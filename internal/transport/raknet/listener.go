package raknet

import (
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// ErrListenerClosed 在监听器已关闭时由 Accept 返回。
var ErrListenerClosed = errors.New("raknet: 监听器已关闭")

// Listener 在 UDP 上监听 RakNet 连接。
type Listener struct {
	socket net.PacketConn
	guid   int64
	logf   func(string, ...any)

	pong  atomic.Pointer[[]byte]
	trace atomic.Pointer[func(string, ...any)]

	mu       sync.RWMutex
	conns    map[netip.AddrPort]*Conn
	incoming chan *Conn
	closed   chan struct{}
	once     sync.Once
}

// Listen 在 address 上监听。maxConnections 为 0 时不限制。
func Listen(address string) (*Listener, error) {
	socket, err := net.ListenPacket("udp", address)
	if err != nil {
		return nil, err
	}
	if uc, ok := socket.(*net.UDPConn); ok {
		// 调大接收缓冲，减轻突发大量分片时的丢包。
		_ = uc.SetReadBuffer(4 << 20)
	}
	l := &Listener{
		socket:   socket,
		guid:     rand.Int64(),
		conns:    make(map[netip.AddrPort]*Conn),
		incoming: make(chan *Conn),
		closed:   make(chan struct{}),
		logf:     func(string, ...any) {},
	}
	go l.serve()
	return l, nil
}

// SetLogFunc 设置内部错误的输出函数，默认丢弃。
func (l *Listener) SetLogFunc(f func(string, ...any)) {
	if f != nil {
		l.logf = f
	}
}

// SetPongData 设置回应发现请求时附带的公告数据，会被复制一份保存。
func (l *Listener) SetPongData(data []byte) {
	own := append([]byte(nil), data...)
	l.pong.Store(&own)
}

// SetTraceFunc 设置调试输出函数：每个来自未知地址的数据报都会经它记录一次。传 nil 关闭。
func (l *Listener) SetTraceFunc(f func(string, ...any)) {
	if f == nil {
		l.trace.Store(nil)
		return
	}
	l.trace.Store(&f)
}

// ID 返回服务器的 GUID。
func (l *Listener) ID() int64 { return l.guid }

// Addr 返回实际监听的地址。
func (l *Listener) Addr() net.Addr { return l.socket.LocalAddr() }

// Port 返回监听端口。
func (l *Listener) Port() uint16 {
	if ap, ok := l.socket.LocalAddr().(*net.UDPAddr); ok {
		return uint16(ap.Port)
	}
	return 0
}

// Accept 等待一条完成握手的连接。
func (l *Listener) Accept() (*Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.closed:
		return nil, ErrListenerClosed
	}
}

// Close 关闭监听并断开所有连接。
func (l *Listener) Close() error {
	l.once.Do(func() {
		close(l.closed)
		_ = l.socket.Close()
		l.mu.Lock()
		conns := l.conns
		l.conns = make(map[netip.AddrPort]*Conn)
		l.mu.Unlock()
		for _, c := range conns {
			c.shutdown(false)
		}
	})
	return nil
}

// remove 把连接从连接表里摘掉。
func (l *Listener) remove(key netip.AddrPort, c *Conn) {
	l.mu.Lock()
	if l.conns[key] == c {
		delete(l.conns, key)
	}
	l.mu.Unlock()
}

// serve 是唯一的读循环：按来源地址把数据报分给已有连接，或者按未连接报文处理。
func (l *Listener) serve() {
	buf := make([]byte, 65535)
	failures := 0
	for {
		n, addr, err := l.socket.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// 偶发的读错误不致命，连续出错时稍作退避。
			if failures++; failures >= 10 {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		failures = 0
		if n == 0 {
			continue
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		key, ok := connKey(udp)
		if !ok {
			continue
		}
		l.mu.RLock()
		c := l.conns[key]
		l.mu.RUnlock()
		if c != nil {
			c.receive(buf[:n])
			continue
		}
		l.handleUnconnected(buf[:n], udp, key)
	}
}

// handleUnconnected 处理来自未知地址的报文：发现请求、握手前两步，其余忽略。
func (l *Listener) handleUnconnected(b []byte, from *net.UDPAddr, key netip.AddrPort) {
	if len(b) == 0 {
		return
	}
	if trace := l.trace.Load(); trace != nil {
		(*trace)("%s 未连接报文 id=0x%02x 长度=%d 头部=% x", from, b[0], len(b), b[:min(len(b), 24)])
	}
	switch b[0] {
	case idUnconnectedPing, idUnconnectedPingOpenConnections:
		ping, ok := decodeUnconnectedPing(b)
		if !ok {
			return
		}
		var ad []byte
		if data := l.pong.Load(); data != nil {
			ad = *data
		}
		l.write(encodeUnconnectedPong(ping.time, l.guid, ad), from)

	case idOpenConnectionRequest1:
		protocol, ok := decodeOpenConnectionRequest1(b)
		if !ok {
			return
		}
		if protocol != ProtocolVersion {
			l.write(encodeIncompatibleProtocolVersion(protocol, l.guid), from)
			return
		}
		// 客户端把请求填充到 MTU - 28 字节，用实际收到的长度协商 MTU。
		l.write(encodeOpenConnectionReply1(l.guid, clampMTU(len(b)+ipUDPHeader)), from)

	case idOpenConnectionReply1, idOpenConnectionReply2, idUnconnectedPong, idIncompatibleProtocolVersion:
		// 对端发来的应答类报文，服务端不关心。

	case idOpenConnectionRequest2:
		req, ok := decodeOpenConnectionRequest2(b)
		if !ok {
			return
		}
		client := netip.AddrPortFrom(key.Addr(), key.Port())
		l.write(encodeOpenConnectionReply2(l.guid, client, clampMTU(int(req.mtu))), from)
		l.mu.Lock()
		// 客户端会重发握手包，同一个地址只建一条连接。
		_, exists := l.conns[key]
		if !exists {
			c := newConn(l, from, key, clampMTU(int(req.mtu)), req.guid)
			l.conns[key] = c
			l.mu.Unlock()
			go l.awaitReady(c)
			return
		}
		l.mu.Unlock()
	}
}

// awaitReady 等连接完成握手后交给 Accept。
func (l *Listener) awaitReady(c *Conn) {
	timer := time.NewTimer(readyTimeout)
	defer timer.Stop()
	select {
	case <-c.ready:
		select {
		case l.incoming <- c:
		case <-l.closed:
			c.shutdown(false)
		}
	case <-timer.C:
		c.shutdown(false)
	case <-c.done:
	case <-l.closed:
		c.shutdown(false)
	}
}

func (l *Listener) write(b []byte, to net.Addr) {
	if _, err := l.socket.WriteTo(b, to); err != nil && !l.isClosed() {
		l.logf("写入 " + to.String() + " 失败: " + err.Error())
	}
}

func (l *Listener) isClosed() bool {
	select {
	case <-l.closed:
		return true
	default:
		return false
	}
}
