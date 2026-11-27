package batch

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// 以下基准由 OpenSSL 独立算出（secp384r1 两个密钥做 ECDH，盐为 000102…0f）：
//
//	共享密钥 = 80e0deb3…2a5903，会话密钥 = SHA-256(盐 || 共享密钥)
//	负载为单个数据包 "Hello"（05 48656c6c6f）、计数器 0
//	→ 校验值 95bfcbc9b3f98197，密文 b35434d319307d76efe25fe63d3b
const (
	vectorKey    = "3fcf83375ebf9e60fda1928c13b66b97f749a006d8497f3050552e45a6245e4f"
	vectorCipher = "b35434d319307d76efe25fe63d3b"
	vectorSum    = "95bfcbc9b3f98197"
)

func TestEncodeUncompressed(t *testing.T) {
	c := New()
	got, err := c.Encode([][]byte{{0x01, 0x02}, {0x03}})
	if err != nil {
		t.Fatal(err)
	}
	// fe | 长度 2、01 02 | 长度 1、03
	if want := "fe0201020103"; hex(got) != want {
		t.Fatalf("编码为 %s，期望 %s", hex(got), want)
	}
	packets, err := c.Decode(got)
	if err != nil || len(packets) != 2 || !bytes.Equal(packets[0], []byte{1, 2}) || !bytes.Equal(packets[1], []byte{3}) {
		t.Fatalf("解码 = %x, %v", packets, err)
	}
}

