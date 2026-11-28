package nethernet

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// SCTP（RFC 4960）被动方最小实现：只够 WebRTC 数据通道用——四次握手、SACK/DATA 可靠传输、
// 心跳应答。校验和是 CRC32c（Castagnoli），线上按小端存放（实测 usrsctp 客户端如此）。
const (
	sctpChunkData             = 0
	sctpChunkInit             = 1
	sctpChunkInitAck          = 2
	sctpChunkSack             = 3
	sctpChunkHeartbeat        = 4
	sctpChunkHeartbeatAck     = 5
	sctpChunkAbort            = 6
	sctpChunkShutdown         = 7
	sctpChunkShutdownAck      = 8
	sctpChunkCookieEcho       = 10
	sctpChunkCookieAck        = 11
	sctpChunkShutdownComplete = 14

	sctpParamStateCookie = 7

	sctpPPIDDCEP        = 50
	sctpPPIDString      = 51
	sctpPPIDBinary      = 52
	sctpPPIDStringEmpty = 53
	sctpPPIDBinaryEmpty = 54

	sctpMaxChunkPayload = 1100 // 单个 DATA 分片的用户数据上限，留出记录与包头的余量
	sctpOurRwnd         = 1 << 20
	sctpRetransmitAfter = time.Second

	// 发送窗口（字节）。实测（2026-11-29）：600 列区块一口气全部写出，UDP 链路大
	// 量丢包，客户端表现为成片空洞 + 持续“区块仍在加载”；限制在途字节后按确认推进。
	sctpInitCwnd = 32 * 1024
	sctpMaxCwnd  = 512 * 1024
)

