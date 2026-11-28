package protocol

import (
	"bytes"
	"testing"
)

func TestEncodeStorageUniform(t *testing.T) {
	got := encodeStorage([]uint32{BlockAir}, nil)
	want := []byte{0x01, 0x9c, 0xa7, 0x02} // 0 位均匀存储 + zigzag varint(18894)
	if !bytes.Equal(got, want) {
		t.Fatalf("均匀存储: % x，期望 % x", got, want)
	}
	got = encodeStorage([]uint32{BiomePlains}, nil)
	if !bytes.Equal(got, []byte{0x01, 0x02}) {
		t.Fatalf("群系均匀存储: % x", got)
	}
}

func TestEncodeStoragePaletted(t *testing.T) {
	palette := []uint32{BlockBedrock, BlockStone, BlockDirt, BlockGrass, BlockAir}
	got := encodeStorage(palette, func(x, y, z int) int { return 4 })
	if got[0] != 0x07 { // 3 位 << 1 | 1
		t.Fatalf("5 项调色板应为 3 位: %02x", got[0])
	}
	if len(got) != 1+410*4+1+3+2+3+3+3 {
		t.Fatalf("3 位存储字数应为 410: 长度 %d", len(got))
	}
	// 全空气索引：每个索引字都应是 4 重复的 3 位模式。
	word := uint32(got[1]) | uint32(got[2])<<8 | uint32(got[3])<<16 | uint32(got[4])<<24
	var want uint32
	for k := 0; k < 10; k++ {
		want |= 4 << (k * 3)
	}
	if word != want {
		t.Fatalf("索引字 %08x，期望 %08x", word, want)
	}
}

func TestFlatChunkPayloadLayout(t *testing.T) {
	p := FlatChunkPayload()
	// 首个子 chunk 为空：版本 9、零层、绝对 Y 索引 -4（0xfc）。
	if p[0] != 9 || p[1] != 0 || p[2] != 0xfc {
		t.Fatalf("首子 chunk 头: % x", p[:3])
	}
	// 地形子 chunk 在数组索引 4（前 4 个空子 chunk 各 3 字节，偏移 12）：版本 9、一层、绝对 Y 索引 0。
	off := 4 * 3
	if p[off] != 9 || p[off+1] != 1 || p[off+2] != 0 {
		t.Fatalf("地形子 chunk 头: % x", p[off:off+3])
	}
	if p[len(p)-1] != 0 {
		t.Fatal("末尾边框方块计数应为 0")
	}
	// 群系段：24 个均匀 plains 存储（0x01 0x02），紧接边框 0。
	biome := encodeStorage([]uint32{BiomePlains}, nil)
	tail := p[len(p)-1-OverworldSubChunks*len(biome) : len(p)-1]
	for i := 0; i < OverworldSubChunks; i++ {
		if !bytes.Equal(tail[i*len(biome):(i+1)*len(biome)], biome) {
			t.Fatalf("群系存储 %d 不是均匀 plains", i)
		}
	}
}

func TestStartGameBodyPrefix(t *testing.T) {
	b := StartGameBody("GougoMC", [3]int32{0, 6, 0}, [3]float32{0.5, 6, 0.5})
	want := []byte{0x02, 0x01, 0x02, 0x00, 0x00, 0x00, 0x3f}
	if !bytes.Equal(b[:7], want) {
		t.Fatalf("StartGame 开头: % x，期望 % x", b[:7], want)
	}
}

func TestLevelChunkBodyPrefix(t *testing.T) {
	b := LevelChunkBody(0, -1, 4, []byte{9, 1, 0})
	want := []byte{0x00, 0x01, 0x00, 0x04, 0x00, 0x00, 0x00}
	if !bytes.Equal(b[:7], want) {
		t.Fatalf("LevelChunk 开头: % x，期望 % x", b[:7], want)
	}
}

func TestModeAbilities(t *testing.T) {
	cases := []struct {
		mode   int32
		flying bool
		want   uint32
	}{
		{GameModeSurvival, false, 0x3F},
		{GameModeCreative, false, 0xD3F},
		{GameModeCreative, true, 0xF3F},
		{GameModeAdventure, false, 0x3C},
		{GameModeSpectator, true, 0x3F},
	}
	for _, c := range cases {
		if got := ModeAbilities(c.mode, c.flying); got != c.want {
			t.Errorf("ModeAbilities(%d,%v)=0x%X, 期望 0x%X", c.mode, c.flying, got, c.want)
		}
	}
}

func TestParseChatMessage(t *testing.T) {
	b := []byte{0, 1, TextTypeChat}
	b = putString(b, "Steve")
	b = putString(b, "/gamemode creative")
	b = putString(b, "")
	b = putString(b, "")
	b = append(b, 0)
	msg, ok := ParseChatMessage(b)
	if !ok || msg != "/gamemode creative" {
		t.Fatalf("ParseChatMessage = %q,%v, 期望 /gamemode creative,true", msg, ok)
	}
	// 非聊天类型不解析。
	sys := TextSystemBody("你好")
	if _, ok := ParseChatMessage(sys); ok {
		t.Fatal("系统消息不应被当作聊天解析")
	}
}
