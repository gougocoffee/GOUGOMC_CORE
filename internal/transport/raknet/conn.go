package raknet

import (
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// 调度周期：合并 ACK、检查重传、保活都挂在同一个定时器上。
	tickEvery    = 20 * time.Millisecond
	pingEvery    = 500 * time.Millisecond
	readyTimeout = 10 * time.Second // 等客户端回 NewIncomingConnection 的时限
	idleTimeout  = 10 * time.Second // 多久收不到任何数据判定断线

	// RTO 按 RFC 6298 由 RTT 估算，这里限定它的上下限与初值。
	rtoInitial = 200 * time.Millisecond
	rtoFloor   = 100 * time.Millisecond
	rtoCeiling = 3 * time.Second

	maxRetransmits = 20 // 单个数据报的重传上限，超过即判定连接失效

	// 分片重组的保护上限。
	maxSplitParts     = 8192
	maxSplitGroups    = 128
	maxReassemblySize = 32 << 20

	// 发给上层的包队列容量，写满时读循环会等待。
	packetQueueSize = 1024
)

// started 是进程启动时刻，保活时间戳从它起算。
var started = time.Now()

// now 返回进程启动以来的毫秒数，用作保活时间戳。
func now() int64 { return time.Since(started).Milliseconds() }

// pendingDatagram 是已发出、等待确认的数据报。
type pendingDatagram struct {
	frames [][]byte // 已编码的帧，不含数据报头；重传时原样复用
	sent   time.Time
	retx   int
}

// assembly 是正在重组的一组分片。
type assembly struct {
	count  int
	parts  [][]byte
	filled int
}

// Conn 是一条 RakNet 连接。Accept 返回时握手已经完成，
// 之后 ReadPacket 读到的都是上层（游戏）数据包。
type Conn struct {
	listener   *Listener
	socket     net.PacketConn
	raddr      *net.UDPAddr
	key        netip.AddrPort
	clientGUID int64
	mtu        uint16

	packets   chan []byte
	ready     chan struct{} // 收到 NewIncomingConnection 后关闭
	done      chan struct{} // 连接关闭后关闭
	closeOnce sync.Once

	lastRecv atomic.Int64 // 最近一次收到对端数据的时间（纳秒时间戳）
	rttNanos atomic.Int64 // 平滑后的往返时延

	ackMu    sync.Mutex
	ackQueue []uint32

	// 发送状态。写包、处理 ACK、重传都会碰，统一由 sendMu 保护。
	sendMu       sync.Mutex
	closed       bool
	nextSeq      uint32
	nextOrder    uint32
	nextMessage  uint32
	nextSplitID  uint16
	inflight     map[uint32]*pendingDatagram
	srtt         time.Duration
	rttVar       time.Duration
	rto          time.Duration
	writeFailure bool

	// 接收状态。只有 Listener 的读协程会访问，不加锁。
	window      rxWindow // 数据报序号窗口
	nacked      map[uint32]time.Time
	reorder     reorderBuf // 有序帧的重排缓冲
	messages    rxWindow   // 可靠帧消息序号去重
	splits      map[uint16]*assembly
	established bool
}

func newConn(l *Listener, raddr *net.UDPAddr, key netip.AddrPort, mtu uint16, guid int64) *Conn {
	c := &Conn{
		listener:   l,
		socket:     l.socket,
		raddr:      raddr,
		key:        key,
		clientGUID: guid,
		mtu:        mtu,
		packets:    make(chan []byte, packetQueueSize),
		ready:      make(chan struct{}),
		done:       make(chan struct{}),
		inflight:   make(map[uint32]*pendingDatagram),
		rto:        rtoInitial,
		nacked:     make(map[uint32]time.Time),
		splits:     make(map[uint16]*assembly),
	}
	c.lastRecv.Store(time.Now().UnixNano())
	go c.run()
	return c
}

// ReadPacket 读取一个上层数据包，返回的切片归调用方所有。连接关闭后返回错误。
func (c *Conn) ReadPacket() ([]byte, error) {
	select {
	case b := <-c.packets:
		return b, nil
	case <-c.done:
		return nil, net.ErrClosed
	}
}

