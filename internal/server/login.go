// Package server 实现传输层之上的入服流程。当前覆盖登录阶段：
// 协商网络设置、解析登录请求、建立加密，直到向客户端报告登录成功。
package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/login"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
	"gougomc/core/internal/world"
)

// 登录阶段用到的数据包 ID（1.26.60）。
const (
	packetLogin                   = 1
	packetPlayStatus              = 2
	packetServerToClientHandshake = 3
	packetClientToServerHandshake = 4
	packetDisconnect              = 5
	packetNetworkSettings         = 143
	packetRequestNetworkSettings  = 193
)

// PlayStatus 的状态值。
const (
	statusLoginSuccess      int32 = 0
	statusLoginFailedClient int32 = 1 // 客户端版本过旧
	statusLoginFailedServer int32 = 2 // 服务端版本过旧
)

// LoginTimeout 是登录阶段允许的总时长。
const LoginTimeout = 30 * time.Second

// Transport 是登录流程需要的传输层能力。
type Transport interface {
	ReadPacket() ([]byte, error)
	WritePacket([]byte) error
	RemoteAddr() net.Addr
}

// ErrLoginTimeout 表示登录阶段超时。
var ErrLoginTimeout = errors.New("登录超时")

// ErrUnexpectedPacket 表示客户端发来的包不符合当前阶段。
var ErrUnexpectedPacket = errors.New("收到了不符合当前阶段的数据包")

// Session 是一条完成登录的连接。
type Session struct {
	conn   Transport
	codec  *batch.Codec
	logf   func(string, ...any)
	remote net.Addr

	// Identity 是由登录证书链给出的玩家身份。
	Identity login.Identity
	// Client 是客户端自报的信息。
	Client login.ClientData

	// pending 是当前批次里尚未处理的数据包。
	pending [][]byte

	// noEncryption 表示传输层自带加密（如 NetherNet 的 DTLS），不做 Minecraft 层加密握手。
	noEncryption bool

	// viewRadius 是协商后的视距（区块数）。
	viewRadius uint32
	// sentChunks 记录已下发的区块坐标，避免重复发送。
	sentChunks map[[2]int32]bool
	// lastCenter 是上次更新发布范围时玩家所在的区块坐标。
	lastCenter [2]int32
	// lastPublish 是上次区块发布范围中心（方块坐标）。对照 dragonfly：玩家每跨过
	// 一个方块就重发 NetworkChunkPublisherUpdate，而不是等跨区块。
	lastPublish [3]int32

	// gameMode 是本地玩家的游戏模式（0 生存、1 创造、2 冒险、3 旁观）。
	gameMode int32
	// flying 记录玩家当前是否处于飞行状态。
	flying bool

	// 生存机制：血量与摔落追踪。
	health    float32
	lastY     float32
	fallDist  float32
	haveLastY bool

	// nextEntity 是掉落物等实体的 runtimeID 分配器。
	nextEntity uint64
	// worldPlayerID 是本玩家在世界中的实体 runtimeID（hub 分配，用于互相可见）。
	worldPlayerID uint64
	// pos 是玩家当前位置（PlayerAuthInput 更新），用于 AddPlayer/传送。
	pos [3]float32
	// 移动广播节流（仅 playWorld goroutine 访问）。
	lastBcastPos [3]float32
	haveBcast    bool
	moveTick     uint64
	// inventory 是服务器权威的背包（36 槽：0-8 快捷栏 + 9-35 主背包），仅本会话 goroutine 访问。
	inventory []protocol.InvSlot

	// world 是共享的世界提供器，负责区块加载/生成与方块持久化。
	world *world.Provider

	// clientCache 记录客户端是否启用 blob 缓存（ClientCacheStatus）。
	clientCache bool
	// 交付统计：已下发多少列区块、客户端实际索取了多少列，两者差额就是没拿到数据的列。
	reqCols map[[2]int32]bool
	// chunkMu 保护 sentChunks/reqCols/outstanding/curPos：区块泵跑在独立 goroutine 里
	// （对照 dragonfly 的 background ticker），与读包 goroutine 并发。
	chunkMu sync.Mutex
	// curPos 是泵用的最新玩家方块坐标。
	curPos [3]int32
	// pumpDone 在会话结束时关闭，让区块泵退出。
	pumpDone chan struct{}
	// outstanding 是"已下发 58、客户端还没来索取"的列数，用来对齐 dragonfly 的
	// openChunkTransactions 背压（最多 8 列在途），避免把客户端网格队列灌爆。
	outstanding int
	// blobs 是待客户端确认的 blob 缓存（哈希→数据）。
	blobs map[uint64][]byte

	// ioMu 串行化本会话的编解码与写包，允许其他会话安全地广播到本会话。
	ioMu sync.Mutex
	// stateMu 保护跨会话读取的可变状态（pos/gameMode）。
	stateMu sync.Mutex
}

