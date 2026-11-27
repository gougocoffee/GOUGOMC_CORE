package wire

import (
	"bytes"
	"errors"
	"testing"
)

func TestUint32(t *testing.T) {
	cases := []struct {
		hex string
		val uint32
	}{
		{"00", 0},
		{"7f", 0x7f},
		{"8001", 0x80},
		{"ac02", 300},
		{"ffff7f", 0x1fffff},
		{"8080808001", 1 << 28},
		{"ffffffff0f", 0xffffffff},
	}
	for _, c := range cases {
		var buf []byte
		buf = PutUint32(buf, c.val)
		if got := hex(buf); got != c.hex {
			t.Errorf("PutUint32(%#x) = %s，期望 %s", c.val, got, c.hex)
		}
		v, rest, err := Uint32(fromHex(c.hex))
		if err != nil || v != c.val || len(rest) != 0 {
			t.Errorf("Uint32(%s) = %#x, %x, %v", c.hex, v, rest, err)
		}
	}
	for _, bad := range []string{"80", "8080", "808080808080"} {
		if _, _, err := Uint32(fromHex(bad)); !errors.Is(err, ErrTruncated) && !errors.Is(err, ErrMalformed) {
			t.Errorf("Uint32(%s) 应当报错，得到 %v", bad, err)
		}
	}
}

// 手算的基准：300 = 0b100101100 → 低 7 位 0101100|1 = 0xac，高位 10 = 0x02。
func TestUint32KnownAnswer(t *testing.T) {
	var buf []byte
	buf = PutUint32(buf, 300)
	if !bytes.Equal(buf, []byte{0xac, 0x02}) {
		t.Fatalf("300 应编码为 ac02，得到 %x", buf)
	}
}

func TestStringAndBytes(t *testing.T) {
	var buf []byte
	buf = PutString(buf, "MCPE")
	buf = PutBytes(buf, []byte{0xff, 0x00})
	// 长度 4 是一个字节 04；其后是 MCPE 的 4 个字节，再是长度 2 和两个字节。
	want := "044d43504502ff00"
	if got := hex(buf); got != want {
		t.Fatalf("编码结果 %s，期望 %s", got, want)
	}
	s, rest, err := String(fromHex(want))
	if err != nil || s != "MCPE" {
		t.Fatalf("String = %q, %v", s, err)
	}
	p, rest, err := Bytes(rest)
	if err != nil || !bytes.Equal(p, []byte{0xff, 0x00}) || len(rest) != 0 {
		t.Fatalf("Bytes = %x, %x, %v", p, rest, err)
	}
	if _, _, err := String(fromHex("056d6350")); !errors.Is(err, ErrTruncated) {
		t.Fatalf("被截断的字符串应当报 ErrTruncated，得到 %v", err)
	}
}

func TestHeader(t *testing.T) {
	// ID 193 = 0b11000001，发送方 1、接收方 2：(2<<12)|(1<<10)|193 = 9409 = 0x24c1。
	// 低 7 位 1000001 加续位为 c1，余下 0100100 为 49。
	var buf []byte
	buf = PutHeader(buf, 193, 1, 2)
	if got := hex(buf); got != "c149" {
		t.Fatalf("包头编码为 %s，期望 c149", got)
	}
	id, sender, target, rest, err := Header(fromHex("c14905"))
	if err != nil || id != 193 || sender != 1 || target != 2 || hex(rest) != "05" {
		t.Fatalf("Header = %d, %d, %d, %x, %v", id, sender, target, rest, err)
	}
}

func fromHex(s string) []byte {
	b := make([]byte, len(s)/2)
	for i := range b {
		var v byte
		for j := 0; j < 2; j++ {
			c := s[2*i+j]
			switch {
			case c >= '0' && c <= '9':
				v = v<<4 | (c - '0')
			case c >= 'a' && c <= 'f':
				v = v<<4 | (c - 'a' + 10)
			default:
				panic("测试数据不是十六进制: " + s)
			}
		}
		b[i] = v
	}
	return b
}

func hex(b []byte) string {
	const digits = "0123456789abcdef"
	s := make([]byte, 0, len(b)*2)
	for _, v := range b {
		s = append(s, digits[v>>4], digits[v&15])
	}
	return string(s)
}
