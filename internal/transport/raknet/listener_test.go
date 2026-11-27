package raknet

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// rawClient 是测试用的最小 RakNet 客户端：握手报文手工拼字节，
// 帧的编码复用被测代码（已有十六进制基准测试兜底），接收逻辑自己实现。
type rawClient struct {
	t    *testing.T
	pc   *net.UDPConn
	mtu  int
	seq  uint32
	next struct {
		order   uint32
		message uint32
		splitID uint16
	}

	rxCount  atomic.Int32 // 收到的数据报数
	txCount  atomic.Int32 // 发出的报文数
	recv     chan []byte  // 按序到达的上层包
	control  chan byte    // 握手后收到的 RakNet 控制报文 ID
	dropBig  atomic.Int32
	stop     chan struct{}
	datagram func(seq uint32) []byte
}

func dialRaw(t *testing.T, server string) *rawClient {
	t.Helper()
	raddr, err := net.ResolveUDPAddr("udp", server)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	return &rawClient{t: t, pc: pc, mtu: 1492, recv: make(chan []byte, 64), control: make(chan byte, 8), stop: make(chan struct{})}
}

func (c *rawClient) send(b []byte) {
	c.t.Helper()
	c.txCount.Add(1)
	if _, err := c.pc.Write(b); err != nil {
		c.t.Fatalf("客户端发送失败: %v", err)
	}
}

// recvRaw 在超时前读一条原始数据报。
func (c *rawClient) recvRaw(timeout time.Duration) []byte {
	c.t.Helper()
	_ = c.pc.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 65535)
	n, err := c.pc.Read(buf)
	if err != nil {
		c.t.Fatalf("客户端等待数据报超时: %v", err)
	}
	return buf[:n]
}

// datagram 把若干帧封装进一个新序号的数据报。
func (c *rawClient) datagramWith(frames ...[]byte) []byte {
	seq := c.seq
	c.seq = (c.seq + 1) & seqMask
	out := []byte{flagValid | flagDgramExtra, byte(seq), byte(seq >> 8), byte(seq >> 16)}
	for _, f := range frames {
		out = append(out, f...)
	}
	return out
}

// sendPacket 按有序可靠方式发送一个包，必要时分片，每片单独一个数据报。
// 返回发出的全部数据报，便于测试重发。
func (c *rawClient) sendPacket(payload []byte) [][]byte {
	c.t.Helper()
	f := frame{reliability: reliableOrdered, orderIndex: c.next.order}
	c.next.order = (c.next.order + 1) & seqMask
	maxPart := c.mtu - ipUDPHeader - f.headerLen()
	if len(payload) > maxPart {
		f.split = true
		maxPart -= splitInfoLen
	}
	parts := cutPayload(payload, maxPart)
	if f.split {
		f.splitCount, f.splitID = uint32(len(parts)), c.next.splitID
		c.next.splitID++
	}
	var sent [][]byte
	for i, part := range parts {
		f.messageIndex = c.next.message
		c.next.message = (c.next.message + 1) & seqMask
		f.splitIndex = uint32(i)
		f.payload = part
		dg := c.datagramWith(f.encode(nil))
		c.send(dg)
		sent = append(sent, dg)
	}
	return sent
}

