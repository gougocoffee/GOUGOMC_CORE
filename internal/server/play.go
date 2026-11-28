package server

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"

	"gougomc/core/internal/protocol"
	"gougomc/core/internal/world"
)

// useBlobCache 决定是否走客户端 blob 缓存（dragonfly 的 sendBlobHashes 路径）。
// 关掉时走 dragonfly 的经典路径 sendNetworkChunk：LevelChunk 只带群系、CacheEnabled=false，
// 子区块应答把负载整段内联进 SubChunkEntry，完全不依赖客户端的持久缓存。
// 真机实证（2026-11-29 00:29 会话）：开缓存时客户端对我们每个子区块哈希都回"已持有"
// （BlobStatus 缺失=0、命中 12/8/7…，共 279 个包），于是它根本不来索取子区块——714 列
// 只发了 228 个 175 请求，其余列永远没有方块数据，出生点周围就是一圈洞。超平坦世界里
// 每列子区块负载完全相同、哈希也就完全相同，客户端持久缓存里那条记录一旦残留就会
// 但缓存路径的整体观感明显更好（整片地面出现，只剩玩家身边一圈洞），而关缓存后
// 客户端虽然对每列都发索取、我们也都回了，画面却整片消失——说明客户端只认它自己
// 的缓存/哈希语义。故保留缓存路径，并用在途背压把"发了但客户端还没索取"的列压到
// dragonfly 同款的 8 列以内。
const useBlobCache = true

// packetPlayerAuthInput 是客户端每 tick 上报的移动/输入包。
const packetPlayerAuthInput = 144

// packetText 是聊天/系统消息包（客户端聊天命令由此进入）。
const packetText = 9

// chunksPerTick 限制每个输入包最多补发的区块数，避免一次性灌满可靠通道。
const chunksPerTick = 4

// chunkStreamPadding 是补发区块时在协商视距外多铺的环数。
const chunkStreamPadding int32 = 0

// sendChunk 下发一个区块。统一走全量内联 LevelChunk（SubChunkCount=24 + 全部子区块
// + 群系）。真机实证：blob 缓存路径在部分客户端上只渲染出生点（缓存数据握手不可靠），
// 而全量内联在所有已测客户端上都能铺满视距，故忽略 ClientCacheStatus 一律内联。
// 缓存客户端若仍发 SubChunkRequest，由 handleSubChunkRequest 兜底。
func (s *Session) sendChunk(cx, cz int32) error {
	key := [2]int32{cx, cz}
	if s.sentChunks[key] {
		return nil
	}
	// 全量内联已经被真机证伪（地面只有零星几块、其余永久空洞），改回 dragonfly 的
	// 子区块请求路径（session/chunk.go：subChunkRequests=true）：
	//   - 开了 blob 缓存 → sendBlobHashes：SubChunkCount=0、SubChunkLimit=最高填充子区块
	//     计数、CacheEnabled=true、BlobHashes=[群系哈希]、RawPayload=[0]
	//   - 没开缓存 → sendNetworkChunk：SubChunkCount=0、SubChunkLimit 同上、
	//     RawPayload=群系+[0]
	// 两者方块数据都不随 58 下发，等客户端发 SubChunkRequest(175) 再按偏移回 SubChunk(174)。
	// 这条路径每列区块都有客户端来索取，交付是否成功可见可查，不会像内联那样"发了但没生效"。
	// 回到真机上观感最好的一次：58 直接带 24 个子区块全量负载（CacheEnabled=false），
	// 客户端不必再发 SubChunkRequest。请求路径在真机上反复出现"数据都发了却不渲染"，
	// 而全量内联时地面基本连片。
	payload := s.world.NetworkPayload(cx, cz)
	payload = append(payload, 0) // 边界方块计数
	body := protocol.LevelChunkBody(cx, cz, uint32(world.SubChunkCount), payload)
	if err := s.send(protocol.PacketLevelChunk, body); err != nil {
		return err
	}
	s.sentChunks[key] = true
	s.outstanding++
	return nil
}

