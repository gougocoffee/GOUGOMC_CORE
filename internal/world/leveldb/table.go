package leveldb

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
)

// SSTable（.ldb/.sst）格式：数据块序列 + metaindex + index + 48 字节 footer。
// 数据块内条目做前缀压缩：shared varint32 + unshared varint32 + vallen varint32
// + key_delta + value；每 restartInterval 个条目一个全量 restart。
// 块尾：restart 数组(u32 LE) + num_restarts(u32 LE)。块外 trailer：type1 + crc4。

const tableMagic = 0xdb4775248b80fb57
const restartInterval = 16

type kv struct{ key, val []byte }

type blockHandle struct{ offset, size uint64 }

func appendHandle(b []byte, h blockHandle) []byte {
	b = appendVarint64(b, h.offset)
	return appendVarint64(b, h.size)
}

func decodeHandle(b []byte) (blockHandle, int) {
	o, n1 := decodeVarint64(b)
	if n1 == 0 {
		return blockHandle{}, 0
	}
	s, n2 := decodeVarint64(b[n1:])
	if n2 == 0 {
		return blockHandle{}, 0
	}
	return blockHandle{o, s}, n1 + n2
}

// buildBlock 生成一个数据块内容（不含 trailer）。
func buildBlock(entries []kv) []byte {
	var b []byte
	var restarts []uint32
	var prev []byte
	for i, e := range entries {
		shared := 0
		if i%restartInterval != 0 {
			for shared < len(prev) && shared < len(e.key) && prev[shared] == e.key[shared] {
				shared++
			}
		} else {
			restarts = append(restarts, uint32(len(b)))
		}
		unshared := len(e.key) - shared
		b = appendVarint32(b, uint32(shared))
		b = appendVarint32(b, uint32(unshared))
		b = appendVarint32(b, uint32(len(e.val)))
		b = append(b, e.key[shared:]...)
		b = append(b, e.val...)
		prev = e.key
	}
	for _, r := range restarts {
		b = binary.LittleEndian.AppendUint32(b, r)
	}
	b = binary.LittleEndian.AppendUint32(b, uint32(len(restarts)))
	return b
}

// parseBlock 解析数据块内容为有序 kv 列表。
func parseBlock(data []byte) ([]kv, error) {
	if len(data) < 4 {
		return nil, fmt.Errorf("leveldb: block 太短")
	}
	n := int(binary.LittleEndian.Uint32(data[len(data)-4:]))
	if len(data) < 4+4*n {
		return nil, fmt.Errorf("leveldb: restart 数组越界")
	}
	end := len(data) - 4 - 4*n
	var out []kv
	var prev []byte
	p := 0
	for p < end {
		shared, n1 := decodeVarint32(data[p:])
		unshared, n2 := decodeVarint32(data[p+n1:])
		vlen, n3 := decodeVarint32(data[p+n1+n2:])
		p += n1 + n2 + n3
		if n1 == 0 || n2 == 0 || n3 == 0 || p+int(unshared)+int(vlen) > end {
			return nil, fmt.Errorf("leveldb: block 条目越界")
		}
		key := make([]byte, int(shared)+int(unshared))
		copy(key, prev[:shared])
		copy(key[shared:], data[p:p+int(unshared)])
		p += int(unshared)
		val := append([]byte(nil), data[p:p+int(vlen)]...)
		p += int(vlen)
		out = append(out, kv{key, val})
		prev = key
	}
	return out, nil
}

// writeBlock 写块内容 + trailer（type0 不压缩 + crc），返回 handle。
func writeBlock(w io.Writer, offset uint64, content []byte) (blockHandle, uint64, error) {
	trailer := []byte{0} // 不压缩
	trailer = binary.LittleEndian.AppendUint32(trailer, checksum(append(append([]byte(nil), content...), 0)))
	if _, err := w.Write(content); err != nil {
		return blockHandle{}, offset, err
	}
	if _, err := w.Write(trailer); err != nil {
		return blockHandle{}, offset, err
	}
	h := blockHandle{offset, uint64(len(content))}
	return h, offset + uint64(len(content)) + 5, nil
}

