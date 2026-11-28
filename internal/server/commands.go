package server

import (
	"fmt"
	"strconv"
	"strings"

	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

// Version 是当前服务端版本。
const Version = "0.14.0"

// handleCommandRequest 处理 CommandRequest(77)：客户端把 "/" 开头的输入作为命令
// 经此包下发（而非聊天 Text）。首字段为原始命令行字符串。
func (s *Session) handleCommandRequest(body []byte) error {
	line, _, err := wire.String(body)
	if err != nil {
		return nil
	}
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/"))
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}
	s.logf("%s 命令：%s", s.remote, line)
	return s.handleCommand(fields)
}

// handleCommand 分发聊天指令（Nukkit 式）。fields 为去掉前导 / 后的分词。
func (s *Session) handleCommand(fields []string) error {
	switch strings.ToLower(fields[0]) {
	case "gamemode", "gm":
		if len(fields) < 2 {
			return s.reply("用法：/gamemode <生存|创造|冒险|旁观> 或 0-3")
		}
		mode, ok := parseGameMode(fields[1])
		if !ok {
			return s.reply("未知模式：" + fields[1] + "（可用 生存/创造/冒险/旁观 或 0-3）")
		}
		return s.setGameMode(mode)

	case "ver", "version":
		return s.reply(fmt.Sprintf("本服务器运行 GOUGOMC_CORE %s，实现基岩版 v%s（协议 %d）",
			Version, protocol.CurrentVersion, protocol.CurrentProtocol))

	case "about":
		sp := s.world.Spawn()
		return s.reply(fmt.Sprintf("GOUGOMC_CORE %s · 自研基岩版服务端\n世界：%s · 出生点 (%d,%d,%d) · 种子 %d",
			Version, s.world.Name(), sp[0], sp[1], sp[2], s.world.Seed()))

	case "seed":
		return s.reply(fmt.Sprintf("世界种子：%d", s.world.Seed()))

	case "tp", "teleport":
		if len(fields) < 4 {
			return s.reply("用法：/tp <x> <y> <z>")
		}
		var pos [3]float32
		for i := 0; i < 3; i++ {
			v, err := strconv.ParseFloat(fields[i+1], 32)
			if err != nil {
				return s.reply("坐标不是数字：" + fields[i+1])
			}
			pos[i] = float32(v)
		}
		return s.teleport(pos)

	case "spawn":
		sp := s.world.Spawn()
		return s.teleport([3]float32{float32(sp[0]) + 0.5, float32(sp[1]), float32(sp[2]) + 0.5})

	case "time":
		if len(fields) < 3 || strings.ToLower(fields[1]) != "set" {
			return s.reply("用法：/time set <数值|day|noon|night|midnight>")
		}
		var val int32
		switch strings.ToLower(fields[2]) {
		case "day":
			val = 1000
		case "noon":
			val = 6000
		case "night":
			val = 13000
		case "midnight":
			val = 18000
		default:
			v, err := strconv.Atoi(fields[2])
			if err != nil {
				return s.reply("时间不是数字：" + fields[2])
			}
			val = int32(v)
		}
		if err := s.send(protocol.PacketSetTime, protocol.SetTimeBody(val)); err != nil {
			return err
		}
		return s.reply(fmt.Sprintf("时间已设为 %d", val))

	case "save":
		if err := s.world.Save(); err != nil {
			return s.reply("保存失败：" + err.Error())
		}
		return s.reply("世界已保存到 LevelDB")

	case "give":
		if len(fields) < 2 {
			return s.reply("用法：/give <物品名> [数量]")
		}
		name := fields[1]
		if !strings.HasPrefix(name, "minecraft:") {
			name = "minecraft:" + name
		}
		id, ok := protocol.ItemNetworkID(name)
		if !ok {
			return s.reply("未知物品：" + fields[1])
		}
		count := 1
		if len(fields) >= 3 {
			v, err := strconv.Atoi(fields[2])
			if err != nil || v < 1 {
				return s.reply("数量不是正整数：" + fields[2])
			}
			count = v
		}
		if count > 64*36 {
			count = 64 * 36
		}
		added := 0
		for i := 0; i < count; i++ {
			if !s.addItem(id) {
				break
			}
			added++
		}
		s.syncInventory()
		return s.reply(fmt.Sprintf("已给予 %s ×%d", name, added))

	case "clear":
		for i := range s.inventory {
			s.inventory[i] = protocol.InvSlot{}
		}
		s.syncInventory()
		return s.reply("背包已清空")

	case "help", "?":
		return s.reply("可用指令：/help /ver /about /seed /gamemode /tp /spawn /time set /save /give /clear\n模式可用 生存/创造/冒险/旁观 或 0-3")

	default:
		return s.reply("未知指令：/" + fields[0] + "，输入 /help 查看可用指令")
	}
}

// reply 发送一条系统消息。
func (s *Session) reply(msg string) error {
	return s.send(protocol.PacketText, protocol.TextSystemBody(msg))
}

// teleport 用 MovePlayer(19) 把本地玩家传送到 pos（脚底坐标），并刷新发布中心。
func (s *Session) teleport(pos [3]float32) error {
	if err := s.send(protocol.PacketMovePlayer, protocol.MovePlayerBody(pos, 0)); err != nil {
		return err
	}
	cx, cz := chunkCoord(pos[0]), chunkCoord(pos[2])
	blockPos := [3]int32{int32(pos[0]), int32(pos[1]), int32(pos[2])}
	s.chunkMu.Lock()
	s.lastCenter = [2]int32{cx, cz}
	s.lastPublish = blockPos
	if s.pumpDone != nil {
		s.curPos = blockPos // 让区块泵改按新位置继续铺
	}
	s.chunkMu.Unlock()
	if err := s.send(protocol.PacketNetworkChunkPublisherUpdate, protocol.ChunkPublisherBody(blockPos, s.viewRadius<<4)); err != nil {
		return err
	}
	s.logf("%s 传送到 (%.1f,%.1f,%.1f)", s.remote, pos[0], pos[1], pos[2])
	return s.reply(fmt.Sprintf("已传送到 (%.1f, %.1f, %.1f)", pos[0], pos[1], pos[2]))
}
