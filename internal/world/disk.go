package world

import (
	"encoding/binary"
	"fmt"

	"gougomc/core/internal/block"
	"gougomc/core/internal/nbt"
)

// paletteBits 返回容纳 n 个调色板值所需的位数（1 个值时为 0，即均匀存储）。
func paletteBits(n int) int {
	for _, s := range []int{0, 1, 2, 3, 4, 5, 6, 8, 16} {
		if n <= 1<<s {
			return s
		}
	}
	return 16
}

func padded(bits int) bool { return bits == 3 || bits == 5 || bits == 6 }

func wordCount(bits int) int {
	if bits == 0 {
		return 0
	}
	perWord := 32 / bits
	w := 4096 / perWord
	if padded(bits) {
		w++
	}
	return w
}

func packWords(idx []uint16, bits int) []byte {
	if bits == 0 {
		return nil
	}
	perWord := 32 / bits
	words := wordCount(bits)
	b := make([]byte, words*4)
	for w := 0; w < words; w++ {
		var word uint32
		for k := 0; k < perWord; k++ {
			i := w*perWord + k
			if i >= 4096 {
				break
			}
			word |= uint32(idx[i]) << (k * bits)
		}
		binary.LittleEndian.PutUint32(b[w*4:], word)
	}
	return b
}

func unpackWords(b []byte, bits int) ([4096]uint16, error) {
	var idx [4096]uint16
	if bits == 0 {
		return idx, nil
	}
	perWord := 32 / bits
	words := wordCount(bits)
	if len(b) < words*4 {
		return idx, fmt.Errorf("world: 索引字不足（需 %d 字节，余 %d）", words*4, len(b))
	}
	mask := uint32(1<<bits) - 1
	for w := 0; w < words; w++ {
		word := binary.LittleEndian.Uint32(b[w*4:])
		for k := 0; k < perWord; k++ {
			i := w*perWord + k
			if i >= 4096 {
				break
			}
			idx[i] = uint16((word >> (k * bits)) & mask)
		}
	}
	return idx, nil
}

// encodeDiskStorage 编码磁盘调色板存储。isBiome 决定调色板项是群系 uint32LE
// 还是方块状态 NBT。返回字节串。
func encodeDiskStorage(s *Storage, isBiome bool) []byte {
	bits := paletteBits(len(s.Palette))
	b := []byte{byte(bits << 1)} // 磁盘 network 位为 0
	b = append(b, packWords(s.Indices[:], bits)...)
	if bits != 0 {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(s.Palette)))
	}
	for _, v := range s.Palette {
		if isBiome {
			b = binary.LittleEndian.AppendUint32(b, v)
		} else {
			b = append(b, encodeBlockEntry(v)...)
		}
	}
	return b
}

// encodeBlockEntry 把 runtimeID 编码为磁盘方块状态 NBT（定宽小端）。
func encodeBlockEntry(rid uint32) []byte {
	st, ok := block.RuntimeIDToState(rid)
	if !ok {
		st, _ = block.RuntimeIDToState(block.AirRuntimeID())
	}
	m := map[string]any{
		"name":    st.Name,
		"states":  st.Properties,
		"version": st.Version,
	}
	b, err := nbt.Encode(m, nbt.LittleEndian)
	if err != nil {
		return []byte{0x0a, 0x00, 0x00}
	}
	return b
}

// decodeDiskStorage 解码磁盘调色板存储，返回存储、消耗字节数。
// 遇到 0x7f 头（群系「沿用上一层」指针）返回 nil 存储。
func decodeDiskStorage(b []byte, isBiome bool) (*Storage, int, error) {
	if len(b) < 1 {
		return nil, 0, fmt.Errorf("world: 存储为空")
	}
	p := 0
	bits := int(b[p] >> 1)
	p++
	if bits == 0x7f {
		return nil, p, nil // 沿用上一层
	}
	if bits > 16 {
		return nil, 0, fmt.Errorf("world: 非法位数 %d", bits)
	}
	idx, err := unpackWords(b[p:], bits)
	if err != nil {
		return nil, 0, err
	}
	p += wordCount(bits) * 4
	count := 1
	if bits != 0 {
		if len(b) < p+4 {
			return nil, 0, fmt.Errorf("world: 调色板计数不足")
		}
		count = int(binary.LittleEndian.Uint32(b[p:]))
		p += 4
	}
	if count <= 0 {
		return nil, 0, fmt.Errorf("world: 调色板计数 %d 非法", count)
	}
	palette := make([]uint32, count)
	for i := 0; i < count; i++ {
		if isBiome {
			if len(b) < p+4 {
				return nil, 0, fmt.Errorf("world: 群系调色板不足")
			}
			palette[i] = binary.LittleEndian.Uint32(b[p:])
			p += 4
		} else {
			rid, n, err := decodeBlockEntry(b[p:])
			if err != nil {
				return nil, 0, err
			}
			palette[i] = rid
			p += n
		}
	}
	return &Storage{Palette: palette, Indices: idx}, p, nil
}

