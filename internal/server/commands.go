package server

import (
	"fmt"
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
		return s.reply(fmt.Sprintf("GOUGOMC_CORE %s（基岩 %s，协议 %d，Go 标准库零依赖）",
			Version, protocol.CurrentVersion, protocol.CurrentProtocol))

	case "about":
		sp := s.world.Spawn()
		return s.reply(fmt.Sprintf("GOUGOMC_CORE %s · 自研基岩版服务端（AGPL-3.0）\n世界：%s · 出生点 (%d,%d,%d) · 种子 %d",
			Version, s.world.Name(), sp[0], sp[1], sp[2], s.world.Seed()))

	case "seed":
		return s.reply(fmt.Sprintf("世界种子：%d", s.world.Seed()))

	case "help", "?":
		return s.reply("可用指令：/help /ver /about /seed /gamemode <模式>\n模式可用 生存/创造/冒险/旁观 或 0-3")

	default:
		return s.reply("未知指令：/" + fields[0] + "，输入 /help 查看可用指令")
	}
}

// reply 发送一条系统消息。
func (s *Session) reply(msg string) error {
	return s.send(protocol.PacketText, protocol.TextSystemBody(msg))
}
