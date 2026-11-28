package protocol

import (
	"encoding/binary"
	"math"

	"gougomc/core/internal/wire"
)

// 进世界阶段用到的数据包 ID（1.26.60 / 协议 2225）。
const (
	PacketStartGame                   = 11
	PacketLevelChunk                  = 58
	PacketRequestChunkRadius          = 69
	PacketChunkRadiusUpdated          = 70
	PacketNetworkChunkPublisherUpdate = 121
	PacketBiomeDefinitionList         = 122
	PacketSetLocalPlayerAsInitialised = 113
)

// 方块 runtimeID 与群系 ID 由 internal/block 注册表与 internal/world 提供器管理，
// 本包只负责数据包帧编码。

func putF32(b []byte, v float32) []byte {
	return binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
}

func putI16(b []byte, v int16) []byte {
	return binary.LittleEndian.AppendUint16(b, uint16(v))
}

func putI32(b []byte, v int32) []byte {
	return binary.LittleEndian.AppendUint32(b, uint32(v))
}

func putI64(b []byte, v int64) []byte {
	return binary.LittleEndian.AppendUint64(b, uint64(v))
}

func putU64(b []byte, v uint64) []byte {
	return binary.LittleEndian.AppendUint64(b, v)
}

func putZ32(b []byte, v int32) []byte {
	return binary.AppendVarint(b, int64(v))
}

func putZ64(b []byte, v int64) []byte {
	return binary.AppendVarint(b, v)
}

func putUvar64(b []byte, v uint64) []byte {
	return binary.AppendUvarint(b, v)
}

func putUvar32(b []byte, v uint32) []byte {
	return binary.AppendUvarint(b, uint64(v))
}

// putString 追加一个字符串：varuint32 字节长度 + 原始字节。
func putString(b []byte, s string) []byte {
	b = putUvar32(b, uint32(len(s)))
	return append(b, s...)
}

func putBlockPos(b []byte, p [3]int32) []byte {
	b = putZ32(b, p[0])
	b = putZ32(b, p[1])
	return putZ32(b, p[2])
}

// emptyNBT 是 network little-endian 的空根复合标签。
var emptyNBT = []byte{0x0a, 0x00, 0x00}