// SetWorld 绑定世界提供器，须在 Serve 之前调用。
func (s *Session) SetWorld(p *world.Provider) { s.world = p }

// Login 在 conn 上执行登录流程，成功后返回会话。logf 可以为 nil。
func Login(conn Transport, logf func(string, ...any)) (*Session, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	codec := batch.New()
	if bf, ok := conn.(interface{ BatchHeader() []byte }); ok && bf.BatchHeader() == nil {
		codec = batch.NewStream()
	}
	s := &Session{conn: conn, codec: codec, logf: logf, remote: conn.RemoteAddr()}
	if de, ok := conn.(interface{ DisableEncryption() bool }); ok && de.DisableEncryption() {
		s.noEncryption = true
	}
	deadline := time.Now().Add(LoginTimeout)

	stage := "请求网络设置"
	for {
		id, body, err := s.next()
		if err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			s.send(packetPlayStatus, beInt32(statusLoginFailedClient))
			return nil, ErrLoginTimeout
		}
		if id == packetDisconnect {
			reason, message := parseDisconnect(body)
			return nil, fmt.Errorf("客户端在「%s」阶段主动断开（原因 %d）%s", stage, reason, message)
		}
		switch stage {
		case "请求网络设置":
			if id != packetRequestNetworkSettings {
				return nil, unexpected(stage, id)
			}
			if err := s.handleRequestNetworkSettings(body); err != nil {
				return nil, err
			}
			stage = "登录"
		case "登录":
			if id != packetLogin {
				return nil, unexpected(stage, id)
			}
			if err := s.handleLogin(body); err != nil {
				return nil, err
			}
			if s.noEncryption {
				if err := s.send(packetPlayStatus, beInt32(statusLoginSuccess)); err != nil {
					return nil, err
				}
				return s, nil
			}
			stage = "加密握手"
		case "加密握手":
			if id != packetClientToServerHandshake {
				return nil, unexpected(stage, id)
			}
			if err := s.send(packetPlayStatus, beInt32(statusLoginSuccess)); err != nil {
				return nil, err
			}
			return s, nil
		}
	}
}

// handleRequestNetworkSettings 检查协议版本，回网络设置并从此启用压缩。
func (s *Session) handleRequestNetworkSettings(body []byte) error {
	client, rest, err := beInt32From(body)
	if err != nil || len(rest) != 0 {
		return fmt.Errorf("请求网络设置: %w", err)
	}
	if client != int32(protocol.CurrentProtocol) {
		status := statusLoginFailedClient
		if client > int32(protocol.CurrentProtocol) {
			status = statusLoginFailedServer
		}
		_ = s.send(packetPlayStatus, beInt32(status))
		return fmt.Errorf("协议版本不匹配: 客户端 %d，服务端 %d", client, protocol.CurrentProtocol)
	}
	// 压缩阈值 256，算法 flate；客户端限速相关三项关闭。
	network := make([]byte, 0, 11)
	network = binary.LittleEndian.AppendUint16(network, batch.DefaultThreshold)
	network = binary.LittleEndian.AppendUint16(network, batch.Flate)
	network = append(network, 0, 0)
	network = binary.LittleEndian.AppendUint32(network, 0)
	if err := s.send(packetNetworkSettings, network); err != nil {
		return fmt.Errorf("发送网络设置: %w", err)
	}
	// 网络设置本身不压缩，发出之后才启用。
	return s.codec.EnableCompression(batch.Flate, batch.DefaultThreshold)
}

