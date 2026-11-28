package world

import "encoding/binary"

// encodeNetworkStorage 编码网络调色板存储：头字节 bits<<1|1；均匀存储头 0x01 +
// zigzag varint32 单值（无索引字、无计数）；否则索引字（定宽 LE，XZY 位序）+
// varint32 计数 + varint32 各调色板值。方块与群系在网络上都用 varint32 调色板。
// 索引位序 x<<8|z<<4|y，与 dragonfly 网络编码一致。
func encodeNetworkStorage(s *Storage) []byte {
	bits := paletteBits(len(s.Palette))
	if bits == 0 {
		b := []byte{0x01}
		return binary.AppendVarint(b, int64(int32(s.Palette[0])))
	}
	b := []byte{byte(bits<<1 | 1)}
	b = append(b, packWords(s.Indices[:], bits)...)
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
	// 与 dragonfly chunk.EncodeBiomes 一致：仅 24 个群系存储，不含尾部边界方块计数；
	// 该计数 0 属于 LevelChunk 的 RawPayload（内联模式拼在 raw 末尾，blob 模式单独为 [0]）。
	return b
}

// BiomePayload 生成新协议 LevelChunk 的负载：仅 24 个群系存储 + 末尾 1 字节边界方块计数 0。
// 1.18+ 客户端的方块数据全部经 SubChunk(174) 获取；LevelChunk 若 SubChunkCount=0，
// 客户端会主动发 SubChunkRequest（对照 dragonfly sendNetworkChunk 的 subChunkRequests 路径）。
func (c *Chunk) BiomePayload() []byte {
	b := make([]byte, 0, 512)
	for i := 0; i < SubChunkCount; i++ {
		s := c.Biome[i]
		if s == nil {
			s = UniformStorage(plainsBiomeID)
		}
		b = append(b, encodeNetworkStorage(s)...)
	}
	// 与 dragonfly chunk.EncodeBiomes 一致：仅 24 个群系存储，不含尾部边界方块计数；
	// 该计数 0 属于 LevelChunk 的 RawPayload（内联模式拼在 raw 末尾，blob 模式单独为 [0]）。
	return b
}
