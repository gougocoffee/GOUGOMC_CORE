package nethernet

import (
	"crypto/ecdsa"
	"encoding/binary"
	"errors"
)

// DTLS 握手消息头（RFC 6347 第 4.2.2 节）：类型 1、长度 3、消息序号 2、分片偏移 3、分片长度 3。
// 比 TLS 的握手头多出后三项，用来在没有可靠传输的情况下重组和去重。
const (
	dtlsHandshakeHeaderLen = 12

	handshakeClientHello       byte = 1
	handshakeServerHello       byte = 2
	handshakeCertificate       byte = 11
	handshakeServerKeyExchange byte = 12
	handshakeServerHelloDone   byte = 14
	handshakeClientKeyExchange byte = 16
	handshakeFinished          byte = 20

	// 唯一支持的套件：TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256（RFC 5289 第 2 节）。
	suiteECDHEECDSAAES128GCM uint16 = 0xc02b

	namedCurveX25519   uint16 = 0x001d
	namedCurveP256     uint16 = 0x0017
	namedCurveP384     uint16 = 0x0018
	extSupportedGroups uint16 = 10
	extPointFormats    uint16 = 11
	extSignatureAlgs   uint16 = 13
	extEncryptThenMAC  uint16 = 22
	extMasterSecret    uint16 = 23
	extRenegotiation   uint16 = 0xff01

	sigAlgECDSAP256SHA256 uint16 = 0x0403
	sigAlgECDSASHA256     uint16 = 0x0303

	// 告警描述（RFC 5246 第 7.2 节）。
	alertHandshakeFailure byte = 40
	alertBadRecordMAC     byte = 20
	alertDecodeError      byte = 50
	alertDecryptError     byte = 51
	alertInternalError    byte = 80
	alertIllegalParameter byte = 47
)

var (
	errBadHandshake   = errors.New("不是完整的 DTLS 握手消息")
	errBadClientHello = errors.New("ClientHello 格式不对")
)

type dtlsHandshakeHeader struct {
	typ     byte
	length  int
	msgSeq  uint16
	fragOff int
	fragLen int
}

// parseDTLSHandshake 解析一个握手分片，返回头部、分片正文与余下的字节。
func parseDTLSHandshake(b []byte) (h dtlsHandshakeHeader, frag, rest []byte, err error) {
	if len(b) < dtlsHandshakeHeaderLen {
		return h, nil, nil, errBadHandshake
	}
	n := int(uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]))
	off := int(uint32(b[6])<<16 | uint32(b[7])<<8 | uint32(b[8]))
	fn := int(uint32(b[9])<<16 | uint32(b[10])<<8 | uint32(b[11]))
	if off+fn > n || len(b) < dtlsHandshakeHeaderLen+fn {
		return h, nil, nil, errBadHandshake
	}
	h.typ, h.length, h.msgSeq, h.fragOff, h.fragLen = b[0], n, binary.BigEndian.Uint16(b[4:6]), off, fn
	return h, b[dtlsHandshakeHeaderLen : dtlsHandshakeHeaderLen+fn], b[dtlsHandshakeHeaderLen+fn:], nil
}

// appendDTLSHandshakeMessage 追加一条完整的握手消息（不分片）。
func appendDTLSHandshakeMessage(dst []byte, typ byte, msgSeq uint16, body []byte) []byte {
	dst = append(dst, typ, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)), byte(msgSeq>>8), byte(msgSeq), 0, 0, 0,
		byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
	return append(dst, body...)
}

// appendTranscript 把一条握手消息按 DTLS 的形式（类型 1、长度 3、消息序号 2、分片偏移 3=0、
// 分片长度 3=全长、正文）接到握手记录后面，用于算扩展主密钥和 Finished。
// 实测对端（Pion 与真实客户端）的会话哈希与 Finished 都覆盖带消息序号的 DTLS 握手头，
// 用 TLS 的四字节头会算出不同的主密钥。不含记录头。
func appendTranscript(transcript []byte, typ byte, msgSeq uint16, body []byte) []byte {
	transcript = append(transcript, typ, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)),
		byte(msgSeq>>8), byte(msgSeq), 0, 0, 0, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
	return append(transcript, body...)
}

// dtlsMessage 是一条重组完成的握手消息。
type dtlsMessage struct {
	typ  byte
	seq  uint16
	body []byte
}

