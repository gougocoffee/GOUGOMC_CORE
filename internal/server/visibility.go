package server

import "gougomc/core/internal/protocol"

// presenceSnapshot 是跨会话读取的玩家状态快照（stateMu 保护）。
type presenceSnapshot struct {
	pos  [3]float32
	mode int32
	id   uint64
	name string
	uuid [16]byte
}

func (s *Session) snapshot() presenceSnapshot {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return presenceSnapshot{pos: s.pos, mode: s.gameMode, id: s.worldPlayerID, name: s.Identity.DisplayName, uuid: parseUUID(s.Identity.UUID)}
}

func (s *Session) setPos(p [3]float32) {
	s.stateMu.Lock()
	s.pos = p
	s.stateMu.Unlock()
}

func (s *Session) storeGameMode(m int32) {
	s.stateMu.Lock()
	s.gameMode = m
	s.stateMu.Unlock()
}

// sendPresence 把 other 的玩家列表条目与 AddPlayer 发给 target，使 target 看见 other。
// 必须先 PlayerList 再 AddPlayer（客户端从玩家列表取皮肤）。
func (s *Session) sendPresence(target, other *Session) {
	o := other.snapshot()
	_ = target.send(protocol.PacketPlayerList, protocol.PlayerListAddBody(o.uuid, o.name, int64(o.id)))
	_ = target.send(protocol.PacketAddPlayer, protocol.AddPlayerBody(o.uuid, o.name, o.id, o.pos, o.mode))
}

// announcePresence 进世界时双向交换可见性：自己看见所有在线玩家，其他玩家看见自己。
func (s *Session) announcePresence() {
	for _, o := range worldHub.others(s) {
		s.sendPresence(s, o)
		s.sendPresence(o, s)
	}
}

// broadcastMove 把本玩家的走动以 MovePlayer(Normal) 广播给其他会话，位移超过阈值才发（节流）。
// 仅 playWorld goroutine 调用，故节流字段无需加锁。
func (s *Session) broadcastMove(pos [3]float32) {
	s.moveTick++
	if s.haveBcast {
		dx := pos[0] - s.lastBcastPos[0]
		dy := pos[1] - s.lastBcastPos[1]
		dz := pos[2] - s.lastBcastPos[2]
		if dx*dx+dy*dy+dz*dz < 0.0025 { // 0.05 格阈值
			return
		}
	}
	s.lastBcastPos = pos
	s.haveBcast = true
	worldHub.broadcastExcept(s, protocol.PacketMovePlayer, protocol.MovePlayerNormalBody(s.worldPlayerID, pos, true, s.moveTick))
}

// broadcastDeparture 离开时通知其他会话移除自己的实体与玩家列表条目。
func (s *Session) broadcastDeparture() {
	uuid := parseUUID(s.Identity.UUID)
	for _, o := range worldHub.others(s) {
		_ = o.send(protocol.PacketRemoveActor, protocol.RemoveActorBody(s.worldPlayerID))
		_ = o.send(protocol.PacketPlayerList, protocol.PlayerListRemoveBody(uuid))
	}
}