// serve 是握手完成后的接收循环：逐个数据报确认，帧按排序序号重排后交给 recv。
func (c *rawClient) serve() {
	buf := make([]byte, 65535)
	pending := make(map[uint32][]byte)
	splits := make(map[uint16][][]byte)
	var next uint32
	flush := func() {
		for {
			p, ok := pending[next]
			if !ok {
				return
			}
			delete(pending, next)
			next = (next + 1) & seqMask
			if len(p) == 0 {
				continue
			}
			c.recv <- append([]byte(nil), p...)
		}
	}
	for {
		_ = c.pc.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := c.pc.Read(buf)
		if err != nil {
			select {
			case <-c.stop:
				close(c.recv)
				return
			default:
				continue
			}
		}
		b := buf[:n]
		c.rxCount.Add(1)
		if len(b) < dgramHeaderLen || b[0]&flagValid == 0 || b[0]&(flagAck|flagNak) != 0 {
			continue
		}
		seq := getUint24(b[1:]) // 数据报头：标志 1 字节，序号 3 字节
		if c.dropBig.Load() > 0 && n > 1000 {
			c.dropBig.Add(-1)
			continue // 既不确认也不处理，模拟丢包
		}
		c.send(encodeAcks(flagAck, []uint32{seq}))
		body := b[4:]
		for len(body) > 0 {
			f, used, err := decodeFrame(body)
			if err != nil {
				break
			}
			body = body[used:]
			payload := append([]byte(nil), f.payload...)
			if f.split {
				parts, ok := splits[f.splitID]
				if !ok {
					parts = make([][]byte, f.splitCount)
					splits[f.splitID] = parts
				}
				parts[f.splitIndex] = payload
				if slices.ContainsFunc(parts, func(p []byte) bool { return p == nil }) {
					continue
				}
				delete(splits, f.splitID)
				payload = nil
				for _, p := range parts {
					payload = append(payload, p...)
				}
			}
			// 不可靠帧没有排序序号；握手阶段的控制报文由传输层自己消化。只有有序的游戏包才排队。
			// 控制报文按 ID 加精确长度识别，避免把首字节恰好在 RakNet 取值范围内的数据包误吞。
			if isControlPayload(payload) {
				if payload[0] == idDisconnectNotification {
					select {
					case c.control <- payload[0]:
					default:
					}
				}
				if !f.reliability.isOrdered() {
					continue
				}
				payload = nil // 有序的控制帧也要推进排序下沿，用空负载占位
			} else if !f.reliability.isOrdered() {
				continue
			}
			pending[f.orderIndex] = payload
			flush()
		}
	}
}

func (c *rawClient) await(timeout time.Duration) []byte {
	c.t.Helper()
	select {
	case p := <-c.recv:
		return p
	case <-time.After(timeout):
		c.t.Fatalf("客户端等待上层包超时")
		return nil
	}
}