// StartGameBody 生成 StartGame 负载：平坦超世界、生存以外的创造模式、
// 无资源包无实验无自定义方块。字段顺序对照 gophertunnel 协议 2225 的 Marshal。
func StartGameBody(worldName, worldID string, spawn [3]int32, eye [3]float32, generator int32) []byte {
	b := make([]byte, 0, 256)
	b = putZ64(b, 1)    // EntityUniqueID
	b = putUvar64(b, 1) // EntityRuntimeID
	b = putZ32(b, 1)    // PlayerGameMode: 创造
	b = putF32(b, eye[0])
	b = putF32(b, eye[1])
	b = putF32(b, eye[2])
	b = putF32(b, 0) // Pitch
	b = putF32(b, 0) // Yaw
	b = putI64(b, 123456789)
	b = putI16(b, 0)          // SpawnBiomeType
	b = wire.PutString(b, "") // UserDefinedBiomeName：对照 dragonfly 留空，非空会让客户端按自定义群系解析
	b = putZ32(b, 0)          // Dimension: 超世界
	b = putZ32(b, generator)  // Generator: 1=无限 2=平坦
	b = putZ32(b, 1)          // WorldGameMode: 创造
	b = append(b, 0)          // Hardcore
	b = putZ32(b, 0)          // Difficulty: 和平
	b = putBlockPos(b, spawn)
	b = append(b, 1)         // AchievementsDisabled
	b = putZ32(b, 0)         // EditorWorldType
	b = append(b, 0, 0)      // CreatedInEditor, ExportedFromEditor
	b = append(b, 0)         // EditorLevelMigrationVersion
	b = putZ32(b, 0)         // DayCycleLockTime（对照 dragonfly 为 0）
	b = wire.PutUint32(b, 0) // EducationEditionOffer
	b = append(b, 1)         // EducationFeaturesEnabled（对照 dragonfly）
	b = wire.PutString(b, "")
	b = putF32(b, 0)         // RainLevel
	b = putF32(b, 0)         // LightningLevel
	b = append(b, 0)         // ConfirmedPlatformLockedContent
	b = append(b, 1)         // MultiPlayerGame
	b = append(b, 1)         // LANBroadcastEnabled（对照 dragonfly）
	b = putZ32(b, 0)         // XBLBroadcastMode
	b = putZ32(b, 0)         // PlatformBroadcastMode
	b = append(b, 1)         // CommandsEnabled
	b = append(b, 0)         // TexturePackRequired
	b = wire.PutUint32(b, 2) // GameRules: naturalregeneration=false, locatorBar=false（对照 dragonfly）
	b = append(b, gameRuleBool("naturalregeneration", false)...)
	b = append(b, gameRuleBool("locatorBar", false)...)
	b = putI32(b, 0)                         // Experiments: 空（定长 uint32 计数）
	b = append(b, 0)                         // ExperimentsPreviouslyToggled
	b = append(b, 0)                         // BonusChestEnabled
	b = append(b, 0)                         // StartWithMapEnabled
	b = append(b, 1)                         // PlayerPermissions: 成员
	b = putI32(b, 0)                         // ServerChunkTickRadius（对照 dragonfly 为 0）
	b = append(b, 0, 0, 0, 0, 0, 0, 0, 0, 0) // 九个锁定/模板/Persona 布尔
	b = append(b, 0)                         // EmoteChatMuted
	b = wire.PutString(b, CurrentVersion)
	b = putI32(b, 0) // LimitedWorldWidth
	b = putI32(b, 0) // LimitedWorldDepth
	b = append(b, 0) // NewNether
	b = wire.PutString(b, "")
	b = wire.PutString(b, "") // EducationSharedResourceURI
	b = append(b, 0)          // ForceExperimentalGameplay: 无
	b = append(b, 0)          // ChatRestrictionLevel
	b = append(b, 0)          // DisablePlayerInteractions
	b = putZ32(b, 0)          // ServerEditorConnectionPolicy
	b = append(b, 0)          // AllowAnonymousBlockDropsInEditorWorlds
	b = wire.PutString(b, "") // LevelID（对照 dragonfly 留空）
	b = wire.PutString(b, worldName)
	b = wire.PutString(b, "") // TemplateContentIdentity
	b = append(b, 0)          // Trial
	b = putZ32(b, 0)          // PlayerMovementSettings.RewindHistorySize
	// ServerAuthoritativeBlockBreaking 关掉：打开后客户端不再发 InventoryTransaction(30)，
	// 只在 PlayerAuthInput 的 BlockActions 里上报 Start/StopBreak，我们还没解析那一段，
	// 服务端就永远不确认 → 创造模式挖方块纹丝不动（真机实测本会话 1207 个 AuthInput、
	// 0 个 30、0 个 36）。改回客户端预测 + InventoryTransaction 路径。
	b = append(b, 0)                                              // ServerAuthoritativeBlockBreaking
	b = putI64(b, 1)                                              // Time（对照 dragonfly 为 1）
	b = putZ32(b, 0)                                              // EnchantmentSeed
	b = append(b, dataDrivenBlocksBody()...)                      // Blocks: 数据驱动方块（客户端建表必需）
	b = wire.PutString(b, "515bdb57-283b-3ef0-baa4-b6951e83398e") // MultiPlayerCorrelationID
	// ServerAuthoritativeInventory 关掉：开了这项客户端每次挪物品都要走
	// ItemStackRequest(147)→ItemStackResponse，我们还没实现，表现就是背包面板点不动/
	// 打不开。先让背包走客户端权威，等 ItemStackRequest 补齐再打开。
	b = append(b, 0) // ServerAuthoritativeInventory
	b = wire.PutString(b, CurrentVersion)
	b = append(b, emptyNBT...)         // PropertyData
	b = putU64(b, 0)                   // ServerBlockStateChecksum: 0 表示不校验
	b = append(b, make([]byte, 16)...) // WorldTemplateID
	// 以下是 2225 协议 StartGame 的尾部字段（对照参考实现），缺了任何一个，客户端都会
	// 越界把后续包的字节当字段读，整个批包字节流错位——表现为区块/背包/粒子全面异常
	// 与随机崩溃，绝不能省。
	b = append(b, 0)          // ClientSideGeneration: 无服务端地形生成
	b = append(b, 0)          // UseBlockNetworkIDHashes: 用数字 runtime id 而非哈希
	b = append(b, 0)          // ServerAuthoritativeSound: 非权威音效
	b = append(b, 0)          // ServerJoinInformation: 不携带
	b = wire.PutString(b, "") // ServerID
	b = wire.PutString(b, "") // ScenarioID
	b = wire.PutString(b, worldID)
	b = wire.PutString(b, "") // OwnerID
	b = append(b, 0)                   // ClientSideGeneration
	b = append(b, 0)                   // UseBlockNetworkIDHashes
	b = append(b, 0)                   // ServerAuthoritativeSound
	b = append(b, 0)                   // ServerJoinInformation: 无
	b = wire.PutString(b, "")          // ServerID（遥测用，对照 dragonfly 留空）
	b = wire.PutString(b, "")          // ScenarioID
	b = wire.PutString(b, "")          // WorldID：对照 dragonfly 留空（仅用于遥测）
	_ = worldID
	b = wire.PutString(b, "") // OwnerID
	return b
}

