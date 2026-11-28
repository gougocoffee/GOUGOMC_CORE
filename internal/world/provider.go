// Package world 提供基岩版世界加载与持久化：基于自研 LevelDB 读写 BDS/vanilla
// 存档，解码子区块与群系为调色板供网络下发，支持方块挖放写回。无存档时生成超平坦。
package world

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gougomc/core/internal/block"
	"gougomc/core/internal/nbt"
	"gougomc/core/internal/world/leveldb"
)

// chunkVersion 是写回存档的区块版本（对照参考实现）。
const chunkVersion = 42

// Provider 是一个世界提供器：持有 LevelDB、区块缓存与出生点等元数据。
type Provider struct {
	mu     sync.Mutex
	db     *leveldb.DB
	dir    string
	chunks map[[2]int32]*Chunk
	dirty  map[[2]int32]bool

	spawn   [3]int32
	name    string
	worldID string
	ldat    map[string]any
	ldatVer int32
	isNew   bool
}

// Open 打开（或创建）dir 下的世界。dir 为世界文件夹，LevelDB 位于 dir/db，
// level.dat 位于 dir/level.dat。
func Open(dir string) (*Provider, error) {
	db, err := leveldb.Open(filepath.Join(dir, "db"))
	if err != nil {
		return nil, fmt.Errorf("world: 打开 LevelDB: %w", err)
	}
	p := &Provider{
		db:     db,
		dir:    dir,
		chunks: map[[2]int32]*Chunk{},
		dirty:  map[[2]int32]bool{},
	}
	if err := p.loadLevelDat(); err != nil {
		db.Close()
		return nil, err
	}
	// WorldID 每次开服变化，失效客户端旧世界缓存，保证重新拉取区块。
	p.worldID = fmt.Sprintf("%s-%d", p.name, time.Now().UnixNano())
	return p, nil
}

func (p *Provider) loadLevelDat() error {
	data, err := os.ReadFile(filepath.Join(p.dir, "level.dat"))
	if err != nil {
		// 新世界：超平坦，出生点草方块上方。
		p.isNew = true
		p.name = "GougoMC"
		p.spawn = [3]int32{0, -60, 0}
		p.ldatVer = 10
		p.ldat = map[string]any{
			"LevelName":      p.name,
			"SpawnX":         p.spawn[0],
			"SpawnY":         p.spawn[1],
			"SpawnZ":         p.spawn[2],
			"RandomSeed":     time.Now().UnixNano(),
			"GameType":       int32(1),
			"Difficulty":     int32(0),
			"LastPlayed":     time.Now().Unix(),
			"StorageVersion": int32(10),
		}
		return p.writeLevelDat()
	}
	if len(data) < 8 {
		return fmt.Errorf("world: level.dat 头不足")
	}
	p.ldatVer = int32(binary.LittleEndian.Uint32(data[0:4]))
	length := binary.LittleEndian.Uint32(data[4:8])
	if int(length) > len(data)-8 {
		return fmt.Errorf("world: level.dat 长度越界")
	}
	v, _, err := nbt.Decode(data[8:8+int(length)], nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("world: 解析 level.dat: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("world: level.dat 根非 compound")
	}
	p.ldat = m
	p.name, _ = m["LevelName"].(string)
	if p.name == "" {
		p.name = "GougoMC"
	}
	sx, _ := m["SpawnX"].(int32)
	sy, _ := m["SpawnY"].(int32)
	sz, _ := m["SpawnZ"].(int32)
	p.spawn = [3]int32{sx, sy, sz}
	return nil
}

func (p *Provider) writeLevelDat() error {
	body, err := nbt.Encode(p.ldat, nbt.LittleEndian)
	if err != nil {
		return fmt.Errorf("world: 编码 level.dat: %w", err)
	}
	buf := make([]byte, 8, 8+len(body))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(p.ldatVer))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(body)))
	buf = append(buf, body...)
	return os.WriteFile(filepath.Join(p.dir, "level.dat"), buf, 0o644)
}

// Spawn 返回世界出生点。
func (p *Provider) Spawn() [3]int32 { return p.spawn }