// WritePacket 发送一个上层数据包。超过 MTU 的包会被分片，按有序可靠方式送达。
func (c *Conn) WritePacket(b []byte) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	return c.writeLocked(b, reliableOrdered)
}

// Close 通知对端断开并释放连接。
func (c *Conn) Close() error {
	c.shutdown(true)
	return nil
}

// RemoteAddr 返回对端地址。
func (c *Conn) RemoteAddr() net.Addr { return c.raddr }

// LocalAddr 返回监听地址。
func (c *Conn) LocalAddr() net.Addr { return c.socket.LocalAddr() }

// ID 返回客户端在握手里申报的 GUID。
func (c *Conn) ID() int64 { return c.clientGUID }

// MTU 返回协商出的 MTU（含 IP 头与 UDP 头）。
func (c *Conn) MTU() uint16 { return c.mtu }

// Latency 返回估算的单程时延。
func (c *Conn) Latency() time.Duration { return time.Duration(c.rttNanos.Load() / 2) }

// shutdown 关闭连接。notify 为 true 时先发一条断开通知。
func (c *Conn) shutdown(notify bool) {
	c.closeOnce.Do(func() {
		c.sendMu.Lock()
		if notify && !c.closed {
			_ = c.writeLocked([]byte{idDisconnectNotification}, reliableOrdered)
		}
		c.closed = true
		c.inflight = nil
		c.sendMu.Unlock()
		close(c.done)
		c.listener.remove(c.key, c)
	})
}

// —— 发送 ——

// maxPayload 返回不拆分时一帧最多能带多少数据。
func (c *Conn) maxPayload() int {
	return int(c.mtu) - ipUDPHeader - (&frame{reliability: reliableOrdered}).headerLen()
}

// writeLocked 把一个包编码成帧，并尽量塞进少的数据报里发出去。调用方持有 sendMu。
func (c *Conn) writeLocked(payload []byte, rel reliability) error {
	limit := int(c.mtu) - ipUDPHeader
	maxPart := limit - (&frame{reliability: rel}).headerLen()
	f := frame{reliability: rel}
	// 放不进一帧就要拆分片，每片还要多带 10 字节分片信息。
	if len(payload) > maxPart {
		f.split = true
		maxPart -= splitInfoLen
	}
	parts := cutPayload(payload, maxPart)
	if f.split {
		f.splitCount, f.splitID = uint32(len(parts)), c.nextSplitID
		c.nextSplitID++
	}
	if rel.isOrdered() {
		f.orderIndex = c.nextOrder // 同一包的各分片共用一个排序序号
		c.nextOrder = (c.nextOrder + 1) & seqMask
	}

	dg := &pendingDatagram{}
	size := dgramHeaderLen
	for i, part := range parts {
		if rel.hasMessageIndex() {
			f.messageIndex = c.nextMessage
			c.nextMessage = (c.nextMessage + 1) & seqMask
		}
		f.splitIndex = uint32(i)
		f.payload = part
		encoded := make([]byte, 0, f.headerLen()+len(part))
		encoded = f.encode(encoded)
		if len(dg.frames) > 0 && size+len(encoded) > limit {
			if err := c.sendDatagramLocked(dg, time.Now()); err != nil {
				return err
			}
			dg = &pendingDatagram{}
			size = dgramHeaderLen
		}
		dg.frames = append(dg.frames, encoded)
		size += len(encoded)
	}
	return c.sendDatagramLocked(dg, time.Now())
}

// sendDatagramLocked 给一组帧加上数据报头发出，并登记为在途。调用方持有 sendMu。
func (c *Conn) sendDatagramLocked(dg *pendingDatagram, at time.Time) error {
	if len(dg.frames) == 0 {
		return nil
	}
	seq := c.nextSeq
	c.nextSeq = (c.nextSeq + 1) & seqMask
	buf := append(make([]byte, 0, dgramHeaderLen+dg.size()), datagramHeader(seq)...)
	for _, fr := range dg.frames {
		buf = append(buf, fr...)
	}
	dg.sent = at
	c.inflight[seq] = dg
	return c.write(buf)
}

