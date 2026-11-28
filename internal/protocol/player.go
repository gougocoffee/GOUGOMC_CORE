package protocol

import "encoding/binary"

// 玩家可见性相关包 ID。
const (
	PacketAddPlayer   = 12
	PacketRemoveActor = 14
)

// defaultSkinData 是 64x64 RGBA 的默认皮肤像素（纯色，保证尺寸校验通过）。
func defaultSkinData() []byte {
	d := make([]byte, 64*64*4)
	for i := 0; i < len(d); i += 4 {
		d[i], d[i+1], d[i+2], d[i+3] = 0x8d, 0x55, 0x24, 0xff // 棕
	}
	return d
}

// putSkin 按 gophertunnel v1.63 Skin 布局编码一个最小可信默认皮肤。
func putSkin(b []byte, skinID string) []byte {
	b = putString(b, skinID)
	b = putByteSlice(b, []byte(`{"geometry":{"default":"geometry.humanoid.custom"}}`))
	b = binary.LittleEndian.AppendUint32(b, 64)
	b = binary.LittleEndian.AppendUint32(b, 64)
	b = putByteSlice(b, defaultSkinData())
	b = putUvar32(b, 0) // Animations
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = putByteSlice(b, nil)
	b = putByteSlice(b, nil)  // SkinGeometry
	b = putByteSlice(b, nil)  // GeometryDataEngineVersion
	b = putByteSlice(b, nil)  // AnimationData
	b = putString(b, "")      // CapeID
	b = putString(b, skinID)  // FullID
	b = append(b, 1)          // ArmSize wide
	b = append(b, 0, 0, 0, 0) // SkinColour BEARGB
	b = putUvar32(b, 0)       // PersonaPieces
	b = putUvar32(b, 0)       // PieceTintColours
	b = append(b, 0)          // PremiumSkin
	b = append(b, 0)          // PersonaSkin
	b = append(b, 0)          // PersonaCapeOnClassicSkin
	b = append(b, 1)          // PrimaryUser
	b = append(b, 1)          // OverrideAppearance
	b = putString(b, "true")  // Trusted
	b = putString(b, "")      // ProfileHash
	return b
}

// PlayerListAddBody 生成 PlayerList(63) add 条目（对照 gophertunnel player_list.go）：
// varuint32 条目数 + [varuint32 variant(1) + uint8 legacy(0) + UUID + uniqueID +
// 名字/XUID/PlayFabID/PlatformChatID + BuildPlatform + Skin + 3bool + PlayerColour]。
func PlayerListAddBody(uuid [16]byte, name string, uniqueID int64) []byte {
	b := putUvar32(nil, 1) // 条目数
	b = putUvar32(b, 1)    // variant add
	b = append(b, 0)       // legacy add
	b = append(b, uuid[:]...)
	b = putZ64(b, uniqueID)
	b = putString(b, name)
	b = putString(b, "")      // XUID
	b = putString(b, "")      // PlayFabID
	b = putString(b, "")      // PlatformChatID
	b = append(b, 0, 0, 0, 0) // BuildPlatform int32 LE
	b = putSkin(b, name+"-skin")
	b = append(b, 0, 0, 0)    // Teacher/Host/SubClient
	b = append(b, 0, 0, 0, 0) // PlayerColour BEARGB
	return b
}

// PlayerListRemoveBody 生成 PlayerList remove 条目：variant0 + legacy0 + UUID。
func PlayerListRemoveBody(uuid [16]byte) []byte {
	b := putUvar32(nil, 1)
	b = putUvar32(b, 0)
	b = append(b, 0)
	b = append(b, uuid[:]...)
	return b
}

// AddPlayerBody 生成 AddPlayer(12) 负载（对照 gophertunnel add_player.go）。
func AddPlayerBody(uuid [16]byte, name string, runtimeID uint64, pos [3]float32, mode int32) []byte {
	b := append([]byte(nil), uuid[:]...)
	b = putString(b, name)
	b = putUvar64(b, runtimeID)
	b = putString(b, "") // PlatformChatID
	for _, v := range pos {
		b = putF32(b, v)
	}
	b = putF32(b, 0)
	b = putF32(b, 0)
	b = putF32(b, 0) // pitch/yaw/headyaw
	b = append(b, emptyItem(nil)...)
	b = putZ32(b, mode)
	// EntityMetadata 空（客户端用默认值；名字已在 Username 字段）
	b = putUvar32(b, 0)
	b = putUvar32(b, 0) // EntityProperties int
	b = putUvar32(b, 0) // EntityProperties float
	// AbilityData: uniqueID + perm + cmdperm + 0 层（客户端用默认能力）
	b = putI64(b, int64(runtimeID))
	b = append(b, 1, 0)
	b = putUvar32(b, 0)
	b = putUvar32(b, 0)       // EntityLinks
	b = append(b, 0)          // PassengerOfBlock optional
	b = putString(b, "")      // DeviceID
	b = append(b, 0, 0, 0, 0) // BuildPlatform int32
	return b
}

// RemoveActorBody 生成 RemoveActor(14) 负载：varuint64 runtimeID。
func RemoveActorBody(runtimeID uint64) []byte {
	return putUvar64(nil, runtimeID)
}
