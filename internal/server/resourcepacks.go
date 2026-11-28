package server

import (
	"encoding/binary"
	"fmt"

	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

// 资源包协商阶段用到的数据包 ID（1.26.60）。
const (
	packetResourcePacksInfo          = 6
	packetResourcePackStack          = 7
	packetResourcePackClientResponse = 8
	packetClientCacheStatus          = 129
)

// 客户端资源包响应的取值。
const (
	packResponseRefused            = 0
	packResponseSendPacks          = 1
	packResponseAllPacksDownloaded = 2
	packResponseCompleted          = 3
)

// negotiateResourcePacks 走登录后的资源包协商：服务端目前不带任何资源包，
// 发空的信息与堆叠列表，等客户端确认完成。布局对照 gophertunnel 协议 2225：
// 列表长度前缀是 varuint32（堆叠里的实验列表是定长 uint32）。
func (s *Session) negotiateResourcePacks() error {
	if err := s.send(packetResourcePacksInfo, resourcePacksInfoBody()); err != nil {
		return fmt.Errorf("资源包: 发送信息: %w", err)
	}
	sentStack := false
	for {
		id, body, err := s.next()
		if err != nil {
			return err
		}
		switch id {
		case packetClientCacheStatus:
			// 客户端 blob 缓存开关：必须记录，决定后续区块走 blob 还是内联。
			// 客户端在此阶段（资源包响应后）就启用缓存，若忽略会导致远端区块不被接受。
			s.handleClientCacheStatus(body)
		case packetResourcePackClientResponse:
			resp, rest, err := wire.Uint32(body)
			if err != nil {
				return fmt.Errorf("资源包: 读响应: %w", err)
			}
			name, _, err := wire.String(rest)
			if err != nil {
				return fmt.Errorf("资源包: 读响应名: %w", err)
			}
			switch resp {
			case packResponseRefused:
				return fmt.Errorf("资源包: 客户端拒绝资源包（%s）", name)
			case packResponseSendPacks:
				return fmt.Errorf("资源包: 客户端要求下载资源包但服务端没有包（%s）", name)
			case packResponseAllPacksDownloaded:
				if sentStack {
					continue
				}
				if err := s.send(packetResourcePackStack, resourcePackStackBody()); err != nil {
					return fmt.Errorf("资源包: 发送堆叠: %w", err)
				}
				sentStack = true
			case packResponseCompleted:
				s.logf("%s 资源包协商完成", s.remote)
				return nil
			default:
				return fmt.Errorf("资源包: 未知响应 %d（%s）", resp, name)
			}
		default:
			s.logf("%s 资源包阶段收到意外包 id=%d，忽略", s.remote, id)
		}
	}
}

// resourcePacksInfoBody 生成空资源包信息：四个布尔、空模板 UUID、空版本、空列表。
func resourcePacksInfoBody() []byte {
	b := make([]byte, 0, 22)
	b = append(b, 0, 0, 0, 0)
	b = append(b, make([]byte, 16)...)
	b = wire.PutString(b, "")
	b = wire.PutUint32(b, 0)
	return b
}

// resourcePackStackBody 生成空资源包堆叠：不强制材质、空列表、基版版本、无实验。
func resourcePackStackBody() []byte {
	b := []byte{0}
	b = wire.PutUint32(b, 0)
	b = wire.PutString(b, protocol.CurrentVersion)
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = append(b, 0, 0)
	return b
}