// handshakeBytes 手工拼出握手各步的报文。
func pingBytes(t int64, guid int64) []byte {
	b := []byte{idUnconnectedPing}
	b = binary.BigEndian.AppendUint64(b, uint64(t))
	b = append(b, magic[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(guid))
}

func ocr1Bytes(protocol byte) []byte {
	b := append([]byte{idOpenConnectionRequest1}, magic[:]...)
	b = append(b, protocol)
	return append(b, make([]byte, 1492-ipUDPHeader-len(b))...) // 填充到 MTU-28
}

func loopbackAddrBytes(port uint16) []byte {
	// 127.0.0.1 取反后是 80 ff ff fe
	return append([]byte{4, 0x80, 0xff, 0xff, 0xfe}, byte(port>>8), byte(port))
}

func ocr2Bytes(port uint16, mtu uint16, guid int64) []byte {
	b := append([]byte{idOpenConnectionRequest2}, magic[:]...)
	b = append(b, loopbackAddrBytes(port)...)
	b = binary.BigEndian.AppendUint16(b, mtu)
	return binary.BigEndian.AppendUint64(b, uint64(guid))
}

// orderedFrame 把一个负载编成有序可靠帧，并按序分配排序序号与消息序号。
func (c *rawClient) orderedFrame(payload []byte) []byte {
	f := frame{reliability: reliableOrdered, orderIndex: c.next.order, messageIndex: c.next.message, payload: payload}
	c.next.order = (c.next.order + 1) & seqMask
	c.next.message = (c.next.message + 1) & seqMask
	return f.encode(nil)
}

// isControlPayload 判断负载是否为服务端会发的 RakNet 控制报文：保活、保活应答、连接接受、断开通知。
func isControlPayload(p []byte) bool {
	switch p[0] {
	case idConnectedPing:
		return len(p) == 9
	case idConnectedPong:
		return len(p) == 17
	case idDisconnectNotification:
		return len(p) == 1
	case idConnectionRequestAccepted:
		return len(p) == 1+7+2+systemAddressCount*7+16
	}
	return false
}

func TestPongAndProtocolMismatch(t *testing.T) {
	l, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetPongData([]byte("MCPE;probe;2225;1.26.60;0;20;1;s;Survival;1;19132;19132;0;0;"))

	c := dialRaw(t, l.Addr().String())
	c.send(pingBytes(0x1234, -3))
	pong := c.recvRaw(2 * time.Second)
	// ID，时间原样带回，服务器 GUID，魔数，长度，公告串
	if len(pong) < 35 || pong[0] != idUnconnectedPong || binary.BigEndian.Uint64(pong[1:9]) != 0x1234 ||
		int64(binary.BigEndian.Uint64(pong[9:17])) != l.ID() || !bytes.HasPrefix(pong[17:], magic[:]) {
		t.Fatalf("pong 不符: %x", pong)
	}
	if string(pong[35:]) != "MCPE;probe;2225;1.26.60;0;20;1;s;Survival;1;19132;19132;0;0;" {
		t.Fatalf("公告串不符: %q", pong[35:])
	}

	// RakNet 协议号不是 11 的客户端应收到 0x19，且不会进入握手。
	c.send(ocr1Bytes(10))
	if r := c.recvRaw(2 * time.Second); r[0] != idIncompatibleProtocolVersion || r[1] != 10 {
		t.Fatalf("协议不匹配应答不符: %x", r)
	}
	_ = c.pc.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _ := c.pc.Read(make([]byte, 1500)); n > 0 {
		t.Fatal("协议不匹配后不应继续收到握手应答")
	}
}

func TestHandshakeAndReliableTransfer(t *testing.T) {
	l, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c := dialRaw(t, l.Addr().String())
	_, port, _ := net.SplitHostPort(l.Addr().String())
	portNum := uint16(0)
	for _, ch := range []byte(port) {
		if ch < '0' || ch > '9' {
			t.Fatalf("端口解析失败: %q", port)
		}
		portNum = portNum*10 + uint16(ch-'0')
	}

	// MTU 协商
	c.send(ocr1Bytes(11))
	r1 := c.recvRaw(2 * time.Second)
	if r1[0] != idOpenConnectionReply1 || binary.BigEndian.Uint16(r1[26:28]) != 1492 || int64(binary.BigEndian.Uint64(r1[17:25])) != l.ID() {
		t.Fatalf("Reply1 不符: %x", r1)
	}
	c.send(ocr2Bytes(portNum, 1492, 0x1234))
	r2 := c.recvRaw(2 * time.Second)
	// Reply2 回显的是客户端自己的外部地址，也就是客户端套接字的本地端口。
	clientPort := uint16(c.pc.LocalAddr().(*net.UDPAddr).Port)
	if r2[0] != idOpenConnectionReply2 || !bytes.Equal(r2[25:32], loopbackAddrBytes(clientPort)) || binary.BigEndian.Uint16(r2[32:34]) != 1492 {
		t.Fatalf("Reply2 不符: %x", r2)
	}
	// 客户端会重发握手包，同地址不应建出第二条连接。
	c.send(ocr2Bytes(portNum, 1492, 0x1234))
	_ = c.recvRaw(2 * time.Second)

	// 握手：ConnectionRequest → ConnectionRequestAccepted；NewIncomingConnection → 连接就绪
	accepted := make(chan *Conn, 4)
	go func() {
		conn, err := l.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	var request bytes.Buffer
	request.Write(make([]byte, 8)) // 客户端 GUID
	request.Write([]byte{0, 0, 0, 0, 0, 0, 0, 42})
	request.WriteByte(0)
	payload := make([]byte, 0, 18)
	payload = append(payload, idConnectionRequest)
	payload = append(payload, request.Bytes()...)
	c.send(c.datagramWith(c.orderedFrame(payload)))
	// 等待期间可能先收到 ACK，直到拿到 0x10
	deadline := time.Now().Add(2 * time.Second)
	for {
		b := c.recvRaw(time.Until(deadline))
		if b[0]&flagValid == 0 || b[0]&(flagAck|flagNak) != 0 {
			continue
		}
		f, _, err := decodeFrame(b[4:])
		if err != nil || f.payload[0] != idConnectionRequestAccepted {
			t.Fatalf("应收到连接接受: %x", b)
		}
		if binary.BigEndian.Uint64(f.payload[len(f.payload)-8:]) == 0 {
			t.Fatal("连接接受应带应答时间")
		}
		break
	}
	// NewIncomingConnection：ID，服务器地址，20 个系统地址，收发时间。服务端只看 ID。
	nic := append([]byte{idNewIncomingConnection}, loopbackAddrBytes(portNum)...)
	nic = append(nic, make([]byte, 16)...)
	c.send(c.datagramWith(c.orderedFrame(nic)))
	var conn *Conn
	select {
	case conn = <-accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("握手完成后 Accept 应返回连接")
	}
	if conn.ID() != 0x1234 || conn.MTU() != 1492 {
		t.Fatalf("连接属性不符: guid=%d mtu=%d", conn.ID(), conn.MTU())
	}
	go c.serve()
	defer close(c.stop)
	reader := newPacketReader(conn)

	// 客户端 → 服务端：200000 字节，139 个分片数据报
	up := make([]byte, 200_000)
	for i := range up {
		up[i] = byte(rand.IntN(256))
	}
	c.sendPacket(up)
	got := reader.next(5 * time.Second)
	if got == nil {
		t.Fatal("服务端未收到分片大包")
	}
	if !bytes.Equal(got, up) {
		t.Fatalf("服务端收到的内容不符: 长度 %d", len(got))
	}

	// 重复数据报只交付一次：同一个数据报原样再发一遍，服务端只应读到一份
	dup := c.sendPacket([]byte{0xC1, 1, 2, 3})
	c.send(dup[0])
	if p := reader.next(2 * time.Second); !bytes.Equal(p, []byte{0xC1, 1, 2, 3}) {
		t.Fatalf("小包内容不符: %x", p)
	}
	if p := reader.next(300 * time.Millisecond); p != nil {
		t.Fatalf("重复数据报不应再次交付: %x", p)
	}

	// 乱序：先发排序序号大的，再发小的，服务端应按序收到
	a := frame{reliability: reliableOrdered, orderIndex: c.next.order + 1, messageIndex: c.next.message, payload: []byte("second")}
	c.next.message++
	b := frame{reliability: reliableOrdered, orderIndex: c.next.order, messageIndex: c.next.message, payload: []byte("first")}
	c.next.order += 2
	c.next.message++
	c.send(c.datagramWith(a.encode(nil)))
	c.send(c.datagramWith(b.encode(nil)))
	if p := reader.next(2 * time.Second); string(p) != "first" {
		t.Fatalf("乱序后应先收到 first，得到 %q", p)
	}
	if p := reader.next(2 * time.Second); string(p) != "second" {
		t.Fatalf("乱序后应再收到 second，得到 %q", p)
	}

	// 服务端 → 客户端：100000 字节，客户端丢掉一个大分片，服务端应重传补齐
	down := make([]byte, 100_000)
	for i := range down {
		down[i] = byte(rand.IntN(256))
	}
	c.dropBig.Store(1)
	if err := conn.WritePacket(down); err != nil {
		t.Fatalf("服务端写包失败: %v", err)
	}
	if p := c.await(5 * time.Second); !bytes.Equal(p, down) {
		t.Fatalf("丢一个分片后客户端收到的内容不符: 长度 %d", len(p))
	}

	// 服务端主动关闭：客户端应收到断开通知
	conn.Close()
	select {
	case id := <-c.control:
		if id != idDisconnectNotification {
			t.Fatalf("应收到断开通知，收到 0x%02x", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("未收到断开通知")
	}
	if p := reader.next(300 * time.Millisecond); p != nil {
		t.Fatal("连接关闭后不应再读到包")
	}
}

// packetReader 用唯一的协程读连接，避免多个读协程互相抢包。
type packetReader struct {
	packets chan []byte
}

func newPacketReader(conn *Conn) *packetReader {
	r := &packetReader{packets: make(chan []byte, 64)}
	go func() {
		for {
			p, err := conn.ReadPacket()
			if err != nil {
				close(r.packets)
				return
			}
			r.packets <- p
		}
	}()
	return r
}

// next 在超时前取下一个包，超时返回 nil。
func (r *packetReader) next(timeout time.Duration) []byte {
	select {
	case p := <-r.packets:
		return p
	case <-time.After(timeout):
		return nil
	}
}

func TestListenerCloseClosesConnections(t *testing.T) {
	l, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if _, err := l.Accept(); err != ErrListenerClosed {
			t.Errorf("关闭后 Accept 应返回 ErrListenerClosed，得到 %v", err)
		}
	}()
	time.Sleep(50 * time.Millisecond)
	l.Close()
	time.Sleep(50 * time.Millisecond)
}
