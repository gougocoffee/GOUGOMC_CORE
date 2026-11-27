package raknet

import (
	"bytes"
	"encoding/binary"
	"net"
	"net/netip"
)

// 报文 ID。握手完成后游戏包会占用同一段取值，
// 所以 Conn 只在握手完成前把 0x09、0x13 当作 RakNet 控制报文。
const (
	idConnectedPing                  byte = 0x00
	idUnconnectedPing                byte = 0x01
	idUnconnectedPingOpenConnections byte = 0x02
	idConnectedPong                  byte = 0x03
	idDetectLostConnections          byte = 0x04
	idOpenConnectionRequest1         byte = 0x05
	idOpenConnectionReply1           byte = 0x06
	idOpenConnectionRequest2         byte = 0x07
	idOpenConnectionReply2           byte = 0x08
	idConnectionRequest              byte = 0x09
	idConnectionRequestAccepted      byte = 0x10
	idNewIncomingConnection          byte = 0x13
	idDisconnectNotification         byte = 0x15
	idIncompatibleProtocolVersion    byte = 0x19
	idUnconnectedPong                byte = 0x1c
)

const (
	// ProtocolVersion 是 RakNet 自身的协议版本，与游戏协议号无关。
	ProtocolVersion byte = 11

	minMTU      = 400
	maxMTU      = 1492
	ipUDPHeader = 28 // IPv4 头 20 + UDP 头 8
	magicLen    = 16
	// systemAddressCount 是连接接受报文里跟在客户端地址后面的系统地址条数。
	systemAddressCount = 20
	defaultPort        = 19132
)

// magic 是每条未连接报文在 ID 后面带有的固定字节。
var magic = [magicLen]byte{0x00, 0xff, 0xff, 0x00, 0xfe, 0xfe, 0xfe, 0xfe, 0xfd, 0xfd, 0xfd, 0xfd, 0x12, 0x34, 0x56, 0x78}

// —— 读侧：按字段顺序游标式读取，越界时记下错误 ——

type reader struct {
	b   []byte
	err bool
}

func newReader(b []byte, id byte) *reader {
	r := &reader{}
	if len(b) == 0 || b[0] != id {
		r.err = true
		return r
	}
	r.b = b[1:]
	return r
}

func (r *reader) ok() bool { return !r.err }

func (r *reader) take(n int) []byte {
	if r.err || len(r.b) < n {
		r.err = true
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) takeMagic() bool {
	m := r.take(magicLen)
	return m != nil && bytes.Equal(m, magic[:])
}

func (r *reader) u8() byte {
	b := r.take(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *reader) u16() uint16 {
	b := r.take(2)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint16(b)
}

func (r *reader) i64() int64 {
	b := r.take(8)
	if b == nil {
		return 0
	}
	return int64(binary.BigEndian.Uint64(b))
}

// addr 读取一个 RakNet 地址。版本 4 占 7 字节且 IP 取反存储，版本 6 占 29 字节。
func (r *reader) addr() netip.AddrPort {
	switch version := r.u8(); version {
	case 4, 0:
		ip := r.take(4)
		port := r.u16()
		if ip == nil {
			return netip.AddrPort{}
		}
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte{^ip[0], ^ip[1], ^ip[2], ^ip[3]}), port)
	case 6:
		r.take(2) // 地址族
		port := r.u16()
		r.take(4) // 零
		ip := r.take(16)
		if ip == nil {
			return netip.AddrPort{}
		}
		addr, _ := netip.AddrFromSlice(ip)
		return netip.AddrPortFrom(addr, port)
	}
	r.err = true
	return netip.AddrPort{}
}

// —— 写侧 ——

// appendAddr 追加一个 RakNet 地址，能按 IPv4 表示的一律写 IPv4。
func appendAddr(b []byte, ap netip.AddrPort) []byte {
	addr := ap.Addr()
	if addr.Is4() || addr.Is4In6() {
		ip := addr.As4()
		b = append(b, 4, ^ip[0], ^ip[1], ^ip[2], ^ip[3])
		return binary.BigEndian.AppendUint16(b, ap.Port())
	}
	ip := addr.As16()
	b = append(b, 6)
	b = binary.LittleEndian.AppendUint16(b, 23) // AF_INET6
	b = binary.BigEndian.AppendUint16(b, ap.Port())
	b = append(b, 0, 0, 0, 0)
	return append(b, ip[:]...)
}

func begin(id byte) []byte {
	b := make([]byte, 0, 64)
	b = append(b, id)
	return append(b, magic[:]...)
}

// —— 未连接阶段的报文 ——

// unconnectedPing 是客户端发来的发现请求。
// 线上布局：ID，时间 8，魔数 16，客户端 GUID 8。
type unconnectedPing struct {
	time int64
	guid int64
}

func decodeUnconnectedPing(b []byte) (unconnectedPing, bool) {
	r := newReader(b, idUnconnectedPing)
	p := unconnectedPing{time: r.i64()}
	if !r.takeMagic() {
		r.err = true
	}
	p.guid = r.i64()
	return p, r.ok()
}