// dtlsInbound 按消息序号重组握手消息。分片按偏移写进预留的正文里，每个字节是否已到用一张位图记，
// 这样重复或互相覆盖的分片不会把计数算错。只有序号为 expected 的那条收齐后才交付，再依次看下一条。
type dtlsInbound struct {
	expected uint16
	parts    map[uint16]*dtlsPartial
}

type dtlsPartial struct {
	typ  byte
	body []byte
	got  []bool
	need int
}

// push 存入一个分片，返回此刻可以按序交付的消息。seq 早于 expected 的是重复消息，直接忽略。
func (in *dtlsInbound) push(h dtlsHandshakeHeader, frag []byte) []dtlsMessage {
	if h.msgSeq < in.expected || h.length > 1<<16 {
		return nil
	}
	if in.parts == nil {
		in.parts = make(map[uint16]*dtlsPartial)
	}
	p := in.parts[h.msgSeq]
	if p == nil {
		p = &dtlsPartial{typ: h.typ, body: make([]byte, h.length), got: make([]bool, h.length), need: h.length}
		in.parts[h.msgSeq] = p
	}
	if p.typ != h.typ || h.fragOff+h.fragLen > len(p.body) {
		return nil
	}
	copy(p.body[h.fragOff:], frag)
	for i := h.fragOff; i < h.fragOff+h.fragLen; i++ {
		if !p.got[i] {
			p.got[i] = true
			p.need--
		}
	}
	var out []dtlsMessage
	for {
		p := in.parts[in.expected]
		if p == nil || p.need != 0 {
			return out
		}
		out = append(out, dtlsMessage{typ: p.typ, seq: in.expected, body: p.body})
		delete(in.parts, in.expected)
		in.expected++
	}
}

// dtlsClientHello 是解析后的 ClientHello（RFC 5246 第 7.4.1.2 节，DTLS 多一个 cookie 字段）。
type dtlsClientHello struct {
	version              uint16
	random               [32]byte
	cipherSuites         []uint16
	supportedGroups      []uint16
	sigAlgs              []uint16
	pointFormats         []byte
	extendedMasterSecret bool
	renegotiationInfo    bool
}

func parseClientHello(b []byte) (*dtlsClientHello, error) {
	c := &dtlsClientHello{}
	// 版本 2、随机数 32、会话编号长度 1 及编号 0..32、cookie 长度 1 及内容 0..255。
	if len(b) < 35 || int(b[34]) > 32 {
		return nil, errBadClientHello
	}
	c.version = binary.BigEndian.Uint16(b[0:2])
	copy(c.random[:], b[2:34])
	r := b[35:]
	if len(r) < int(b[34])+1 {
		return nil, errBadClientHello
	}
	r = r[int(b[34]):]
	// cookie
	cookieLen := int(r[0])
	if len(r) < 1+cookieLen+2 {
		return nil, errBadClientHello
	}
	r = r[1+cookieLen:]
	// 套件列表
	n := int(binary.BigEndian.Uint16(r[0:2]))
	if n < 2 || n%2 != 0 || len(r) < 2+n+1 {
		return nil, errBadClientHello
	}
	for i := 0; i < n; i += 2 {
		c.cipherSuites = append(c.cipherSuites, binary.BigEndian.Uint16(r[2+i:4+i]))
	}
	r = r[2+n:]
	// 压缩方法
	m := int(r[0])
	if m == 0 || len(r) < 1+m {
		return nil, errBadClientHello
	}
	r = r[1+m:]
	// 扩展可以没有
	if len(r) == 0 {
		return c, nil
	}
	if len(r) < 2 || len(r)-2 != int(binary.BigEndian.Uint16(r[0:2])) {
		return nil, errBadClientHello
	}
	r = r[2:]
	for len(r) > 0 {
		if len(r) < 4 {
			return nil, errBadClientHello
		}
		typ, n := binary.BigEndian.Uint16(r[0:2]), int(binary.BigEndian.Uint16(r[2:4]))
		if len(r) < 4+n {
			return nil, errBadClientHello
		}
		data := r[4 : 4+n]
		r = r[4+n:]
		switch typ {
		case extSupportedGroups:
			if n < 2 || int(binary.BigEndian.Uint16(data[0:2]))+2 != n || n%2 != 0 {
				return nil, errBadClientHello
			}
			for i := 2; i < n; i += 2 {
				c.supportedGroups = append(c.supportedGroups, binary.BigEndian.Uint16(data[i:i+2]))
			}
		case extPointFormats:
			if n < 1 || int(data[0])+1 != n {
				return nil, errBadClientHello
			}
			c.pointFormats = data[1:]
		case extSignatureAlgs:
			if n < 2 || n%2 != 0 || int(binary.BigEndian.Uint16(data[0:2]))+2 != n {
				return nil, errBadClientHello
			}
			for i := 2; i < n; i += 2 {
				c.sigAlgs = append(c.sigAlgs, binary.BigEndian.Uint16(data[i:i+2]))
			}
		case extMasterSecret:
			c.extendedMasterSecret = n == 0
		case extRenegotiation:
			c.renegotiationInfo = true
		}
	}
	return c, nil
}