var crc32cTable = func() [256]uint32 {
	var t [256]uint32
	for i := range t {
		c := uint32(i)
		for k := 0; k < 8; k++ {
			if c&1 != 0 {
				c = (c >> 1) ^ 0x82F63B78
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return t
}()

func crc32c(b []byte) uint32 {
	c := uint32(0xFFFFFFFF)
	for _, x := range b {
		c = crc32cTable[byte(c)^x] ^ (c >> 8)
	}
	return c ^ 0xFFFFFFFF
}

type sctpChunk struct {
	typ   byte
	flags byte
	value []byte
}

// parseSCTP 校验公共头与 CRC32c，拆出各块。块长度含 4 字节块头，按 4 字节对齐。
func parseSCTP(b []byte) (srcPort, dstPort uint16, vtag uint32, chunks []sctpChunk, err error) {
	if len(b) < 12 {
		return 0, 0, 0, nil, errors.New("SCTP 包太短")
	}
	sum := binary.LittleEndian.Uint32(b[8:12])
	zeroed := append([]byte(nil), b...)
	binary.LittleEndian.PutUint32(zeroed[8:12], 0)
	if crc32c(zeroed) != sum {
		return 0, 0, 0, nil, errors.New("SCTP 校验和不对")
	}
	srcPort = binary.BigEndian.Uint16(b[0:2])
	dstPort = binary.BigEndian.Uint16(b[2:4])
	vtag = binary.BigEndian.Uint32(b[4:8])
	for r := b[12:]; len(r) >= 4; {
		n := int(binary.BigEndian.Uint16(r[2:4]))
		if n < 4 || n > len(r) {
			return 0, 0, 0, nil, errors.New("SCTP 块长度不对")
		}
		chunks = append(chunks, sctpChunk{typ: r[0], flags: r[1], value: r[4:n]})
		pad := (n + 3) &^ 3
		if pad > len(r) {
			pad = len(r)
		}
		r = r[pad:]
	}
	return srcPort, dstPort, vtag, chunks, nil
}

func appendSCTPChunk(dst []byte, typ, flags byte, value []byte) []byte {
	n := 4 + len(value)
	dst = append(dst, typ, flags, byte(n>>8), byte(n))
	dst = append(dst, value...)
	for len(dst)%4 != 0 {
		dst = append(dst, 0)
	}
	return dst
}

// buildSCTP 组一个 SCTP 包并填 CRC32c（小端）。
func buildSCTP(dst []byte, srcPort, dstPort uint16, vtag uint32, chunks [][]byte) []byte {
	dst = binary.BigEndian.AppendUint16(dst, srcPort)
	dst = binary.BigEndian.AppendUint16(dst, dstPort)
	dst = binary.BigEndian.AppendUint32(dst, vtag)
	dst = binary.BigEndian.AppendUint32(dst, 0)
	for _, c := range chunks {
		dst = append(dst, c...)
	}
	binary.LittleEndian.PutUint32(dst[8:12], crc32c(dst))
	return dst
}

// SCTPMessage 是一条交付给上层的用户消息（已重组）。
type SCTPMessage struct {
	Stream uint16
	PPID   uint32
	Data   []byte
}

// SCTPChannel 是一条经 DCEP 打开的数据通道。
type SCTPChannel struct {
	Label       string
	Protocol    string
	ChannelType byte
	Reliability uint32
	Priority    uint16
}

type sctpOutData struct {
	tsn      uint32
	stream   uint16
	ssn      uint16
	ppid     uint32
	flags    byte
	payload  []byte
	lastSent time.Time
	acked    bool
}

// sctpMsgAsm 重组一条用户消息：分片按 TSN 存，收齐 B 到 E 的连续段才算完整。
type sctpMsgAsm struct {
	begun, ended bool
	first, last  uint32
	ppid         uint32
	parts        map[uint32][]byte
}

func (m *sctpMsgAsm) add(tsn uint32, flags byte, ppid uint32, payload []byte) bool {
	if flags&0x02 != 0 {
		m.begun, m.first = true, tsn
	}
	if flags&0x01 != 0 {
		m.ended, m.last = true, tsn
	}
	m.ppid = ppid
	m.parts[tsn] = payload
	if !m.begun || !m.ended || m.first > m.last {
		return false
	}
	for t := m.first; t <= m.last; t++ {
		if _, ok := m.parts[t]; !ok {
			return false
		}
	}
	return true
}

func (m *sctpMsgAsm) bytes() []byte {
	var out []byte
	for t := m.first; t <= m.last; t++ {
		out = append(out, m.parts[t]...)
	}
	return out
}

type sctpInStream struct {
	nextSSN  uint16
	ordAsm   map[uint16]*sctpMsgAsm // 有序：同一条消息的分片共用 SSN
	ordDone  map[uint16]SCTPMessage // 已收齐但还没轮到交付的
	unordAsm map[uint32]*sctpMsgAsm // 无序：按起始 TSN 找组
}

type sctpAssoc struct {
	state      byte // 0 等 INIT，1 等 COOKIE-ECHO，2 已建立，3 正在关闭
	localPort  uint16
	remotePort uint16
	localTag   uint32
	remoteTag  uint32
	myNextTSN  uint32
	cumTSN     uint32 // 已连续收到的最大 TSN
	peerRwnd   uint32
	recv       map[uint32]sctpChunk
	outQueue   []*sctpOutData
	outSSN     map[uint16]uint16
	inStreams  map[uint16]*sctpInStream
	channels   map[uint16]*SCTPChannel
	delivered  []SCTPMessage
	cookieKey  [32]byte
	tracef     func(string, ...any)

	// 发送窗口状态：pending 是受窗口限制还没写出的 DATA；flightBytes 是已写
	// 出、还没被 SACK 确认的字节数；cwnd 是拥塞窗口上限。没有窗口时一次性把
	// 几 MB 写进 UDP，真机 WiFi 链路大量丢包，客户端收到的区块成片缺失。
	pending     []*sctpOutData
	flightBytes int
	cwnd        int
}

func newSCTPAssoc(port uint16, tracef func(string, ...any)) *sctpAssoc {
	a := &sctpAssoc{
		localPort: port,
		recv:      map[uint32]sctpChunk{},
		outSSN:    map[uint16]uint16{},
		inStreams: map[uint16]*sctpInStream{},
		channels:  map[uint16]*SCTPChannel{},
		tracef:    tracef,
	}
	_, _ = rand.Read(a.cookieKey[:])
	var tb [4]byte
	_, _ = rand.Read(tb[:])
	a.localTag = binary.BigEndian.Uint32(tb[:])
	if a.localTag == 0 {
		a.localTag = 1
	}
	_, _ = rand.Read(tb[:])
	a.myNextTSN = binary.BigEndian.Uint32(tb[:])
	return a
}

func (a *sctpAssoc) established() bool { return a.state == 2 }

// handle 吃一个 SCTP 包，把要回的包追加到 out，返回重组交付的用户消息。
func (a *sctpAssoc) handle(b []byte, out *[][]byte) ([]SCTPMessage, error) {
	src, dst, vtag, chunks, err := parseSCTP(b)
	if err != nil {
		return nil, err
	}
	if dst != a.localPort {
		return nil, fmt.Errorf("SCTP 目的端口不对: %d", dst)
	}
	a.remotePort = src
	a.delivered = nil
	for _, c := range chunks {
		switch c.typ {
		case sctpChunkInit:
			if a.state != 0 {
				continue
			}
			if err := a.onInit(c.value, out); err != nil {
				return nil, err
			}
		case sctpChunkCookieEcho:
			if a.state != 1 {
				continue
			}
			if err := a.onCookieEcho(c.value, out); err != nil {
				return nil, err
			}
		case sctpChunkSack:
			if a.state == 2 {
				a.onSack(c.value, out)
			}
		case sctpChunkData:
			if a.state == 2 && vtag == a.localTag {
				a.onData(c)
				a.sendSack(out)
			}
		case sctpChunkHeartbeat:
			hb := appendSCTPChunk(nil, sctpChunkHeartbeatAck, 0, c.value)
			*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{hb}))
		case sctpChunkShutdown:
			if a.state == 2 {
				ack := make([]byte, 4)
				binary.BigEndian.PutUint32(ack, a.cumTSN)
				ck := appendSCTPChunk(nil, sctpChunkShutdownAck, 0, ack)
				*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{ck}))
				a.state = 3
			}
		case sctpChunkShutdownComplete:
			return a.delivered, errors.New("对端关闭了 SCTP 关联")
		case sctpChunkAbort:
			return a.delivered, errors.New("对端中止了 SCTP 关联")
		default:
			// 块类型高两位为 10 的跳过继续（如 RE-CONFIG 0x82），其余未知块忽略。
			a.tracef("忽略 SCTP 块 类型=%d 长度=%d", c.typ, len(c.value))
		}
	}
	return a.delivered, nil
}

