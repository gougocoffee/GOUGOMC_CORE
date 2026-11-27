package nethernet

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"
)

// dtlsServer 是 DTLS 1.2 的服务端握手（被动方，RFC 6347）。只支持一个套件：
// TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256，配本端的 P-256 证书；密钥交换曲线在客户端支持的里面挑。
// 不发 HelloVerifyRequest（规范里是可选的），收到 ClientHello 直接回 ServerHello。
//
// 全部收发都发生在 Peer 的读循环里，本类型不需要加锁。
type dtlsServer struct {
	key               *ecdsa.PrivateKey
	certDER           []byte
	expectFingerprint string // 提议里声明的客户端证书指纹（冒号大写十六进制）
	tracef            func(string, ...any)

	state        dtlsState
	client       *dtlsClientHello
	clientRandom [32]byte
	serverRandom [32]byte
	curve        ecdh.Curve
	ecdhKey      *ecdh.PrivateKey
	transcript   []byte // 按 TLS 形式串起来的握手消息，算扩展主密钥与 Finished 用
	master       []byte
	clientKey    []byte // 客户端写密钥与隐式盐，收到 CCS 后装进接收状态
	clientIV     [aeadIVLen]byte
	serverKey    []byte
	serverIV     [aeadIVLen]byte
	recvReady    bool

	inbound        dtlsInbound
	flight1        []dtlsFlightMessage // ServerHello..ServerHelloDone，客户端重发 ClientHello 时重发
	flight2        []dtlsFlightMessage // CCS 之后的 Finished，客户端重发末尾飞行时重发
	lastRetransmit time.Time
}

type dtlsFlightMessage struct {
	typ    byte
	msgSeq uint16
	body   []byte
}

type dtlsState int

const (
	dtlsWaitClientHello dtlsState = iota
	dtlsWaitClientKeyExchange
	dtlsWaitClientFinished
	dtlsEstablished
)

const alertUnexpectedMessage byte = 10

func newDTLSServer(key *ecdsa.PrivateKey, certDER []byte, expectFingerprint string, tracef func(string, ...any)) *dtlsServer {
	if tracef == nil {
		tracef = func(string, ...any) {}
	}
	return &dtlsServer{key: key, certDER: certDER, expectFingerprint: expectFingerprint, tracef: tracef}
}

// Established 在握手完成后为 true。
func (s *dtlsServer) Established() bool { return s.state == dtlsEstablished }

// handle 处理客户端发来的一个数据报：要回的数据报逐条追加到 out，返回收到的应用数据。
// 返回错误表示握手无法继续，调用方应结束这条连接。
func (s *dtlsServer) handle(b []byte, send *dtlsWriteState, recv *dtlsReadState, out *[][]byte) (app [][]byte, err error) {
	for len(b) > 0 {
		h, body, rest, perr := parseDTLSRecord(b)
		if perr != nil {
			s.tracef("丢弃残缺的 DTLS 数据报 长度=%d", len(b))
			return app, nil
		}
		b = rest
		if h.epoch > 1 {
			continue
		}
		plain, derr := recv.decryptRecord(h, body)
		if derr != nil {
			if s.recvReady || s.state == dtlsEstablished {
				s.tracef("丢弃无法解密的记录：%s", derr)
				continue
			}
			return nil, s.fail(send, out, alertBadRecordMAC, derr)
		}
		switch h.typ {
		case recordAlert:
			if len(plain) < 2 {
				return nil, s.fail(send, out, alertDecodeError, errors.New("告警记录长度不对"))
			}
			if plain[0] == 1 {
				s.tracef("客户端告警（警告）描述=%d", plain[1])
				continue
			}
			return nil, fmt.Errorf("客户端回告警终止握手 级别=%d 描述=%d", plain[0], plain[1])
		case recordChangeCipherSpec:
			if s.master == nil || len(plain) != 1 || plain[0] != 1 {
				continue
			}
			if !s.recvReady {
				gcm, gerr := newAEAD(s.clientKey)
				if gerr != nil {
					return nil, s.fail(send, out, alertInternalError, gerr)
				}
				recv.gcm, recv.iv, s.recvReady = gcm, s.clientIV, true
				s.tracef("客户端切换密码规范，接收密钥已安装")
			}
		case recordHandshake:
			if herr := s.handleHandshakeRecord(h, plain, send, out); herr != nil {
				return nil, herr
			}
		case recordApplicationData:
			if s.state == dtlsEstablished && h.epoch == 1 {
				app = append(app, plain)
			} else {
				s.tracef("握手未完成就收到应用数据 长度=%d", len(plain))
			}
		default:
			s.tracef("忽略 DTLS 记录类型=%d 长度=%d", h.typ, len(plain))
		}
	}
	return app, nil
}

