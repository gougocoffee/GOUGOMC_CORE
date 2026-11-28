// Package wire 提供 Minecraft 基岩版数据包的基础读写：变长整数、字符串、字节串和包头。
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// ErrTruncated 表示数据在读完之前就结束了。
var ErrTruncated = errors.New("数据不足")

// ErrMalformed 表示数据的结构不合法。
var ErrMalformed = errors.New("数据格式错误")

// PutUint32 把一个无符号 32 位变长整数追加到 dst 末尾。
func PutUint32(dst []byte, x uint32) []byte {
	return binary.AppendUvarint(dst, uint64(x))
}

// Uint32 从 b 的开头读出一个无符号 32 位变长整数，返回它和剩余的数据。
func Uint32(b []byte) (uint32, []byte, error) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, b, fmt.Errorf("%w: 变长整数", ErrTruncated)
	}
	if v > math.MaxUint32 {
		return 0, b, fmt.Errorf("%w: 变长整数超出 32 位: %d", ErrMalformed, v)
	}
	return uint32(v), b[n:], nil
}

// PutZigzag32 把一个 zigzag 变长的 32 位整数追加到 dst 末尾。
// 协议里带符号的变长整数都用 zigzag 编码（RequestChunkRadius 的半径就是）。
func PutZigzag32(dst []byte, x int32) []byte {
	return binary.AppendVarint(dst, int64(x))
}

// Zigzag32 从 b 的开头读出一个 zigzag 变长的 32 位整数。
func Zigzag32(b []byte) (int32, []byte, error) {
	v, n := binary.Varint(b)
	if n <= 0 {
		return 0, b, fmt.Errorf("%w: 变长整数", ErrTruncated)
	}
	if v > math.MaxInt32 || v < math.MinInt32 {
		return 0, b, fmt.Errorf("%w: 变长整数超出 32 位: %d", ErrMalformed, v)
	}
	return int32(v), b[n:], nil
}

// PutString 把一个带长度前缀的字符串追加到 dst 末尾。
func PutString(dst []byte, s string) []byte {
	dst = PutUint32(dst, uint32(len(s)))
	return append(dst, s...)
}

// PutBytes 把一个带长度前缀的字节串追加到 dst 末尾。
func PutBytes(dst []byte, p []byte) []byte {
	dst = PutUint32(dst, uint32(len(p)))
	return append(dst, p...)
}

// String 从 b 的开头读出一个带长度前缀的字符串。
func String(b []byte) (string, []byte, error) {
	p, rest, err := Bytes(b)
	return string(p), rest, err
}

// Bytes 从 b 的开头读出一个带长度前缀的字节串。返回的切片引用原数据。
func Bytes(b []byte) ([]byte, []byte, error) {
	n, rest, err := Uint32(b)
	if err != nil {
		return nil, b, err
	}
	if uint64(n) > uint64(len(rest)) {
		return nil, b, fmt.Errorf("%w: 字节串需要 %d 字节，只剩 %d 字节", ErrTruncated, n, len(rest))
	}
	return rest[:n], rest[n:], nil
}

// PutHeader 生成数据包头：低 10 位是包 ID，其后 2 位是发送方子客户端，再 2 位是接收方子客户端。
func PutHeader(dst []byte, id uint32, sender, target byte) []byte {
	if id > 0x3ff || sender > 3 || target > 3 {
		panic("包头字段越界")
	}
	return PutUint32(dst, id|uint32(sender)<<10|uint32(target)<<12)
}

// Header 从 b 的开头读出包头，返回包 ID、发送方与接收方子客户端和包头之后的数据。
func Header(b []byte) (id uint32, sender, target byte, rest []byte, err error) {
	v, rest, err := Uint32(b)
	if err != nil {
		return 0, 0, 0, b, err
	}
	return v & 0x3ff, byte(v>>10) & 3, byte(v>>12) & 3, rest, nil
}
