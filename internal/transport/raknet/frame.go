package raknet

import (
	"encoding/binary"
	"errors"
	"time"
)

// 已连接状态下报文首字节的标志位。
const (
	flagValid      byte = 0x80 // 数据报、ACK、NAK 都带这一位
	flagAck        byte = 0x40
	flagNak        byte = 0x20
	flagDgramExtra byte = 0x04 // 数据报头里固定带着，没有实际作用
	flagSplit      byte = 0x10 // 帧头：这一帧是分片
)

const (
	dgramHeaderLen = 4  // 标志 1 字节 + 数据报序号 3 字节
	splitInfoLen   = 10 // 分片总数 4 + 分片组 2 + 分片序号 4
	seqSpace       = 1 << 24
	seqMask        = seqSpace - 1
	rxWindowLimit  = 8192 // 接收窗口最多跨多少个序号
)

var errMalformed = errors.New("raknet: 报文格式错误")

// reliability 是帧头高 3 位的可靠性类型。
type reliability byte

const (
	unreliable reliability = iota
	unreliableSequenced
	reliable
	reliableOrdered
	reliableSequenced
	unreliableWithReceipt
	reliableWithReceipt
	reliableOrderedWithReceipt
	reliabilityCount
)

// 每种可靠性在「长度」字段之后还带哪些字段：消息序号 3 字节、排序序号 3 字节加通道号 1 字节。
var reliabilityExtra = [reliabilityCount]struct{ message, order int }{
	unreliable:                 {},
	unreliableSequenced:        {order: 4},
	reliable:                   {message: 3},
	reliableOrdered:            {message: 3, order: 4},
	reliableSequenced:          {message: 3, order: 4},
	unreliableWithReceipt:      {},
	reliableWithReceipt:        {},
	reliableOrderedWithReceipt: {order: 4},
}

// hasMessageIndex 判断这种可靠性是否带消息序号，可靠帧靠它去重。
func (r reliability) hasMessageIndex() bool { return reliabilityExtra[r].message > 0 }

// isOrdered 判断这种可靠性是否必须按顺序交给上层。基岩版实际只用 reliableOrdered。
func (r reliability) isOrdered() bool {
	return r == reliableOrdered || r == reliableOrderedWithReceipt
}

// frame 是一份数据的封装，一个数据报里可以首尾相接放多个帧。
type frame struct {
	reliability  reliability
	messageIndex uint32 // 可靠帧的去重序号
	orderIndex   uint32 // 排序序号
	channel      byte
	split        bool
	splitCount   uint32
	splitID      uint16
	splitIndex   uint32
	payload      []byte
}

// headerLen 返回帧头长度。
func (f *frame) headerLen() int {
	extra := reliabilityExtra[f.reliability]
	n := 3 + extra.message + extra.order
	if f.split {
		n += splitInfoLen
	}
	return n
}

// encode 把帧写到 buf 末尾。payload 会被复制进去。
func (f *frame) encode(buf []byte) []byte {
	head := byte(f.reliability) << 5
	if f.split {
		head |= flagSplit
	}
	buf = append(buf, head)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(f.payload))*8)
	extra := reliabilityExtra[f.reliability]
	if extra.message > 0 {
		buf = putUint24(buf, f.messageIndex)
	}
	if extra.order > 0 {
		buf = putUint24(buf, f.orderIndex)
		buf = append(buf, f.channel)
	}
	if f.split {
		buf = binary.BigEndian.AppendUint32(buf, f.splitCount)
		buf = binary.BigEndian.AppendUint16(buf, f.splitID)
		buf = binary.BigEndian.AppendUint32(buf, f.splitIndex)
	}
	return append(buf, f.payload...)
}

// decodeFrame 从 data 开头解出一帧，返回这帧占用的字节数。payload 引用 data，不复制。
func decodeFrame(data []byte) (frame, int, error) {
	var f frame
	if len(data) < 3 {
		return f, 0, errMalformed
	}
	f.split = data[0]&flagSplit != 0
	f.reliability = reliability(data[0] >> 5)
	if f.reliability >= reliabilityCount {
		return f, 0, errMalformed
	}
	payloadLen := int(binary.BigEndian.Uint16(data[1:3]) / 8)
	if payloadLen == 0 {
		return f, 0, errMalformed
	}
	extra := reliabilityExtra[f.reliability]
	total := 3 + extra.message + extra.order + payloadLen
	if f.split {
		total += splitInfoLen
	}
	if len(data) < total {
		return f, 0, errMalformed
	}
	p := data[3:]
	if extra.message > 0 {
		f.messageIndex = getUint24(p)
		p = p[3:]
	}
	if extra.order > 0 {
		f.orderIndex = getUint24(p)
		f.channel = p[3]
		p = p[4:]
	}
	if f.split {
		f.splitCount = binary.BigEndian.Uint32(p)
		f.splitID = binary.BigEndian.Uint16(p[4:])
		f.splitIndex = binary.BigEndian.Uint32(p[6:])
		p = p[splitInfoLen:]
	}
	f.payload = p[:payloadLen]
	return f, total, nil
}

func getUint24(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
}

func putUint24(buf []byte, v uint32) []byte {
	return append(buf, byte(v), byte(v>>8), byte(v>>16))
}

// setUint24 把 v 的低 24 位原地写进 b 的前三个字节，供已经分配好空间的报头使用。
func setUint24(b []byte, v uint32) {
	b[0], b[1], b[2] = byte(v), byte(v>>8), byte(v>>16)
}

