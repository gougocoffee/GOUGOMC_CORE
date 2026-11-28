package server

import (
	"encoding/binary"
	"fmt"
	"math"

	"gougomc/core/internal/protocol"
)

// packetPlayerAuthInput 是客户端每 tick 上报的移动/输入包。
const packetPlayerAuthInput = 144

// chunksPerTick 限制每个输入包最多补发的区块数，避免一次性灌满可靠通道。
const chunksPerTick = 8

// sendChunk 下发一个平坦区块（若尚未发送过），并记录坐标。
func (s *Session) sendChunk(cx, cz int32) error {
	key := [2]int32{cx, cz}
	if s.sentChunks[key] {
		return nil
	}
	if err := s.send(protocol.PacketLevelChunk, protocol.LevelChunkBody(cx, cz, protocol.OverworldSubChunks, protocol.FlatChunkPayload())); err != nil {
		return err
	}
	s.sentChunks[key] = true
	return nil
}

// playWorld 是进世界后的持续游戏循环：追踪玩家位置、按视距流式补发区块。
func (s *Session) playWorld() error {
	for {
		id, body, err := s.next()
		if err != nil {
			return err
		}
		switch id {
		case packetDisconnect:
			return nil
		case packetPlayerAuthInput:
			if len(body) < 20 {
				continue
			}
			x := math.Float32frombits(binary.LittleEndian.Uint32(body[8:12]))
			y := math.Float32frombits(binary.LittleEndian.Uint32(body[12:16]))
			z := math.Float32frombits(binary.LittleEndian.Uint32(body[16:20]))
			cx, cz := chunkCoord(x), chunkCoord(z)
			if err := s.streamChunks(cx, cz, [3]int32{int32(math.Floor(float64(x))), int32(math.Floor(float64(y))), int32(math.Floor(float64(z)))}); err != nil {
				return err
			}
		}
	}
}

// chunkCoord 把世界坐标换算成区块坐标（向下取整除以 16）。
func chunkCoord(v float32) int32 {
	return int32(math.Floor(float64(v) / 16))
}

// streamChunks 以玩家所在区块为中心，按视距由近及远补发未发送的区块；
// 玩家跨区块时更新 NetworkChunkPublisherUpdate 的发布中心。
func (s *Session) streamChunks(cx, cz int32, blockPos [3]int32) error {
	if cx != s.lastCenter[0] || cz != s.lastCenter[1] {
		if err := s.send(protocol.PacketNetworkChunkPublisherUpdate, protocol.ChunkPublisherBody(blockPos, s.viewRadius<<4)); err != nil {
			return fmt.Errorf("更新区块发布范围: %w", err)
		}
		s.logf("%s 移动到区块 %d,%d，已下发 %d 个区块", s.remote, cx, cz, len(s.sentChunks))
		s.lastCenter = [2]int32{cx, cz}
	}
	r := int32(s.viewRadius)
	budget := chunksPerTick
	// 按切比雪夫环由近及远遍历，圆内（dx²+dz²<=r²）的未发区块优先补发。
	for d := int32(0); d <= r && budget > 0; d++ {
		for dx := -d; dx <= d && budget > 0; dx++ {
			for dz := -d; dz <= d && budget > 0; dz++ {
				if max(abs(dx), abs(dz)) != d {
					continue // 只处理当前环
				}
				if dx*dx+dz*dz > r*r {
					continue
				}
				if s.sentChunks[[2]int32{cx + dx, cz + dz}] {
					continue
				}
				if err := s.sendChunk(cx+dx, cz+dz); err != nil {
					return fmt.Errorf("流式补发区块 %d,%d: %w", cx+dx, cz+dz, err)
				}
				budget--
			}
		}
	}
	return nil
}

func abs(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