func (dg *pendingDatagram) size() int {
	n := 0
	for _, fr := range dg.frames {
		n += len(fr)
	}
	return n
}

// write 把数据写到 UDP 套接字。同一连接只记录一次写失败，避免刷屏。
func (c *Conn) write(b []byte) error {
	if _, err := c.socket.WriteTo(b, c.raddr); err != nil && !c.isDone() {
		c.sendMu.Lock()
		first := !c.writeFailure
		c.writeFailure = true
		c.sendMu.Unlock()
		if first {
			c.listener.logf("写入 %s 失败: %v", c.raddr, err)
		}
	}
	return nil
}

func (c *Conn) isDone() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// —— 定时任务 ——

func (c *Conn) run() {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-c.done:
			return
		case at := <-ticker.C:
			ticks++
			c.flushAcks()
			if c.retransmitExpired(at) {
				return
			}
			if at.Sub(time.Unix(0, c.lastRecv.Load())) > idleTimeout {
				c.shutdown(false)
				return
			}
			if ticks%int(pingEvery/tickEvery) == 0 {
				c.sendPing()
			}
		}
	}
}

// flushAcks 把攒下的确认合成尽量少的报文发出。
func (c *Conn) flushAcks() {
	c.ackMu.Lock()
	if len(c.ackQueue) == 0 {
		c.ackMu.Unlock()
		return
	}
	seqs := c.ackQueue
	c.ackQueue = nil
	c.ackMu.Unlock()

	slices.Sort(seqs)
	// 一条记录最多 7 字节，按这个上限切分，实际长度只会更短。
	perPacket := max(1, (int(c.mtu)-ipUDPHeader-3)/7)
	for len(seqs) > 0 {
		n := min(len(seqs), perPacket)
		c.write(encodeAcks(flagAck, seqs[:n]))
		seqs = seqs[n:]
	}
}

// retransmitExpired 重发超时未确认的数据报。返回 true 表示连接已因此关闭。
func (c *Conn) retransmitExpired(at time.Time) bool {
	c.sendMu.Lock()
	if c.closed {
		c.sendMu.Unlock()
		return false
	}
	expired := make([]uint32, 0, 4)
	for seq, dg := range c.inflight {
		if at.Sub(dg.sent) >= c.rto {
			expired = append(expired, seq)
		}
	}
	if len(expired) == 0 {
		c.sendMu.Unlock()
		return false
	}
	slices.Sort(expired)
	dead := false
	for _, seq := range expired {
		dg := c.inflight[seq]
		if dg.retx >= maxRetransmits {
			dead = true
			continue
		}
		delete(c.inflight, seq)
		dg.retx++
		_ = c.sendDatagramLocked(dg, at)
	}
	// 出现超时说明链路变差，RTO 翻倍退避；下一次有效采样会把它拉回来。
	c.rto = min(c.rto*2, rtoCeiling)
	c.sendMu.Unlock()
	if dead {
		c.shutdown(true)
	}
	return dead
}

// sendPing 发一条保活。不要求可靠，丢了就等下一个周期。
func (c *Conn) sendPing() {
	var head [9]byte
	head[0] = idConnectedPing
	binary.BigEndian.PutUint64(head[1:], uint64(now()))
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return
	}
	f := frame{reliability: unreliable, payload: head[:]}
	seq := c.nextSeq
	c.nextSeq = (c.nextSeq + 1) & seqMask
	buf := append(make([]byte, 0, dgramHeaderLen+f.headerLen()+len(head)), datagramHeader(seq)...)
	buf = f.encode(buf)
	c.write(buf)
}

