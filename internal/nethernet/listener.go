package nethernet

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Listener 接收客户端的 NetherNet 协商。每个协商单独开一个随机端口的 UDP 套接字，
// 不占用 RakNet 的端口：客户端是主动往服务端候选地址发包的一方。
type Listener struct {
	identity       *serverIdentity
	allowAnonymous bool
	logf           func(string, ...any)
	trace          atomic.Pointer[func(string, ...any)]

	mu     sync.Mutex
	peers  map[*Peer]struct{}
	closed bool
}

// NewListener 读取或生成身份，身份文件保存在 identityPrefix 指定的位置。
func NewListener(identityPrefix string, logf func(string, ...any)) (*Listener, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	identity, err := loadOrCreateServerIdentity(identityPrefix, time.Now())
	if err != nil {
		return nil, fmt.Errorf("加载 NetherNet 身份: %w", err)
	}
	return &Listener{identity: identity, logf: logf, peers: make(map[*Peer]struct{})}, nil
}

// SetAllowAnonymous 决定是否接受没有身份断言的提议。默认不接受。
func (l *Listener) SetAllowAnonymous(allow bool) { l.allowAnonymous = allow }

// SetTraceFunc 设置调试输出函数。传 nil 关闭。
func (l *Listener) SetTraceFunc(f func(string, ...any)) {
	if f == nil {
		l.trace.Store(nil)
		return
	}
	l.trace.Store(&f)
}

// Fingerprint 返回服务端 DTLS 证书的 SHA-256 指纹。
func (l *Listener) Fingerprint() string { return l.identity.fingerprint() }

// Negotiate 处理客户端的 SDP 提议，返回 SDP 应答。networkID 是信令路径里的网络编号，只用于日志。
//
// 目前完成到 DTLS 握手为止：ICE 打通后被动完成 DTLS 1.2 握手；SCTP 数据通道尚未实现。
func (l *Listener) Negotiate(networkID string, offerBytes []byte) ([]byte, error) {
	offer, err := ParseOffer(offerBytes)
	if err != nil {
		return nil, fmt.Errorf("解析提议: %w", err)
	}
	var client *clientIdentity
	if offer.Identity != nil {
		c, err := verifyClientIdentity(offer.Identity, offer.Fingerprint, time.Now())
		if err != nil {
			return nil, fmt.Errorf("校验客户端身份: %w", err)
		}
		client = &c
	} else if !l.allowAnonymous {
		return nil, errors.New("提议不带身份，且未允许匿名连接")
	}
	setup, err := AnswerSetup(offer.Setup)
	if err != nil {
		return nil, err
	}
	if setup != "passive" {
		return nil, errors.New("客户端要求由服务端先发起 DTLS，暂不支持")
	}

	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return nil, errors.New("监听器已关闭")
	}

	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, fmt.Errorf("打开 UDP 套接字: %w", err)
	}
	_ = conn.SetReadBuffer(1 << 20)
	port := conn.LocalAddr().(*net.UDPAddr).Port
	ufrag, pwd, err := randomICECredentials()
	if err != nil {
		conn.Close()
		return nil, err
	}
	attribute, err := l.identity.identityAttribute(l.identity.fingerprint(), time.Now())
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("签发服务端身份: %w", err)
	}
	p := &Peer{
		listener: l,
		conn:     conn,
		addr:     conn.LocalAddr().(*net.UDPAddr),
		closed:   make(chan struct{}),
		offer:    offer,
		client:   client,
		local: localDescription{
			ICEUfrag:    ufrag,
			ICEPwd:      pwd,
			Fingerprint: l.identity.fingerprint(),
			Setup:       setup,
			Candidates:  gatherHostCandidates(port),
			Identity:    attribute,
		},
	}
	p.dtls = newDTLSServer(l.identity.dtlsKey, l.identity.dtlsCert, offer.Fingerprint, p.tracef)
	p.sctp = newSCTPAssoc(5000, p.tracef)
	answer, err := encodeAnswer(p.local)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("生成应答: %w", err)
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		conn.Close()
		return nil, errors.New("监听器已关闭")
	}
	l.peers[p] = struct{}{}
	l.mu.Unlock()

	auth := "匿名"
	if client != nil {
		auth = "已校验身份断言"
	}
	l.logf("NetherNet 协商开始 网络编号=%s 本端端口=%d 候选=%v 客户端候选=%v %s",
		networkID, port, p.local.Candidates, offer.Candidates, auth)
	go p.serve()
	go p.expire()
	return answer, nil
}