func (c *dtlsClientHello) hasSuite(s uint16) bool {
	for _, v := range c.cipherSuites {
		if v == s {
			return true
		}
	}
	return false
}

func (c *dtlsClientHello) hasGroup(g uint16) bool {
	for _, v := range c.supportedGroups {
		if v == g {
			return true
		}
	}
	return false
}

// pickSignatureAlgorithm 返回用来签 ServerKeyExchange 的算法。证书是 P-256 的，所以优先
// ecdsa_secp256r1_sha256；客户端没列它时，退而接受不指定曲线的 ecdsa_sha256。
func (c *dtlsClientHello) pickSignatureAlgorithm() (uint16, bool) {
	for _, want := range []uint16{sigAlgECDSAP256SHA256, sigAlgECDSASHA256} {
		for _, v := range c.sigAlgs {
			if v == want {
				return want, true
			}
		}
	}
	return 0, false
}

// buildServerHello 编码 ServerHello：版本、随机数、空会话编号、套件、无压缩，然后是回给客户端的扩展。
func buildServerHello(random [32]byte, suite uint16, ems, pointFormats, renegotiation bool) []byte {
	b := make([]byte, 0, 64)
	b = append(b, dtlsVersionMajor, dtlsVersionMinor)
	b = append(b, random[:]...)
	b = append(b, 0) // 会话编号：空
	b = binary.BigEndian.AppendUint16(b, suite)
	b = append(b, 0) // 压缩方法：无
	var ext []byte
	if renegotiation {
		ext = binary.BigEndian.AppendUint16(ext, extRenegotiation)
		ext = binary.BigEndian.AppendUint16(ext, 1)
		ext = append(ext, 0) // renegotiated_connection 长度为 0
	}
	if pointFormats {
		ext = binary.BigEndian.AppendUint16(ext, extPointFormats)
		ext = binary.BigEndian.AppendUint16(ext, 2)
		ext = append(ext, 1, 0) // 只用未压缩点
	}
	if ems {
		ext = binary.BigEndian.AppendUint16(ext, extMasterSecret)
		ext = binary.BigEndian.AppendUint16(ext, 0)
	}
	b = binary.BigEndian.AppendUint16(b, uint16(len(ext)))
	return append(b, ext...)
}

// buildCertificate 编码 Certificate：三字节的总长度，后面每张证书再各带三字节长度。
func buildCertificate(certDER []byte) []byte {
	b := make([]byte, 3, 3+3+len(certDER))
	putUint24(b, 3+len(certDER))
	var head [3]byte
	putUint24(head[:], len(certDER))
	b = append(b, head[:]...)
	return append(b, certDER...)
}

// buildServerKeyExchange 编码 ECDHE 的 ServerKeyExchange（RFC 4492 第 5.4 节）：
// 命名曲线、临时公钥，然后是对 params 的签名。
func buildServerKeyExchange(curve uint16, pub []byte, sigAlg uint16, sig []byte) []byte {
	b := []byte{3, byte(curve >> 8), byte(curve), byte(len(pub))}
	b = append(b, pub...)
	b = append(b, byte(sigAlg>>8), byte(sigAlg), byte(len(sig)>>8), byte(len(sig)))
	return append(b, sig...)
}

func putUint24(b []byte, v int) {
	b[0], b[1], b[2] = byte(v>>16), byte(v>>8), byte(v)
}

// signServerKeyExchange 对「客户端随机数‖服务端随机数‖params」做 SHA-256 后用证书私钥签名。
// TLS 1.2 握手里的 ECDSA 签名是 DER 编码的序列（RFC 4492 第 5.4 节）。
func signServerKeyExchange(key *ecdsa.PrivateKey, clientRandom, serverRandom [32]byte, params []byte) ([]byte, error) {
	h := newHandshakeHash()
	h.Write(clientRandom[:])
	h.Write(serverRandom[:])
	h.Write(params)
	return ecdsaSign(key, h.Sum(nil))
}
