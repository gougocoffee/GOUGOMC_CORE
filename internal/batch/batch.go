// Package batch 实现 Minecraft 基岩版的游戏包成帧：把若干数据包合并成一个以 0xfe 开头的批次，
// 按需压缩，并在登录握手之后按需加密。
package batch

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"gougomc/core/internal/wire"
)

// 批次的压缩算法编号，取值写入批次头之后的一个字节。
const (
	Flate uint16 = 0      // 原始 DEFLATE 流（没有 zlib 头）
	None  uint16 = 0xffff // 不压缩
)

const (
	headerByte = 0xfe

	// DefaultThreshold 是启用压缩后，小于该长度的批次直接以明文发送。
	DefaultThreshold = 256

	// MaxDecompressed 是解压后允许的最大字节数，防止对方用小包撑爆内存。
	MaxDecompressed = 16 << 20

	// maxPackets 是一个批次里允许的最多数据包个数。
	maxPackets = 4096
)

var (
	// ErrHeader 表示数据的第一个字节不是 0xfe。
	ErrHeader = errors.New("批次头不是 0xfe")

	// ErrChecksum 表示加密批次的校验值不匹配。
	ErrChecksum = errors.New("批次校验值不匹配")

	// ErrTooLarge 表示批次超过大小或个数上限。
	ErrTooLarge = errors.New("批次过大")
)

// Codec 负责批次的编码与解码。编码和解码各自可以并发调用，彼此之间不互斥。
type Codec struct {
	compressed bool
	threshold  int
	stream     bool // NetherNet 数据通道没有 0xfe 批次头

	encMu sync.Mutex
	out   *cipherState

	decMu sync.Mutex
	in    *cipherState
}

// New 返回一个既不压缩也不加密的编解码器。
func New() *Codec {
	return &Codec{threshold: DefaultThreshold}
}

// NewStream 返回不带 0xfe 批次头的编解码器，用于 NetherNet 数据通道：
// 那里每条消息直接是「varint 长度 + 数据包」的批次内容，压缩标记照旧。
func NewStream() *Codec {
	return &Codec{threshold: DefaultThreshold, stream: true}
}

// EnableCompression 让此后编码的批次带上压缩标记，并按算法和阈值压缩。
func (c *Codec) EnableCompression(alg uint16, threshold int) error {
	if alg != Flate && alg != None {
		return fmt.Errorf("不支持的压缩算法 %d", alg)
	}
	if threshold <= 0 {
		threshold = DefaultThreshold
	}
	c.encMu.Lock()
	c.compressed, c.threshold = alg == Flate, threshold
	c.encMu.Unlock()
	c.decMu.Lock()
	c.compressed = alg == Flate
	c.decMu.Unlock()
	return nil
}

// EnableEncryption 用 32 字节的会话密钥启用加密。之后每个批次都带 8 字节校验并整体加密。
// 两个方向各有一个从 0 开始、逐批次递增的计数器，参与校验值的计算。
func (c *Codec) EnableEncryption(key [32]byte) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		panic("会话密钥长度不是 32 字节: " + err.Error())
	}
	// 初始向量：密钥的前 12 字节，再补 00 00 00 02。
	iv := make([]byte, aes.BlockSize)
	copy(iv, key[:12])
	iv[15] = 2
	out := &cipherState{key: key, stream: cipher.NewCTR(block, iv)}
	in := &cipherState{key: key, stream: cipher.NewCTR(block, iv)}
	c.encMu.Lock()
	c.out = out
	c.encMu.Unlock()
	c.decMu.Lock()
	c.in = in
	c.decMu.Unlock()
}

// Compressed 报告编解码器当前是否工作在压缩模式。
func (c *Codec) Compressed() bool {
	c.decMu.Lock()
	defer c.decMu.Unlock()
	return c.compressed
}

// Encode 把若干数据包合并成一个批次，返回可以直接交给传输层发送的数据。
func (c *Codec) Encode(packets [][]byte) ([]byte, error) {
	if len(packets) == 0 {
		return nil, errors.New("空批次")
	}
	if len(packets) > maxPackets {
		return nil, ErrTooLarge
	}
	c.encMu.Lock()
	defer c.encMu.Unlock()

	buf := make([]byte, 0, 512)
	if !c.stream {
		buf = append(buf, headerByte)
	}
	mark := -1
	if c.compressed {
		mark = len(buf)
		buf = append(buf, 0)
	}
	for _, p := range packets {
		if len(p) == 0 {
			return nil, errors.New("空数据包")
		}
		buf = wire.PutUint32(buf, uint32(len(p)))
		buf = append(buf, p...)
	}
	if c.compressed {
		body := buf[mark+1:]
		if len(body) < c.threshold {
			buf[mark] = 0xff // 不压缩的标记
		} else {
			body, err := compress(body)
			if err != nil {
				return nil, err
			}
			buf[mark] = byte(Flate)
			buf = append(buf[:mark+1], body...)
		}
	}
	if c.out != nil {
		buf = c.out.seal(buf)
	}
	return buf, nil
}