// BiomeDefinitionListBody 返回完整 vanilla 群系定义表（固化自参考实现抓包）。
//
//	vanilla 群系 BiomeID=-1，客户端按名字匹配内置 ID；网络群系调色板直接用 vanilla ID。
func BiomeDefinitionListBody() []byte { return biomeDefinitionData }

// LevelChunkBody 生成 LevelChunk 负载：全量子 chunk、不开 blob 缓存。
// 区块负载（子区块 + 群系）由 internal/world 提供器生成。
// LevelChunkBody 生成 LevelChunk 负载。subChunkLimit>=0 时写入可选 SubChunkLimit（varint32），
// 告知客户端子区块上限；新协议路径 subCount=0 + 仅群系负载，方块由 SubChunk(174) 按请求下发。
func LevelChunkBody(x, z int32, subCount uint32, payload []byte) []byte {
	return LevelChunkBodyWithLimit(x, z, subCount, -1, payload)
}

// LevelChunkBodyWithLimit 同 LevelChunkBody，但可携带 SubChunkLimit。
func LevelChunkBodyWithLimit(x, z int32, subCount uint32, subChunkLimit int32, payload []byte) []byte {
	b := putZ32(nil, x)
	b = putZ32(b, z)
	b = putZ32(b, 0) // Dimension
	b = wire.PutUint32(b, subCount)
	if subChunkLimit >= 0 {
		b = append(b, 1)
		b = putZ32(b, subChunkLimit)
	} else {
		b = append(b, 0)
	}
	b = append(b, 0)         // CacheEnabled
	b = wire.PutUint32(b, 0) // BlobHashes
	b = wire.PutBytes(b, payload)
	return append(b, 0) // ClientBiomeUpdate
}

// LevelChunkRequestBody 生成现代子区块请求路径的 LevelChunk 负载：SubChunkCount=0、
// SubChunkLimit=最高填充子区块计数、RawPayload=群系+边界字节，子区块数据随后由
// SubChunk(174) 响应客户端 SubChunkRequest(175) 下发。不开 blob 缓存。
func LevelChunkRequestBody(x, z, limit int32, payload []byte) []byte {
	b := putZ32(nil, x)
	b = putZ32(b, z)
	b = putZ32(b, 0)    // Dimension
	b = putUvar32(b, 0) // SubChunkCount: 0（走请求路径）
	b = append(b, 1)    // SubChunkLimit 可选：存在
	b = putZ32(b, limit)
	b = append(b, 0)         // CacheEnabled: 否
	b = wire.PutUint32(b, 0) // BlobHashes: 无
	b = wire.PutBytes(b, payload)
	return append(b, 0) // ClientBiomeUpdate
}

// LevelChunkBodyBlob 生成 dragonfly sendBlobHashes 的 LevelChunk 负载：SubChunkCount=0、
// SubChunkLimit=最高填充子区块计数、CacheEnabled=true、BlobHashes=[群系哈希]、
// RawPayload=[0]（仅边界方块计数占位）。客户端据此回报 ClientCacheBlobStatus 并发
// SubChunkRequest 索取子区块。
func LevelChunkBodyBlob(x, z, limit int32, hashes []uint64, payload []byte) []byte {
	b := putZ32(nil, x)
	b = putZ32(b, z)
	b = putZ32(b, 0)    // Dimension
	b = putUvar32(b, 0) // SubChunkCount: 0
	b = append(b, 1)    // SubChunkLimit 可选：存在
	b = putZ32(b, limit)
	b = append(b, 1) // CacheEnabled: 是
	b = wire.PutUint32(b, uint32(len(hashes)))
	for _, h := range hashes {
		b = binary.LittleEndian.AppendUint64(b, h)
	}
	b = wire.PutBytes(b, payload)
	return append(b, 0) // ClientBiomeUpdate
}

// 破坏方块用的两个效果包：LevelEvent(25) 承载破坏粒子，LevelSoundEvent(123) 承载挖掘音效。
// 对照 dragonfly：session/world.go 里 particle.BlockBreak → LevelEventParticlesDestroyBlock，
// sound.BlockBreaking → SoundEventHit + ExtraData=方块 runtime id。
const (
	PacketLevelEvent      = 25
	PacketLevelSoundEvent = 123

	// LevelEventParticlesDestroyBlock 是"方块被破坏"粒子事件类型。
	LevelEventParticlesDestroyBlock int32 = 2001
)

// LevelEventBody 生成 LevelEvent 负载：事件类型、位置（Vec3 三个 float32）、事件数据。
func LevelEventBody(eventType int32, pos [3]float32, data int32) []byte {
	b := putZ32(nil, eventType)
	b = putF32(b, pos[0])
	b = putF32(b, pos[1])
	b = putF32(b, pos[2])
	return putZ32(b, data)
}

