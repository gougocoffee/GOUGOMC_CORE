package server

import (
	"encoding/binary"
	"math"
	"testing"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/block"
	"gougomc/core/internal/protocol"
)

// buildUseItem 构造一个无库存动作的 UseItem 交易负载，供服务端处理测试。
func buildUseItem(action uint32, pos [3]int32, face int32, heldRID, blkRID uint32) []byte {
	var b []byte
	b = binary.AppendVarint(b, 0)  // LegacyRequestID
	b = append(b, 0)               // hasLegacy=false
	b = binary.AppendUvarint(b, 2) // txType=UseItem
	b = binary.AppendUvarint(b, 0) // 无动作
	b = binary.AppendVarint(b, int64(int32(action)))
	b = append(b, 0) // TriggerType
	for _, v := range pos {
		b = binary.AppendVarint(b, int64(v))
	}
	b = append(b, byte(face))
	b = binary.AppendVarint(b, 0) // HotBarSlot
	b = append(b, 0)              // Hand
	// HeldItem
	b = binary.LittleEndian.AppendUint16(b, 100) // networkID
	b = binary.LittleEndian.AppendUint16(b, 1)   // count
	b = binary.AppendUvarint(b, 0)               // metadata
	b = append(b, 0)                             // hasStackNetworkID=false
	b = binary.AppendUvarint(b, uint64(heldRID))
	b = binary.AppendUvarint(b, 0) // 用户数据空
	for i := 0; i < 6; i++ {       // Position + ClickedPosition
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(0))
	}
	b = binary.AppendUvarint(b, uint64(blkRID))
	b = append(b, 1) // ClientPrediction=success
	b = append(b, 0) // ClientCooldownState
	return b
}

func TestHandleBreakBlock(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 1, world: testWorld(t)}
	grass, _ := block.StateToRuntimeID("minecraft:grass_block", nil)
	if got := s.world.Block(0, -61, 0); got != grass {
		t.Fatalf("初始应为草方块，got %d", got)
	}
	body := buildUseItem(protocol.UseItemActionBreakBlock, [3]int32{0, -61, 0}, 1, 0, grass)
	if err := s.handleInventoryTransaction(body); err != nil {
		t.Fatal(err)
	}
	if got := s.world.Block(0, -61, 0); got != block.AirRuntimeID() {
		t.Fatalf("挖掘后应为空气，got %d", got)
	}
	ids := tr.packetIDs(t)
	// UpdateBlock 确认 + LevelEvent(25) 破坏粒子 + LevelSoundEvent(123) 挖掘音效。
	if len(ids) != 3 || ids[0] != protocol.PacketUpdateBlock ||
		ids[1] != protocol.PacketLevelEvent || ids[2] != protocol.PacketLevelSoundEvent {
		t.Fatalf("应回 UpdateBlock/LevelEvent/LevelSoundEvent，got %v", ids)
	}
}

func TestHandlePlaceBlock(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 1, world: testWorld(t)}
	stone, _ := block.StateToRuntimeID("minecraft:stone", nil)
	grass, _ := block.StateToRuntimeID("minecraft:grass_block", nil)
	// 点击草方块顶面（face 1）→ 放置在 (0,-60,0)。
	body := buildUseItem(protocol.UseItemActionClickBlock, [3]int32{0, -61, 0}, 1, stone, grass)
	if err := s.handleInventoryTransaction(body); err != nil {
		t.Fatal(err)
	}
	if got := s.world.Block(0, -60, 0); got != stone {
		t.Fatalf("放置后 (0,-60,0) 应为石头，got %d", got)
	}
	ids := tr.packetIDs(t)
	if len(ids) != 1 || ids[0] != protocol.PacketUpdateBlock {
		t.Fatalf("应回 1 个 UpdateBlock，got %v", ids)
	}
}

func TestHandlePlaceRejectedOccupied(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 1, world: testWorld(t)}
	stone, _ := block.StateToRuntimeID("minecraft:stone", nil)
	grass, _ := block.StateToRuntimeID("minecraft:grass_block", nil)
	// 点击草方块底面（face 0）→ 目标 (0,-62,0) 已是泥土，应拒绝并保持。
	dirt, _ := block.StateToRuntimeID("minecraft:dirt", nil)
	body := buildUseItem(protocol.UseItemActionClickBlock, [3]int32{0, -61, 0}, 0, stone, grass)
	if err := s.handleInventoryTransaction(body); err != nil {
		t.Fatal(err)
	}
	if got := s.world.Block(0, -62, 0); got != dirt {
		t.Fatalf("被占用格应保持泥土，got %d", got)
	}
}

func TestHandleBreakDeniedAdventure(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 2, world: testWorld(t)}
	grass, _ := block.StateToRuntimeID("minecraft:grass_block", nil)
	body := buildUseItem(protocol.UseItemActionBreakBlock, [3]int32{0, -61, 0}, 1, 0, grass)
	if err := s.handleInventoryTransaction(body); err != nil {
		t.Fatal(err)
	}
	if got := s.world.Block(0, -61, 0); got != grass {
		t.Fatalf("冒险模式不应挖掘，got %d", got)
	}
}
