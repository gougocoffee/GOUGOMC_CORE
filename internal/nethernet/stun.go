package nethernet

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"hash/crc32"
	"net"
)

// STUN 绑定消息，见 RFC 5389。ICE 用它探测连通性：客户端发绑定请求，服务端回成功应答，
// 并在应答里告诉对方它看到的来源地址。
const (
	stunMagic uint32 = 0x2112a442
	// 指纹的 CRC-32 异或的是 ASCII 的 "STUN"，不是魔术字（RFC 5389 第 15.5 节）。
	stunFingerprintXOR uint32 = 0x5354554e

	stunBindingRequest uint16 = 0x0001
	stunBindingSuccess uint16 = 0x0101
	stunBindingError   uint16 = 0x0111

	attrUsername         uint16 = 0x0006
	attrMessageIntegrity uint16 = 0x0008
	attrXORMappedAddress uint16 = 0x0020
	attrPriority         uint16 = 0x0024
	attrUseCandidate     uint16 = 0x0025
	// 0x8022 是 SOFTWARE，不要和它混：客户端靠 0x8028 找指纹，编号错了应答就被当成没有指纹而丢弃。
	attrFingerprint    uint16 = 0x8028
	attrICEControlled  uint16 = 0x8029
	attrICEControlling uint16 = 0x802a
)

// stunMessage 是一条解析后的 STUN 消息。attrs 保存各属性的值（已去掉填充）；
// integrityAt 与 fingerprintAt 是这两个属性在原始报文里的起始偏移，校验时要用，不存在时为 -1。
type stunMessage struct {
	typ           uint16
	txid          [12]byte
	attrs         map[uint16][]byte
	integrityAt   int
	fingerprintAt int
}

// isSTUN 判断一个 UDP 数据报是不是 STUN 消息：前两位为 0、带魔术字、长度与报文一致。
func isSTUN(b []byte) bool {
	return len(b) >= 20 && b[0]&0xc0 == 0 &&
		binary.BigEndian.Uint32(b[4:8]) == stunMagic &&
		int(binary.BigEndian.Uint16(b[2:4])) == len(b)-20
}

// parseSTUN 解析一条 STUN 消息。属性被截断或填充越界时返回 false。
func parseSTUN(b []byte) (stunMessage, bool) {
	var m stunMessage
	if !isSTUN(b) {
		return m, false
	}
	m.typ = binary.BigEndian.Uint16(b[0:2])
	copy(m.txid[:], b[8:20])
	m.attrs = make(map[uint16][]byte)
	m.integrityAt, m.fingerprintAt = -1, -1
	for off := 20; off < len(b); {
		if off+4 > len(b) {
			return m, false
		}
		typ, n := binary.BigEndian.Uint16(b[off:off+2]), int(binary.BigEndian.Uint16(b[off+2:off+4]))
		if off+4+n > len(b) || (4-n%4)%4 > len(b)-off-4-n {
			return m, false
		}
		switch typ {
		case attrMessageIntegrity:
			m.integrityAt = off
		case attrFingerprint:
			m.fingerprintAt = off
		}
		if _, dup := m.attrs[typ]; !dup {
			m.attrs[typ] = b[off+4 : off+4+n]
		}
		off += 4 + n + (4-n%4)%4
	}
	return m, true
}

// checkIntegrity 用 key（ICE 短期凭据下就是本方的密码）校验 MESSAGE-INTEGRITY。
// 报文里没有这个属性时返回 false。
func (m stunMessage) checkIntegrity(b []byte, key []byte) bool {
	if m.integrityAt < 0 {
		return false
	}
	mac, ok := m.attrs[attrMessageIntegrity]
	if !ok || len(mac) != sha1.Size {
		return false
	}
	// 计算 HMAC 时，头部里的长度要算到 MESSAGE-INTEGRITY 属性的末尾。
	scratch := append([]byte(nil), b[:m.integrityAt]...)
	binary.BigEndian.PutUint16(scratch[2:4], uint16(m.integrityAt+24-20))
	got := hmac.New(sha1.New, key)
	got.Write(scratch)
	return hmac.Equal(got.Sum(nil), mac)
}

