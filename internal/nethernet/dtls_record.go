package nethernet

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
)

// DTLS 1.2 记录层（RFC 6347 第 4.1 节）。
const (
	dtlsVersionMajor byte = 0xfe
	dtlsVersionMinor byte = 0xfd // 线上版本 DTLS 1.2

	recordChangeCipherSpec byte = 20
	recordAlert            byte = 21
	recordHandshake        byte = 22
	recordApplicationData  byte = 23

	dtlsRecordHeaderLen = 13
	// dtlsMaxPlaintext 是一条记录里明文的上限（RFC 5246 第 6.2.1 节）。
	dtlsMaxPlaintext = 1 << 14

	aeadIVLen  = 4  // 隐式盐的长度（RFC 5288 第 3 节）
	aeadTagLen = 16 // AES-GCM 校验值的长度
	aeadKeyLen = 16 // AES-128

	dtlsAlertLevel byte = 2 // fatal
)

var errBadRecord = errors.New("不是完整的 DTLS 记录")

// dtlsRecordHeader 是记录头：类型 1、版本 2、纪元 2、序号 6、长度 2。
type dtlsRecordHeader struct {
	typ     byte
	version uint16 // 线上版本；握手初期客户端可能写 0xfeff
	epoch   uint16
	seq     uint64
	length  int
}

// parseDTLSRecord 从数据报开头解析一条记录，返回记录头、正文与余下的字节。
// 记录声明的长度超过剩余数据时视为残缺：调用方丢弃整个数据报。
func parseDTLSRecord(b []byte) (h dtlsRecordHeader, body, rest []byte, err error) {
	if len(b) < dtlsRecordHeaderLen || b[1] != dtlsVersionMajor {
		return h, nil, nil, errBadRecord
	}
	n := int(binary.BigEndian.Uint16(b[11:13]))
	if len(b) < dtlsRecordHeaderLen+n {
		return h, nil, nil, errBadRecord
	}
	h.typ = b[0]
	h.version = binary.BigEndian.Uint16(b[1:3])
	h.epoch = binary.BigEndian.Uint16(b[3:5])
	h.seq = uint64(binary.BigEndian.Uint16(b[5:7]))<<32 | uint64(binary.BigEndian.Uint32(b[7:11]))
	h.length = n
	return h, b[dtlsRecordHeaderLen : dtlsRecordHeaderLen+n], b[dtlsRecordHeaderLen+n:], nil
}

// dtlsWriteState 是一个方向的发送状态：当前纪元与下一个序号；纪元 1 起带 AEAD 密钥。
type dtlsWriteState struct {
	epoch uint16
	seq   uint64
	gcm   cipher.AEAD
	iv    [aeadIVLen]byte
}

// writeRecord 往 dst 末尾追加一条记录。纪元 0 的记录不加密；带密钥时按 RFC 5288 加密：
// 显式随机数（纪元‖序号，共 8 字节）随记录发送，隐式盐是密钥块里的 4 字节 IV。
func (w *dtlsWriteState) writeRecord(dst []byte, typ byte, payload []byte) ([]byte, error) {
	if len(payload) > dtlsMaxPlaintext {
		return dst, errors.New("记录明文超过上限")
	}
	seq := w.seq
	w.seq++
	var header [dtlsRecordHeaderLen]byte
	header[0] = typ
	header[1], header[2] = dtlsVersionMajor, dtlsVersionMinor
	binary.BigEndian.PutUint16(header[3:5], w.epoch)
	binary.BigEndian.PutUint16(header[5:7], uint16(seq>>32))
	binary.BigEndian.PutUint32(header[7:11], uint32(seq))
	start := len(dst)
	dst = append(dst, header[:]...)
	if w.gcm == nil {
		binary.BigEndian.PutUint16(dst[start+11:start+13], uint16(len(payload)))
		return append(dst, payload...), nil
	}
	nonce := make([]byte, aeadIVLen+8)
	copy(nonce, w.iv[:])
	copy(nonce[aeadIVLen:], header[3:11]) // 显式部分就是纪元‖序号
	// 附加数据：序号（纪元‖序号）8、类型 1、版本 2、明文长度 2。
	// AAD = 纪元(2)‖序号(6)‖类型(1)‖版本(2)‖明文长(2)（RFC 6347 §4.1.2.4）。
	aad := make([]byte, 13)
	copy(aad[0:8], header[3:11])
	aad[8] = typ
	aad[9], aad[10] = dtlsVersionMajor, dtlsVersionMinor
	binary.BigEndian.PutUint16(aad[11:13], uint16(len(payload)))
	dst = append(dst, header[3:11]...)
	dst = w.gcm.Seal(dst, nonce, payload, aad)
	binary.BigEndian.PutUint16(dst[start+11:start+13], uint16(len(dst)-start-dtlsRecordHeaderLen))
	return dst, nil
}

