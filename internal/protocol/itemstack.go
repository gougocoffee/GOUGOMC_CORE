package protocol

// 物品堆栈请求系统包 ID（ServerAuthoritativeInventory 启用后客户端走此路径）。
const (
	PacketItemStackRequest  = 147
	PacketItemStackResponse = 148

	ItemStackResponseStatusOK = 0
)

// ItemStackRequestInfo 是一个请求的解析结果（仅取 RequestID 与动作摘要）。
type ItemStackRequestInfo struct {
	RequestID int32
}

// slot 跳过 StackRequestSlotInfo：FullContainerName(uint8+可选uint32) + uint8槽 + int32网络ID。
func (r *txReader) skipSlot() {
	r.uint8() // ContainerID
	if r.boolean() {
		r.take(4) // DynamicContainerID uint32
	}
	r.uint8() // Slot
	r.take(4) // StackNetworkID int32 定宽
}

// skipAction 跳过一个 StackRequestAction：varuint32 变体 + uint8 旧ID + 负载。
func (r *txReader) skipAction() {
	variant := r.varuint32()
	r.uint8() // legacyID
	id := variant
	if variant >= 8 { // PlaceInContainer 起跳号 +2
		id += 2
	}
	switch id {
	case 0, 1: // Take / Place
		r.uint8()
		r.skipSlot()
		r.skipSlot()
	case 2: // Swap
		r.skipSlot()
		r.skipSlot()
	case 3: // Drop
		r.uint8()
		r.skipSlot()
		r.uint8() // Randomly
	case 4, 5: // Destroy / Consume
		r.uint8()
		r.skipSlot()
	case 12: // MineBlock
		r.varint32()
		r.varint32()
		r.take(4) // StackNetworkID 定宽
	case 13, 15, 16, 17, 18, 19: // CraftRecipe/Creative/Optional/Grindstone/Loom/Reserved
		r.varuint32()
		r.uint8()
	case 14: // CraftRecipeAuto（含配料描述符，暂不支持完整跳过）
		r.varuint32()
		r.uint8()
		r.ok = false
	default:
		r.ok = false
	}
}

// ParseItemStackRequestIDs 解析 ItemStackRequest 负载，返回各请求的 RequestID。
// 负载=varuint32 请求数 + 每请求(varint32 ID + varuint32 动作数 + 动作 +
// varuint32 过滤串数 + 串 + int32 过滤原因)。
func ParseItemStackRequestIDs(body []byte) ([]int32, bool) {
	r := &txReader{b: body, ok: true}
	n := r.varuint32()
	ids := make([]int32, 0, n)
	for i := uint32(0); i < n && r.ok; i++ {
		id := r.varint32()
		actions := r.varuint32()
		for j := uint32(0); j < actions && r.ok; j++ {
			r.skipAction()
		}
		filters := r.varuint32()
		for j := uint32(0); j < filters && r.ok; j++ {
			r.skipSlice()
		}
		r.take(4) // FilterCause int32
		ids = append(ids, id)
	}
	if !r.ok {
		return nil, false
	}
	return ids, true
}

// ItemStackResponseBody 生成 ItemStackResponse 负载：对每个请求回 Status=OK +
// RequestID + 空容器信息（接受客户端预测，创造背包/挖放即生效）。
func ItemStackResponseBody(requestIDs []int32) []byte {
	b := putUvar32(nil, uint32(len(requestIDs)))
	for _, id := range requestIDs {
		b = append(b, ItemStackResponseStatusOK) // Status uint8
		b = putZ32(b, id)                        // RequestID varint32
		b = append(b, 0)                         // ContainerInfo 可选：空（bool 0）
	}
	return b
}