// sendChunkForce 无视 sentChunks 去重，强制发一次该列区块。
func (s *Session) sendChunkForce(cx, cz int32) error {
	sent := s.sentChunks[[2]int32{cx, cz}]
	delete(s.sentChunks, [2]int32{cx, cz})
	err := s.sendChunk(cx, cz)
	if sent {
		s.sentChunks[[2]int32{cx, cz}] = true
	}
	return err
}

// handleSubChunkRequest 响应客户端的子区块请求：按偏移逐个子区块回 SubChunk(174)，
// 内联子区块网络数据 + 高度图（不开 blob 缓存）。
func (s *Session) handleSubChunkRequest(body []byte) error {
	req, ok := protocol.ParseSubChunkRequest(body)
	if !ok {
		s.logf("%s SubChunkRequest 解析失败 len=%d", s.remote, len(body))
		return nil
	}
	minY, maxY := int8(127), int8(-128)
	for _, off := range req.Offsets {
		if off[1] < minY {
			minY = off[1]
		}
		if off[1] > maxY {
			maxY = off[1]
		}
	}
	s.chunkMu.Lock()
	if s.reqCols == nil {
		s.reqCols = map[[2]int32]bool{}
	}
	for _, off := range req.Offsets {
		col := [2]int32{req.Center[0] + int32(off[0]), req.Center[2] + int32(off[2])}
		if !s.reqCols[col] {
			s.reqCols[col] = true
			if s.outstanding > 0 {
				s.outstanding--
			}
		}
	}
	if len(s.reqCols) >= 20 && len(s.reqCols)%20 == 0 {
		s.logf("%s 交付核对：已发 %d 列，客户端索取过 %d 列，差额 %d 列", s.remote,
			len(s.sentChunks), len(s.reqCols), len(s.sentChunks)-len(s.reqCols))
	}
	s.chunkMu.Unlock()
	entries := make([]protocol.SubChunkEntry, 0, len(req.Offsets))
	for _, off := range req.Offsets {
		cx := req.Center[0] + int32(off[0])
		cz := req.Center[2] + int32(off[2])
		ind := int(req.Center[1]) + int(off[1]) - (world.MinY >> 4)
		if ind < 0 || ind >= world.SubChunkCount {
			entries = append(entries, protocol.SubChunkEntry{Offset: off, Result: protocol.SubChunkResultIndexOutOfBounds})
			continue
		}
		entries = append(entries, s.buildSubChunkEntry(cx, cz, ind, off, useBlobCache && s.clientCache))
	}
	s.logf("%s SubChunk 应答 中心=%v 条目=%d", s.remote, req.Center, len(entries))
	// 缓存模式跟随客户端 ClientCacheStatus：开缓存时带 BlobHash（dragonfly 同款），否则内联。
	return s.send(protocol.PacketSubChunk, protocol.SubChunkBody(req.Dimension, req.Center, useBlobCache && s.clientCache, entries))
}

// buildSubChunkEntry 构建一个子区块响应条目（useCache 为 true 时带 BlobHash，否则内联负载）。
func (s *Session) buildSubChunkEntry(cx, cz int32, ind int, off [3]int8, useCache bool) protocol.SubChunkEntry {
	payload, hasData := s.world.SubChunkPayload(cx, cz, ind)
	hmType, hm := s.world.HeightMap(cx, cz, ind)
	e := protocol.SubChunkEntry{
		Offset:              off,
		HeightMapType:       hmType,
		RenderHeightMapType: hmType,
	}
	if hmType == protocol.HeightMapHasData {
		hd := hm
		e.HeightMapData = &hd
		e.RenderHeightMapData = &hd
	}
	if hasData {
		e.Result = protocol.SubChunkResultSuccess
		if useCache {
			h := hashBlob(payload)
			s.trackBlob(h, payload)
			e.BlobHash = &h
			// 对照 dragonfly：缓存模式下 RawPayload 仍"置位但为空"（仅承载方块实体 NBT），
			// 协议层 Optional<ByteSlice> 的 has 标志必须为 1。
			e.Payload = []byte{}
		} else {
			e.Payload = payload
		}
	} else {
		e.Result = protocol.SubChunkResultSuccessAllAir
	}
	return e
}

