package world

import "encoding/binary"

// packWordsNetwork 按客户端网络位序打包索引字：网络索引 j = x + 16z + 256y
// （x 最快、y 最慢），与磁盘位序 x<<8|z<<4|y 不同。内部 Indices 按磁盘位序存放，
// 这里重映射取值。经真实客户端验证：网络用此位序才渲染平整（磁盘位序会成竖直墙）。
func packWordsNetwork(idx *[4096]uint16, bits int) []byte {
	if bits == 0 {
		return nil
	}
	perWord := 32 / bits
	words := wordCount(bits)
	b := make([]byte, words*4)
	for w := 0; w < words; w++ {
		var word uint32
		for k := 0; k < perWord; k++ {
			j := w*perWord + k
			if j >= 4096 {
				break
			}
			x, z, y := j&15, (j>>4)&15, j>>8
			word |= uint32(idx[x<<8|z<<4|y]) << (k * bits)
		}
		binary.LittleEndian.PutUint32(b[w*4:], word)
	}
	return b
}

// encodeNetworkStorage 编码网络调色板存储：头字节 bits<<1|1；均匀存储头 0x01 +
// zigzag varint32 单值（无索引字、无计数）；否则索引字（定宽 LE，网络位序）+
// varint32 计数 + varint32 各调色板值。方块与群系在网络上都用 varint32 调色板。
func encodeNetworkStorage(s *Storage) []byte {
	bits := paletteBits(len(s.Palette))
	if bits == 0 {
		b := []byte{0x01}
		return binary.AppendVarint(b, int64(int32(s.Palette[0])))
	}
	b := []byte{byte(bits<<1 | 1)}
	b = append(b, packWordsNetwork(&s.Indices, bits)...)
	b = binary.AppendVarint(b, int64(int32(len(s.Palette))))
	for _, v := range s.Palette {
		b = binary.AppendVarint(b, int64(int32(v)))
	}
	return b
}

// NetworkPayload 生成 LevelChunk 的区块负载：24 个子区块（版本 9，Y 索引为绝对
// 坐标）+ 24 个群系存储 + 末尾 1 字节边界方块计数 0。空气子区块写 0 层。
func (c *Chunk) NetworkPayload() []byte {
	b := make([]byte, 0, 4096)
	for i := 0; i < SubChunkCount; i++ {
		absY := byte(indexToAbsY(i))
		sc := c.Sub[i]
		if sc == nil || len(sc.Layers) == 0 {
			b = append(b, 9, 0, absY)
			continue
		}
		b = append(b, 9, byte(len(sc.Layers)), absY)
		for _, s := range sc.Layers {
			b = append(b, encodeNetworkStorage(s)...)
		}
	}
	for i := 0; i < SubChunkCount; i++ {
		s := c.Biome[i]
		if s == nil {
			s = UniformStorage(plainsBiomeID)
		}
		b = append(b, encodeNetworkStorage(s)...)
	}
	return append(b, 0)
}