// Close 结束全部协商并关闭监听器。
func (l *Listener) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	peers := l.peers
	l.peers = make(map[*Peer]struct{})
	l.mu.Unlock()
	for p := range peers {
		p.close("监听器关闭")
	}
}

func (l *Listener) remove(p *Peer) {
	l.mu.Lock()
	delete(l.peers, p)
	l.mu.Unlock()
}

// Peer 是一条进行中的协商：从收到提议，到 ICE 打通，再到之后的 DTLS 与数据通道。
type Peer struct {
	listener *Listener
	conn     *net.UDPConn
	addr     *net.UDPAddr // 套接字关闭后 conn.LocalAddr() 会变成空，所以在这里存一份
	offer    Offer
	local    localDescription
	client   *clientIdentity // 客户端身份；匿名连接时为 nil

	// remote 是经 ICE 绑定请求确认的客户端地址，此后的数据只认这个来源。
	remote      atomic.Pointer[net.UDPAddr]
	dtlsStarted atomic.Bool

	// DTLS 握手与记录层状态，只在 serve 读循环里访问。
	sctp            *sctpAssoc
	dtls            *dtlsServer
	dtlsSend        dtlsWriteState
	dtlsRecv        dtlsReadState
	dtlsEstablished atomic.Bool

	closeOnce   sync.Once
	closeReason atomic.Value // string
	closed      chan struct{}
}

// 协商各阶段的时限。
const (
	iceTimeout  = 20 * time.Second // 收到提议后，等客户端第一个绑定请求
	dtlsTimeout = 30 * time.Second // ICE 打通后，等客户端开始 DTLS 握手
)

// RemoteAddr 返回经 ICE 确认的客户端地址，尚未打通时为 nil。
func (p *Peer) RemoteAddr() *net.UDPAddr { return p.remote.Load() }

// Closed 在协商结束时关闭。
func (p *Peer) Closed() <-chan struct{} { return p.closed }

// CloseReason 返回协商结束的原因，尚未结束时为空字符串。
func (p *Peer) CloseReason() string {
	if r, ok := p.closeReason.Load().(string); ok {
		return r
	}
	return ""
}

// LocalAddr 返回本端为这条协商打开的 UDP 地址。
func (p *Peer) LocalAddr() *net.UDPAddr { return p.addr }

// Offer 返回客户端的提议。
func (p *Peer) Offer() Offer { return p.offer }

func (p *Peer) tracef(format string, a ...any) {
	if f := p.listener.trace.Load(); f != nil {
		(*f)(fmt.Sprintf("NetherNet %s "+format, append([]any{p.LocalAddr()}, a...)...))
	}
}

func (p *Peer) close(reason string) {
	p.closeOnce.Do(func() {
		p.closeReason.Store(reason)
		close(p.closed)
		_ = p.conn.Close()
		p.listener.remove(p)
		p.listener.logf("NetherNet 协商结束 %s 客户端=%s：%s", p.LocalAddr(), p.RemoteAddr(), reason)
	})
}