// Name 返回世界名。
func (p *Provider) Name() string { return p.name }

// Seed 返回世界随机种子。
func (p *Provider) Seed() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	seed, _ := p.ldat["RandomSeed"].(int64)
	return seed
}

// WorldID 返回本次开服的世界 ID（用于 StartGame）。
func (p *Provider) WorldID() string { return p.worldID }

// IsNew 报告是否为本次新建的世界。
func (p *Provider) IsNew() bool { return p.isNew }

// Chunk 返回区块 (cx,cz)：优先缓存，其次存档，缺失则生成超平坦。
func (p *Provider) Chunk(cx, cz int32) *Chunk {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.chunkLocked(cx, cz)
}

// NetworkPayload 在锁内生成区块 (cx,cz) 的 LevelChunk 负载。
func (p *Provider) NetworkPayload(cx, cz int32) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.chunkLocked(cx, cz).NetworkPayload()
}

// BiomePayload 返回区块的群系负载（新协议 LevelChunk 仅携带群系）。
func (p *Provider) BiomePayload(cx, cz int32) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.chunkLocked(cx, cz).BiomePayload()
}

func (p *Provider) chunkLocked(cx, cz int32) *Chunk {
	key := [2]int32{cx, cz}
	if c, ok := p.chunks[key]; ok {
		return c
	}
	c := p.loadChunk(cx, cz)
	p.chunks[key] = c
	return c
}

func (p *Provider) loadChunk(cx, cz int32) *Chunk {
	c := &Chunk{}
	found := false
	for i := 0; i < SubChunkCount; i++ {
		data, ok := p.db.Get(subChunkKey(cx, cz, indexToAbsY(i)))
		if !ok || len(data) == 0 {
			continue
		}
		sc, err := decodeDiskSubChunk(data)
		if err != nil || sc == nil || len(sc.Layers) == 0 {
			continue
		}
		c.Sub[i] = sc
		found = true
	}
	if data, ok := p.db.Get(chunkKey(cx, cz, key3DData)); ok {
		if biomes, err := decodeDiskBiomes(data); err == nil {
			c.Biome = biomes
		}
	}
	if !found {
		flat := NewFlatChunk()
		c.Sub = flat.Sub
	}
	// 群系统一为 plains（vanilla 数值 1）。此前写入 0，而 0 在 vanilla 群系表里是
	// ocean：客户端会据此套上海洋的 client_biome（水下色雾、短雾距），整片地面在
	// 几格外就被雾吞成天空色，真机看起来就是"楔形虚空 + 远处一条薄草地"。
	for i := range c.Biome {
		c.Biome[i] = UniformStorage(plainsBiomeID)
	}
	return c
}

// Block 返回世界坐标处的方块 runtimeID。
func (p *Provider) Block(x, y, z int32) uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chunkLocked(x>>4, z>>4)
	return c.Block(int(x&15), int(y), int(z&15))
}

// BiomesPayload 返回区块群系的网络负载（24 个群系存储）。
func (p *Provider) BiomesPayload(cx, cz int32) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chunkLocked(cx, cz)
	var b []byte
	for i := 0; i < SubChunkCount; i++ {
		s := c.Biome[i]
		if s == nil {
			s = UniformStorage(plainsBiomeID)
		}
		b = append(b, encodeNetworkStorage(s)...)
	}
	return b
}

// SubChunkPayload 返回子区块 i 的网络负载（版本 9 头 + 存储）。
// 空气子区块返回 [9,0,absY] 与 false。
func (p *Provider) SubChunkPayload(cx, cz int32, i int) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chunkLocked(cx, cz)
	absY := byte(indexToAbsY(i))
	sc := c.Sub[i]
	if sc == nil || len(sc.Layers) == 0 {
		return []byte{9, 0, absY}, false
	}
	b := []byte{9, byte(len(sc.Layers)), absY}
	for _, s := range sc.Layers {
		b = append(b, encodeNetworkStorage(s)...)
	}
	return b, true
}