// Decode 解析传输层交上来的一个批次，返回其中的数据包。返回的切片引用 data。
// 注意：启用加密后，解密会就地改写 data，调用方不应在 Decode 之后继续使用它。
func (c *Codec) Decode(data []byte) ([][]byte, error) {
	var body []byte
	if c.stream {
		if len(data) == 0 {
			return nil, nil
		}
		body = data
	} else {
		if len(data) == 0 || data[0] != headerByte {
			return nil, ErrHeader
		}
		body = data[1:]
	}

	c.decMu.Lock()
	defer c.decMu.Unlock()
	if c.in != nil {
		var err error
		if body, err = c.in.open(body); err != nil {
			return nil, err
		}
	}
	if c.compressed {
		if len(body) == 0 {
			return nil, fmt.Errorf("压缩批次缺少算法字节")
		}
		switch body[0] {
		case 0xff:
			body = body[1:]
		case byte(Flate):
			var err error
			if body, err = decompress(body[1:]); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("未知的压缩算法 %d", body[0])
		}
	}
	if len(body) > MaxDecompressed {
		return nil, ErrTooLarge
	}

	var packets [][]byte
	for len(body) > 0 {
		if len(packets) == maxPackets {
			return nil, ErrTooLarge
		}
		n, rest, err := wire.Uint32(body)
		if err != nil {
			return nil, fmt.Errorf("读数据包长度: %w", err)
		}
		if n == 0 {
			return nil, errors.New("批次里有空数据包")
		}
		if uint64(n) > uint64(len(rest)) {
			return nil, fmt.Errorf("数据包声明 %d 字节，只剩 %d 字节", n, len(rest))
		}
		packets = append(packets, rest[:n:n])
		body = rest[n:]
	}
	if len(packets) == 0 {
		return nil, errors.New("批次里没有数据包")
	}
	return packets, nil
}

// cipherState 是一个方向上的加密状态：计数器、密钥和计数器模式的流。
type cipherState struct {
	counter uint64
	key     [32]byte
	stream  cipher.Stream
}

// checksum 计算校验值：SHA-256(计数器小端 8 字节 || 负载 || 密钥) 的前 8 字节，然后计数器加一。
func (s *cipherState) checksum(payload []byte) (sum [8]byte) {
	var ctr [8]byte
	binary.LittleEndian.PutUint64(ctr[:], s.counter)
	s.counter++
	h := sha256.New()
	h.Write(ctr[:])
	h.Write(payload)
	h.Write(s.key[:])
	var full [sha256.Size]byte
	h.Sum(full[:0])
	copy(sum[:], full[:8])
	return sum
}

// seal 给批次追加校验值，然后加密 0xfe 之后的所有字节。
func (s *cipherState) seal(buf []byte) []byte {
	sum := s.checksum(buf[1:])
	buf = append(buf, sum[:]...)
	s.stream.XORKeyStream(buf[1:], buf[1:])
	return buf
}

// open 解密负载、校验并去掉末尾 8 字节。解密直接改写传入的切片。
func (s *cipherState) open(body []byte) ([]byte, error) {
	if len(body) < 8 {
		return nil, fmt.Errorf("%w: 加密批次只有 %d 字节", ErrChecksum, len(body))
	}
	s.stream.XORKeyStream(body, body)
	payload, sum := body[:len(body)-8], body[len(body)-8:]
	if want := s.checksum(payload); !bytes.Equal(sum, want[:]) {
		return nil, ErrChecksum
	}
	return payload, nil
}

func compress(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(src); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decompress(src []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(src))
	out, err := io.ReadAll(io.LimitReader(r, MaxDecompressed+1))
	if err != nil {
		return nil, fmt.Errorf("解压失败: %w", err)
	}
	if len(out) > MaxDecompressed {
		return nil, ErrTooLarge
	}
	return out, nil
}
