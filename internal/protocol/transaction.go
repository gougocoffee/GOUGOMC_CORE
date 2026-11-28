package protocol

import (
	"encoding/binary"
)

// 方块挖放相关包 ID 与 UseItem 动作类型（协议 2225）。
const (
	PacketInventoryTransaction = 20
	PacketUpdateBlock          = 21

	UseItemActionClickBlock = 0 // 点击方块（放置）
	UseItemActionClickAir   = 1 // 点击空气（使用物品）
	UseItemActionBreakBlock = 2 // 破坏方块
)

// UseItemTransaction 是从 InventoryTransaction 解析出的方块交互数据。
type UseItemTransaction struct {
	ActionType         uint32
	BlockPosition      [3]int32
	BlockFace          int32
	BlockRuntimeID     uint32 // 被点击方块的 runtimeID
	HeldBlockRuntimeID uint32 // 手持物品对应的方块 runtimeID（放置用）
	HeldItemNetworkID  int32
	ClientPrediction   uint8
}

// txReader 是带越界保护的游标读取器。任何读取失败置 ok=false。
type txReader struct {
	b  []byte
	p  int
	ok bool
}

func (r *txReader) take(n int) []byte {
	if !r.ok || n < 0 || r.p+n > len(r.b) {
		r.ok = false
		return nil
	}
	s := r.b[r.p : r.p+n]
	r.p += n
	return s
}

func (r *txReader) uint8() uint8 {
	s := r.take(1)
	if s == nil {
		return 0
	}
	return s[0]
}

func (r *txReader) boolean() bool { return r.uint8() != 0 }

func (r *txReader) int16() int16 {
	s := r.take(2)
	if s == nil {
		return 0
	}
	return int16(binary.LittleEndian.Uint16(s))
}

func (r *txReader) uint16() uint16 {
	s := r.take(2)
	if s == nil {
		return 0
	}
	return binary.LittleEndian.Uint16(s)
}

// int32le 读一个定宽小端 int32（SubChunkPos 用）。
func (r *txReader) int32le() int32 {
	s := r.take(4)
	if s == nil {
		return 0
	}
	return int32(binary.LittleEndian.Uint32(s))
}

func (r *txReader) varint32() int32 {
	if !r.ok {
		return 0
	}
	v, n := binary.Varint(r.b[r.p:])
	if n <= 0 {
		r.ok = false
		return 0
	}
	r.p += n
	return int32(v)
}

func (r *txReader) varuint32() uint32 {
	if !r.ok {
		return 0
	}
	v, n := binary.Uvarint(r.b[r.p:])
	if n <= 0 {
		r.ok = false
		return 0
	}
	r.p += n
	return uint32(v)
}

func (r *txReader) blockPos() [3]int32 {
	return [3]int32{r.varint32(), r.varint32(), r.varint32()}
}

func (r *txReader) skipVec3() { r.take(12) }

// skipSlice 跳过一个 varuint32 长度前缀字节串。
func (r *txReader) skipSlice() {
	n := r.varuint32()
	r.take(int(n))
}

// itemInstanceIDs 读物品实例的网络 ID 与方块 runtimeID，并跳过其余字段。
func (r *txReader) itemInstanceIDs() (networkID int32, blockRuntimeID uint32) {
	networkID = int32(r.int16())
	r.uint16()       // Count
	r.varuint32()    // MetadataValue
	if r.boolean() { // hasStackNetworkID
		r.varint32()
	}
	blockRuntimeID = r.varuint32()
	r.skipSlice() // 用户数据（NBT/CanBePlacedOn/CanBreak 等），整段跳过
	return
}

func (r *txReader) skipItemInstance() { r.itemInstanceIDs() }

// ParseUseItemTransaction 解析 InventoryTransaction 负载，仅当交易类型为
// UseItem（方块交互）时返回数据与 true。其余类型（普通/实体/释放）返回 false。
func ParseUseItemTransaction(body []byte) (UseItemTransaction, bool) {
	r := &txReader{b: body, ok: true}
	r.varint32()     // LegacyRequestID
	if r.boolean() { // hasLegacySetItemSlots
		n := r.varuint32()
		for i := uint32(0); i < n && r.ok; i++ {
			r.uint8() // ContainerID
			r.skipSlice()
		}
	}
	txType := r.varuint32()
	actions := r.varuint32()
	for i := uint32(0); i < actions && r.ok; i++ {
		r.varuint32()    // SourceType
		if r.boolean() { // WindowID 可选
			r.uint8()
		}
		if r.boolean() { // SourceFlags 可选
			r.varuint32()
		}
		r.varuint32() // InventorySlot
		r.skipItemInstance()
		r.skipItemInstance()
	}
	if !r.ok || txType != 2 { // InventoryTransactionTypeUseItem
		return UseItemTransaction{}, false
	}
	var t UseItemTransaction
	t.ActionType = uint32(r.varint32())
	r.uint8() // TriggerType
	t.BlockPosition = r.blockPos()
	t.BlockFace = int32(r.uint8())
	r.varint32() // HotBarSlot
	r.uint8()    // Hand
	t.HeldItemNetworkID, t.HeldBlockRuntimeID = r.itemInstanceIDs()
	r.skipVec3() // Position
	r.skipVec3() // ClickedPosition
	t.BlockRuntimeID = r.varuint32()
	t.ClientPrediction = r.uint8()
	r.uint8() // ClientCooldownState
	if !r.ok {
		return UseItemTransaction{}, false
	}
	return t, true
}

// UpdateBlockBody 生成 UpdateBlock 负载：位置 + 新方块 runtimeID + 标志 + 层。
// flags=2 表示网络更新（下发客户端，不做服务端邻块更新），与真实抓包一致。
func UpdateBlockBody(pos [3]int32, runtimeID uint32) []byte {
	b := putBlockPos(nil, pos)
	b = putUvar32(b, runtimeID)
	b = putUvar32(b, 2)    // Flags: 网络更新
	return putUvar32(b, 0) // Layer
}

// faceOffset 返回方块面索引对应的单位偏移（0=-Y,1=+Y,2=-Z,3=+Z,4=-X,5=+X）。
func faceOffset(face int32) [3]int32 {
	switch face {
	case 0:
		return [3]int32{0, -1, 0}
	case 1:
		return [3]int32{0, 1, 0}
	case 2:
		return [3]int32{0, 0, -1}
	case 3:
		return [3]int32{0, 0, 1}
	case 4:
		return [3]int32{-1, 0, 0}
	case 5:
		return [3]int32{1, 0, 0}
	}
	return [3]int32{}
}

// PlacePosition 由被点击方块位置与面计算放置位置。
func PlacePosition(pos [3]int32, face int32) [3]int32 {
	off := faceOffset(face)
	return [3]int32{pos[0] + off[0], pos[1] + off[1], pos[2] + off[2]}
}