// sendChunkSubChunks 主动下发一个区块的全部 24 个子区块映射（保留的兜底路径，当前未被调用）。
func (s *Session) sendChunkSubChunks(cx, cz int32) error {
	center := [3]int32{cx, int32(world.MinY >> 4), cz} // 绝对子区块 Y 起点 -4
	entries := make([]protocol.SubChunkEntry, 0, world.SubChunkCount)
	for i := 0; i < world.SubChunkCount; i++ {
		entries = append(entries, s.buildSubChunkEntry(cx, cz, i, [3]int8{0, int8(i), 0}, false))
	}
	return s.send(protocol.PacketSubChunk, protocol.SubChunkBody(0, center, false, entries))
}

// playWorld 是进世界后的持续游戏循环：追踪玩家位置、按视距流式补发区块。
func (s *Session) playWorld() error {
	s.announcePresence()
	defer s.broadcastDeparture()
	// 玩家真正进入世界之后，按视距由近及远"滴灌"补发区块（每个输入包最多 4 列，对照
	// dragonfly 每 tick 4 列）。不再一次性爆发下整片视距：真机实证一次灌几百列时客户端
	// 会长时间停在"区块仍在加载"，并出现成片/成条的缺口。
	spawn := s.world.Spawn()
	s.lastCenter = [2]int32{spawn[0] >> 4, spawn[2] >> 4}
	s.curPos = [3]int32{spawn[0], spawn[1], spawn[2]}
	s.pumpDone = make(chan struct{})
	go s.chunkPump()
	defer close(s.pumpDone)
	// 飞行切换后的短时 y 坐标跟踪：用于定位“取消飞行仍缓慢上升”。
	var traceYUntil time.Time

	for {
		id, body, err := s.next()
		if err != nil {
			return err
		}
		if id != packetPlayerAuthInput {
			s.logf("%s 包 id=%d len=%d", s.remote, id, len(body))
		}
		switch id {
		case packetDisconnect:
			return nil
		case packetRespawn:
			// 客户端重生确认：服务端已在死亡时自动重生，这里仅确认。
			continue
		case packetPlayerAuthInput:
			if len(body) < 20 {
				continue
			}
			x := math.Float32frombits(binary.LittleEndian.Uint32(body[8:12]))
			y := math.Float32frombits(binary.LittleEndian.Uint32(body[12:16]))
			z := math.Float32frombits(binary.LittleEndian.Uint32(body[16:20]))
			if !traceYUntil.IsZero() && time.Now().Before(traceYUntil) {
				flags := inputFlags(body)
				mode, play, deltaY := authInputTail(body, flags)
				s.logf("%s Y跟踪 flying=%v y=%.3f Δy=%.4f 输入=%d 游玩=%d 标志=%v",
					s.remote, s.flying, y, deltaY, mode, play, flags)
			}
			s.setPos([3]float32{x, y, z})
			s.broadcastMove([3]float32{x, y, z})
			s.tryPickup([3]float32{x, y, z})
			// 区块补发交给独立的 20Hz 区块泵（对照 dragonfly background ticker），这里只
			// 更新位置。实测靠输入包驱动会在客户端不发送输入时整条流停摆。
			s.chunkMu.Lock()
			s.curPos = [3]int32{int32(math.Floor(float64(x))), int32(math.Floor(float64(y))), int32(math.Floor(float64(z)))}
			s.chunkMu.Unlock()
			s.tickSurvival(y)
			// 双击起飞/降落主要由输入标志驱动（对照 dragonfly）。
			for _, f := range inputFlags(body) {
				switch f {
				case protocol.InputFlagStartFlying:
					s.logf("%s 标志 StartFlying y=%.3f", s.remote, y)
					if err := s.setFlying(true); err != nil {
						return err
					}
					traceYUntil = time.Now().Add(4 * time.Second)
				case protocol.InputFlagStopFlying:
					s.logf("%s 标志 StopFlying y=%.3f", s.remote, y)
					if err := s.setFlying(false); err != nil {
						return err
					}
					traceYUntil = time.Now().Add(4 * time.Second)
				}
			}
		case protocol.PacketRequestAbility:
			if err := s.handleRequestAbility(body); err != nil {
				return err
			}
		case packetText:
			if err := s.handleText(body); err != nil {
				return err
			}
		case protocol.PacketCommandRequest:
			if err := s.handleCommandRequest(body); err != nil {
				return err
			}
		case protocol.PacketItemStackRequest:
			if err := s.handleItemStackRequest(body); err != nil {
				return err
			}
		case protocol.PacketInventoryTransaction:
			if err := s.handleInventoryTransaction(body); err != nil {
				return err
			}
		case protocol.PacketSubChunkRequest:
			if err := s.handleSubChunkRequest(body); err != nil {
				return err
			}
		case protocol.PacketClientCacheStatus:
			s.handleClientCacheStatus(body)
		case protocol.PacketClientCacheBlobStatus:
			if err := s.handleClientCacheBlobStatus(body); err != nil {
				return err
			}
		default:
			s.logf("%s 未处理包 id=%d len=%d", s.remote, id, len(body))
		}
	}
}