// LevelSoundEventBody 生成 LevelSoundEvent 负载：音效名、位置、附加数据、实体类型与
// 那几个布尔/ID 尾部字段（无火焰位置）。
func LevelSoundEventBody(sound string, pos [3]float32, extraData int32) []byte {
	b := putString(nil, sound)
	b = putF32(b, pos[0])
	b = putF32(b, pos[1])
	b = putF32(b, pos[2])
	b = putZ32(b, extraData)
	b = putString(b, "")
	b = append(b, 0, 0) // BabyMob、DisableRelativeVolume
	b = putZ64(b, 0)    // EntityUniqueID
	return append(b, 0) // FireAtPosition 可选：无
}

// ChunkPublisherBody 生成 NetworkChunkPublisherUpdate 负载。
func ChunkPublisherBody(pos [3]int32, radius uint32) []byte {
	b := putBlockPos(nil, pos)
	b = wire.PutUint32(b, radius)
	return putI32(b, 0) // SavedChunks: 空
}

// 属性与出生相关包 ID。
const (
	PacketUpdateAttributes  = 29
	PacketSetPlayerGameType = 62
)

// attribute 是一条实体属性：最小/当前/最大 + 三个默认值 + 名称 + 空修饰器列表。
type attribute struct {
	name                                 string
	min, value, max                      float32
	defaultMin, defaultMax, defaultValue float32
}

// UpdateAttributesBody 生成 UpdateAttributes 负载：本地玩家（runtime 1）、属性列表、tick 0。
func UpdateAttributesBody(attrs []attribute) []byte {
	b := putUvar64(nil, 1) // EntityRuntimeID
	b = wire.PutUint32(b, uint32(len(attrs)))
	for _, a := range attrs {
		b = putF32(b, a.min)
		b = putF32(b, a.max)
		b = putF32(b, a.value)
		b = putF32(b, a.defaultMin)
		b = putF32(b, a.defaultMax)
		b = putF32(b, a.defaultValue)
		b = wire.PutString(b, a.name)
		b = wire.PutUint32(b, 0) // 修饰器：无
	}
	return putUvar64(b, 0)
}

// HealthBody 生成仅更新血量的 UpdateAttributes 负载（生存伤害/治疗）。
func HealthBody(value float32) []byte {
	return UpdateAttributesBody([]attribute{{"minecraft:health", 0, 20, value, 0, 20, 20}})
}

// RespawnBody 生成 Respawn(45) 负载：位置 + 状态 + 本地玩家 runtimeID。
func RespawnBody(pos [3]float32, state byte) []byte {
	b := putF32(nil, pos[0])
	b = putF32(b, pos[1])
	b = putF32(b, pos[2])
	b = append(b, state)
	return putUvar64(b, 1)
}

// PlayerAttributes 是进世界时本地玩家应有的 vanilla 属性（满血满饥饿、常速）。
func PlayerAttributes() []attribute {
	const inf = float32(math.MaxFloat32)
	return []attribute{
		{"minecraft:health", 0, 20, 20, 0, 20, 20},
		{"minecraft:absorption", 0, 0, inf, 0, inf, 0},
		{"minecraft:player.hunger", 0, 20, 20, 0, 20, 20},
		{"minecraft:player.saturation", 0, 20, 20, 0, 20, 20},
		{"minecraft:player.exhaustion", 0, 0, 5, 0, 5, 0},
		{"minecraft:player.level", 0, 0, 24791, 0, 24791, 0},
		{"minecraft:player.experience", 0, 0, 1, 0, 1, 0},
		{"minecraft:movement", 0, 0.1, inf, 0, inf, 0.1},
	}
}

// SetPlayerGameTypeBody 生成 SetPlayerGameType 负载。
func SetPlayerGameTypeBody(mode int32) []byte { return putZ32(nil, mode) }

// 出生后补包 ID（对照 gophertunnel id.go 核实）。
const (
	PacketSetSpawnPosition     = 43
	PacketInventoryContent     = 49
	PacketText                 = 9
	PacketSetTime              = 10
	PacketGameRulesChanged     = 72
	PacketSetActorData         = 39
	PacketPlayerList           = 63
	PacketUpdatePlayerGameType = 151
	PacketRequestAbility       = 184
	PacketUpdateAbilities      = 187
	PacketCommandRequest       = 77
	PacketMovePlayer           = 19
	PacketRespawn              = 45
)