// HighestFilled 返回最高非空气子区块的「计数」（索引+1），无则 0，用作 SubChunkLimit。
func (p *Provider) HighestFilled(cx, cz int32) int32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chunkLocked(cx, cz)
	for i := SubChunkCount - 1; i >= 0; i-- {
		if c.Sub[i] != nil && len(c.Sub[i].Layers) > 0 {
			return int32(i + 1)
		}
	}
	return 0
}

// 高度图类型（对照协议）。
const (
	HeightMapHasData = 1
	HeightMapTooHigh = 2
	HeightMapTooLow  = 3
)

// HeightMap 计算子区块 ind 的高度图：按每列全局最高方块相对 ind 的位置，
// 全在上方→TooHigh、全在下方→TooLow、否则 HasData（值为列最高方块局部Y）。
func (p *Provider) HeightMap(cx, cz int32, ind int) (byte, [16][16]int8) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chunkLocked(cx, cz)
	air := block.AirRuntimeID()
	var hm [16][16]int8
	allHigh, allLow := true, true
	for z := 0; z < 16; z++ {
		for x := 0; x < 16; x++ {
			// 与 dragonfly chunk.HeightMap 语义一致：列高 = 最高非空气方块 y+1（0 表示全空气）。
			// 子区块高度图写的是“高度”而非方块索引；最高方块位于本子区块顶层时高度 16 归入上一子区块。
			hCol, localY := -1, 0
			for i := SubChunkCount - 1; i >= 0; i-- {
				sc := c.Sub[i]
				if sc == nil || len(sc.Layers) == 0 {
					continue
				}
				for y := 15; y >= 0; y-- {
					if sc.Layers[0].At(x, y, z) != air {
						hCol, localY = i, y+1
						break
					}
				}
				if hCol >= 0 {
					break
				}
			}
			if hCol >= 0 && localY == 16 {
				hCol, localY = hCol+1, 0
			}
			switch {
			case hCol > ind:
				hm[z][x] = 16
				allLow = false
			case hCol < ind:
				hm[z][x] = -1
				allHigh = false
			default:
				hm[z][x] = int8(localY)
				allHigh, allLow = false, false
			}
		}
	}
	switch {
	case allHigh:
		return HeightMapTooHigh, hm
	case allLow:
		return HeightMapTooLow, hm
	}
	return HeightMapHasData, hm
}

// SetBlock 设置世界坐标处的方块并标记区块为脏。
func (p *Provider) SetBlock(x, y, z int32, rid uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cx, cz := x>>4, z>>4
	c := p.chunkLocked(cx, cz)
	c.SetBlock(int(x&15), int(y), int(z&15), rid)
	p.dirty[[2]int32{cx, cz}] = true
}

// Save 把所有脏区块写回 LevelDB（版本 9 子区块 + 群系 + 版本/完成键）。
func (p *Provider) Save() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range p.dirty {
		c := p.chunks[key]
		if c == nil {
			continue
		}
		cx, cz := key[0], key[1]
		if err := p.db.Put(chunkKey(cx, cz, keyVersion), []byte{chunkVersion}); err != nil {
			return err
		}
		for i := 0; i < SubChunkCount; i++ {
			absY := indexToAbsY(i)
			if err := p.db.Put(subChunkKey(cx, cz, absY), encodeDiskSubChunk(c.Sub[i], absY)); err != nil {
				return err
			}
		}
		if err := p.db.Put(chunkKey(cx, cz, key3DData), encodeDiskBiomes(c)); err != nil {
			return err
		}
		var fin [4]byte
		binary.LittleEndian.PutUint32(fin[:], 2)
		if err := p.db.Put(chunkKey(cx, cz, keyFinalisation), fin[:]); err != nil {
			return err
		}
		delete(p.dirty, key)
	}
	return nil
}

// Close 刷写脏区块与 level.dat 并关闭 LevelDB。
func (p *Provider) Close() error {
	if err := p.Save(); err != nil {
		return err
	}
	p.mu.Lock()
	p.ldat["LastPlayed"] = time.Now().Unix()
	p.mu.Unlock()
	if err := p.writeLevelDat(); err != nil {
		return err
	}
	return p.db.Close()
}