// handleText 处理客户端聊天消息。以 / 开头的视为命令，分发到 handleCommand。
func (s *Session) handleText(body []byte) error {
	msg, ok := protocol.ParseChatMessage(body)
	s.logf("%s 收到文本 ok=%v msg=%q", s.remote, ok, msg)
	if !ok || msg == "" {
		return nil
	}
	if !strings.HasPrefix(msg, "/") {
		// 普通聊天：回显给自己并广播给其他在线会话（多人共享聊天）。
		line := "<" + s.Identity.DisplayName + "> " + msg
		if err := s.send(protocol.PacketText, protocol.TextSystemBody(line)); err != nil {
			return err
		}
		worldHub.broadcastExcept(s, protocol.PacketText, protocol.TextSystemBody(line))
		return nil
	}
	fields := strings.Fields(msg[1:])
	if len(fields) == 0 {
		return nil
	}
	return s.handleCommand(fields)
}

// parseGameMode 把命令参数解析为游戏模式 ID，支持数字与中英文名。
func parseGameMode(arg string) (int32, bool) {
	switch strings.ToLower(arg) {
	case "0", "s", "survival", "生存":
		return protocol.GameModeSurvival, true
	case "1", "c", "creative", "创造":
		return protocol.GameModeCreative, true
	case "2", "a", "adventure", "冒险":
		return protocol.GameModeAdventure, true
	case "3", "sp", "spectator", "旁观":
		return protocol.GameModeSpectator, true
	}
	return 0, false
}

// gameModeName 返回模式的中文名，用于提示。
func gameModeName(mode int32) string {
	switch mode {
	case protocol.GameModeSurvival:
		return "生存"
	case protocol.GameModeCreative:
		return "创造"
	case protocol.GameModeAdventure:
		return "冒险"
	case protocol.GameModeSpectator:
		return "旁观"
	}
	return "未知"
}

// setGameMode 切换本地玩家游戏模式：更新状态与飞行，重发 62/187/151 三包，
// 并回一条系统消息确认（对照 dragonfly SendGameMode + ViewEntityGameMode）。
func (s *Session) setGameMode(mode int32) error {
	s.storeGameMode(mode)
	// 旁观强制飞行；不允许飞行的模式落地。
	switch mode {
	case protocol.GameModeSpectator:
		s.flying = true
	case protocol.GameModeCreative:
		// 保留当前飞行状态。
	default:
		s.flying = false
	}
	if err := s.send(protocol.PacketSetPlayerGameType, protocol.SetPlayerGameTypeBody(mode)); err != nil {
		return err
	}
	if err := s.send(protocol.PacketUpdateAbilities, protocol.UpdateAbilitiesBody(1, mode, s.flying)); err != nil {
		return err
	}
	// 元数据里的碰撞位随模式变化（旁观不参与碰撞），需重发 SetActorData。
	if err := s.send(protocol.PacketSetActorData, protocol.SetActorDataBody(1, s.Identity.DisplayName, mode != protocol.GameModeSpectator)); err != nil {
		return err
	}
	s.logf("游戏模式切换为 %s(%d)", gameModeName(mode), mode)
	return s.send(protocol.PacketText, protocol.TextSystemBody("游戏模式已切换为："+gameModeName(mode)))
}

