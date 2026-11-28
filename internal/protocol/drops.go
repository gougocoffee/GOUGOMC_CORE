package protocol

import "encoding/binary"

// PacketAddItemActor 是掉落物实体包。
const PacketAddItemActor = 15

// PacketTakeItemActor 是拾取掉落物包（物品实体飞向拾取者）。
const PacketTakeItemActor = 17

// TakeItemActorBody 生成拾取负载：varuint64 物品runtimeID + varuint64 拾取者runtimeID。
func TakeItemActorBody(itemRuntimeID, takerRuntimeID uint64) []byte {
	b := putUvar64(nil, itemRuntimeID)
	return putUvar64(b, takerRuntimeID)
}

// ItemNetworkID 从固化的 vanilla 物品注册表按名查找网络 ID。
// 注册表条目布局：varuint32 名长 + 名 + int16 LE RuntimeID + …，故按「长度前缀+名」
// 精确匹配后读紧随的 int16，避免误匹配前缀同名物品。
func ItemNetworkID(name string) (int16, bool) {
	prefix := putUvar32(nil, uint32(len(name)))
	prefix = append(prefix, name...)
	for i := 0; i+len(prefix)+2 <= len(itemRegistryData); i++ {
		if string(itemRegistryData[i:i+len(prefix)]) == string(prefix) {
			// 还需确认上一个字节是条目边界（前一条目的 NBT 结尾），这里直接信任长度前缀匹配。
			return int16(binary.LittleEndian.Uint16(itemRegistryData[i+len(prefix):])), true
		}
	}
	return 0, false
}

// itemInstance 编码一个网络物品实例（无 NBT、无堆栈 ID）。
func itemInstance(id int16, count uint16) []byte {
	b := putI16(nil, id)
	b = binary.LittleEndian.AppendUint16(b, count)
	b = putUvar64(b, 0) // 元数据
	b = append(b, 0)    // 无堆栈网络ID
	b = putUvar64(b, 0) // 方块 runtimeID
	b = putUvar64(b, 0) // 用户数据为空
	return b
}

// AddItemActorBody 生成掉落物实体负载：uniqueID/runtimeID + 物品 + 位置/速度 + 空元数据。
func AddItemActorBody(uniqueID int64, runtimeID uint64, itemID int16, pos, vel [3]float32) []byte {
	b := putZ64(nil, uniqueID)
	b = putUvar64(b, runtimeID)
	b = append(b, itemInstance(itemID, 1)...)
	for _, v := range pos {
		b = putF32(b, v)
	}
	for _, v := range vel {
		b = putF32(b, v)
	}
	b = putUvar32(b, 0) // 元数据：0 项
	b = append(b, 0)    // FromFishing=false
	return b
}