func (a *sctpAssoc) onInit(v []byte, out *[][]byte) error {
	if len(v) < 16 {
		return errors.New("INIT 太短")
	}
	a.remoteTag = binary.BigEndian.Uint32(v[0:4])
	a.peerRwnd = binary.BigEndian.Uint32(v[4:8])
	os := binary.BigEndian.Uint16(v[8:10])
	is := binary.BigEndian.Uint16(v[10:12])
	peerTSN := binary.BigEndian.Uint32(v[12:16])
	a.cumTSN = peerTSN - 1
	// 状态 cookie：把重建关联需要的字段原样带上，再截一段 HMAC 防伪造。
	var fields []byte
	fields = binary.BigEndian.AppendUint32(fields, a.remoteTag)
	fields = binary.BigEndian.AppendUint32(fields, peerTSN)
	fields = binary.BigEndian.AppendUint32(fields, a.peerRwnd)
	fields = binary.BigEndian.AppendUint16(fields, os)
	fields = binary.BigEndian.AppendUint16(fields, is)
	fields = binary.BigEndian.AppendUint32(fields, a.localTag)
	fields = binary.BigEndian.AppendUint32(fields, a.myNextTSN)
	fields = binary.BigEndian.AppendUint64(fields, uint64(time.Now().Unix()))
	mac := hmac.New(sha256.New, a.cookieKey[:])
	mac.Write(fields)
	cookie := append(append([]byte(nil), fields...), mac.Sum(nil)[:16]...)
	var body []byte
	body = binary.BigEndian.AppendUint32(body, a.localTag)
	body = binary.BigEndian.AppendUint32(body, sctpOurRwnd)
	body = binary.BigEndian.AppendUint16(body, 65535)
	body = binary.BigEndian.AppendUint16(body, 65535)
	body = binary.BigEndian.AppendUint32(body, a.myNextTSN)
	body = binary.BigEndian.AppendUint16(body, sctpParamStateCookie)
	body = binary.BigEndian.AppendUint16(body, uint16(4+len(cookie)))
	body = append(body, cookie...)
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	ck := appendSCTPChunk(nil, sctpChunkInitAck, 0, body)
	*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{ck}))
	a.state = 1
	a.tracef("SCTP 收到 INIT 标签=%08x 初始TSN=%d 流=%d/%d，已回 INIT-ACK", a.remoteTag, peerTSN, os, is)
	return nil
}

func (a *sctpAssoc) onCookieEcho(v []byte, out *[][]byte) error {
	if len(v) < 24+8+16 {
		return errors.New("COOKIE-ECHO 太短")
	}
	fields, mac := v[:len(v)-16], v[len(v)-16:]
	h := hmac.New(sha256.New, a.cookieKey[:])
	h.Write(fields)
	if !hmac.Equal(h.Sum(nil)[:16], mac) {
		return errors.New("COOKIE-ECHO 的 HMAC 不对")
	}
	stamp := int64(binary.BigEndian.Uint64(fields[24:32]))
	if d := time.Now().Unix() - stamp; d < 0 || d > 60 {
		return errors.New("COOKIE-ECHO 过期")
	}
	ck := appendSCTPChunk(nil, sctpChunkCookieAck, 0, nil)
	*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{ck}))
	a.state = 2
	a.tracef("SCTP 关联已建立（COOKIE-ECHO 校验通过）")
	return nil
}