// sampleRTT 用一次确认的往返时间更新 RTO。
func (c *Conn) sampleRTT(r time.Duration) {
	if c.srtt == 0 {
		c.srtt, c.rttVar = r, r/2
	} else {
		c.rttVar = 3*c.rttVar/4 + absDuration(c.srtt-r)/4
		c.srtt = 7*c.srtt/8 + r/8
	}
	c.rto = min(max(c.srtt+max(c.rttVar, time.Millisecond)*4, rtoFloor), rtoCeiling)
	c.rttNanos.Store(int64(c.srtt))
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// —— 接收。以下方法只在 Listener 的读协程里调用 ——

// receive 处理一条来自对端的数据报。
func (c *Conn) receive(b []byte) {
	if c.isDone() || len(b) == 0 {
		return
	}
	c.lastRecv.Store(time.Now().UnixNano())
	switch {
	case b[0]&flagAck != 0:
		c.handleAcks(b[1:])
	case b[0]&flagNak != 0:
		c.handleNaks(b[1:])
	case b[0]&flagValid != 0:
		c.receiveDatagram(b[1:])
	}
}

func (c *Conn) handleAcks(b []byte) {
	seqs, err := decodeAcks(b)
	if err != nil {
		return
	}
	at := time.Now()
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	for _, seq := range seqs {
		dg, ok := c.inflight[seq]
		if !ok {
			continue
		}
		delete(c.inflight, seq)
		if dg.retx == 0 { // 重传过的包测不准时延，不采样
			c.sampleRTT(at.Sub(dg.sent))
		}
	}
}

func (c *Conn) handleNaks(b []byte) {
	seqs, err := decodeAcks(b)
	if err != nil {
		return
	}
	at := time.Now()
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return
	}
	for _, seq := range seqs {
		dg, ok := c.inflight[seq]
		if !ok {
			continue
		}
		delete(c.inflight, seq)
		dg.retx++
		_ = c.sendDatagramLocked(dg, at)
	}
}

// receiveDatagram 处理一个数据报：去重、确认、解帧，然后请求补发中间缺失的序号。
func (c *Conn) receiveDatagram(b []byte) {
	if len(b) < dgramHeaderLen {
		return
	}
	seq := getUint24(b)
	at := time.Now()
	if _, ok := c.window.at(seq); ok {
		c.queueAck(seq) // 重复到达也再确认一次，对端可能没收到上一次确认
		return
	}
	if !c.window.mark(seq, at) {
		return
	}
	c.queueAck(seq)
	c.receiveFrames(b[3:])
	c.requestMissing(at)
	c.window.advance()
}

func (c *Conn) queueAck(seq uint32) {
	c.ackMu.Lock()
	c.ackQueue = append(c.ackQueue, seq)
	n := len(c.ackQueue)
	c.ackMu.Unlock()
	if n >= 16 {
		c.flushAcks()
	}
}

// requestMissing 在发现「后面的到了、前面的没到」时发 NAK，让对端立刻重发而不必等超时。
// 已经请求过的序号记在 nacked 里，避免每个数据报都重复请求。
func (c *Conn) requestMissing(at time.Time) {
	if c.window.span <= 1 {
		return
	}
	// 至少等到比一个往返略长，避免把正常的乱序当成丢包。
	threshold := max(3*time.Duration(c.rttNanos.Load())/2, 20*time.Millisecond)
	var missing []uint32
	afterLate := false
	for d := int(c.window.span) - 1; d >= 0; d-- {
		seq := (c.window.base + uint32(d)) & seqMask
		arrived, ok := c.window.at(seq)
		if ok {
			if at.Sub(arrived) >= threshold {
				afterLate = true
			}
			continue
		}
		if last, asked := c.nacked[seq]; afterLate && (!asked || at.Sub(last) > threshold) {
			missing = append(missing, seq)
			c.nacked[seq] = at
		}
	}
	if len(missing) == 0 {
		return
	}
	slices.Sort(missing)
	c.write(encodeAcks(flagNak, missing))
	// 清掉已经落到窗口下沿之前的记录。
	for seq := range c.nacked {
		if c.window.distance(seq) >= c.window.span {
			delete(c.nacked, seq)
		}
	}
}