// datagramHeader 生成数据报头：标志 1 字节加序号 3 字节（小端）。
func datagramHeader(seq uint32) []byte {
	h := make([]byte, dgramHeaderLen)
	h[0] = flagValid | flagDgramExtra
	setUint24(h[1:], seq)
	return h
}

// ACK 与 NAK 的记录：首字节 1 表示单条，后跟 1 个序号；首字节 0 表示区间，后跟起止两个序号。
const (
	recordRange  byte = 0
	recordSingle byte = 1
)

// encodeAcks 生成一条 ACK 或 NAK 报文。seqs 必须已升序排列，连续的序号会合并成区间。
func encodeAcks(flag byte, seqs []uint32) []byte {
	out := make([]byte, 0, 3+5*len(seqs))
	out = append(out, flag|flagValid)
	out = binary.BigEndian.AppendUint16(out, 0)
	records := 0
	for i := 0; i < len(seqs); {
		j := i
		for j+1 < len(seqs) && (seqs[j+1]-seqs[j])&seqMask == 1 {
			j++
		}
		if j == i {
			out = append(out, recordSingle)
			out = putUint24(out, seqs[i])
		} else {
			out = append(out, recordRange)
			out = putUint24(out, seqs[i])
			out = putUint24(out, seqs[j])
		}
		records++
		i = j + 1
	}
	binary.BigEndian.PutUint16(out[1:], uint16(records))
	return out
}

// decodeAcks 解析一条 ACK 或 NAK，返回它提到的数据报序号。
func decodeAcks(data []byte) ([]uint32, error) {
	if len(data) < 2 {
		return nil, errMalformed
	}
	var seqs []uint32
	p := data[2:]
	for i, count := 0, int(binary.BigEndian.Uint16(data)); i < count; i++ {
		if len(p) == 0 {
			return nil, errMalformed
		}
		switch p[0] {
		case recordSingle:
			if len(p) < 4 {
				return nil, errMalformed
			}
			seqs = append(seqs, getUint24(p[1:]))
			p = p[4:]
		case recordRange:
			if len(p) < 7 {
				return nil, errMalformed
			}
			first, last := getUint24(p[1:]), getUint24(p[4:])
			span := int((last - first) & seqMask)
			if len(seqs)+span+1 > rxWindowLimit {
				return nil, errMalformed
			}
			for s := first; ; s = (s + 1) & seqMask {
				seqs = append(seqs, s)
				if s == last {
					break
				}
			}
			p = p[7:]
		default:
			return nil, errMalformed
		}
	}
	return seqs, nil
}

// cutPayload 把 payload 按 maxSize 切片，切片引用原数据。
func cutPayload(payload []byte, maxSize int) [][]byte {
	parts := make([][]byte, 0, len(payload)/maxSize+1)
	for len(payload) > maxSize {
		parts = append(parts, payload[:maxSize])
		payload = payload[maxSize:]
	}
	return append(parts, payload)
}

// rxWindow 记录已收到的序号及到达时间，序号到 2^24 回绕。
// base 是窗口下沿（第一个可能还没收到的序号），span 是窗口跨度。
type rxWindow struct {
	base uint32
	span uint32
	got  map[uint32]time.Time
}

// distance 返回 seq 相对窗口下沿的前向距离。
func (w *rxWindow) distance(seq uint32) uint32 {
	return (seq - w.base) & seqMask
}

// at 返回序号的到达时间，没收到过返回 false。
func (w *rxWindow) at(seq uint32) (time.Time, bool) {
	if w.got == nil || w.distance(seq) >= w.span {
		return time.Time{}, false
	}
	t, ok := w.got[seq]
	return t, ok
}

// mark 记下一个新序号；重复或超出窗口上限的返回 false。
func (w *rxWindow) mark(seq uint32, now time.Time) bool {
	if _, ok := w.at(seq); ok {
		return false
	}
	d := w.distance(seq)
	if d >= rxWindowLimit {
		return false
	}
	if w.got == nil {
		w.got = make(map[uint32]time.Time)
	}
	if d >= w.span {
		w.span = d + 1
	}
	w.got[seq] = now
	return true
}

// advance 把下沿推到第一个尚未收到的序号，返回推过了多少个。
func (w *rxWindow) advance() int {
	n := 0
	for w.span > 0 {
		if _, ok := w.got[w.base]; !ok {
			break
		}
		delete(w.got, w.base)
		w.base = (w.base + 1) & seqMask
		w.span--
		n++
	}
	return n
}

// reorderBuf 暂存乱序到达的有序帧，等 next 到齐后按序取出。
type reorderBuf struct {
	next    uint32
	pending map[uint32][]byte
}

// hold 放入一个负载。早于 next 或重复的返回 false。
func (b *reorderBuf) hold(index uint32, payload []byte) bool {
	if (index-b.next)&seqMask >= rxWindowLimit {
		return false
	}
	if b.pending == nil {
		b.pending = make(map[uint32][]byte)
	}
	if _, dup := b.pending[index]; dup {
		return false
	}
	b.pending[index] = payload
	return true
}

// release 取出从 next 起连续到齐的负载。
func (b *reorderBuf) release() [][]byte {
	var out [][]byte
	for {
		payload, ok := b.pending[b.next]
		if !ok {
			return out
		}
		delete(b.pending, b.next)
		b.next = (b.next + 1) & seqMask
		out = append(out, payload)
	}
}
