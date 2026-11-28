package world

import "gougomc/core/internal/block"

// blockIndex 是子区块内 4096 格的索引位序：x*256 + z*16 + y（XZY，y 最快）。
// 与参考实现及真实客户端一致（经真实 BDS 存档出生点列验证）。
func blockIndex(x, y, z int) int { return x<<8 | z<<4 | y }

// Storage 是一个 4096 格的调色板存储。Palette 存方块 runtimeID（或群系 ID），
// Indices 存每格在调色板中的下标。单值存储 Palette 长度为 1、Indices 全 0。
type Storage struct {
	Palette []uint32
	Indices [4096]uint16
}

// UniformStorage 构造一个充满 v 的均匀存储。
func UniformStorage(v uint32) *Storage {
	return &Storage{Palette: []uint32{v}}
}

// At 返回 (x,y,z) 处的值。
func (s *Storage) At(x, y, z int) uint32 {
	return s.Palette[s.Indices[blockIndex(x, y, z)]]
}

// Set 把 (x,y,z) 处的值设为 v，必要时扩充调色板。
func (s *Storage) Set(x, y, z int, v uint32) {
	idx := -1
	for i, p := range s.Palette {
		if p == v {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = len(s.Palette)
		s.Palette = append(s.Palette, v)
	}
	s.Indices[blockIndex(x, y, z)] = uint16(idx)
}

// SubChunk 是一个 16³ 子区块，含若干方块层（通常 1 层；第 0 层为基方块）。
type SubChunk struct {
	Layers []*Storage
}

// Chunk 是一个区块柱：24 个子区块 + 24 个群系存储。
// Sub[i]==nil 表示该子区块全空气；Biome[i] 恒非 nil。
type Chunk struct {
	Sub   [SubChunkCount]*SubChunk
	Biome [SubChunkCount]*Storage
}

// Block 返回世界坐标 (x,y,z) 处的方块 runtimeID（越界或空气子区块返回 air）。
func (c *Chunk) Block(x, y, z int) uint32 {
	ay := y - MinY
	if ay < 0 || ay >= Height {
		return block.AirRuntimeID()
	}
	sc := c.Sub[ay>>4]
	if sc == nil || len(sc.Layers) == 0 {
		return block.AirRuntimeID()
	}
	return sc.Layers[0].At(x&15, ay&15, z&15)
}

// SetBlock 设置子区块内局部坐标处的基方块（第 0 层）。
func (c *Chunk) SetBlock(x, y, z int, rid uint32) {
	ay := y - MinY
	if ay < 0 || ay >= Height {
		return
	}
	i := ay >> 4
	if c.Sub[i] == nil {
		c.Sub[i] = &SubChunk{Layers: []*Storage{UniformStorage(block.AirRuntimeID())}}
	}
	sc := c.Sub[i]
	if len(sc.Layers) == 0 {
		sc.Layers = []*Storage{UniformStorage(block.AirRuntimeID())}
	}
	sc.Layers[0].Set(x&15, ay&15, z&15, rid)
}

// plainsBiomeID 是 plains 的 vanilla 群系 ID。
const plainsBiomeID uint32 = 1

// flatRuntimeIDs 缓存超平坦用到的方块 runtimeID。
var flatRuntimeIDs = struct {
	bedrock, dirt, grass, air uint32
}{
	bedrock: mustRID("minecraft:bedrock"),
	dirt:    mustRID("minecraft:dirt"),
	grass:   mustRID("minecraft:grass_block"),
	air:     block.AirRuntimeID(),
}

func mustRID(name string) uint32 {
	rid, ok := block.StateToRuntimeID(name, nil)
	if !ok {
		panic("world: 缺少方块状态 " + name)
	}
	return rid
}

// NewFlatChunk 生成一个超平坦区块：最底部子区块 [-64,-49) 为
// 基岩(y0)/泥土(y1,y2)/草(y3)/空气(其余)，其余子区块全空气，群系全 plains。
// 调色板 air 居首（与 dragonfly 网络字节一致，客户端约定首项为空气）。
func NewFlatChunk() *Chunk {
	c := &Chunk{}
	palette := []uint32{flatRuntimeIDs.air, flatRuntimeIDs.bedrock, flatRuntimeIDs.dirt, flatRuntimeIDs.grass}
	s := &Storage{Palette: palette}
	for x := 0; x < 16; x++ {
		for z := 0; z < 16; z++ {
			for y := 0; y < 16; y++ {
				var pi uint16
				switch y {
				case 0:
					pi = 1 // 基岩
				case 1, 2:
					pi = 2 // 泥土
				case 3:
					pi = 3 // 草
				default:
					pi = 0 // 空气
				}
				s.Indices[blockIndex(x, y, z)] = pi
			}
		}
	}
	c.Sub[0] = &SubChunk{Layers: []*Storage{s}}
	for i := range c.Biome {
		// 群系必须是 plains（vanilla 数值 1）：0 是 ocean，客户端会套海洋雾，
		// 地面在几格外被吞成天空色（真机表现为"楔形虚空"）。
		c.Biome[i] = UniformStorage(plainsBiomeID)
	}
	return c
}
