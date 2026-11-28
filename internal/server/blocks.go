package server

import (
	"gougomc/core/internal/block"
	"gougomc/core/internal/protocol"
)

// handleItemStackRequest 处理客户端物品堆栈请求（创造背包取物/挖放等，
// ServerAuthoritativeInventory 启用后的主路径）。解析各请求 ID 并回 OK 接受
// 客户端预测，使创造背包与挖放生效。
func (s *Session) handleItemStackRequest(body []byte) error {
	ids, ok := protocol.ParseItemStackRequestIDs(body)
	if !ok || len(ids) == 0 {
		return nil
	}
	return s.send(protocol.PacketItemStackResponse, protocol.ItemStackResponseBody(ids))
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
		pos := t.BlockPosition
		cur := s.world.Block(pos[0], pos[1], pos[2])
		if !canEdit || cur == air {
			// 不允许挖掘或本就空气：回送当前方块纠正客户端预测。
			return s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, cur))
		}
		s.world.SetBlock(pos[0], pos[1], pos[2], air)
		s.logf("%s 挖掘方块 (%d,%d,%d)", s.remote, pos[0], pos[1], pos[2])
		if err := s.send(protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, air)); err != nil {
			return err
		}
		worldHub.broadcastExcept(s, protocol.PacketUpdateBlock, protocol.UpdateBlockBody(pos, air))
		return nil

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