// 启用压缩后，不足阈值的批次以 ff 标记明文发送；之后两端都按压缩模式解析。
func TestCompressionBelowThreshold(t *testing.T) {
	c := New()
	if err := c.EnableCompression(Flate, 256); err != nil {
		t.Fatal(err)
	}
	got, err := c.Encode([][]byte{{0x01, 0x02}, {0x03}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "feff0201020103"; hex(got) != want {
		t.Fatalf("编码为 %s，期望 %s", hex(got), want)
	}
	if _, err := c.Decode(fromHex("fe0201020103")); err == nil {
		t.Fatal("压缩模式下不带算法字节的批次应当被拒绝")
	}
	packets, err := c.Decode(got)
	if err != nil || len(packets) != 2 {
		t.Fatalf("解码 = %x, %v", packets, err)
	}
}

func TestCompressionRoundTrip(t *testing.T) {
	c := New()
	if err := c.EnableCompression(Flate, 256); err != nil {
		t.Fatal(err)
	}
	var want [][]byte
	for i := 0; i < 200; i++ {
		want = append(want, []byte(strings.Repeat("gougomc", 3)))
	}
	got, err := c.Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	if got[1] != byte(Flate) {
		t.Fatalf("批次应以 flate 压缩，算法字节为 %#x", got[1])
	}
	if len(got) >= 200*21 {
		t.Fatalf("压缩后应当明显变小，得到 %d 字节", len(got))
	}
	packets, err := c.Decode(got)
	if err != nil || len(packets) != len(want) {
		t.Fatalf("解码得到 %d 个包, %v", len(packets), err)
	}
	for i := range want {
		if !bytes.Equal(packets[i], want[i]) {
			t.Fatalf("第 %d 个包不一致", i)
		}
	}
}

// 对照 OpenSSL 的密文与校验值，确认线上格式正确。
func TestEncryptionMatchesOpenSSL(t *testing.T) {
	c := New()
	c.EnableEncryption(key32(vectorKey))
	// 单个数据包 "Hello"：批次负载 = 05 48656c6c6f。
	got, err := c.Encode([][]byte{[]byte("Hello")})
	if err != nil {
		t.Fatal(err)
	}
	if want := "fe" + vectorCipher; hex(got) != want {
		t.Fatalf("加密批次为 %s，期望 %s", hex(got), want)
	}

	// 解密方向：计数器独立，从 0 开始。
	packets, err := c.Decode(got)
	if err != nil || len(packets) != 1 || string(packets[0]) != "Hello" {
		t.Fatalf("解密 = %q, %v", packets, err)
	}
}

func TestEncryptionCounterAndTamper(t *testing.T) {
	c := New()
	c.EnableEncryption(key32(vectorKey))
	first, _ := c.Encode([][]byte{[]byte("Hello")})
	second, _ := c.Encode([][]byte{[]byte("Hello")})
	if bytes.Equal(first, second) {
		t.Fatal("两个批次的计数器不同，密文不应相同")
	}
	// 新建一个编解码器当作对端，验证计数器随批次递增。解密会就地改写输入，所以传副本。
	peer := New()
	peer.EnableEncryption(key32(vectorKey))
	if _, err := peer.Decode(append([]byte(nil), second...)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("跳过第一个批次直接解第二个，应报校验错误，得到 %v", err)
	}
	// 校验失败即意味着连接报废：失败的一方的计数器不会倒回，所以这里另建一个对端按顺序验证。
	ordered := New()
	ordered.EnableEncryption(key32(vectorKey))
	for _, b := range [][]byte{first, second} {
		if _, err := ordered.Decode(b); err != nil {
			t.Fatalf("按顺序解码失败: %v", err)
		}
	}
	bad := append([]byte(nil), second...)
	bad[len(bad)-1] ^= 0x01
	if _, err := ordered.Decode(bad); !errors.Is(err, ErrChecksum) {
		t.Fatalf("被篡改的批次应报校验错误，得到 %v", err)
	}
}

func TestRejectsMalformed(t *testing.T) {
	c := New()
	for name, data := range map[string]string{
		"空数据":    "",
		"头不对":    "ff0101",
		"长度超出":   "fe050102",
		"空数据包":   "fe00",
		"没有数据包":  "fe",
		"长度被截断":  "fe80",
		"未知压缩算法": "fe07",
	} {
		if data == "fe07" || data == "fe" {
			if err := c.EnableCompression(Flate, 256); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.Decode(fromHex(data)); err == nil {
			t.Errorf("%s: 期望报错", name)
		}
	}
	if err := c.EnableCompression(7, 256); err == nil {
		t.Error("未知算法应当报错")
	}
	if _, err := c.Encode(nil); err == nil {
		t.Error("空批次应当报错")
	}
}

func xor(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}

func key32(s string) [32]byte {
	b := fromHex(s)
	var k [32]byte
	copy(k[:], b)
	return k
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

func TestStreamCodecNoHeader(t *testing.T) {
	c := NewStream()
	pkts := [][]byte{[]byte{0xc1, 0x01, 0x00, 0x00, 0x00, 0x00, 0x08, 0xb1}, []byte{0x01, 0x02, 0x03}}
	enc, err := c.Encode(pkts)
	if err != nil {
		t.Fatal(err)
	}
	if enc[0] == 0xfe {
		t.Fatalf("流模式不应带 0xfe 批次头: % x", enc[:4])
	}
	got, err := c.Decode(enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got[0]) != string(pkts[0]) || string(got[1]) != string(pkts[1]) {
		t.Fatalf("流模式往返不一致: % x", got)
	}
	// 真机首包：剩余段数 0 剥离后就是 varint 长度 6 + RequestNetworkSettings。
	real := []byte{0x06, 0xc1, 0x01, 0x00, 0x00, 0x08, 0xb1}
	got, err = c.Decode(real)
	if err != nil || len(got) != 1 || got[0][0] != 0xc1 {
		t.Fatalf("真机首包解析失败: %v % x", err, got)
	}
}

func TestStreamCodecCompressed(t *testing.T) {
	c := NewStream()
	if err := c.EnableCompression(Flate, 1); err != nil {
		t.Fatal(err)
	}
	pkts := [][]byte{bytes.Repeat([]byte{0x41}, 4096)}
	enc, err := c.Encode(pkts)
	if err != nil {
		t.Fatal(err)
	}
	if enc[0] == 0xfe {
		t.Fatal("流模式压缩后也不应带 0xfe 头")
	}
	got, err := c.Decode(enc)
	if err != nil || len(got) != 1 || len(got[0]) != 4096 {
		t.Fatalf("流模式压缩往返失败: %v", err)
	}
}