// handleRequestAbility 处理客户端的能力请求（创造模式双击起飞/降落）。
// 负载为 varint32 能力索引 + AbilityValue（uint8 类型 + 值：bool 型 1 字节）。
// 飞行请求被允许时更新飞行状态并回送能力表确认，客户端据此真正进入/退出飞行。
func (s *Session) handleRequestAbility(body []byte) error {
	ability, n := getZ32(body)
	if n <= 0 || len(body) < n+1 {
		return nil
	}
	if ability != protocol.AbilityFlyingIndex {
		return nil
	}
	valType := body[n]
	if valType != 1 || len(body) < n+2 { // bool 型值
		return nil
	}
	flying := body[n+1] != 0
	s.logf("%s RequestAbility 飞行=%v", s.remote, flying)
	return s.setFlying(flying)
}

// setFlying 更新飞行状态并回送 UpdateAbilities。仅创造/旁观允许飞行；
// 不允许时回送一份不带飞行位的能力表把客户端拉回地面（对照 dragonfly）。
func (s *Session) setFlying(flying bool) error {
	if s.gameMode != 1 && s.gameMode != 3 {
		if flying {
			return s.send(protocol.PacketUpdateAbilities, protocol.UpdateAbilitiesBody(1, s.gameMode, false))
		}
		return nil
	}
	// 旁观者始终飞行，不接受降落。
	if s.gameMode == 3 && !flying {
		return nil
	}
	// 仅在状态真正变化时发包（对照 dragonfly StartFlying/StopFlying 的守卫）：
	// 客户端飞行中会持续上报飞行标志，若每 tick 重发能力表会干扰移动速度。
	if s.flying == flying {
		return nil
	}
	// 仅状态变化时发包（对照 dragonfly StartFlying/StopFlying 守卫）。
	if s.flying == flying {
		return nil
	}
	s.flying = flying
	s.logf("玩家飞行状态切换为 %v", s.flying)
	// 对照 dragonfly SendGameMode：SetPlayerGameType + UpdateAbilities，
	// 客户端需服务端能力表确认才会真正进入/退出飞行。
	if err := s.send(protocol.PacketSetPlayerGameType, protocol.SetPlayerGameTypeBody(s.gameMode)); err != nil {
		return err
	}
	return s.send(protocol.PacketUpdateAbilities, protocol.UpdateAbilitiesBody(1, s.gameMode, s.flying))
}

// inputFlags 解析 PlayerAuthInput 的输入标志稀疏列表（偏移 32 起：
// varuint32 计数 + 计数个 zigzag varint32 标志索引），返回置位的标志索引。
func inputFlags(body []byte) []int32 {
	if len(body) < 32 {
		return nil
	}
	b := body[32:]
	count, n := binary.Uvarint(b)
	if n <= 0 || count > protocol.InputFlagCount {
		return nil
	}
	b = b[n:]
	ids := make([]int32, 0, count)
	for i := uint64(0); i < count; i++ {
		v, n := getZ32(b)
		if n <= 0 {
			break
		}
		ids = append(ids, v)
		b = b[n:]
	}
	return ids
}

// authInputTail 解析 PlayerAuthInput 标志列表之后的字段：InputMode、PlayMode，
// 以及 δ 位置中的 y 分量（用于观察客户端自己上报的每 tick 位移）。解析失败返回 0。
func authInputTail(body []byte, flags []int32) (inputMode, playMode uint32, deltaY float32) {
	if len(body) < 32 {
		return 0, 0, 0
	}
	b := body[32:]
	count, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0
	}
	b = b[n:]
	for i := uint64(0); i < count; i++ {
		_, n := getZ32(b)
		if n <= 0 {
			return 0, 0, 0
		}
		b = b[n:]
	}
	// InputMode、PlayMode 均为 varuint32；随后 InteractionModel varint32、InteractPitch、
	// InteractYaw 各 4 字节，Tick 为 varuint64，然后才是 δ 位置（Vec3）。
	im, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0
	}
	b = b[n:]
	pm, n := binary.Uvarint(b)
	if n <= 0 {
		return uint32(im), 0, 0
	}
	b = b[n:]
	_, n = getZ32(b)
	if n <= 0 {
		return uint32(im), uint32(pm), 0
	}
	b = b[n:]
	if len(b) < 8 {
		return uint32(im), uint32(pm), 0
	}
	b = b[8:]
	_, n = binary.Uvarint(b)
	if n <= 0 || len(b[n:]) < 12 {
		return uint32(im), uint32(pm), 0
	}
	b = b[n:]
	return uint32(im), uint32(pm), math.Float32frombits(binary.LittleEndian.Uint32(b[4:8]))
}

