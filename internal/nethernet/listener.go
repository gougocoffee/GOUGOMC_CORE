package nethernet

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"gougomc/core/internal/server"
	"gougomc/core/internal/world"
)

// Listener 接收客户端的 NetherNet 协商。每个协商单独开一个随机端口的 UDP 套接字，
// 不占用 RakNet 的端口：客户端是主动往服务端候选地址发包的一方。
type Listener struct {
	identity       *serverIdentity
	allowAnonymous bool
	logf           func(string, ...any)
	trace          atomic.Pointer[func(string, ...any)]
	world          *world.Provider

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

// SetWorld 绑定世界提供器，NetherNet 会话进世界前会注入到 Session。
func (l *Listener) SetWorld(p *world.Provider) { l.world = p }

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
	p.reliableStream = -1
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
	reliableStream  int // 可靠数据通道的流编号，-1 表示还没打开
	inbox           chan []byte
	asm             []byte     // 可靠通道分段重组缓冲（仅读循环触碰）
	asmRemaining    int        // 上一段承诺的剩余段数
	sendMu          sync.Mutex // 保护 sctp 与 dtlsSend：读循环和登录 goroutine 都会发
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
		p.listener.logf("NetherNet DTLS 握手完成 %s 客户端=%s（进入 SCTP 数据通道阶段）", p.LocalAddr(), from)
		go p.sctpTimerLoop()
	}
	for _, a := range app {
		p.handleSCTP(a, from)
	}
}

// handleSCTP 把 DTLS 解密出的应用数据交给 SCTP 关联，回包再经 DTLS 加密发回。
func (p *Peer) handleSCTP(a []byte, from *net.UDPAddr) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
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
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.sendSCTPLocked(stream, ppid, data, from)
}

// sendSCTPLocked 是 sendSCTP 的无锁内核，供已持有 sendMu 的读循环调用。
// Go 的互斥锁不可重入：读循环里再调 sendSCTP 会自己锁死自己。
func (p *Peer) sendSCTPLocked(stream uint16, ppid uint32, data []byte, from *net.UDPAddr) {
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
			p.listener.logf("NetherNet 数据通道已打开 %s 流=%d 标签=%q 类型=%d",
				p.LocalAddr(), m.Stream, ch.Label, ch.ChannelType)
			p.sendSCTPLocked(m.Stream, sctpPPIDDCEP, []byte{dcepAck}, from)
			if ch.Label == "ReliableDataChannel" && p.reliableStream < 0 {
				p.reliableStream = int(m.Stream)
				p.inbox = make(chan []byte, 256)
				go p.serveSession()
			}
		}
		return
	}
	ch := p.sctp.channels[m.Stream]
	label := ""
	if ch != nil {
		label = ch.Label
	}
	p.tracef("数据通道消息 %s 流=%d 标签=%q PPID=%d 长度=%d 头部=% x", from, m.Stream, label, m.PPID, len(m.Data), m.Data[:min(len(m.Data), 48)])
	if int(m.Stream) == p.reliableStream && p.inbox != nil {
		p.feedReliable(m.Data)
	}
}

// feedReliable 按「剩余段数」重组可靠通道消息：每段首字节是剩余段数，
// 从 总段数-1 递减到 0（最后一段）。重组完整后才交给登录流程。
func (p *Peer) feedReliable(b []byte) {
	if len(b) == 0 {
		p.tracef("可靠通道空消息，丢弃")
		return
	}
	rem := int(b[0])
	if p.asmRemaining > 0 && rem != p.asmRemaining-1 {
		p.tracef("可靠通道段数不连续：期望 %d 实得 %d，丢弃整条消息", p.asmRemaining-1, rem)
		p.asm, p.asmRemaining = nil, 0
		return
	}
	p.asm = append(p.asm, b[1:]...)
	if rem > 0 {
		p.asmRemaining = rem
		return
	}
	data := p.asm
	p.asm, p.asmRemaining = nil, 0
	select {
	case p.inbox <- data:
	default:
		p.tracef("可靠通道收件箱已满，丢弃 %d 字节", len(data))
	}
}

