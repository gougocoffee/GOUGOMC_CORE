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

// 平坦世界用到的方块运行时 ID：vanilla 方块状态表（23960 项）里的下标，
// 协议 2225 客户端内置同一张表，网络调色板直接引用这些下标。
const (
	BlockAir     uint32 = 18894
	BlockStone   uint32 = 3317
	BlockDirt    uint32 = 14825
	BlockGrass   uint32 = 16313
	BlockBedrock uint32 = 19770
)

// BiomePlains 是 plains 的 vanilla 生物群系 ID。
const BiomePlains uint32 = 1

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
func StartGameBody(worldName string, spawn [3]int32, eye [3]float32) []byte {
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
	b = putI16(b, 0) // SpawnBiomeType
	b = wire.PutString(b, "plains")
	b = putZ32(b, 0) // Dimension: 超世界
	b = putZ32(b, 2) // Generator: 平坦
	b = putZ32(b, 1) // WorldGameMode: 创造
	b = append(b, 0) // Hardcore
	b = putZ32(b, 0) // Difficulty: 和平
	b = putBlockPos(b, spawn)
	b = append(b, 1)         // AchievementsDisabled
	b = putZ32(b, 0)         // EditorWorldType
	b = append(b, 0, 0)      // CreatedInEditor, ExportedFromEditor
	b = append(b, 0)         // EditorLevelMigrationVersion
	b = putZ32(b, -1)        // DayCycleLockTime: 不锁定
	b = wire.PutUint32(b, 0) // EducationEditionOffer
	b = append(b, 0)         // EducationFeaturesEnabled
	b = wire.PutString(b, "")
	b = putF32(b, 0)                         // RainLevel
	b = putF32(b, 0)                         // LightningLevel
	b = append(b, 0)                         // ConfirmedPlatformLockedContent
	b = append(b, 1)                         // MultiPlayerGame
	b = append(b, 0)                         // LANBroadcastEnabled
	b = putZ32(b, 0)                         // XBLBroadcastMode
	b = putZ32(b, 0)                         // PlatformBroadcastMode
	b = append(b, 1)                         // CommandsEnabled
	b = append(b, 0)                         // TexturePackRequired
	b = wire.PutUint32(b, 0)                 // GameRules: 空
	b = putI32(b, 0)                         // Experiments: 空（定长 uint32 计数）
	b = append(b, 0)                         // ExperimentsPreviouslyToggled
	b = append(b, 0)                         // BonusChestEnabled
	b = append(b, 0)                         // StartWithMapEnabled
	b = append(b, 1)                         // PlayerPermissions: 成员
	b = putI32(b, 4)                         // ServerChunkTickRadius
	b = append(b, 0, 0, 0, 0, 0, 0, 0, 0, 0) // 九个锁定/模板/Persona 布尔
	b = append(b, 0)                         // EmoteChatMuted
	b = wire.PutString(b, CurrentVersion)
	b = putI32(b, 0) // LimitedWorldWidth
	b = putI32(b, 0) // LimitedWorldDepth
	b = append(b, 1) // NewNether
	b = wire.PutString(b, "")
	b = wire.PutString(b, "") // EducationSharedResourceURI
	b = append(b, 0)          // ForceExperimentalGameplay: 无
	b = append(b, 0)          // ChatRestrictionLevel
	b = append(b, 0)          // DisablePlayerInteractions
	b = putZ32(b, 0)          // ServerEditorConnectionPolicy
	b = append(b, 0)          // AllowAnonymousBlockDropsInEditorWorlds
	b = wire.PutString(b, "gougomc-core")
	b = wire.PutString(b, worldName)
	b = wire.PutString(b, "")                                     // TemplateContentIdentity
	b = append(b, 0)                                              // Trial
	b = putZ32(b, 0)                                              // PlayerMovementSettings.RewindHistorySize
	b = append(b, 0)                                              // ServerAuthoritativeBlockBreaking
	b = putI64(b, 0)                                              // Time
	b = putZ32(b, 0)                                              // EnchantmentSeed
	b = wire.PutUint32(b, 0)                                      // Blocks: 无自定义方块
	b = wire.PutString(b, "515bdb57-283b-3ef0-baa4-b6951e83398e") // MultiPlayerCorrelationID
	b = append(b, 1)                                              // ServerAuthoritativeInventory
	b = wire.PutString(b, CurrentVersion)
	b = append(b, emptyNBT...)                        // PropertyData
	b = putU64(b, 0)                                  // ServerBlockStateChecksum: 0 表示不校验
	b = append(b, make([]byte, 16)...)                // WorldTemplateID
	b = append(b, 0)                                  // ClientSideGeneration
	b = append(b, 0)                                  // UseBlockNetworkIDHashes
	b = append(b, 1)                                  // ServerAuthoritativeSound
	b = append(b, 0)                                  // ServerJoinInformation: 无
	b = wire.PutString(b, "gougomc-core")             // ServerID
	b = wire.PutString(b, "")                         // ScenarioID
	b = wire.PutString(b, "gougomc-superflat-0.12.0") // WorldID：变化以失效客户端旧世界缓存
	b = wire.PutString(b, "")                         // OwnerID
	return b
}