// getZ32 读取一个 zigzag varint32，返回值与消耗字节数。
func getZ32(b []byte) (int32, int) {
	u, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, n
	}
	return int32(u>>1) ^ -int32(u&1), n
}

// chunkCoord 把世界坐标换算成区块坐标（向下取整除以 16）。
func chunkCoord(v float32) int32 {
	return int32(math.Floor(float64(v) / 16))
}

// chunkPump 每 1/20 秒推进一批区块，对照 dragonfly session.background 里的 ticker。
func (s *Session) chunkPump() {
	t := time.NewTicker(time.Second / 20)
	defer t.Stop()
	// 进世界后先停 500ms 再开始铺：真机上刚进世界那批 58 客户端会整片丢掉。
	select {
	case <-s.pumpDone:
		return
	case <-time.After(500 * time.Millisecond):
	}
	ticks := 0
	for {
		select {
		case <-s.pumpDone:
			return
		case <-t.C:
		}
		s.chunkMu.Lock()
		pos := s.curPos
		s.chunkMu.Unlock()
		cx, cz := chunkCoord(float32(pos[0])), chunkCoord(float32(pos[2]))
		if err := s.streamChunks(cx, cz, pos); err != nil {
			return
		}
		// 每 2 秒把玩家身边 3×3 强制重发一遍（绕过"已下发"去重）。这是自愈手段：
		// 如果客户端收重复包会重建网格，出生点/跑图后残留的洞就能自己补上。
		if ticks++; ticks%40 == 0 {
			if err := s.resendAround(cx, cz); err != nil {
				return
			}
		}
	}
}

// resendAround 强制重发以 (cx,cz) 为中心的 3×3 列区块。
func (s *Session) resendAround(cx, cz int32) error {
	s.chunkMu.Lock()
	defer s.chunkMu.Unlock()
	for dx := int32(-1); dx <= 1; dx++ {
		for dz := int32(-1); dz <= 1; dz++ {
			if err := s.sendChunkForce(cx+dx, cz+dz); err != nil {
				return err
			}
		}
	}
	return nil
}

// streamChunks 以玩家所在区块为中心，按视距由近及远补发未发送的区块；
// 玩家跨区块时更新 NetworkChunkPublisherUpdate 的发布中心。
func (s *Session) streamChunks(cx, cz int32, blockPos [3]int32) error {
	s.chunkMu.Lock()
	defer s.chunkMu.Unlock()
	// 对照 dragonfly sendChunks：只要玩家方块坐标变了就重发发布范围（dragonfly 命中
	// 条件是 int32(pos)<<4 变化，等价于跨过一个方块），而不是等跨区块才发。
	if blockPos != s.lastPublish {
		if err := s.send(protocol.PacketNetworkChunkPublisherUpdate, protocol.ChunkPublisherBody(blockPos, s.viewRadius<<4)); err != nil {
			return fmt.Errorf("更新区块发布范围: %w", err)
		}
		s.lastPublish = blockPos
	}
	if cx != s.lastCenter[0] || cz != s.lastCenter[1] {
		s.logf("%s 移动到区块 %d,%d，已下发 %d 个区块", s.remote, cx, cz, len(s.sentChunks))
		s.lastCenter = [2]int32{cx, cz}
	}
	// 视距按协商值，外圈再多铺 2 环（对照 dragonfly：它给客户端报 5 区块、
	// 实际补发到 7 环），避免最外圈因为缺邻居而露缝。
	r := int32(s.viewRadius) + chunkStreamPadding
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
