package world

import (
	"testing"

	"gougomc/core/internal/block"
)

func TestFlatChunk(t *testing.T) {
	c := NewFlatChunk()
	rid := func(name string) uint32 { r, _ := block.StateToRuntimeID(name, nil); return r }
	cases := []struct {
		y    int
		want uint32
	}{
		{-64, rid("minecraft:bedrock")},
		{-63, rid("minecraft:dirt")},
		{-62, rid("minecraft:dirt")},
		{-61, rid("minecraft:grass_block")},
		{-60, rid("minecraft:air")},
		{0, rid("minecraft:air")},
		{319, rid("minecraft:air")},
	}
	for _, tc := range cases {
		for _, xz := range [][2]int{{0, 0}, {8, 8}, {15, 15}, {3, 7}} {
			if got := c.Block(xz[0], tc.y, xz[1]); got != tc.want {
				t.Fatalf("Block(%d,%d,%d)=%d 期望 %d", xz[0], tc.y, xz[1], got, tc.want)
			}
		}
	}
}

func TestSetBlock(t *testing.T) {
	c := NewFlatChunk()
	stone, _ := block.StateToRuntimeID("minecraft:stone", nil)
	c.SetBlock(5, -60, 9, stone)
	if got := c.Block(5, -60, 9); got != stone {
		t.Fatalf("设石后 = %d 期望 %d", got, stone)
	}
	// 邻格不受影响。
	if got := c.Block(5, -60, 10); got != block.AirRuntimeID() {
		t.Fatalf("邻格被污染 = %d", got)
	}
	// 跨子区块写入（Y=0 在索引 4）。
	c.SetBlock(1, 0, 2, stone)
	if got := c.Block(1, 0, 2); got != stone {
		t.Fatalf("高空设石 = %d", got)
	}
}

func TestDiskRoundTrip(t *testing.T) {
	c := NewFlatChunk()
	stone, _ := block.StateToRuntimeID("minecraft:stone", nil)
	oak, _ := block.StateToRuntimeID("minecraft:oak_log", map[string]any{"pillar_axis": "x"})
	c.SetBlock(3, -60, 4, stone)
	c.SetBlock(10, 5, 12, oak)
	for i := 0; i < SubChunkCount; i++ {
		absY := indexToAbsY(i)
		data := encodeDiskSubChunk(c.Sub[i], absY)
		got, err := decodeDiskSubChunk(data)
		if err != nil {
			t.Fatalf("子区块 %d 解码: %v", i, err)
		}
		for x := 0; x < 16; x++ {
			for z := 0; z < 16; z++ {
				for y := 0; y < 16; y++ {
					want := c.Block(x, int(absY)*16+y, z)
					var have uint32
					if got == nil || len(got.Layers) == 0 {
						have = block.AirRuntimeID()
					} else {
						have = got.Layers[0].At(x, y, z)
					}
					if want != have {
						t.Fatalf("子区块%d (%d,%d,%d) 往返 %d!=%d", i, x, y, z, have, want)
					}
				}
			}
		}
	}
	// 群系往返。
	biomes := encodeDiskBiomes(c)
	gotB, err := decodeDiskBiomes(biomes)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < SubChunkCount; i++ {
		if gotB[i].At(0, 0, 0) != plainsBiomeID { // 超平坦群系统一 plains(1)
			t.Fatalf("群系 %d 往返错误: %d", i, gotB[i].At(0, 0, 0))
		}
	}
}

func TestNetworkPayloadShape(t *testing.T) {
	c := NewFlatChunk()
	p := c.NetworkPayload()
	// 首子区块：版本9、1层、绝对Y=-4(0xFC)。
	if p[0] != 9 || p[1] != 1 || p[2] != 0xFC {
		t.Fatalf("首子区块头 = %d,%d,%d", p[0], p[1], p[2])
	}
	// 负载末尾是最后一个群系存储（zigzag 单值 plains=1 → 0x02），边界方块计数由
	// LevelChunk 组包时追加，不在本负载内。
	if p[len(p)-1] != 0x02 {
		t.Fatalf("末尾字节 = %#x，期望 0x02（zigzag plains）", p[len(p)-1])
	}
}

// TestBiomePayloadIsPlains 锁住网络群系负载：24 个子区块群系存储，调色板条目必须是
// plains(1)。写成 0 时客户端按 vanilla 表读成 ocean，整片地面被海洋雾吞掉。
func TestBiomePayloadIsPlains(t *testing.T) {
	c := NewFlatChunk()
	b := c.BiomePayload()
	for i := 0; i < SubChunkCount; i++ {
		if len(b) < 2 {
			t.Fatalf("群系负载在第 %d 个存储处截断", i)
		}
		if b[0] != 0x01 {
			t.Fatalf("第 %d 个群系存储头 = %#x，期望 0x01（0 位宽 + 网络位）", i, b[0])
		}
		// 网络调色板值走 zigzag varint32（与 protocol.WriteVarint32 一致），plains=1 → 0x02。
		if b[1] != 0x02 {
			t.Fatalf("第 %d 个群系 zigzag = %#x，期望 0x02（plains=1）", i, b[1])
		}
		b = b[2:]
	}
	if len(b) != 0 {
		t.Fatalf("群系负载尾部多出 %d 字节", len(b))
	}
}