func (a *sctpAssoc) onSack(v []byte, out *[][]byte) {
	if len(v) < 12 {
		return
	}
	cum := binary.BigEndian.Uint32(v[0:4])
	a.peerRwnd = binary.BigEndian.Uint32(v[4:8])
	gaps := int(binary.BigEndian.Uint16(v[8:10]))
	acked := func(tsn uint32) bool {
		if int32(tsn-cum) <= 0 {
			return true
		}
		for i := 0; i < gaps && 12+4*i+4 <= len(v); i++ {
			start := binary.BigEndian.Uint16(v[12+4*i : 14+4*i])
			end := binary.BigEndian.Uint16(v[14+4*i : 16+4*i])
			d := int32(tsn - cum)
			if d >= int32(start) && d <= int32(end) {
				return true
			}
		}
		return false
	}
	ackedBytes := 0
	kept := a.outQueue[:0]
	for _, d := range a.outQueue {
		if acked(d.tsn) {
			d.acked = true
			ackedBytes += len(d.payload) + 24
			continue
		}
		kept = append(kept, d)
	}
	a.outQueue = kept
	if ackedBytes > 0 {
		// 慢启动：确认多少字节窗口就涨多少，封顶后线性推进；同时释放窗口内的 pending。
		a.flightBytes -= ackedBytes
		if a.flightBytes < 0 {
			a.flightBytes = 0
		}
		a.cwnd += ackedBytes
		if a.cwnd > sctpMaxCwnd {
			a.cwnd = sctpMaxCwnd
		}
		a.flush(out)
	}
}

func (a *sctpAssoc) sendSack(out *[][]byte) {
	var body []byte
	body = binary.BigEndian.AppendUint32(body, a.cumTSN)
	body = binary.BigEndian.AppendUint32(body, sctpOurRwnd)
	// 间隙块：cum 之后已收到的连续段
	var gaps []uint16
	start := uint32(0)
	for t := a.cumTSN + 1; ; t++ {
		_, ok := a.recv[t]
		if ok && start == 0 {
			start = t - a.cumTSN
		}
		if !ok && start != 0 {
			gaps = append(gaps, uint16(start), uint16(t-1-a.cumTSN))
			start = 0
		}
		if !ok && t > a.cumTSN+64 {
			break
		}
		if t-a.cumTSN > 128 {
			break
		}
	}
	body = binary.BigEndian.AppendUint16(body, uint16(len(gaps)/2))
	body = binary.BigEndian.AppendUint16(body, 0)
	for _, g := range gaps {
		body = binary.BigEndian.AppendUint16(body, g)
	}
	ck := appendSCTPChunk(nil, sctpChunkSack, 0, body)
	*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{ck}))
}

func (a *sctpAssoc) onData(c sctpChunk) {
	v := c.value
	if len(v) < 12 {
		return
	}
	tsn := binary.BigEndian.Uint32(v[0:4])
	if int32(tsn-a.cumTSN) <= 0 {
		return // 重复
	}
	if _, dup := a.recv[tsn]; dup {
		return
	}
	a.recv[tsn] = c
	a.reassemble(c)
	for {
		if _, ok := a.recv[a.cumTSN+1]; !ok {
			break
		}
		a.cumTSN++
		delete(a.recv, a.cumTSN) // 重组已在收到时做过，这里只推进连续点
	}
}