// serveSession 把可靠数据通道桥接到入服流程：登录、加密握手，然后持续读包。
func (p *Peer) serveSession() {
	t := &channelTransport{p: p}
	s, err := server.Login(t, p.listener.logf)
	if err != nil {
		p.listener.logf("NetherNet 登录失败 %s: %v", p.LocalAddr(), err)
		p.close("登录失败: " + err.Error())
		return
	}
	s.SetWorld(p.listener.world)
	id := s.Identity
	auth := "离线"
	switch {
	case id.Authenticated:
		auth = "Xbox Live 已验证"
	case id.Unverified:
		auth = "新式令牌，未校验"
	}
	p.listener.logf("NetherNet 登录成功 %s 名称=%q XUID=%q 身份=%s 认证=%s 设备=%d 版本=%s",
		p.LocalAddr(), id.DisplayName, id.XUID, id.UUID, auth, s.Client.DeviceOS, s.Client.GameVersion)
	if err := s.Serve(); err != nil {
		p.listener.logf("NetherNet 会话结束 %s: %v", p.LocalAddr(), err)
	}
	p.close("会话结束")
}

// channelTransport 把可靠数据通道适配成入服流程要的 Transport。
type channelTransport struct {
	p *Peer
}

func (t *channelTransport) ReadPacket() ([]byte, error) {
	timer := time.NewTimer(server.LoginTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case b := <-t.p.inbox:
		return b, nil
	case <-t.p.closed:
		return nil, errors.New("连接已关闭")
	case <-timer.C:
		return nil, errors.New("可靠通道读超时")
	}
}

func (t *channelTransport) WritePacket(b []byte) error {
	remote := t.p.remote.Load()
	if remote == nil {
		return errors.New("还没有确认的客户端地址")
	}
	segs, err := segmentForChannel(b, channelSegmentSize)
	if err != nil {
		return err
	}
	for _, seg := range segs {
		t.p.sendSCTP(uint16(t.p.reliableStream), sctpPPIDBinary, seg, remote)
	}
	return nil
}

// BatchHeader 返回 nil：NetherNet 通道上的批次没有 0xfe 头。
func (t *channelTransport) BatchHeader() []byte { return nil }

// DisableEncryption 报告 true：DTLS 已加密，不做 Minecraft 层加密握手。
func (t *channelTransport) DisableEncryption() bool { return true }

// channelSegmentSize 是单个通道分段的载荷上限，取保守值，远小于 SCTP 消息上限。
const channelSegmentSize = 10000

// segmentForChannel 把批次内容切成通道分段：每段前置 uint8 剩余段数，
// 从 总段数-1 递减到 0，与 vanilla 客户端的重组规则一致。
func segmentForChannel(b []byte, segSize int) ([][]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("空批次")
	}
	total := (len(b)-1)/segSize + 1
	if total > 255 {
		return nil, fmt.Errorf("批次过大：%d 字节需要 %d 段（上限 255）", len(b), total)
	}
	out := make([][]byte, 0, total)
	remaining := total - 1
	for i := 0; i < len(b); i += segSize {
		frag := b[i:min(len(b), i+segSize)]
		seg := make([]byte, 0, len(frag)+1)
		seg = append(seg, byte(remaining))
		seg = append(seg, frag...)
		out = append(out, seg)
		remaining--
	}
	return out, nil
}

func (t *channelTransport) RemoteAddr() net.Addr {
	if r := t.p.remote.Load(); r != nil {
		return r
	}
	return t.p.LocalAddr()
}

// isDTLSRecord 判断数据报是不是 DTLS 记录层报文。
func isDTLSRecord(b []byte) bool {
	return len(b) >= 13 && b[0] >= 20 && b[0] <= 23 && b[1] == 0xfe && (b[2] == 0xfd || b[2] == 0xff)
}

// sctpTimerLoop 以固定节奏驱动 SCTP 的超时重传与窗口放行，不再依赖"收到客户端包"
// 才顺带触发：客户端加载区块期间会停止发送，丢失的段如果只在收包时补，就永远补
// 不回来，真机表现就是成片空洞 + 持续"区块仍在加载"。
func (p *Peer) sctpTimerLoop() {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-p.closed:
			return
		case <-t.C:
		}
		p.sendMu.Lock()
		if !p.dtls.Established() {
			p.sendMu.Unlock()
			continue
		}
		from := p.remote.Load()
		if from == nil {
			p.sendMu.Unlock()
			continue
		}
		var sout [][]byte
		p.sctp.retransmit(time.Now(), &sout)
		p.sctp.flush(&sout)
		for _, pkt := range sout {
			rec, werr := p.dtlsSend.writeRecord(nil, recordApplicationData, pkt)
			if werr != nil {
				p.sendMu.Unlock()
				p.close("加密 SCTP 回包失败: " + werr.Error())
				return
			}
			if _, werr := p.conn.WriteTo(rec, from); werr != nil {
				p.sendMu.Unlock()
				p.close("发送 SCTP 回包失败: " + werr.Error())
				return
			}
		}
		p.sendMu.Unlock()
	}
}
