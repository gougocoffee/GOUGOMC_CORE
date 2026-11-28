package leveldb

import (
	"encoding/binary"
	"fmt"
	"io"
)

// LevelDB WAL（.log）以 32KB 物理块组织，记录头 7 字节：
// crc4(LE) + length2(LE) + type1。type: 1=full 2=first 3=middle 4=last。
// 块尾不足 7 字节时以零填充跳过。
const logBlockSize = 32768

const (
	recFull   = 1
	recFirst  = 2
	recMiddle = 3
	recLast   = 4
)

// logReader 逐条读取 WAL 完整记录。
type logReader struct {
	rd  io.Reader
	buf []byte
	pos int
	eof bool
}

func newLogReader(rd io.Reader) *logReader {
	return &logReader{rd: rd}
}

// nextBlock 读取下一个物理块；返回 false 表示流结束。
func (r *logReader) nextBlock() bool {
	r.buf = make([]byte, logBlockSize)
	n, err := io.ReadFull(r.rd, r.buf)
	if n == 0 {
		r.eof = true
		return false
	}
	r.buf = r.buf[:n]
	r.pos = 0
	if err == io.ErrUnexpectedEOF || err == io.EOF {
		r.eof = true
	}
	return true
}

// fragment 读取一个记录片段。
func (r *logReader) fragment() ([]byte, byte, error) {
	for {
		if r.pos >= len(r.buf) {
			if !r.nextBlock() {
				return nil, 0, io.EOF
			}
		}
		if len(r.buf)-r.pos < 7 {
			// 块尾零填充，跳到下一块。
			r.pos = len(r.buf)
			continue
		}
		h := r.buf[r.pos : r.pos+7]
		length := int(binary.LittleEndian.Uint16(h[4:6]))
		typ := h[6]
		if r.pos+7+length > len(r.buf) {
			return nil, 0, fmt.Errorf("leveldb: 记录跨越物理块")
		}
		payload := r.buf[r.pos+7 : r.pos+7+length]
		want := binary.LittleEndian.Uint32(h[0:4])
		if got := checksum(append([]byte{typ}, payload...)); got != want {
			return nil, 0, fmt.Errorf("leveldb: 记录 CRC 不匹配")
		}
		r.pos += 7 + length
		return payload, typ, nil
	}
}

// readRecord 组装一条完整记录（full 或 first+middle*+last）。
func (r *logReader) readRecord() ([]byte, error) {
	var out []byte
	inRec := false
	for {
		payload, typ, err := r.fragment()
		if err != nil {
			if err == io.EOF && inRec {
				return nil, fmt.Errorf("leveldb: 记录未闭合")
			}
			return nil, err
		}
		switch typ {
		case recFull:
			if inRec {
				return nil, fmt.Errorf("leveldb: full 出现在记录中")
			}
			return append([]byte(nil), payload...), nil
		case recFirst:
			if inRec {
				return nil, fmt.Errorf("leveldb: first 嵌套")
			}
			inRec = true
			out = append([]byte(nil), payload...)
		case recMiddle:
			if !inRec {
				return nil, fmt.Errorf("leveldb: middle 无 first")
			}
			out = append(out, payload...)
		case recLast:
			if !inRec {
				return nil, fmt.Errorf("leveldb: last 无 first")
			}
			out = append(out, payload...)
			return out, nil
		default:
			return nil, fmt.Errorf("leveldb: 未知记录类型 %d", typ)
		}
	}
}