// readBlock 按 handle 读块并校验/解压。
func readBlock(r io.ReaderAt, h blockHandle) ([]byte, error) {
	buf := make([]byte, h.size+5)
	if _, err := r.ReadAt(buf, int64(h.offset)); err != nil {
		return nil, err
	}
	content := buf[:h.size]
	typ := buf[h.size]
	want := binary.LittleEndian.Uint32(buf[h.size+1:])
	if got := checksum(append(append([]byte(nil), content...), typ)); got != want {
		return nil, fmt.Errorf("leveldb: block CRC 不匹配")
	}
	switch typ {
	case 0:
		return content, nil
	case 1:
		return snappyDecode(content)
	case 2: // zlib
		zr, err := zlib.NewReader(bytes.NewReader(content))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(zr)
	case 4: // Mojang raw deflate
		fr := flate.NewReader(bytes.NewReader(content))
		defer fr.Close()
		return io.ReadAll(fr)
	default:
		return nil, fmt.Errorf("leveldb: 不支持的压缩类型 %d", typ)
	}
}

// writeTable 把有序 kv 写成 SSTable。
func writeTable(w io.Writer, entries []kv) error {
	var offset uint64
	var index []kv
	var pending []kv
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		content := buildBlock(pending)
		h, no, err := writeBlock(w, offset, content)
		if err != nil {
			return err
		}
		offset = no
		index = append(index, kv{pending[len(pending)-1].key, appendHandle(nil, h)})
		pending = nil
		return nil
	}
	for _, e := range entries {
		pending = append(pending, e)
		if len(pending) >= 64 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	// metaindex（空）与 index 块。
	miContent := buildBlock(nil)
	mi, no, err := writeBlock(w, offset, miContent)
	if err != nil {
		return err
	}
	offset = no
	idxContent := buildBlock(index)
	idx, no, err := writeBlock(w, offset, idxContent)
	if err != nil {
		return err
	}
	offset = no
	// footer 48 字节。
	var footer []byte
	footer = appendHandle(footer, mi)
	footer = appendHandle(footer, idx)
	for len(footer) < 40 {
		footer = append(footer, 0)
	}
	footer = binary.LittleEndian.AppendUint64(footer, tableMagic)
	_, err = w.Write(footer)
	return err
}

// tableReader 提供按 key 查询。
type tableReader struct {
	r     io.ReaderAt
	index []kv // key=块最大key, val=handle
}

func openTable(r io.ReaderAt, size int64) (*tableReader, error) {
	if size < 48 {
		return nil, fmt.Errorf("leveldb: table 太短")
	}
	footer := make([]byte, 48)
	if _, err := r.ReadAt(footer, size-48); err != nil {
		return nil, err
	}
	if binary.LittleEndian.Uint64(footer[40:]) != tableMagic {
		return nil, fmt.Errorf("leveldb: table magic 不符")
	}
	_, n1 := decodeHandle(footer)
	idx, n2 := decodeHandle(footer[n1:])
	if n1 == 0 || n2 == 0 {
		return nil, fmt.Errorf("leveldb: footer handle 无效")
	}
	content, err := readBlock(r, idx)
	if err != nil {
		return nil, err
	}
	index, err := parseBlock(content)
	if err != nil {
		return nil, err
	}
	return &tableReader{r: r, index: index}, nil
}

// get 查询 key；返回 value 与是否存在。
func (t *tableReader) get(key []byte) ([]byte, bool, error) {
	for _, ie := range t.index {
		if string(ie.key) >= string(key) {
			h, n := decodeHandle(ie.val)
			if n == 0 {
				return nil, false, fmt.Errorf("leveldb: index handle 无效")
			}
			content, err := readBlock(t.r, h)
			if err != nil {
				return nil, false, err
			}
			entries, err := parseBlock(content)
			if err != nil {
				return nil, false, err
			}
			for _, e := range entries {
				if string(e.key) == string(key) {
					return e.val, true, nil
				}
			}
			return nil, false, nil
		}
	}
	return nil, false, nil
}
