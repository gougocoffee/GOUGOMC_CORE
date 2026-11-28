package leveldb

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestVarint(t *testing.T) {
	for _, v := range []uint32{0, 1, 127, 128, 300, 1 << 20} {
		b := appendVarint32(nil, v)
		got, n := decodeVarint32(b)
		if got != v || n != len(b) {
			t.Fatalf("varint32 %d -> %d (n=%d)", v, got, n)
		}
	}
}

func TestSnappyLiteral(t *testing.T) {
	src := []byte{0x05, 0x10, 'h', 'e', 'l', 'l', 'o'}
	got, err := snappyDecode(src)
	if err != nil || string(got) != "hello" {
		t.Fatalf("snappy literal: %q %v", got, err)
	}
}

func TestSnappyCopy(t *testing.T) {
	// "aaaaaa": literal 'a' + copy1(len5,offset1)。
	src := []byte{0x06, 0x00, 'a', 0x05, 0x01}
	got, err := snappyDecode(src)
	if err != nil || string(got) != "aaaaaa" {
		t.Fatalf("snappy copy: %q %v", got, err)
	}
}

// buildLog 把若干记录写入一个 32KB 物理块（测试用）。
func buildLog(records [][]byte) []byte {
	block := make([]byte, logBlockSize)
	pos := 0
	for _, rec := range records {
		h := make([]byte, 7)
		binary.LittleEndian.PutUint16(h[4:6], uint16(len(rec)))
		h[6] = recFull
		binary.LittleEndian.PutUint32(h[0:4], checksum(append([]byte{recFull}, rec...)))
		copy(block[pos:], h)
		copy(block[pos+7:], rec)
		pos += 7 + len(rec)
	}
	return block[:pos]
}

func TestLogReaderFull(t *testing.T) {
	data := buildLog([][]byte{[]byte("hello"), []byte("world")})
	r := newLogReader(bytes.NewReader(data))
	a, err := r.readRecord()
	if err != nil || string(a) != "hello" {
		t.Fatalf("rec1: %q %v", a, err)
	}
	b, err := r.readRecord()
	if err != nil || string(b) != "world" {
		t.Fatalf("rec2: %q %v", b, err)
	}
	if _, err := r.readRecord(); err != io.EOF {
		t.Fatalf("期望 EOF, got %v", err)
	}
}

func TestLogReaderFragmented(t *testing.T) {
	// first + last 组装。
	block := make([]byte, logBlockSize)
	pos := 0
	put := func(typ byte, payload []byte) {
		h := make([]byte, 7)
		binary.LittleEndian.PutUint16(h[4:6], uint16(len(payload)))
		h[6] = typ
		binary.LittleEndian.PutUint32(h[0:4], checksum(append([]byte{typ}, payload...)))
		copy(block[pos:], h)
		copy(block[pos+7:], payload)
		pos += 7 + len(payload)
	}
	put(recFirst, []byte("foo"))
	put(recLast, []byte("bar"))
	r := newLogReader(bytes.NewReader(block))
	got, err := r.readRecord()
	if err != nil || string(got) != "foobar" {
		t.Fatalf("fragmented: %q %v", got, err)
	}
}