// BiomeDefinitionListBody 只声明 plains 一个群系：区块里的群系调色板引用 ID 1。
func BiomeDefinitionListBody() []byte {
	b := wire.PutUint32(nil, 1)
	b = putI16(b, 0) // NameIndex: StringList[0]
	b = putI16(b, int16(BiomePlains))
	b = putF32(b, 0.8)      // Temperature
	b = putF32(b, 0.4)      // Downfall
	b = putF32(b, 0)        // FoliageSnow
	b = putF32(b, 0.125)    // Depth
	b = putF32(b, 0.05)     // Scale
	b = putI32(b, 0x3f76e4) // MapWaterColour
	b = append(b, 1)        // Rain
	b = append(b, 0)        // Tags: 无
	b = append(b, 0)        // ChunkGeneration: 无
	b = wire.PutUint32(b, 1)
	b = wire.PutString(b, "plains")
	return b
}

// paletteBits 返回调色板占用的位数，规则与 vanilla 一致：1,2,3,4,5,6,8,16。
func paletteBits(n int) int {
	for _, s := range []int{1, 2, 3, 4, 5, 6, 8, 16} {
		if n <= 1<<s {
			return s
		}
	}
	return 16
}

// encodeStorage 编码一个 4096 格的调色板存储（network 版）：
// 头字节 = 位数<<1|1；单_entry 调色板用 0 位均匀存储（头字节 0x01，无索引字）。
// 索引按 x|z<<4|y<<8 顺序、每字 32/位数 个（不整除时末尾补一个空字）。
func encodeStorage(palette []uint32, at func(x, y, z int) int) []byte {
	bits := paletteBits(len(palette))
	if len(palette) == 1 {
		b := []byte{0x01}
		return putZ32(b, int32(palette[0]))
	}
	perWord := 32 / bits
	words := 4096 / perWord
	if 32%bits != 0 {
		words++
	}
	b := make([]byte, 0, 1+words*4+16)
	b = append(b, byte(bits<<1|1))
	for w := 0; w < words; w++ {
		var word uint32
		for k := 0; k < perWord; k++ {
			i := w*perWord + k
			if i >= 4096 {
				break
			}
			x, z, y := i&15, (i>>4)&15, i>>8
			word |= uint32(at(x, y, z)) << (k * bits)
		}
		b = binary.LittleEndian.AppendUint32(b, word)
	}
	b = putZ32(b, int32(len(palette)))
	for _, v := range palette {
		b = putZ32(b, int32(v))
	}
	return b
}

// FlatChunkPayload 生成超平坦（superflat）区块负载，对照 dragonfly 默认预设
// [草, 泥土, 泥土, 基岩]（末元素为最底层），放在维度最底部：绝对 Y-64 基岩、
// -63/-62 泥土、-61 草，其余空气。即地形在数组索引 0（绝对 Y-64..-49）子 chunk。
// OverworldSubChunks 是主世界竖直范围的子 chunk 数：[-64,320) 共 384 格 / 16 = 24。
// 客户端按整个维度高度读取群系存储（与 SubChunkCount 无关），少发会在渲染时越界崩溃。
const OverworldSubChunks = 24

// FlatChunkPayload 生成主世界超平坦区块负载：24 个子 chunk（版本 9，Y 索引为绝对坐标
// arrayIndex-4），地形放在数组索引 0（绝对 Y-64..-61），其余为空；随后 24 个群系存储
// （全 plains），末尾 1 字节边界方块计数 0。
func FlatChunkPayload() []byte {
	palette := []uint32{BlockBedrock, BlockDirt, BlockGrass, BlockAir}
	b := make([]byte, 0, 4096)
	for i := 0; i < OverworldSubChunks; i++ {
		yIndex := byte(i - 4) // 绝对子 chunk 坐标：-64>>4 = -4
		if i == 0 {
			b = append(b, 9, 1, yIndex) // 版本 9、一层存储
			b = append(b, encodeStorage(palette, func(x, y, z int) int {
				switch y {
				case 0:
					return 0 // 基岩
				case 1, 2:
					return 1 // 泥土
				case 3:
					return 2 // 草
				}
				return 3 // 空气
			})...)
		} else {
			b = append(b, 9, 0, yIndex) // 版本 9、零层（全空气）
		}
	}
	for i := 0; i < OverworldSubChunks; i++ {
		b = append(b, encodeStorage([]uint32{BiomePlains}, nil)...)
	}
	return append(b, 0)
}

// LevelChunkBody 生成 LevelChunk 负载：全量子 chunk、不开 blob 缓存。
func LevelChunkBody(x, z int32, subCount uint32, payload []byte) []byte {
	b := putZ32(nil, x)
	b = putZ32(b, z)
	b = putZ32(b, 0) // Dimension
	b = wire.PutUint32(b, subCount)
	b = append(b, 0)         // SubChunkLimit: 无
	b = append(b, 0)         // CacheEnabled
	b = wire.PutUint32(b, 0) // BlobHashes
	b = wire.PutBytes(b, payload)
	return append(b, 0) // ClientBiomeUpdate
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
)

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

// SetActorDataBody 生成本地玩家的 SetActorData 负载：runtimeID + 元数据
// （0=flags int64、4=名字 string）+ 空属性 + tick。元数据每项为
// varuint32 键 + varuint32 类型 + uint8 旧类型 + 值（对照 gophertunnel EntityMetadata）。
func SetActorDataBody(runtimeID uint64, name string) []byte {
	b := putUvar64(nil, runtimeID)
	b = putUvar32(b, 2) // 两个元数据项
	// 键 0：flags（int64=7）。
	b = putUvar32(b, 0)
	b = putUvar32(b, 7)
	b = append(b, 7)
	b = putZ64(b, 0)
	// 键 4：名字（string=4）。
	b = putUvar32(b, 4)
	b = putUvar32(b, 4)
	b = append(b, 4)
	b = putString(b, name)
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
