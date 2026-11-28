package server

import (
	"encoding/hex"
	"fmt"
	"strings"

	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

// playStatusPlayerSpawn 是 PlayStatus 的「玩家出生」状态。
const playStatusPlayerSpawn int32 = 3

// enterWorld 走资源包协商之后的进世界流程：生物群系表、StartGame、
// 视距协商、区块下发，等客户端宣告本地玩家初始化后报出生。
func (s *Session) enterWorld() error {
	// 默认创造模式，便于验证飞行与即建。
	s.storeGameMode(1)
	s.health = 20
	s.nextEntity = 100
	s.inventory = make([]protocol.InvSlot, 36)
	// 注册表前置：物品、实体标识、创造栏、配方、纹饰、已解锁配方、命令表。
	// 客户端缺实体标识表就无法生成本地玩家（Boat 断开）。
	registries := []struct {
		id   uint32
		body []byte
	}{
		{protocol.PacketItemRegistry, protocol.ItemRegistryBody()},
		{protocol.PacketAvailableActorIdentifiers, protocol.ActorIdentifiersBody()},
		{protocol.PacketCreativeContent, protocol.CreativeContentBody()},
		{protocol.PacketCraftingData, protocol.CraftingDataBody()},
		{protocol.PacketTrimData, protocol.TrimDataBody()},
		{protocol.PacketUnlockedRecipes, protocol.UnlockedRecipesBody()},
		{protocol.PacketAvailableCommands, protocol.AvailableCommandsBody()},
		{protocol.PacketFeatureRegistry, protocol.FeatureRegistryBody()},
		{protocol.PacketCurrentStructureFeature, protocol.CurrentStructureFeatureBody()},
	}
	for _, r := range registries {
		if err := s.send(r.id, r.body); err != nil {
			return fmt.Errorf("进世界: 发送注册表 %d: %w", r.id, err)
		}
	}
	if err := s.send(protocol.PacketBiomeDefinitionList, protocol.BiomeDefinitionListBody()); err != nil {
		return fmt.Errorf("进世界: 发送群系表: %w", err)
	}
	// 结构数据与体素形状必须在 StartGame 之前到达。
	if err := s.send(protocol.PacketJigsawStructureData, protocol.JigsawStructureBody()); err != nil {
		return fmt.Errorf("进世界: 发送拼图结构数据: %w", err)
	}
	if err := s.send(protocol.PacketVoxelShapes, protocol.VoxelShapesBody()); err != nil {
		return fmt.Errorf("进世界: 发送体素形状: %w", err)
	}
	spawn := s.world.Spawn()
	generator := int32(1) // 无限世界（加载已有存档）
	if s.world.IsNew() {
		generator = 2 // 平坦（新建世界）
	}
	// 出生眼高 = 脚底 + 1.62（对照 dragonfly PlayerPosition），少 1.62 会让客户端
	// 持续上移修正相机高度（真机表现为取消飞行后缓慢上升）。
	eye := [3]float32{float32(spawn[0]) + 0.5, float32(spawn[1]) + 1.62, float32(spawn[2]) + 0.5}
	if err := s.send(protocol.PacketStartGame, protocol.StartGameBody(s.world.Name(), s.world.WorldID(), spawn, eye, generator)); err != nil {
		return fmt.Errorf("进世界: 发送 StartGame: %w", err)
	}
	for {
		id, body, err := s.next()
		if err != nil {
			return err
		}
		switch id {
		case packetDisconnect:
			reason, message := parseDisconnect(body)
			return fmt.Errorf("进世界: 客户端断开（原因 %d）%s", reason, message)
		case protocol.PacketRequestChunkRadius:
			radius, err := parseChunkRadius(body)
			if err != nil {
				return fmt.Errorf("进世界: 读视距请求: %w", err)
			}
			// 真机实测：客户端按自己的滑块只请求 5 格，服务端就只铺 5 格（80 格方块），
			// 于是视界尽头会出现"几何覆盖边界"和雾气边界对不上的大块天空，看着就是区块
			// 缺了一大片。这里给个下限 12 格：ChunkRadiusUpdated 回大于请求值时客户端
			// 会照这个值扩渲染距离，几何覆盖就能盖住雾。上限 16 防止铺得太狠。
			granted := radius
			if granted < 12 {
				granted = 12
			}
			if granted > 16 {
				granted = 16
			}
			if err := s.send(protocol.PacketChunkRadiusUpdated, wire.PutZigzag32(nil, int32(granted))); err != nil {
				return fmt.Errorf("进世界: 发送视距: %w", err)
			}
			s.viewRadius = granted
			s.sentChunks = map[[2]int32]bool{}
			if err := s.send(protocol.PacketNetworkChunkPublisherUpdate, protocol.ChunkPublisherBody(spawn, granted<<4)); err != nil {
				return fmt.Errorf("进世界: 发送区块发布范围: %w", err)
			}
			// 出生状态必须在区块之前发出：客户端收到它才肯完成本地玩家初始化，
			// 之后才会回 SetLocalPlayerAsInitialised。顺序反了会互等死锁。
			if err := s.send(packetPlayStatus, beInt32(playStatusPlayerSpawn)); err != nil {
				return fmt.Errorf("进世界: 发送出生状态: %w", err)
			}
			if err := s.send(protocol.PacketUpdateAttributes, protocol.UpdateAttributesBody(protocol.PlayerAttributes())); err != nil {
				return fmt.Errorf("进世界: 发送玩家属性: %w", err)
			}
			if err := s.send(protocol.PacketSetPlayerGameType, protocol.SetPlayerGameTypeBody(s.gameMode)); err != nil {
				return fmt.Errorf("进世界: 发送游戏模式: %w", err)
			}
			if err := s.send(protocol.PacketUpdateAbilities, protocol.UpdateAbilitiesBody(1, s.gameMode, false)); err != nil {
				return fmt.Errorf("进世界: 发送能力: %w", err)
			}
			if err := s.send(protocol.PacketText, protocol.TextSystemBody("当前为创造模式，双击跳跃可飞行。输入 /gamemode <生存|创造|冒险|旁观> 切换模式。")); err != nil {
				return fmt.Errorf("进世界: 发送模式提示: %w", err)
			}
			if err := s.send(protocol.PacketSetSpawnPosition, protocol.SetSpawnPositionBody(spawn)); err != nil {
				return fmt.Errorf("进世界: 发送出生点: %w", err)
			}
			// 物品栏四个窗口都要同步，客户端出生后立即渲染快捷栏，缺了会崩。
			for _, inv := range []struct {
				window uint32
				slots  int
			}{{0, 36}, {124, 54}, {119, 1}, {120, 4}} {
				if err := s.send(protocol.PacketInventoryContent, protocol.InventoryContentBody(inv.window, inv.slots)); err != nil {
					return fmt.Errorf("进世界: 发送物品栏 %d: %w", inv.window, err)
				}
			}
			// 世界状态：白天、关闭火焰/天气/破坏规则，保持出生体验稳定。
			if err := s.send(protocol.PacketSetTime, protocol.SetTimeBody(6000)); err != nil {
				return fmt.Errorf("进世界: 发送时间: %w", err)
			}
			if err := s.send(protocol.PacketGameRulesChanged, protocol.GameRulesChangedBody([]protocol.BoolGameRule{
				{Name: "dodaylightcycle", Value: true},
				{Name: "doweathercycle", Value: false},
				{Name: "dofiretick", Value: false},
				{Name: "mobgriefing", Value: false},
				{Name: "keepinventory", Value: true},
			})); err != nil {
				return fmt.Errorf("进世界: 发送游戏规则: %w", err)
			}
			// 本地玩家元数据：名字牌。
			// 注意：PlayerList(63) 含皮肤的编码与 1.26.60 客户端不符（invalid enum value），
			// 暂不下发，单人服务端本地玩家仍用自身皮肤渲染。待单独核对皮肤结构后再补。
			if err := s.send(protocol.PacketSetActorData, protocol.SetActorDataBody(1, s.Identity.DisplayName, s.gameMode != protocol.GameModeSpectator)); err != nil {
				return fmt.Errorf("进世界: 发送玩家元数据: %w", err)
			}
			// 这里刻意不下发任何区块：客户端此刻还停在"生成世界"加载屏，收到的区块
			// 只会在本地建一条"已有记录"，等真正进世界后同一区块再发一次会被当作
			// 重复包跳过、网格永远不建，出生点周围就成了永久空洞。区块统一等
			// SetLocalPlayerAsInitialised 之后由 playWorld 由近及远滴灌。
			s.lastCenter = [2]int32{spawn[0] >> 4, spawn[2] >> 4}
			s.logf("%s 进世界流程完成，视距 %d，区块等初始化后再铺", s.remote, radius)
		case protocol.PacketSetLocalPlayerAsInitialised:
			s.logf("%s 进入世界（本地玩家已初始化）", s.remote)
			// 客户端到这一刻才真正开始接收区块。清空"已下发"记录，让 playWorld
			// 立刻按视距重新铺一遍，避免出生点那 3×3 因抢跑而永久留洞。
			s.sentChunks = map[[2]int32]bool{}
			return nil
		case protocol.PacketClientCacheStatus:
			s.handleClientCacheStatus(body)
		case protocol.PacketSubChunkRequest:
			// 客户端在 SetLocalPlayerAsInitialised 之前就会请求第一批子区块；
			// 这些请求不能丢，否则除出生点外的区块会永久等待、地面不铺开。
			if err := s.handleSubChunkRequest(body); err != nil {
				return fmt.Errorf("进世界: 应答子区块请求: %w", err)
			}
		case protocol.PacketClientCacheBlobStatus:
			// 同理，早期 blob 缺失必须立即补发，不能等到进入游戏循环。
			if err := s.handleClientCacheBlobStatus(body); err != nil {
				return fmt.Errorf("进世界: 应答缓存缺失: %w", err)
			}
		default:
			s.logf("%s 进世界阶段收到包 id=%d，忽略", s.remote, id)
		}
	}
}

// parseUUID 把带连字符的 UUID 字符串解析为 16 字节；失败时返回全零。
// parseChunkRadius 解析 RequestChunkRadius 的半径。半径是 zigzag 变长整数
// （客户端默认 5，原始字节 0x0A）。按无符号变长整数解析会读成 10，内部视距
// 翻倍，发布范围随之变成 160 格，而客户端实际只持有 5 区块（80 格）的方块，
// 80 格外全是虚空——就是"地面不铺开 / 楔形草地"的真因。
func parseChunkRadius(body []byte) (uint32, error) {
	radius, _, err := wire.Zigzag32(body)
	if err != nil {
		return 0, err
	}
	if radius < 4 {
		radius = 4
	}
	if radius > 16 {
		radius = 16
	}
	return uint32(radius), nil
}

func parseUUID(s string) [16]byte {
	var out [16]byte
	raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err == nil && len(raw) == 16 {
		copy(out[:], raw)
	}
	return out
}
