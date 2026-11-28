package world

import (
	"testing"

	"gougomc/core/internal/block"
)

func TestProviderNewWorldPersist(t *testing.T) {
	dir := t.TempDir()
	p, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsNew() {
		t.Fatal("应为新世界")
	}
	if p.Spawn() != [3]int32{0, -60, 0} {
		t.Fatalf("出生点 = %v", p.Spawn())
	}
	stone, _ := block.StateToRuntimeID("minecraft:stone", nil)
	grass, _ := block.StateToRuntimeID("minecraft:grass_block", nil)
	// 初始超平坦：草在 y-61。
	if got := p.Block(0, -61, 0); got != grass {
		t.Fatalf("初始草方块 = %d 期望 %d", got, grass)
	}
	p.SetBlock(2, -60, 3, stone)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	// 重开：编辑应持久化，出生点/世界名保留。
	p2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if p2.IsNew() {
		t.Fatal("重开不应是 NEW")
	}
	if got := p2.Block(2, -60, 3); got != stone {
		t.Fatalf("持久化石块 = %d 期望 %d", got, stone)
	}
	if got := p2.Block(0, -61, 0); got != grass {
		t.Fatalf("持久化草方块 = %d 期望 %d", got, grass)
	}
	if p2.WorldID() == "" {
		t.Fatal("WorldID 不应为空")
	}
}

func TestProviderMultiSubChunkPersist(t *testing.T) {
	dir := t.TempDir()
	p, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	oak, _ := block.StateToRuntimeID("minecraft:oak_log", map[string]any{"pillar_axis": "z"})
	p.SetBlock(-5, 100, -9, oak) // 负坐标 + 高空子区块
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if got := p2.Block(-5, 100, -9); got != oak {
		t.Fatalf("负坐标高空持久化 = %d 期望 %d", got, oak)
	}
}