// encodeUnconnectedPong 生成发现应答，data 是给客户端服务器列表看的公告串。
// 线上布局：ID，时间 8，服务器 GUID 8，魔数 16，长度 2，数据。
func encodeUnconnectedPong(pingTime, guid int64, data []byte) []byte {
	b := []byte{idUnconnectedPong}
	b = binary.BigEndian.AppendUint64(b, uint64(pingTime))
	b = binary.BigEndian.AppendUint64(b, uint64(guid))
	b = append(b, magic[:]...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
	return append(b, data...)
}

// decodeOpenConnectionRequest1 读取客户端声明的 RakNet 协议版本。
// 线上布局：ID，魔数，协议版本 1，之后全是填充。
// 客户端会把这条报文填充到「MTU - 28」字节，所以 MTU 由报文长度推出。
func decodeOpenConnectionRequest1(b []byte) (protocol byte, ok bool) {
	r := newReader(b, idOpenConnectionRequest1)
	if !r.takeMagic() {
		r.err = true
	}
	return r.u8(), r.ok()
}

// encodeOpenConnectionReply1 应答 MTU。不启用 RakNet 层加密，也不下发 cookie。
func encodeOpenConnectionReply1(guid int64, mtu uint16) []byte {
	b := begin(idOpenConnectionReply1)
	b = binary.BigEndian.AppendUint64(b, uint64(guid))
	b = append(b, 0)
	return binary.BigEndian.AppendUint16(b, mtu)
}

// openConnectionRequest2 是客户端确认 MTU 并申报自身 GUID 的报文。
type openConnectionRequest2 struct {
	mtu  uint16
	guid int64
}

func decodeOpenConnectionRequest2(b []byte) (openConnectionRequest2, bool) {
	r := newReader(b, idOpenConnectionRequest2)
	if !r.takeMagic() {
		r.err = true
	}
	r.addr() // 客户端眼里服务器的外部地址，服务端不使用
	p := openConnectionRequest2{mtu: r.u16(), guid: r.i64()}
	return p, r.ok()
}

// encodeOpenConnectionReply2 把客户端的外部地址原样回给它。
func encodeOpenConnectionReply2(guid int64, client netip.AddrPort, mtu uint16) []byte {
	b := begin(idOpenConnectionReply2)
	b = binary.BigEndian.AppendUint64(b, uint64(guid))
	b = appendAddr(b, client)
	b = binary.BigEndian.AppendUint16(b, mtu)
	return append(b, 0)
}

// encodeIncompatibleProtocolVersion 告知客户端 RakNet 协议版本不匹配。
func encodeIncompatibleProtocolVersion(protocol byte, guid int64) []byte {
	b := []byte{idIncompatibleProtocolVersion, protocol}
	b = append(b, magic[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(guid))
}

// —— 连接阶段的控制报文（都在帧里传输）——

// decodeConnectionRequest 读取客户端握手请求，返回应答时需原样带回的时间戳。
func decodeConnectionRequest(payload []byte) (requestTime int64, ok bool) {
	// 布局：客户端 GUID 8 字节，请求时间 8 字节，安全标志 1 字节。
	if len(payload) < 16 {
		return 0, false
	}
	return int64(binary.BigEndian.Uint64(payload[8:16])), true
}

// encodeConnectionRequestAccepted 生成握手应答：客户端地址、系统序号、系统地址表、收发时间。
func encodeConnectionRequestAccepted(client netip.AddrPort, requestTime, now int64) []byte {
	b := []byte{idConnectionRequestAccepted}
	b = appendAddr(b, client)
	b = binary.BigEndian.AppendUint16(b, 0)
	placeholder := netip.AddrPortFrom(netip.IPv4Unspecified(), defaultPort)
	for i := 0; i < systemAddressCount; i++ {
		if i == 0 {
			b = appendAddr(b, client)
		} else {
			b = appendAddr(b, placeholder)
		}
	}
	b = binary.BigEndian.AppendUint64(b, uint64(requestTime))
	return binary.BigEndian.AppendUint64(b, uint64(now))
}

// encodeConnectedPong 生成保活应答。
func encodeConnectedPong(pingTime, now int64) []byte {
	b := []byte{idConnectedPong}
	b = binary.BigEndian.AppendUint64(b, uint64(pingTime))
	return binary.BigEndian.AppendUint64(b, uint64(now))
}

// clampMTU 把 MTU 限制在合法范围内。
func clampMTU(mtu int) uint16 {
	if mtu > maxMTU {
		return maxMTU
	}
	if mtu < minMTU {
		return minMTU
	}
	return uint16(mtu)
}

// connKey 把 UDP 地址转成连接表的键，IPv4 映射地址统一成 IPv4。
func connKey(addr net.Addr) (netip.AddrPort, bool) {
	udp, ok := addr.(*net.UDPAddr)
	if !ok {
		return netip.AddrPort{}, false
	}
	ip, ok := netip.AddrFromSlice(udp.IP)
	if !ok {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip.Unmap(), uint16(udp.Port)), true
}
