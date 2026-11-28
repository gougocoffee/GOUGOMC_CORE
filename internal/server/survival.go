package server

import (
	"gougomc/core/internal/protocol"
)

// packetRespawn 是客户端重生确认包。
const packetRespawn = 45

// tickSurvival 按每帧 Y 变化累计摔落距离，落地时结算摔落伤害（>3 格）。
// 仅生存/冒险生效；创造/旁观免疫。飞行中不累计摔落。
func (s *Session) tickSurvival(y float32) {
	if s.gameMode != protocol.GameModeSurvival && s.gameMode != protocol.GameModeAdventure {
		s.haveLastY = false
		s.fallDist = 0
		return
	}
	if s.flying {
		s.haveLastY = false
		s.fallDist = 0
		return
	}
	if !s.haveLastY {
		s.lastY, s.haveLastY = y, true
		return
	}
	if y < s.lastY-0.0001 {
		s.fallDist += s.lastY - y
	} else {
		if s.fallDist > 3 {
			s.damage(s.fallDist - 3)
		}
		s.fallDist = 0
	}
	s.lastY = y
}

// damage 扣血并下发电量属性；归零时死亡并自动重生。
func (s *Session) damage(d float32) {
	if d <= 0 {
		return
	}
	s.health -= d
	if s.health < 0 {
		s.health = 0
	}
	s.logf("%s 受到伤害 %.1f，剩余血量 %.1f", s.remote, d, s.health)
	_ = s.send(protocol.PacketUpdateAttributes, protocol.HealthBody(s.health))
	if s.health == 0 {
		s.respawn()
	}
}

// respawn 死亡后回出生点：重置血量、发 Respawn 两态、传送、补满属性。
func (s *Session) respawn() {
	sp := s.world.Spawn()
	eye := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	s.health = 20
	s.fallDist = 0
	s.haveLastY = false
	_ = s.send(protocol.PacketRespawn, protocol.RespawnBody(eye, 0))
	_ = s.send(protocol.PacketRespawn, protocol.RespawnBody(eye, 1))
	_ = s.teleport(eye)
	_ = s.send(protocol.PacketUpdateAttributes, protocol.UpdateAttributesBody(protocol.PlayerAttributes()))
	s.logf("%s 死亡后重生回出生点", s.remote)
}