// MovePlayerBody 生成服务端→客户端的 MovePlayer(19) 传送负载（Mode=Teleport，
// 带 TeleportData{Cause=Command}），用于 /tp、/spawn（对照 gophertunnel move_player.go）。
func MovePlayerBody(pos [3]float32, tick uint64) []byte {
	b := putUvar64(nil, 1) // 本地玩家 runtimeID
	for _, v := range pos {
		b = putF32(b, v)
	}
	b = putF32(b, 0) // pitch
	b = putF32(b, 0) // yaw
	b = putF32(b, 0) // headYaw
	b = append(b, 2) // MoveModeTeleport
	b = append(b, 1) // OnGround
	b = putUvar64(b, 0)
	b = append(b, 1) // 有 TeleportData
	b = putZ32(b, 3) // TeleportCauseCommand
	b = putZ32(b, 0)
	return putUvar64(b, tick)
}

// MovePlayerNormalBody 生成普通移动（Mode=0 Normal，无 TeleportData）的 MovePlayer(19) 负载，
// 用于把某玩家的走动广播给其他会话。runtimeID 为该玩家的世界实体 ID。
func MovePlayerNormalBody(runtimeID uint64, pos [3]float32, onGround bool, tick uint64) []byte {
	b := putUvar64(nil, runtimeID)
	for _, v := range pos {
		b = putF32(b, v)
	}
	b = putF32(b, 0) // pitch
	b = putF32(b, 0) // yaw
	b = putF32(b, 0) // headYaw
	b = append(b, 0) // MoveModeNormal
	if onGround {
		b = append(b, 1)
	} else {
		b = append(b, 0)
	}
	b = putUvar64(b, 0) // RiddenEntityRuntimeID
	b = append(b, 0)    // 无 TeleportData
	return putUvar64(b, tick)
}

// RequestAbility 用索引枚举（Flying=9），UpdateAbilities 用位掩码（见 AbilityFlying）。
const AbilityFlyingIndex = 9

// PlayerAuthInput 的输入标志索引（稀疏列表，仅列出置位的标志）。
// 双击起飞/降落主要由这两个标志驱动，对照 dragonfly handler_player_auth_input。
const (
	InputFlagStartFlying = 42
	InputFlagStopFlying  = 43
	InputFlagCount       = 66
)

// emptyItem 追加一个空气物品实例：int16 网络ID 0、uint16 数量 0、
// varuint32 元数据 0、bool 无网络堆栈ID、varuint32 方块runtime 0、varuint32 用户数据长度 0。
func emptyItem(b []byte) []byte {
	b = putI16(b, 0)
	b = append(b, 0, 0) // uint16 数量
	b = putUvar64(b, 0) // 元数据
	b = append(b, 0)    // 无堆栈网络ID
	b = putUvar64(b, 0) // 方块 runtime ID
	b = putUvar64(b, 0) // 用户数据为空
	return b
}

// InventoryContentBody 生成 InventoryContent 负载：窗口、slots 个空槽、
// FullContainerName{0,无动态ID}、空 StorageItem。
func InventoryContentBody(windowID uint32, slots int) []byte {
	b := putUvar64(nil, uint64(windowID))
	b = putUvar64(b, uint64(slots))
	for i := 0; i < slots; i++ {
		b = emptyItem(b)
	}
	b = append(b, 0, 0) // 容器ID 0 + 无动态容器ID
	return emptyItem(b)
}

// InvSlot 是背包一个槽位的物品（ID=0 表示空）。
type InvSlot struct {
	ID    int16
	Count uint16
}

// InventoryContentItemsBody 生成带实际物品的 InventoryContent 负载（窗口+槽列表+容器+StorageItem）。
func InventoryContentItemsBody(windowID uint32, slots []InvSlot) []byte {
	b := putUvar64(nil, uint64(windowID))
	b = putUvar64(b, uint64(len(slots)))
	for _, sl := range slots {
		if sl.ID == 0 || sl.Count == 0 {
			b = emptyItem(b)
		} else {
			b = append(b, itemInstance(sl.ID, sl.Count)...)
		}
	}
	b = append(b, 0, 0)
	return emptyItem(b)
}

// SetSpawnPositionBody 生成 SetSpawnPosition 负载：玩家出生点、主世界。
func SetSpawnPositionBody(pos [3]int32) []byte {
	b := putZ32(nil, 0) // SpawnTypePlayer
	b = putBlockPos(b, pos)
	b = putZ32(b, 0) // DimensionOverworld
	return putBlockPos(b, pos)
}

// 游戏模式 ID（对照 gophertunnel set_player_game_type.go）。
const (
	GameModeSurvival  int32 = 0
	GameModeCreative  int32 = 1
	GameModeAdventure int32 = 2
	GameModeSpectator int32 = 3
)

// 能力位掩码（对照 gophertunnel ability.go，1<<iota）。
const (
	AbilityBuild            = 1 << 0
	AbilityMine             = 1 << 1
	AbilityDoorsAndSwitches = 1 << 2
	AbilityOpenContainers   = 1 << 3
	AbilityAttackPlayers    = 1 << 4
	AbilityAttackMobs       = 1 << 5
	AbilityInvulnerable     = 1 << 8
	AbilityFlying           = 1 << 9
	AbilityMayFly           = 1 << 10
	AbilityInstantBuild     = 1 << 11
	AbilityNoClip           = 1 << 17
)