// handleLogin 解析登录请求，发送加密握手并启用加密。
func (s *Session) handleLogin(body []byte) error {
	client, rest, err := beInt32From(body)
	if err != nil {
		return fmt.Errorf("登录: %w", err)
	}
	if client != int32(protocol.CurrentProtocol) {
		_ = s.send(packetPlayStatus, beInt32(statusLoginFailedClient))
		return fmt.Errorf("登录: 协议版本不匹配: 客户端 %d，服务端 %d", client, protocol.CurrentProtocol)
	}
	request, rest, err := wire.Bytes(rest)
	if err != nil || len(rest) != 0 {
		return fmt.Errorf("登录: 读取登录请求: %w", err)
	}
	result, err := login.Parse(request, time.Now())
	if err != nil {
		_ = s.send(packetPlayStatus, beInt32(statusLoginFailedClient))
		return fmt.Errorf("登录: 解析登录请求: %w", err)
	}

	if !s.noEncryption {
		handshake, err := login.NewHandshake()
		if err != nil {
			return fmt.Errorf("登录: %w", err)
		}
		token, err := handshake.Token()
		if err != nil {
			return fmt.Errorf("登录: 生成握手令牌: %w", err)
		}
		// 握手包必须以明文发出，之后才启用加密。
		if err := s.send(packetServerToClientHandshake, wire.PutString(nil, token)); err != nil {
			return fmt.Errorf("登录: 发送加密握手: %w", err)
		}
		key, err := handshake.Key(result.PublicKey)
		if err != nil {
			return fmt.Errorf("登录: %w", err)
		}
		s.codec.EnableEncryption(key)
	}
	s.Identity, s.Client = result.Identity, result.Client
	return nil
}

// Serve 在登录完成后走完资源包协商与进世界，然后进入持续游戏循环。
func (s *Session) Serve() error {
	worldHub.add(s)
	defer worldHub.remove(s)
	if err := s.negotiateResourcePacks(); err != nil {
		return err
	}
	if err := s.enterWorld(); err != nil {
		return err
	}
	return s.playWorld()
}

// RemoteAddr 返回对端地址。
func (s *Session) RemoteAddr() net.Addr { return s.remote }

// Close 关闭底层连接。
func (s *Session) Close() error {
	if c, ok := s.conn.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// next 返回下一个数据包的 ID 和负载。当前批次读完后才从传输层读取下一个批次。
func (s *Session) next() (uint32, []byte, error) {
	for len(s.pending) == 0 {
		data, err := s.conn.ReadPacket()
		if err != nil {
			return 0, nil, err
		}
		s.ioMu.Lock()
		s.pending, err = s.codec.Decode(data)
		s.ioMu.Unlock()
		if err != nil {
			return 0, nil, fmt.Errorf("解析批次: %w", err)
		}
	}
	p := s.pending[0]
	s.pending = s.pending[1:]
	id, sender, target, body, err := wire.Header(p)
	if err != nil {
		return 0, nil, err
	}
	if sender != 0 || target != 0 {
		return 0, nil, fmt.Errorf("登录阶段的子客户端编号不为零: 发送方 %d，接收方 %d", sender, target)
	}
	dumpInbound(id, body)
	return id, body, nil
}

// send 把一个数据包单独装进批次发出去（IO 锁保护，可被其他会话广播调用）。
func (s *Session) send(id uint32, body []byte) error {
	dumpOutbound(id, body)
	p := wire.PutHeader(nil, id, 0, 0)
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	data, err := s.codec.Encode([][]byte{append(p, body...)})
	if err != nil {
		return err
	}
	return s.conn.WritePacket(data)
}

func beInt32(v int32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	return b[:]
}

func beInt32From(b []byte) (int32, []byte, error) {
	if len(b) < 4 {
		return 0, b, errors.New("数据不足 4 字节")
	}
	return int32(binary.BigEndian.Uint32(b)), b[4:], nil
}

// parseDisconnect 读出断开通知：带符号变长整数的原因、是否隐藏断开画面、消息与过滤后的消息。
func parseDisconnect(body []byte) (int32, string) {
	reason, n := binary.Varint(body)
	if n <= 0 {
		return -1, ""
	}
	rest := body[n:]
	if len(rest) == 0 || rest[0] != 0 {
		return int32(reason), ""
	}
	message, _, err := wire.String(rest[1:])
	if err != nil {
		return int32(reason), ""
	}
	return int32(reason), "：" + message
}

func unexpected(stage string, id uint32) error {
	return fmt.Errorf("%w: 在「%s」阶段收到 id=%d", ErrUnexpectedPacket, stage, id)
}