// expire 在各阶段超时后结束协商。
func (p *Peer) expire() {
	timer := time.NewTimer(iceTimeout)
	defer timer.Stop()
	select {
	case <-p.closed:
		return
	case <-timer.C:
	}
	if p.RemoteAddr() == nil {
		p.close(fmt.Sprintf("ICE 超时：%d 秒内没有收到客户端的绑定请求", int(iceTimeout/time.Second)))
		return
	}
	timer.Reset(dtlsTimeout)
	select {
	case <-p.closed:
		return
	case <-timer.C:
	}
	if !p.dtlsEstablished.Load() {
		if !p.dtlsStarted.Load() {
			p.close(fmt.Sprintf("DTLS 超时：ICE 打通后 %d 秒内客户端没有开始握手", int(dtlsTimeout/time.Second)))
		} else {
			p.close(fmt.Sprintf("DTLS 超时：握手开始后 %d 秒内没有完成", int(dtlsTimeout/time.Second)))
		}
	}
}

// serve 是这条协商唯一的读循环。
func (p *Peer) serve() {
	buf := make([]byte, 65535)
	for {
		n, addr, err := p.conn.ReadFrom(buf)
		if err != nil {
			return // 套接字已关闭
		}
		from, ok := addr.(*net.UDPAddr)
		if !ok || n == 0 {
			continue
		}
		b := buf[:n]
		if isSTUN(b) {
			p.handleSTUN(b, from)
			continue
		}
		remote := p.remote.Load()
		if remote == nil || !remote.IP.Equal(from.IP) || remote.Port != from.Port {
			p.tracef("丢弃非 ICE 来源 %s 的数据报 长度=%d 头部=% x", from, n, b[:min(n, 16)])
			continue
		}
		switch {
		case isDTLSRecord(b):
			p.handleDTLS(b, from)
		default:
			p.tracef("来自 %s 的未知数据报 长度=%d 头部=% x", from, n, b[:min(n, 16)])
		}
	}
}

// handleSTUN 应答客户端的绑定请求。请求必须带正确的用户名和用本端密码算出的完整性校验。
func (p *Peer) handleSTUN(b []byte, from *net.UDPAddr) {
	m, ok := parseSTUN(b)
	if !ok || m.typ != stunBindingRequest {
		p.tracef("忽略 STUN 消息 %s 类型=0x%04x 长度=%d", from, m.typ, len(b))
		return
	}
	if string(m.attrs[attrUsername]) != p.local.ICEUfrag+":"+p.offer.ICEUfrag {
		p.tracef("绑定请求 %s 的用户名不对：%q", from, m.attrs[attrUsername])
		return
	}
	if !m.checkIntegrity(b, []byte(p.local.ICEPwd)) {
		p.tracef("绑定请求 %s 的完整性校验失败", from)
		return
	}
	if present, valid := m.checkFingerprint(b); present && !valid {
		p.tracef("绑定请求 %s 的指纹校验失败", from)
		return
	}
	resp := newStunBuilder()
	resp.attr(attrXORMappedAddress, xorAddress(m.txid, from))
	if _, err := p.conn.WriteTo(resp.finish(stunBindingSuccess, m.txid, []byte(p.local.ICEPwd)), from); err != nil {
		p.close("应答绑定请求失败: " + err.Error())
		return
	}
	sel := *from
	if p.remote.CompareAndSwap(nil, &sel) {
		p.listener.logf("NetherNet ICE 打通 %s 客户端=%s", p.LocalAddr(), from)
	} else {
		p.tracef("应答绑定请求 %s", from)
	}
}

