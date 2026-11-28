package server

import (
	"gougomc/core/internal/block"
	"gougomc/core/internal/protocol"
)

// handleItemStackRequest 处理客户端物品堆栈请求（创造背包取物/挖放等，
// ServerAuthoritativeInventory 启用后的主路径）。解析各请求 ID 并回 OK 接受
// 客户端预测，使创造背包与挖放生效。
func (s *Session) handleItemStackRequest(body []byte) error {
	ids, drops, ok := protocol.ParseItemStackRequest(body)
	if !ok || len(ids) == 0 {
		return nil
	}
	changed := false
	for _, d := range drops {
		if d.Container != 0 || int(d.Slot) >= len(s.inventory) {
			continue
		}
		slot := &s.inventory[d.Slot]
		if slot.ID == 0 || slot.Count == 0 {
			continue
		}
		n := int(d.Count)
		if n > int(slot.Count) {
			n = int(slot.Count)
		}
		if n <= 0 {
			continue
		}
		itemID := slot.ID
		slot.Count -= uint16(n)
		if slot.Count == 0 {
			slot.ID = 0
		}
		changed = true
		if d.Spawn {
			for k := 0; k < n; k++ {
				s.spawnItemDrop(itemID, s.pos)
			}
		}
	}
	if changed {
		s.syncInventory()
	}
	return s.send(protocol.PacketItemStackResponse, protocol.ItemStackResponseBody(ids))
}

// spawnItemDrop 在 pos 生成一个指定物品的掉落物实体并登记到 hub（供丢弃/拾取闭环）。
func (s *Session) spawnItemDrop(id int16, pos [3]float32) {
	s.nextEntity++
	ent := s.nextEntity
	body := protocol.AddItemActorBody(int64(ent), ent, id, pos, [3]float32{0, 0.1, 0})
	_ = s.send(protocol.PacketAddItemActor, body)
	worldHub.broadcastExcept(s, protocol.PacketAddItemActor, body)
	worldHub.addDrop(ent, pos, id)
}

// handleInventoryTransaction 处理客户端的方块交互（挖/放）。当前为客户端预测 +
// 服务端校验确认模式：服务端按世界状态校验后落块、回 UpdateBlock 确认或纠正，
// 并标记脏区块由提供器持久化。
func (s *Session) handleInventoryTransaction(body []byte) error {
	t, ok := protocol.ParseUseItemTransaction(body)
	if !ok {
		return nil
	}
	air := block.AirRuntimeID()
	canEdit := s.gameMode == protocol.GameModeSurvival || s.gameMode == protocol.GameModeCreative

	switch t.ActionType {
	case protocol.UseItemActionBreakBlock:
		return s.breakBlockAt(t.BlockPosition)

	case protocol.UseItemActionClickBlock:
		placePos := protocol.PlacePosition(t.BlockPosition, t.BlockFace)
		cur := s.world.Block(placePos[0], placePos[1], placePos[2])
		rid := t.HeldBlockRuntimeID
		if !canEdit || rid == 0 || cur != air {
			// 无法放置：回送目标格当前方块纠正客户端。
			return s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(placePos, cur))
		}
		s.world.SetBlock(placePos[0], placePos[1], placePos[2], rid)
		s.logf("%s 放置方块 (%d,%d,%d) rid=%d", s.remote, placePos[0], placePos[1], placePos[2], rid)
		if err := s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(placePos, rid)); err != nil {
			return err
		}
		worldHub.broadcastExcept(s, protocol.PacketUpdateBlock, protocol.UpdateBlockBody(placePos, rid))
		return nil
	}
	return nil
}

// breakBlockAt 是服务端权威的挖方块：校验世界状态 → 落成空气 → 回 UpdateBlock →
// 补破坏粒子/音效 → 广播 → 生存模式生成掉落。PlayerAction(36) 与
// InventoryTransaction(30) 两条入口共用。
func (s *Session) breakBlockAt(pos [3]int32) error {
	air := block.AirRuntimeID()
	canEdit := s.gameMode == protocol.GameModeSurvival || s.gameMode == protocol.GameModeCreative
	cur := s.world.Block(pos[0], pos[1], pos[2])
	if !canEdit || cur == air {
		// 不允许挖掘或本就空气：回送当前方块纠正客户端预测。
		return s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, cur))
	}
	s.world.SetBlock(pos[0], pos[1], pos[2], air)
	s.logf("%s 挖掘方块 (%d,%d,%d) rid=%d", s.remote, pos[0], pos[1], pos[2], cur)
	if err := s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, air)); err != nil {
		return err
	}
	// 破坏粒子与音效（对照 dragonfly breakBlock）：客户端不会自己补这两个效果，
	// 服务端不发就表现为"方块消失但没粒子、没声音"。
	center := [3]float32{float32(pos[0]) + 0.5, float32(pos[1]) + 0.5, float32(pos[2]) + 0.5}
	_ = s.send(protocol.PacketLevelEvent,
		protocol.LevelEventBody(protocol.LevelEventParticlesDestroyBlock, center, int32(cur)))
	_ = s.send(protocol.PacketLevelSoundEvent,
		protocol.LevelSoundEventBody("hit", center, int32(cur)))
	worldHub.broadcastExcept(s, protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, air))
	if s.gameMode == protocol.GameModeSurvival || s.gameMode == protocol.GameModeAdventure {
		s.spawnDrop(pos, cur)
	}
	return nil
}