// 能力层类型。
const (
	AbilityLayerTypeBase      = 1
	AbilityLayerTypeSpectator = 2
)

// ModeAbilities 按 dragonfly SendAbilities 的算法计算某游戏模式 base 层的能力值。
// flying 仅在允许飞行的模式下生效。旁观模式 base 层固定为交互位，飞行/无敌/穿墙
// 由额外的旁观层承载。
func ModeAbilities(mode int32, flying bool) uint32 {
	var a uint32
	allowsFlying := mode == GameModeCreative || mode == GameModeSpectator
	hasCollision := mode != GameModeSpectator
	takesDamage := mode == GameModeSurvival || mode == GameModeAdventure
	creativeInv := mode == GameModeCreative
	allowsEditing := mode == GameModeSurvival || mode == GameModeCreative
	allowsInteraction := mode != GameModeSpectator

	if allowsFlying {
		a |= AbilityMayFly
		if flying {
			a |= AbilityFlying
		}
	}
	if !hasCollision {
		a |= AbilityNoClip
	}
	if !takesDamage {
		a |= AbilityInvulnerable
	}
	if creativeInv {
		a |= AbilityInstantBuild
	}
	if allowsEditing {
		a |= AbilityBuild | AbilityMine
	}
	if allowsInteraction {
		a |= AbilityDoorsAndSwitches | AbilityOpenContainers | AbilityAttackPlayers | AbilityAttackMobs
	}
	if mode == GameModeSpectator {
		a = AbilityBuild | AbilityMine | AbilityDoorsAndSwitches | AbilityOpenContainers | AbilityAttackPlayers | AbilityAttackMobs
	}
	return a
}

// UpdateAbilitiesBody 生成 UpdateAbilities 负载：本地玩家、成员权限、base 层
// （全能力位集合，值由游戏模式决定）。旁观模式额外前置一个旁观层，承载
// 无敌/飞行/穿墙（对照 dragonfly spectatorAbilityLayer）。
func UpdateAbilitiesBody(uniqueID int64, mode int32, flying bool) []byte {
	b := putI64(nil, uniqueID)
	b = append(b, 1) // PermissionLevelMember
	b = append(b, 0) // CommandPermissionLevelAny

	layers := 1
	if mode == GameModeSpectator {
		layers = 2
	}
	b = putUvar32(b, uint32(layers))

	if mode == GameModeSpectator {
		b = append(b, 2, 0) // uint16 LE：旁观层
		specAbilities := uint32(AbilityBuild | AbilityMine | AbilityDoorsAndSwitches | AbilityOpenContainers |
			AbilityAttackPlayers | AbilityAttackMobs | AbilityInvulnerable | AbilityFlying | AbilityMayFly | AbilityInstantBuild | AbilityNoClip)
		specValues := uint32(AbilityInvulnerable | AbilityFlying | AbilityNoClip)
		b = binary.LittleEndian.AppendUint32(b, specAbilities)
		b = binary.LittleEndian.AppendUint32(b, specValues)
		b = putF32(b, 0) // 旁观层速度均为 0
		b = putF32(b, 0)
		b = putF32(b, 0)
	}

	b = append(b, 1, 0) // uint16 LE：base 层
	b = binary.LittleEndian.AppendUint32(b, (1<<20)-1)
	b = binary.LittleEndian.AppendUint32(b, ModeAbilities(mode, flying))
	b = putF32(b, 0.05) // 飞行速度
	b = putF32(b, 1.0)  // 垂直飞行速度
	b = putF32(b, 0.1)  // 行走速度
	return b
}

// UpdatePlayerGameTypeBody 生成 UpdatePlayerGameType 负载：设置指定玩家的游戏模式。
// GameType 为 zigzag varint32，PlayerUniqueID 为 zigzag varint64，Tick 为 varuint64。
func UpdatePlayerGameTypeBody(gameType int32, playerUniqueID int64, tick uint64) []byte {
	b := putZ32(nil, gameType)
	b = putZ64(b, playerUniqueID)
	return putUvar64(b, tick)
}

// Text 包类型与分类常量。
const (
	TextTypeChat            = 1
	TextTypeSystem          = 6
	textCategoryMessageOnly = 0
)

// TextSystemBody 生成一条系统消息（TextTypeSystem）负载，用于服务端向客户端提示。
func TextSystemBody(message string) []byte {
	b := []byte{0} // NeedsTranslation = false
	b = append(b, textCategoryMessageOnly)
	b = append(b, TextTypeSystem)
	b = putString(b, message)
	b = putString(b, "") // XUID
	b = putString(b, "") // PlatformChatID
	b = append(b, 0)     // FilteredMessage 可选字符串：不存在
	return b
}