func (s *dtlsServer) handleHandshakeRecord(h dtlsRecordHeader, plain []byte, send *dtlsWriteState, out *[][]byte) error {
	for len(plain) > 0 {
		hh, frag, r, herr := parseDTLSHandshake(plain)
		if herr != nil {
			return s.fail(send, out, alertDecodeError, herr)
		}
		plain = r
		now := time.Now()
		switch {
		// 客户端没收到第一组回复，重发 ClientHello：原样重发第一组（限一秒一次）。
		case s.state == dtlsWaitClientKeyExchange && hh.typ == handshakeClientHello && hh.fragOff == 0:
			if now.Sub(s.lastRetransmit) >= time.Second {
				s.lastRetransmit = now
				s.tracef("客户端重发 ClientHello，重发第一组握手消息")
				if err := s.sendFlight(send, out, s.flight1); err != nil {
					return err
				}
			}
			continue
		// 客户端没收到 CCS+Finished，重发末尾飞行：重发第二组。重复的 Finished 会被重组器忽略，
		// 所以要在重组之前按记录内容识别。
		case s.state == dtlsEstablished && h.epoch == 1 && hh.typ == handshakeFinished:
			if now.Sub(s.lastRetransmit) >= time.Second {
				s.lastRetransmit = now
				s.tracef("客户端重发 Finished，重发 CCS 与 Finished")
				*out = append(*out, s.ccsDatagram())
				if err := s.sendFlight(send, out, s.flight2); err != nil {
					return err
				}
			}
			continue
		}
		for _, m := range s.inbound.push(hh, frag) {
			if err := s.handleMessage(m, h.epoch == 1, send, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *dtlsServer) handleMessage(m dtlsMessage, encrypted bool, send *dtlsWriteState, out *[][]byte) error {
	switch m.typ {
	case handshakeClientHello:
		if s.state == dtlsWaitClientHello {
			return s.onClientHello(m.body, m.seq, send, out)
		}
	case handshakeCertificate:
		if s.state == dtlsWaitClientKeyExchange {
			return s.onClientCertificate(m.body, m.seq, send, out)
		}
	case 15: // CertificateVerify：WebRTC 的双向自签证书不要求占有证明，计入握手记录即可
		if s.state == dtlsWaitClientKeyExchange {
			s.transcript = appendTranscript(s.transcript, m.typ, m.seq, m.body)
			return nil
		}
	case handshakeClientKeyExchange:
		if s.state == dtlsWaitClientKeyExchange {
			return s.onClientKeyExchange(m.body, m.seq, send, out)
		}
	case handshakeFinished:
		if s.state == dtlsWaitClientFinished {
			if !encrypted {
				return s.fail(send, out, alertUnexpectedMessage, errors.New("客户端的 Finished 没有加密"))
			}
			return s.onFinished(m.body, m.seq, send, out)
		}
	}
	s.tracef("忽略握手消息 类型=%d 长度=%d", m.typ, len(m.body))
	return nil
}

// onClientHello 选套件与曲线，生成临时密钥，发出 ServerHello、Certificate、ServerKeyExchange、ServerHelloDone。
func (s *dtlsServer) onClientHello(body []byte, msgSeq uint16, send *dtlsWriteState, out *[][]byte) error {
	c, err := parseClientHello(body)
	if err != nil {
		return s.fail(send, out, alertDecodeError, err)
	}
	if !c.hasSuite(suiteECDHEECDSAAES128GCM) {
		return s.fail(send, out, alertHandshakeFailure, fmt.Errorf("客户端不支持 ECDHE_ECDSA_AES_128_GCM_SHA256，套件=%x", c.cipherSuites))
	}
	sigAlg, ok := c.pickSignatureAlgorithm()
	if !ok {
		return s.fail(send, out, alertHandshakeFailure, fmt.Errorf("客户端没有可用的 ECDSA+SHA256 签名算法：%x", c.sigAlgs))
	}
	// 曲线优先级：X25519 > P-256 > P-384。客户端没发 supported_groups 时按 RFC 4492 默认可用 P-256。
	var curveID uint16
	switch {
	case c.hasGroup(namedCurveX25519):
		curveID = namedCurveX25519
	case c.hasGroup(namedCurveP256) || len(c.supportedGroups) == 0:
		curveID = namedCurveP256
	case c.hasGroup(namedCurveP384):
		curveID = namedCurveP384
	default:
		return s.fail(send, out, alertHandshakeFailure, fmt.Errorf("没有共同支持的曲线：%x", c.supportedGroups))
	}
	switch curveID {
	case namedCurveX25519:
		s.curve = ecdh.X25519()
	case namedCurveP256:
		s.curve = ecdh.P256()
	case namedCurveP384:
		s.curve = ecdh.P384()
	}
	s.ecdhKey, err = s.curve.GenerateKey(rand.Reader)
	if err != nil {
		return s.fail(send, out, alertInternalError, err)
	}
	if _, err = rand.Read(s.serverRandom[:]); err != nil {
		return s.fail(send, out, alertInternalError, err)
	}
	s.client, s.clientRandom = c, c.random
	s.transcript = appendTranscript(nil, handshakeClientHello, msgSeq, body)

	sh := buildServerHello(s.serverRandom, suiteECDHEECDSAAES128GCM, c.extendedMasterSecret, c.pointFormats != nil, c.renegotiationInfo)
	cert := buildCertificate(s.certDER)
	pub := s.ecdhKey.PublicKey().Bytes()
	skeHead := buildServerKeyExchange(curveID, pub, sigAlg, nil)
	params := skeHead[:len(skeHead)-4] // 签名覆盖 params：曲线 + 公钥
	sig, err := signServerKeyExchange(s.key, s.clientRandom, s.serverRandom, params)
	if err != nil {
		return s.fail(send, out, alertInternalError, err)
	}
	ske := buildServerKeyExchange(curveID, pub, sigAlg, sig)

	for _, m := range []struct {
		typ  byte
		body []byte
	}{
		{handshakeServerHello, sh},
		{handshakeCertificate, cert},
		{handshakeServerKeyExchange, ske},
		{handshakeServerHelloDone, nil},
	} {
		seq := s.nextMsgSeq()
		s.flight1 = append(s.flight1, dtlsFlightMessage{typ: m.typ, msgSeq: seq, body: m.body})
		s.transcript = appendTranscript(s.transcript, m.typ, seq, m.body)
	}
	s.state = dtlsWaitClientKeyExchange
	s.lastRetransmit = time.Now()
	s.tracef("收到 ClientHello 版本=%04x 套件数=%d 曲线=%x EMS=%v，发出第一组握手消息", c.version, len(c.cipherSuites), curveID, c.extendedMasterSecret)
	return s.sendFlight(send, out, s.flight1)
}

// nextMsgSeq 返回本端下一条握手消息的消息序号。每一方的第一条消息都是 0（RFC 6347 §4.2.2）：
// 不发 HelloVerifyRequest 时 ServerHello 就是 0。客户端按序号从缓存取消息，序号偏了它会无声地一直等。
func (s *dtlsServer) nextMsgSeq() uint16 {
	return uint16(len(s.flight1) + len(s.flight2))
}

// onClientCertificate 核对客户端证书与提议里声明的指纹一致（指纹绑定）。
func (s *dtlsServer) onClientCertificate(body []byte, msgSeq uint16, send *dtlsWriteState, out *[][]byte) error {
	if len(body) < 3 {
		return s.fail(send, out, alertDecodeError, errors.New("Certificate 太短"))
	}
	total := int(uint32(body[0])<<16 | uint32(body[1])<<8 | uint32(body[2]))
	if total+3 != len(body) {
		return s.fail(send, out, alertDecodeError, errors.New("Certificate 长度不符"))
	}
	r := body[3:]
	if len(r) < 3 {
		return s.fail(send, out, alertDecodeError, errors.New("Certificate 列表为空"))
	}
	n := int(uint32(r[0])<<16 | uint32(r[1])<<8 | uint32(r[2]))
	if len(r) < 3+n {
		return s.fail(send, out, alertDecodeError, errors.New("证书长度越界"))
	}
	fp := colonHex(sha256.Sum256(r[3 : 3+n]))
	if s.expectFingerprint != "" && fp != s.expectFingerprint {
		return s.fail(send, out, alertBadRecordMAC, fmt.Errorf("客户端证书指纹与提议不符：%s", fp))
	}
	s.transcript = appendTranscript(s.transcript, handshakeCertificate, msgSeq, body)
	s.tracef("客户端证书指纹核对一致")
	return nil
}

// onClientKeyExchange 完成 ECDH，导出主密钥与密钥块。
func (s *dtlsServer) onClientKeyExchange(body []byte, msgSeq uint16, send *dtlsWriteState, out *[][]byte) error {
	if len(body) < 1 || int(body[0])+1 != len(body) {
		return s.fail(send, out, alertDecodeError, errors.New("ClientKeyExchange 长度不符"))
	}
	remote, err := s.curve.NewPublicKey(body[1:])
	if err != nil {
		return s.fail(send, out, alertIllegalParameter, fmt.Errorf("客户端 ECDH 公钥无效: %w", err))
	}
	preMaster, err := s.ecdhKey.ECDH(remote)
	if err != nil {
		return s.fail(send, out, alertIllegalParameter, fmt.Errorf("ECDH 失败: %w", err))
	}
	s.transcript = appendTranscript(s.transcript, handshakeClientKeyExchange, msgSeq, body)
	sessionHash := sha256.Sum256(s.transcript)
	s.master = deriveMasterSecret(preMaster, s.client.extendedMasterSecret, sessionHash[:], s.clientRandom, s.serverRandom)
	seed := append(append(make([]byte, 0, 64), s.serverRandom[:]...), s.clientRandom[:]...)
	block := psha256(s.master, "key expansion", seed, keyExpansionLen)
	s.clientKey = block[0:aeadKeyLen]
	s.serverKey = block[aeadKeyLen : 2*aeadKeyLen]
	copy(s.clientIV[:], block[2*aeadKeyLen:2*aeadKeyLen+aeadIVLen])
	copy(s.serverIV[:], block[2*aeadKeyLen+aeadIVLen:])
	s.state = dtlsWaitClientFinished
	s.tracef("ECDH 完成，密钥已导出，等客户端 Finished")
	return nil
}

// onFinished 校验客户端 Finished，然后发 CCS、切到纪元 1、发服务端 Finished。
func (s *dtlsServer) onFinished(body []byte, msgSeq uint16, send *dtlsWriteState, out *[][]byte) error {
	want := finishedVerifyData(s.master, "client finished", s.transcript)
	if len(body) != len(want) || subtle.ConstantTimeCompare(body, want) != 1 {
		return s.fail(send, out, alertDecryptError, errors.New("客户端 Finished 校验数据不对"))
	}
	s.transcript = appendTranscript(s.transcript, handshakeFinished, msgSeq, body)
	serverVerify := finishedVerifyData(s.master, "server finished", s.transcript)
	gcm, err := newAEAD(s.serverKey)
	if err != nil {
		return s.fail(send, out, alertInternalError, err)
	}
	ccs, err := send.writeRecord(nil, recordChangeCipherSpec, []byte{1})
	if err != nil {
		return err
	}
	*out = append(*out, ccs)
	send.epoch, send.seq, send.gcm, send.iv = 1, 0, gcm, s.serverIV
	s.flight2 = []dtlsFlightMessage{{typ: handshakeFinished, msgSeq: s.nextMsgSeq(), body: serverVerify}}
	if err := s.sendFlight(send, out, s.flight2); err != nil {
		return err
	}
	s.state = dtlsEstablished
	s.lastRetransmit = time.Now()
	s.tracef("客户端 Finished 校验通过，已发出服务端 Finished")
	return nil
}

// ccsDatagram 是重发用的切换密码规范记录（明文，纪元 0）。CCS 不是握手消息，重复发送无妨。
func (s *dtlsServer) ccsDatagram() []byte {
	var w dtlsWriteState
	out, _ := w.writeRecord(nil, recordChangeCipherSpec, []byte{1})
	return out
}

// sendFlight 把一组握手消息逐条写成记录，合到一个数据报里发出。
func (s *dtlsServer) sendFlight(send *dtlsWriteState, out *[][]byte, flight []dtlsFlightMessage) error {
	var pkt []byte
	for _, m := range flight {
		msg := appendDTLSHandshakeMessage(nil, m.typ, m.msgSeq, m.body)
		var err error
		pkt, err = send.writeRecord(pkt, recordHandshake, msg)
		if err != nil {
			return err
		}
	}
	if len(pkt) > 0 {
		*out = append(*out, pkt)
	}
	return nil
}

// fail 在纪元 0 时回一条致命告警，然后返回错误让调用方结束连接。
func (s *dtlsServer) fail(send *dtlsWriteState, out *[][]byte, desc byte, cause error) error {
	if send.epoch == 0 {
		pkt, _ := send.writeRecord(nil, recordAlert, []byte{dtlsAlertLevel, desc})
		*out = append(*out, pkt)
	}
	return fmt.Errorf("DTLS 握手失败（告警 %d）: %w", desc, cause)
}