// dtlsReadState 是一个方向的接收状态。纪元 1 的记录用对端的写密钥解密，并做防重放检查。
type dtlsReadState struct {
	gcm    cipher.AEAD
	iv     [aeadIVLen]byte
	window dtlsReplayWindow
}

// decryptRecord 解出一条记录的明文。纪元 0 的记录、或不带密钥时的记录原样返回。
// 显式随机数按规范随记录携带；若解不开而它恰好等于纪元‖序号，再按「不带显式随机数」的形式试一次。
func (r *dtlsReadState) decryptRecord(h dtlsRecordHeader, body []byte) ([]byte, error) {
	if h.epoch == 0 || r.gcm == nil {
		return body, nil
	}
	if r.window.seen(h.epoch, h.seq) {
		return nil, errors.New("重复或过期的记录")
	}
	if len(body) < 8+aeadTagLen {
		return nil, errBadRecord
	}
	aad := make([]byte, 13)
	binary.BigEndian.PutUint16(aad[0:2], h.epoch)
	binary.BigEndian.PutUint16(aad[2:4], uint16(h.seq>>32))
	binary.BigEndian.PutUint32(aad[4:8], uint32(h.seq))
	aad[8] = h.typ
	binary.BigEndian.PutUint16(aad[9:11], h.version)
	binary.BigEndian.PutUint16(aad[11:13], uint16(len(body)-8-aeadTagLen))
	nonce := make([]byte, aeadIVLen+8)
	copy(nonce, r.iv[:])
	copy(nonce[aeadIVLen:], body[:8])
	out, err := r.gcm.Open(body[8:8], nonce, body[8:], aad)
	if err != nil {
		var inline [8]byte
		binary.BigEndian.PutUint16(inline[0:2], h.epoch)
		binary.BigEndian.PutUint16(inline[2:4], uint16(h.seq>>32))
		binary.BigEndian.PutUint32(inline[4:8], uint32(h.seq))
		if string(body[:8]) == string(inline[:]) {
			return nil, errors.New("记录解密失败")
		}
		copy(nonce[aeadIVLen:], inline[:])
		binary.BigEndian.PutUint16(aad[11:13], uint16(len(body)-aeadTagLen))
		if out, err = r.gcm.Open(body[:0], nonce, body, aad); err != nil {
			return nil, errors.New("记录解密失败")
		}
	}
	return out, nil
}

// dtlsReplayWindow 是防重放的滑动窗口（RFC 6347 第 4.1.2.6 节），宽度 64。
type dtlsReplayWindow struct {
	started bool
	right   uint64 // 已校验的最大序号
	mask    uint64 // 第 i 位表示序号 right-i 是否已校验
}

// seen 记录一个序号；序号重复或太旧时返回 true。按纪元分别维护，纪元 0 不做检查。
func (w *dtlsReplayWindow) seen(epoch uint16, seq uint64) bool {
	if epoch == 0 {
		return false
	}
	if !w.started {
		w.started, w.right, w.mask = true, seq, 1
		return false
	}
	var d uint64
	switch {
	case seq > w.right:
		d = seq - w.right
		if d >= 64 {
			w.mask = 0
		} else {
			w.mask <<= d
		}
		w.right = seq
		d = 0 // 新序号就是窗口右端
	case seq == w.right:
		return true
	default:
		if d = w.right - seq; d >= 64 {
			return true
		}
	}
	bit := uint64(1) << d
	if w.mask&bit != 0 {
		return true
	}
	w.mask |= bit
	return false
}

// newAEAD 用密钥块里的 16 字节密钥建立 AES-128-GCM。
func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