// handleDTLS 处理来自已确认地址的 DTLS 记录：驱动握手状态机，把要回的数据报发回去。
func (p *Peer) handleDTLS(b []byte, from *net.UDPAddr) {
	if p.dtlsStarted.CompareAndSwap(false, true) {
		p.listener.logf("NetherNet 客户端开始 DTLS 握手 %s 客户端=%s 首个记录 类型=%d 长度=%d",
			p.LocalAddr(), from, b[0], len(b))
	}
	var out [][]byte
	app, err := p.dtls.handle(b, &p.dtlsSend, &p.dtlsRecv, &out)
	for _, pkt := range out {
		p.tracef("发出 DTLS 数据报 %s 长度=%d 头=% x", from, len(pkt), pkt[:min(len(pkt), 16)])
		if _, werr := p.conn.WriteTo(pkt, from); werr != nil {
			p.close("发送 DTLS 数据报失败: " + werr.Error())
			return
		}
	}
	if err != nil {
		p.close(err.Error())
		return
	}
	if p.dtls.Established() && p.dtlsEstablished.CompareAndSwap(false, true) {
		p.listener.logf("NetherNet DTLS 握手完成 %s 客户端=%s（SCTP 数据通道尚未实现）", p.LocalAddr(), from)
	}
	for _, a := range app {
		p.handleSCTP(a, from)
	}
}

// handleSCTP 把 DTLS 解密出的应用数据交给 SCTP 关联，回包再经 DTLS 加密发回。
func (p *Peer) handleSCTP(a []byte, from *net.UDPAddr) {
	var sout [][]byte
	msgs, err := p.sctp.handle(a, &sout)
	p.sctp.retransmit(time.Now(), &sout)
	for _, pkt := range sout {
		rec, werr := p.dtlsSend.writeRecord(nil, recordApplicationData, pkt)
		if werr != nil {
			p.close("加密 SCTP 回包失败: " + werr.Error())
			return
		}
		if _, werr := p.conn.WriteTo(rec, from); werr != nil {
			p.close("发送 SCTP 回包失败: " + werr.Error())
			return
		}
	}
	if err != nil {
		p.close(err.Error())
		return
	}
	for _, m := range msgs {
		p.handleChannelMessage(m, from)
	}
}

// sendSCTP 把一条用户消息经 SCTP/DCEP 通道发出（当前用于 DCEP 应答）。
func (p *Peer) sendSCTP(stream uint16, ppid uint32, data []byte, from *net.UDPAddr) {
	var sout [][]byte
	p.sctp.send(stream, ppid, data, &sout)
	for _, pkt := range sout {
		rec, err := p.dtlsSend.writeRecord(nil, recordApplicationData, pkt)
		if err != nil {
			p.close("加密 SCTP 数据失败: " + err.Error())
			return
		}
		if _, err := p.conn.WriteTo(rec, from); err != nil {
			p.close("发送 SCTP 数据失败: " + err.Error())
			return
		}
	}
}

// handleChannelMessage 处理数据通道消息：PPID 50 是 DCEP 控制，其余是通道用户数据。
func (p *Peer) handleChannelMessage(m SCTPMessage, from *net.UDPAddr) {
	if m.PPID == sctpPPIDDCEP {
		if len(m.Data) > 0 && m.Data[0] == dcepOpen {
			ch, err := parseDCEPOpen(m.Data)
			if err != nil {
				p.tracef("DCEP OPEN 解析失败: %v", err)
				return
			}
			p.sctp.channels[m.Stream] = ch
			p.listener.logf("NetherNet 数据通道已打开 %s 流=%d 标签=%q 类型=%d（游戏包接入尚未实现）",
				p.LocalAddr(), m.Stream, ch.Label, ch.ChannelType)
			p.sendSCTP(m.Stream, sctpPPIDDCEP, []byte{dcepAck}, from)
		}
		return
	}
	ch := p.sctp.channels[m.Stream]
	label := ""
	if ch != nil {
		label = ch.Label
	}
	p.tracef("数据通道消息 %s 流=%d 标签=%q PPID=%d 长度=%d 头部=% x", from, m.Stream, label, m.PPID, len(m.Data), m.Data[:min(len(m.Data), 48)])
}

// isDTLSRecord 判断数据报是不是 DTLS 记录层报文。
func isDTLSRecord(b []byte) bool {
	return len(b) >= 13 && b[0] >= 20 && b[0] <= 23 && b[1] == 0xfe && (b[2] == 0xfd || b[2] == 0xff)
}