// reassemble 把一个 DATA 块放进所属消息的重组组，收齐就交付。
func (a *sctpAssoc) reassemble(c sctpChunk) {
	v := c.value
	tsn := binary.BigEndian.Uint32(v[0:4])
	stream := binary.BigEndian.Uint16(v[4:6])
	ssn := binary.BigEndian.Uint16(v[6:8])
	ppid := binary.BigEndian.Uint32(v[8:12])
	payload := append([]byte(nil), v[12:]...)
	st := a.inStreams[stream]
	if st == nil {
		st = &sctpInStream{ordAsm: map[uint16]*sctpMsgAsm{}, ordDone: map[uint16]SCTPMessage{}, unordAsm: map[uint32]*sctpMsgAsm{}}
		a.inStreams[stream] = st
	}
	if c.flags&0x04 != 0 { // 无序
		var m *sctpMsgAsm
		if c.flags&0x02 != 0 {
			m = &sctpMsgAsm{parts: map[uint32][]byte{}}
			st.unordAsm[tsn] = m
		} else {
			for k, cand := range st.unordAsm {
				if cand.first <= tsn && (!cand.ended || cand.last >= tsn) {
					m = cand
					_ = k
					break
				}
			}
		}
		if m == nil {
			return
		}
		if m.add(tsn, c.flags, ppid, payload) {
			delete(st.unordAsm, m.first)
			a.delivered = append(a.delivered, SCTPMessage{Stream: stream, PPID: ppid, Data: m.bytes()})
		}
		return
	}
	m := st.ordAsm[ssn]
	if m == nil {
		m = &sctpMsgAsm{parts: map[uint32][]byte{}}
		st.ordAsm[ssn] = m
	}
	if !m.add(tsn, c.flags, ppid, payload) {
		return
	}
	delete(st.ordAsm, ssn)
	msg := SCTPMessage{Stream: stream, PPID: ppid, Data: m.bytes()}
	if ssn != st.nextSSN {
		st.ordDone[ssn] = msg
		return
	}
	st.nextSSN++
	a.delivered = append(a.delivered, msg)
	for {
		next, ok := st.ordDone[st.nextSSN]
		if !ok {
			break
		}
		delete(st.ordDone, st.nextSSN)
		st.nextSSN++
		a.delivered = append(a.delivered, next)
	}
}

// send 把一条用户消息分片发出去（有序），追加到 out。
func (a *sctpAssoc) send(stream uint16, ppid uint32, data []byte, out *[][]byte) {
	if a.state != 2 {
		return
	}
	ssn := a.outSSN[stream]
	a.outSSN[stream] = ssn + 1
	for off := 0; off < len(data) || off == 0; off += sctpMaxChunkPayload {
		end := off + sctpMaxChunkPayload
		if end > len(data) {
			end = len(data)
		}
		part := data[off:end]
		flags := byte(0)
		if off == 0 {
			flags |= 0x02
		}
		if end == len(data) {
			flags |= 0x01
		}
		d := &sctpOutData{tsn: a.myNextTSN, stream: stream, ssn: ssn, ppid: ppid, flags: flags, payload: part, lastSent: time.Now()}
		a.myNextTSN++
		a.pending = append(a.pending, d)
		if end == len(data) {
			break
		}
	}
	a.flush(out)
}

// flush 把发送窗口允许的 pending DATA 写出去。对照真实 SCTP 的拥塞窗口：
// 没有窗口时一次灌几 MB 进 UDP，真机 WiFi 链路大量丢包，客户端收到的区块成片缺失。
func (a *sctpAssoc) flush(out *[][]byte) {
	if a.cwnd == 0 {
		a.cwnd = sctpInitCwnd
	}
	for len(a.pending) > 0 && a.flightBytes < a.cwnd {
		d := a.pending[0]
		a.pending = a.pending[1:]
		a.flightBytes += len(d.payload) + 24
		a.writeData(out, d)
		a.outQueue = append(a.outQueue, d)
	}
}

func (a *sctpAssoc) writeData(out *[][]byte, d *sctpOutData) {
	var body []byte
	body = binary.BigEndian.AppendUint32(body, d.tsn)
	body = binary.BigEndian.AppendUint16(body, d.stream)
	body = binary.BigEndian.AppendUint16(body, d.ssn)
	body = binary.BigEndian.AppendUint32(body, d.ppid)
	body = append(body, d.payload...)
	ck := appendSCTPChunk(nil, sctpChunkData, d.flags, body)
	*out = append(*out, buildSCTP(nil, a.localPort, a.remotePort, a.remoteTag, [][]byte{ck}))
	d.lastSent = time.Now()
}

// retransmit 把超过重传时限还没被确认的 DATA 再发一遍。由读循环每次收到包时顺带调用，
// 也由 Peer 的独立定时器定时调用（客户端加载区块期间可能暂停发包，只靠收包驱动会
// 让丢失的段永远补不回来）。重传意味着链路丢包，发送窗口收缩一半，避免重传风暴。
func (a *sctpAssoc) retransmit(now time.Time, out *[][]byte) {
	if a.state != 2 {
		return
	}
	re := false
	for _, d := range a.outQueue {
		if !d.acked && now.Sub(d.lastSent) >= sctpRetransmitAfter {
			if !re {
				re = true
				a.cwnd = max(sctpInitCwnd, a.cwnd/2)
			}
			a.writeData(out, d)
		}
	}
	if re {
		a.flush(out)
	}
}
