// Package leveldb 是仅用 Go 标准库自研的 LevelDB 读/写引擎，
// 目标是兼容 BDS / vanilla 基岩版世界存档（db/ 目录 + level.dat）。
// 不依赖任何第三方 LevelDB 实现（dragonfly 用的 goleveldb 仅作格式对照）。
//
// 分阶段实现：①snappy/varint/CRC/WAL；②SSTable；③MANIFEST；④只读打开；⑤写入。
package leveldb

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

// crcTable 为 LevelDB 使用的 CRC32-C（Castagnoli）。
var crcTable = crc32.MakeTable(crc32.Castagnoli)

// maskCRC 按 LevelDB 规范对 CRC 做掩码旋转。
func maskCRC(c uint32) uint32 {
	return ((c >> 15) | (c << 17)) + 0xa282ead8
}

// checksum 计算 LevelDB 记录校验和。
func checksum(data []byte) uint32 {
	return maskCRC(crc32.Checksum(data, crcTable))
}

// appendVarint32 追加 LevelDB varint32（base-128 小端）。
func appendVarint32(b []byte, v uint32) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// appendVarint64 追加 LevelDB varint64。
func appendVarint64(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// decodeVarint32 读取 varint32，返回值与消耗字节数。
func decodeVarint32(b []byte) (uint32, int) {
	var v uint32
	for i := 0; i < 5 && i < len(b); i++ {
		c := b[i]
		v |= uint32(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// decodeVarint64 读取 varint64。
func decodeVarint64(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < 10 && i < len(b); i++ {
		c := b[i]
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// snappyDecode 解压 LevelDB 使用的 raw snappy 块格式。
func snappyDecode(src []byte) ([]byte, error) {
	dLen, n := decodeVarint32(src)
	if n == 0 {
		return nil, fmt.Errorf("snappy: 长度前缀无效")
	}
	src = src[n:]
	dst := make([]byte, 0, dLen)
	for len(src) > 0 {
		tag := src[0]
		switch tag & 3 {
		case 0: // literal
			l := int(tag>>2) + 1
			if l > 60 {
				extra := l - 60
				if len(src) < 1+extra {
					return nil, fmt.Errorf("snappy: literal 长度越界")
				}
				l = 0
				for i := 0; i < extra; i++ {
					l |= int(src[1+i]) << (8 * i)
				}
				l++
				src = src[1+extra:]
			} else {
				src = src[1:]
			}
			if len(src) < l {
				return nil, fmt.Errorf("snappy: literal 数据越界")
			}
			dst = append(dst, src[:l]...)
			src = src[l:]
		case 1, 2, 3: // copy
			var length, offset int
			if tag&3 == 1 {
				length = 4 + int((tag>>2)&7)
				if len(src) < 2 {
					return nil, fmt.Errorf("snappy: copy1 越界")
				}
				offset = int(tag>>5)<<8 | int(src[1])
				src = src[2:]
			} else if tag&3 == 2 {
				if len(src) < 3 {
					return nil, fmt.Errorf("snappy: copy2 越界")
				}
				length = int(tag>>2) + 1
				offset = int(binary.LittleEndian.Uint16(src[1:3]))
				src = src[3:]
			} else {
				if len(src) < 5 {
					return nil, fmt.Errorf("snappy: copy4 越界")
				}
				length = int(tag>>2) + 1
				offset = int(binary.LittleEndian.Uint32(src[1:5]))
				src = src[5:]
			}
			if offset <= 0 || offset > len(dst) {
				return nil, fmt.Errorf("snappy: copy 偏移无效 %d", offset)
			}
			for i := 0; i < length; i++ {
				dst = append(dst, dst[len(dst)-offset])
			}
		}
	}
	if uint32(len(dst)) != dLen {
		return nil, fmt.Errorf("snappy: 解压长度 %d != 声明 %d", len(dst), dLen)
	}
	return dst, nil
}
