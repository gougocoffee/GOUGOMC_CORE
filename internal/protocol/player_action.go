package protocol

import "encoding/binary"

// readZ32 读取一个 zigzag varint32，返回值与消耗字节数。
func readZ32(b []byte) (int32, int) {
	u, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, n
	}
	return int32(u>>1) ^ -int32(u&1), n
}

// PacketPlayerAction 是客户端上报的玩家动作包（挖掘开始/中止/完成、丢弃物品等）。
const PacketPlayerAction = 36

// PlayerAction 各动作类型（对照 gophertunnel protocol/player_action_types.go）。
const (
	PlayerActionStartBreak            int32 = 0
	PlayerActionAbortBreak            int32 = 1
	PlayerActionStopBreak             int32 = 2
	PlayerActionGetUpdatedBlock       int32 = 3
	PlayerActionDropItem              int32 = 4
	PlayerActionPredictDestroyBlock   int32 = 18
	PlayerActionContinueDestroyBlock  int32 = 19
	PlayerActionCreativePlayerDestroy int32 = 23
	PlayerActionCrackBreak            int32 = 25
	PlayerActionDimensionChangeDone   int32 = 26
)

// PlayerAction 是从 PlayerAction(36) 解析出的动作数据。
type PlayerAction struct {
	EntityRuntimeID uint64
	ActionType      int32
	BlockPosition   [3]int32
	BlockFace       int32
}

// ParsePlayerAction 解析 PlayerAction 负载：
// EntityRuntimeID(varuint64) + ActionType(zigzag32) + BlockPosition(3×zigzag32) + BlockFace(zigzag32)。
func ParsePlayerAction(body []byte) (PlayerAction, bool) {
	var a PlayerAction
	i := 0
	u, n := binary.Uvarint(body)
	if n <= 0 {
		return a, false
	}
	a.EntityRuntimeID = u
	i += n
	v, n := readZ32(body[i:])
	if n <= 0 {
		return a, false
	}
	a.ActionType = v
	i += n
	for k := 0; k < 3; k++ {
		v, n = readZ32(body[i:])
		if n <= 0 {
			return a, false
		}
		a.BlockPosition[k] = v
		i += n
	}
	if v, n = readZ32(body[i:]); n > 0 {
		a.BlockFace = v
	}
	return a, true
}