// receiveFrames 解析数据报里的所有帧。
func (c *Conn) receiveFrames(b []byte) {
	for len(b) > 0 {
		f, n, err := decodeFrame(b)
		if err != nil {
			return
		}
		b = b[n:]
		if f.split {
			if whole, ok := c.assemble(f); ok {
				c.take(f.reliability, f.messageIndex, f.orderIndex, whole)
			}
			continue
		}
		c.take(f.reliability, f.messageIndex, f.orderIndex, f.payload)
	}
}

// assemble 收集分片，凑齐后返回拼好的负载。
func (c *Conn) assemble(f frame) ([]byte, bool) {
	if f.splitCount == 0 || f.splitCount > maxSplitParts || f.splitIndex >= f.splitCount {
		return nil, false
	}
	a, ok := c.splits[f.splitID]
	if !ok {
		if len(c.splits) >= maxSplitGroups {
			return nil, false
		}
		a = &assembly{count: int(f.splitCount), parts: make([][]byte, f.splitCount)}
		c.splits[f.splitID] = a
	}
	if a.count != int(f.splitCount) || a.parts[f.splitIndex] != nil {
		return nil, false
	}
	// 只在当前数据报里引用读缓冲，这里必须复制一份。
	a.parts[f.splitIndex] = append([]byte(nil), f.payload...)
	a.filled++
	if a.filled < a.count {
		return nil, false
	}
	delete(c.splits, f.splitID)
	total := 0
	for _, p := range a.parts {
		total += len(p)
	}
	if total > maxReassemblySize {
		return nil, false
	}
	whole := make([]byte, 0, total)
	for _, p := range a.parts {
		whole = append(whole, p...)
	}
	return whole, true
}

// take 按可靠性把一个负载交给上层：可靠帧按消息序号去重，有序帧经重排缓冲按序放出。
func (c *Conn) take(rel reliability, messageIndex, orderIndex uint32, payload []byte) {
	if !rel.hasMessageIndex() {
		if len(payload) > 0 {
			c.deliver(payload)
		}
		return
	}
	if !c.messages.mark(messageIndex, time.Time{}) {
		return // 重复的可靠帧
	}
	c.messages.advance()
	if !rel.isOrdered() {
		c.deliver(payload)
		return
	}
	if c.reorder.hold(orderIndex, append([]byte(nil), payload...)) {
		for _, p := range c.reorder.release() {
			c.deliver(p)
		}
	}
}

// deliver 处理 RakNet 控制报文，其余交给上层。
func (c *Conn) deliver(payload []byte) {
	if len(payload) == 0 {
		return
	}
	switch payload[0] {
	case idConnectedPing:
		if len(payload) < 9 {
			return
		}
		pong := encodeConnectedPong(int64(binary.BigEndian.Uint64(payload[1:9])), now())
		c.sendMu.Lock()
		err := c.writeLocked(pong, reliableOrdered)
		c.sendMu.Unlock()
		_ = err
		return
	case idConnectedPong:
		return
	case idDisconnectNotification:
		c.shutdown(false)
		return
	}
	if !c.established {
		switch payload[0] {
		case idConnectionRequest:
			c.acceptHandshake(payload[1:])
			return
		case idNewIncomingConnection:
			c.established = true
			close(c.ready)
			return
		case idDetectLostConnections, idConnectionRequestAccepted:
			return
		}
	}
	own := append([]byte(nil), payload...)
	select {
	case c.packets <- own:
	case <-c.done:
	}
}

// acceptHandshake 回应握手请求。
func (c *Conn) acceptHandshake(body []byte) {
	requestTime, ok := decodeConnectionRequest(body)
	if !ok {
		return
	}
	client, _ := netip.AddrFromSlice(c.raddr.IP)
	reply := encodeConnectionRequestAccepted(netip.AddrPortFrom(client.Unmap(), uint16(c.raddr.Port)), requestTime, now())
	c.sendMu.Lock()
	err := c.writeLocked(reply, reliableOrdered)
	c.sendMu.Unlock()
	_ = err
}