// ParseChatMessage 从客户端 Text 负载中提取聊天消息。仅 TextTypeChat 有效，
// 负载布局：bool + uint8 分类 + uint8 类型 + String 来源名 + String 消息 + …。
func ParseChatMessage(body []byte) (string, bool) {
	if len(body) < 3 || body[2] != TextTypeChat {
		return "", false
	}
	b := body[3:]
	_, b, ok := getString(b) // SourceName
	if !ok {
		return "", false
	}
	msg, _, ok := getString(b)
	if !ok {
		return "", false
	}
	return msg, true
}

// getString 读取一个 varuint32 长度前缀字符串，返回值、剩余字节与是否成功。
func getString(b []byte) (string, []byte, bool) {
	n, c := binary.Uvarint(b)
	if c <= 0 {
		return "", nil, false
	}
	b = b[c:]
	if uint64(len(b)) < n {
		return "", nil, false
	}
	return string(b[:n]), b[n:], true
}

// SetTimeBody 生成 SetTime 负载：varint32 时间（tick）。
func SetTimeBody(time int32) []byte { return putZ32(nil, time) }

// BoolGameRule 是一条布尔游戏规则的声明。
type BoolGameRule struct {
	Name      string
	CanModify bool
	Value     bool
}

// GameRulesChangedBody 生成 GameRulesChanged 负载：varuint32 计数 + 每条
// String 名 + bool 可修改 + varuint32 类型(1=bool) + bool 值。
func GameRulesChangedBody(rules []BoolGameRule) []byte {
	b := putUvar32(nil, uint32(len(rules)))
	for _, r := range rules {
		b = putString(b, r.Name)
		if r.CanModify {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
		b = putUvar32(b, 1) // bool 类型
		if r.Value {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	}
	return b
}

// 本地玩家元数据用的实体标志位（对照 gophertunnel EntityDataFlag 序号）。
const (
	EntityDataFlagShowName       uint64 = 1 << 14
	EntityDataFlagAlwaysShowName uint64 = 1 << 15
	EntityDataFlagClimb          uint64 = 1 << 19
	EntityDataFlagBreathing      uint64 = 1 << 35
	EntityDataFlagHasCollision   uint64 = 1 << 48
	EntityDataFlagHasGravity     uint64 = 1 << 49
)

// LocalPlayerFlags 返回本地玩家应有的实体标志：名字牌 + 攀爬 + 呼吸 +
// 碰撞 + 重力。缺 HasGravity/HasCollision 会让客户端认为本地玩家不受重力、
// 不与方块碰撞——表现为取消飞行后不落地、悬停或缓慢上飘。
func LocalPlayerFlags(hasCollision bool) uint64 {
	f := EntityDataFlagShowName | EntityDataFlagAlwaysShowName |
		EntityDataFlagClimb | EntityDataFlagBreathing | EntityDataFlagHasGravity
	if hasCollision {
		f |= EntityDataFlagHasCollision
	}
	return f
}

// SetActorDataBody 生成本地玩家的 SetActorData 负载，逐项对齐 dragonfly 的
// parseEntityMetadata：0=flags、3=颜色索引、4=名字、7=氧气、8=效果色、
// 9=效果氛围、15=值、26=玩家标志、38=缩放、42=最大氧气、53=宽、54=高、
// 81=始终显示名字牌、84=计分板标签、92=标志二、129=已死亡、131=可见效果，
// 末尾空属性列表 + tick。元数据每项为 varuint32 键 + varuint32 类型 +
// uint8 旧类型 + 值（类型 0=byte、1=int16、2=int32(zigzag)、3=float32、
// 4=string、7=int64(zigzag)）。
func SetActorDataBody(runtimeID uint64, name string, hasCollision bool) []byte {
	const (
		tByte    = 0
		tInt16   = 1
		tInt32   = 2
		tFloat32 = 3
		tString  = 4
		tInt64   = 7
	)
	item := func(b []byte, key, typ uint32) []byte {
		b = putUvar32(b, key)
		b = putUvar32(b, typ)
		return append(b, byte(typ))
	}
	b := putUvar64(nil, runtimeID)
	b = putUvar32(b, 17) // 十七个元数据项

	b = item(b, 0, tInt64) // flags
	b = putZ64(b, int64(LocalPlayerFlags(hasCollision)))

	b = item(b, 3, tByte) // 颜色索引
	b = append(b, 0)

	b = item(b, 4, tString) // 名字（名字牌）
	b = putString(b, name)

	b = item(b, 7, tInt16) // 剩余氧气（300 = 15 秒）
	b = putI16(b, 300)

	b = item(b, 8, tInt32) // 效果颜色
	b = putZ32(b, 0)

	b = item(b, 9, tByte) // 效果氛围
	b = append(b, 0)

	b = item(b, 15, tInt32) // 值
	b = putZ32(b, 0)

	b = item(b, 26, tByte) // 玩家标志
	b = append(b, 0)

	b = item(b, 38, tFloat32) // 缩放
	b = putF32(b, 1)

	b = item(b, 42, tInt16) // 最大氧气
	b = putI16(b, 300)

	b = item(b, 53, tFloat32) // 碰撞箱宽
	b = putF32(b, 0.6)

	b = item(b, 54, tFloat32) // 碰撞箱高
	b = putF32(b, 1.8)

	b = item(b, 81, tByte) // 始终显示名字牌
	b = append(b, 1)

	b = item(b, 84, tString) // 计分板标签（空）
	b = putString(b, "")

	b = item(b, 92, tInt64) // 标志二
	b = putZ64(b, 0)

	b = item(b, 129, tByte) // 是否已死亡
	b = append(b, 0)

	b = item(b, 131, tInt64) // 可见效果位图（空）
	b = putZ64(b, 0)
	// 空实体属性：int 列表 0 + float 列表 0。
	b = putUvar32(b, 0)
	b = putUvar32(b, 0)
	return putUvar64(b, 0) // tick
}

// putByteSlice 追加 varuint32 长度前缀字节串。
func putByteSlice(b []byte, v []byte) []byte {
	b = putUvar32(b, uint32(len(v)))
	return append(b, v...)
}

// putBE32 追加大端 int32（用于 BEARGB 颜色）。
func putBE32(b []byte, v int32) []byte {
	return append(b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

// defaultSkin 生成一个 64x64 的空白皮肤（16384 字节），满足 Skin 校验
// （SkinData=宽*高*4，披风 0x0）。用于 PlayerList 自条目，保证结构合法。
func defaultSkin(b []byte) []byte {
	b = putString(b, "Standard_Custom")
	b = putByteSlice(b, nil) // SkinResourcePatch
	b = putI32(b, 64)        // SkinImageWidth（uint32 LE）
	b = putI32(b, 64)        // SkinImageHeight
	b = putByteSlice(b, make([]byte, 64*64*4))
	b = putUvar32(b, 0)                 // Animations
	b = putI32(b, 0)                    // CapeImageWidth
	b = putI32(b, 0)                    // CapeImageHeight
	b = putByteSlice(b, nil)            // CapeData
	b = putByteSlice(b, nil)            // SkinGeometry
	b = putByteSlice(b, nil)            // GeometryDataEngineVersion
	b = putByteSlice(b, nil)            // AnimationData
	b = putString(b, "")                // CapeID
	b = putString(b, "Standard_Custom") // FullID
	b = append(b, 0)                    // ArmSize
	b = putBE32(b, 0)                   // SkinColour
	b = putUvar32(b, 0)                 // PersonaPieces
	b = putUvar32(b, 0)                 // PieceTintColours
	b = append(b, 0)                    // PremiumSkin
	b = append(b, 0)                    // PersonaSkin
	b = append(b, 0)                    // PersonaCapeOnClassicSkin
	b = append(b, 1)                    // PrimaryUser
	b = append(b, 0)                    // OverrideAppearance
	b = putString(b, "true")            // Trusted
	b = putString(b, "")                // ProfileHash
	return b
}

// PlayerListBody 生成 PlayerList 负载：单个 add 条目（本地玩家），含空白皮肤。
// 布局对照 gophertunnel PlayerListEntry：action + UUID + varint64 + 名字/XUID/
// PlayFabID/PlatformChatID + int32 平台 + Skin + 3 bool + BEARGB。
func PlayerListBody(uuid [16]byte, uniqueID int64, username, xuid string, buildPlatform int32) []byte {
	b := putUvar32(nil, 1) // 一个条目
	b = putUvar32(b, 1)    // variant=1（add）
	b = append(b, 0)       // legacyAction=0（add）
	b = append(b, uuid[:]...)
	b = putZ64(b, uniqueID)
	b = putString(b, username)
	b = putString(b, xuid)
	b = putString(b, "") // PlayFabID
	b = putString(b, "") // PlatformChatID
	b = putI32(b, buildPlatform)
	b = defaultSkin(b)
	b = append(b, 0)  // Teacher
	b = append(b, 0)  // Host
	b = append(b, 0)  // SubClient
	b = putBE32(b, 0) // PlayerColour
	return b
}

// gameRuleBool 生成一条 bool 型游戏规则：名称 + 可被玩家修改(bool) + 类型 1 + 值(bool)。
func gameRuleBool(name string, v bool) []byte {
	b := wire.PutString(nil, name)
	b = append(b, 0, 1)
	if v {
		return append(b, 1)
	}
	return append(b, 0)
}