// checkFingerprint 校验 FINGERPRINT（CRC-32 异或 0x5354554e）。返回是否带有该属性、以及校验是否通过。
func (m stunMessage) checkFingerprint(b []byte) (present, ok bool) {
	if m.fingerprintAt < 0 {
		return false, false
	}
	v, ok := m.attrs[attrFingerprint]
	if !ok || len(v) != 4 {
		return true, false
	}
	scratch := append([]byte(nil), b[:m.fingerprintAt]...)
	binary.BigEndian.PutUint16(scratch[2:4], uint16(m.fingerprintAt+8-20))
	return true, binary.BigEndian.Uint32(v) == crc32.ChecksumIEEE(scratch)^stunFingerprintXOR
}

// stunBuilder 按顺序追加属性，最后补上完整性校验与指纹。
type stunBuilder struct {
	buf []byte
}

// newStunBuilder 预留出 20 字节头部。
func newStunBuilder() *stunBuilder {
	return &stunBuilder{buf: make([]byte, 20)}
}

// attr 追加一个属性，值按 4 字节对齐填充。
func (s *stunBuilder) attr(typ uint16, v []byte) {
	var head [4]byte
	binary.BigEndian.PutUint16(head[0:2], typ)
	binary.BigEndian.PutUint16(head[2:4], uint16(len(v)))
	s.buf = append(s.buf, head[:]...)
	s.buf = append(s.buf, v...)
	for len(s.buf)%4 != 0 {
		s.buf = append(s.buf, 0)
	}
}

// finish 写入头部，按需追加 MESSAGE-INTEGRITY（key 非 nil 时）和 FINGERPRINT，返回完整报文。
func (s *stunBuilder) finish(typ uint16, txid [12]byte, key []byte) []byte {
	// s.buf 会随追加而变化，每一步都重新取当前内容。
	binary.BigEndian.PutUint16(s.buf[0:2], typ)
	binary.BigEndian.PutUint32(s.buf[4:8], stunMagic)
	copy(s.buf[8:20], txid[:])
	if key != nil {
		// 完整性的输入是到该属性之前的全部内容，但头部长度要算到该属性末尾。
		binary.BigEndian.PutUint16(s.buf[2:4], uint16(len(s.buf)+24-20))
		mac := hmac.New(sha1.New, key)
		mac.Write(s.buf)
		s.attr(attrMessageIntegrity, mac.Sum(nil))
	}
	// 指纹同理，头部长度要算到指纹属性末尾。
	binary.BigEndian.PutUint16(s.buf[2:4], uint16(len(s.buf)+8-20))
	fp := crc32.ChecksumIEEE(s.buf) ^ stunFingerprintXOR
	var v [4]byte
	binary.BigEndian.PutUint32(v[:], fp)
	s.attr(attrFingerprint, v[:])
	binary.BigEndian.PutUint16(s.buf[2:4], uint16(len(s.buf)-20))
	return s.buf
}

// xorAddress 编码 XOR 地址属性（XOR-MAPPED-ADDRESS、XOR-PEER-ADDRESS）：
// 端口与魔术字高 16 位异或；IPv4 地址与魔术字异或；IPv6 地址与「魔术字‖事务 ID」异或。
func xorAddress(txid [12]byte, addr *net.UDPAddr) []byte {
	ip := addr.IP
	family := byte(0x02)
	if v4 := ip.To4(); v4 != nil {
		ip, family = v4, 0x01
	} else {
		ip = ip.To16()
	}
	v := make([]byte, 4+len(ip))
	v[1] = family
	binary.BigEndian.PutUint16(v[2:4], uint16(addr.Port)^uint16(stunMagic>>16))
	var mask [16]byte
	binary.BigEndian.PutUint32(mask[:4], stunMagic)
	copy(mask[4:], txid[:])
	for i := range ip {
		v[4+i] = ip[i] ^ mask[i]
	}
	return v
}

// decodeXORAddress 是 xorAddress 的逆运算。
func decodeXORAddress(txid [12]byte, v []byte) (*net.UDPAddr, bool) {
	if len(v) < 8 || (v[1] == 0x01 && len(v) != 8) || (v[1] == 0x02 && len(v) != 20) {
		return nil, false
	}
	raw := xorAddress(txid, &net.UDPAddr{
		IP:   append([]byte(nil), v[4:]...),
		Port: int(binary.BigEndian.Uint16(v[2:4])),
	})
	addr := &net.UDPAddr{IP: raw[4:], Port: int(binary.BigEndian.Uint16(raw[2:4]))}
	if v[1] == 0x01 {
		addr.IP = net.IP(raw[4:8])
	} else {
		addr.IP = net.IP(raw[4:20])
	}
	return addr, true
}