// handlePlayerAction 处理 PlayerAction(36)。真机实测：客户端挖方块主要走这条
// （PlayerActionStartBreak/StopBreak），而不是 InventoryTransaction(30)。
func (s *Session) handlePlayerAction(body []byte) error {
	a, ok := protocol.ParsePlayerAction(body)
	if !ok {
		return nil
	}
	switch a.ActionType {
	case protocol.PlayerActionStartBreak, protocol.PlayerActionStopBreak,
		protocol.PlayerActionPredictDestroyBlock, protocol.PlayerActionCreativePlayerDestroy:
		return s.breakBlockAt(a.BlockPosition)
	}
	return nil
}

// spawnDrop 生存/冒险挖块时生成掉落物实体（AddItemActor），并广播给其他会话。
// 方块→掉落物对照 vanilla：石头→圆石、草方块→泥土，其余掉自身；基岩不掉落。
func (s *Session) spawnDrop(pos [3]int32, rid uint32) {
	st, ok := block.RuntimeIDToState(rid)
	if !ok {
		return
	}
	drop := st.Name
	switch st.Name {
	case "minecraft:stone":
		drop = "minecraft:cobblestone"
	case "minecraft:grass_block":
		drop = "minecraft:dirt"
	case "minecraft:bedrock":
		return
	}
	id, ok := protocol.ItemNetworkID(drop)
	if !ok {
		return
	}
	s.nextEntity++
	ent := s.nextEntity
	p := [3]float32{float32(pos[0]) + 0.5, float32(pos[1]) + 0.25, float32(pos[2]) + 0.5}
	body := protocol.AddItemActorBody(int64(ent), ent, id, p, [3]float32{0, 0.1, 0})
	_ = s.send(protocol.PacketAddItemActor, body)
	worldHub.broadcastExcept(s, protocol.PacketAddItemActor, body)
	worldHub.addDrop(ent, p, id)
	s.logf("%s 掉落物 %s (id=%d) @(%d,%d,%d)", s.remote, drop, id, pos[0], pos[1], pos[2])
}

// tryPickup 拾取玩家附近的掉落物：广播 TakeItemActor(17)+RemoveActor(14)，并把物品加入背包。
func (s *Session) tryPickup(pos [3]float32) {
	picked := worldHub.pickupNear(pos, 2.0)
	for _, p := range picked {
		take := protocol.TakeItemActorBody(p.runtimeID, s.worldPlayerID)
		_ = s.send(protocol.PacketTakeItemActor, take)
		worldHub.broadcastExcept(s, protocol.PacketTakeItemActor, take)
		rem := protocol.RemoveActorBody(p.runtimeID)
		_ = s.send(protocol.PacketRemoveActor, rem)
		worldHub.broadcastExcept(s, protocol.PacketRemoveActor, rem)
		s.addItem(p.itemID)
	}
	if len(picked) > 0 {
		s.syncInventory()
	}
}

// addItem 把一个物品放入背包：优先合并同种堆叠（<64），否则放空槽（快捷栏优先）。满包返回 false。
func (s *Session) addItem(id int16) bool {
	for i := range s.inventory {
		if s.inventory[i].ID == id && s.inventory[i].Count < 64 {
			s.inventory[i].Count++
			return true
		}
	}
	for i := range s.inventory {
		if s.inventory[i].ID == 0 {
			s.inventory[i] = protocol.InvSlot{ID: id, Count: 1}
			return true
		}
	}
	return false
}

// syncInventory 把权威背包以 InventoryContent(49) 窗口 0 下发给本客户端。
func (s *Session) syncInventory() {
	_ = s.send(protocol.PacketInventoryContent, protocol.InventoryContentItemsBody(0, s.inventory))
}