// decodeBlockEntry 解码一个磁盘方块状态 NBT 项为 runtimeID。
// 未知/旧版状态降级为空气，保证存档可读。
func decodeBlockEntry(b []byte) (uint32, int, error) {
	v, n, err := nbt.Decode(b, nbt.LittleEndian)
	if err != nil {
		return 0, 0, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return block.AirRuntimeID(), n, nil
	}
	name, _ := m["name"].(string)
	props, _ := m["states"].(map[string]any)
	if props == nil {
		//  pre-1.13 旧存档用 val 元数据，暂不支持升级，降级为空气。
		return block.AirRuntimeID(), n, nil
	}
	rid, ok := block.StateToRuntimeID(name, props)
	if !ok {
		return block.AirRuntimeID(), n, nil
	}
	return rid, n, nil
}

// decodeDiskSubChunk 解码一个子区块键值为 SubChunk。absY 用于版本 1/8 的定位。
func decodeDiskSubChunk(b []byte) (*SubChunk, error) {
	if len(b) < 1 {
		return nil, fmt.Errorf("world: 子区块为空")
	}
	ver := b[0]
	p := 1
	var layers int
	switch ver {
	case 1:
		layers = 1
	case 8:
		if len(b) < p+1 {
			return nil, fmt.Errorf("world: 版本8缺层数")
		}
		layers = int(b[p])
		p++
	case 9:
		if len(b) < p+2 {
			return nil, fmt.Errorf("world: 版本9缺层数/Y索引")
		}
		layers = int(b[p])
		p += 2 // 层数 + 绝对Y索引（定位以键为准）
	default:
		return nil, fmt.Errorf("world: 未知子区块版本 %d", ver)
	}
	sc := &SubChunk{}
	for i := 0; i < layers; i++ {
		s, n, err := decodeDiskStorage(b[p:], false)
		if err != nil {
			return nil, fmt.Errorf("world: 子区块层 %d: %w", i, err)
		}
		p += n
		if s != nil {
			sc.Layers = append(sc.Layers, s)
		}
	}
	return sc, nil
}

// encodeDiskSubChunk 把子区块编码为版本 9 磁盘格式（absY 为绝对子区块Y坐标）。
func encodeDiskSubChunk(sc *SubChunk, absY int8) []byte {
	layers := 0
	if sc != nil {
		layers = len(sc.Layers)
	}
	b := []byte{9, byte(layers), byte(absY)}
	if sc != nil {
		for _, s := range sc.Layers {
			b = append(b, encodeDiskStorage(s, false)...)
		}
	}
	return b
}

// decodeDiskBiomes 解码 '+' 键的群系数据（跳过 512 字节高度图），返回 24 个存储。
func decodeDiskBiomes(b []byte) ([SubChunkCount]*Storage, error) {
	var out [SubChunkCount]*Storage
	if len(b) <= 512 {
		return out, fmt.Errorf("world: 3D 数据不足 513 字节")
	}
	p := 512
	var last *Storage
	for i := 0; i < SubChunkCount; i++ {
		s, n, err := decodeDiskStorage(b[p:], true)
		if err != nil {
			return out, fmt.Errorf("world: 群系 %d: %w", i, err)
		}
		p += n
		if s == nil {
			s = last // 沿用上一层
		} else {
			last = s
		}
		if s == nil {
			s = UniformStorage(plainsBiomeID)
		}
		out[i] = s
	}
	return out, nil
}

// encodeDiskBiomes 编码 24 个群系存储（前置 512 字节空高度图）。
func encodeDiskBiomes(c *Chunk) []byte {
	b := make([]byte, 512)
	for i := 0; i < SubChunkCount; i++ {
		s := c.Biome[i]
		if s == nil {
			s = UniformStorage(plainsBiomeID)
		}
		b = append(b, encodeDiskStorage(s, true)...)
	}
	return b
}
