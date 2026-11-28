// Package testclient 提供一个仅标准库的进程内假客户端，用于在不依赖真机的情况下
// 对服务端做端到端自测（登录→资源包→进世界→移动/飞行→区块流式）。
// 思路借鉴 dragonfly / Nukkit-MOT / PocketMine-MP 的协议测试客户端：
// 用一条内存管道替代网络传输，关闭 Minecraft 层加密（传输自带加密的等价情形），
// 以离线自签身份登录，逐包驱动服务端状态机并记录服务端下行包做断言。
package testclient

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"sync"
	"time"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

// Transport 与 server.Transport 结构一致（内存管道两端实现它）。
type Transport interface {
	ReadPacket() ([]byte, error)
	WritePacket([]byte) error
	RemoteAddr() net.Addr
}

// ---- 内存管道 ----

type pipe struct {
	toSrv chan []byte
	toCli chan []byte
	done  chan struct{}
	once  sync.Once
}

// NewPipe 返回 (服务端端, 客户端端) 两个 Transport。
func NewPipe() (Transport, Transport) {
	p := &pipe{toSrv: make(chan []byte, 256), toCli: make(chan []byte, 4096), done: make(chan struct{})}
	return &end{p: p, rd: p.toSrv, wr: p.toCli}, &end{p: p, rd: p.toCli, wr: p.toSrv}
}

type end struct {
	p  *pipe
	rd chan []byte
	wr chan []byte
}

func (e *end) ReadPacket() ([]byte, error) {
	select {
	case b := <-e.rd:
		return b, nil
	case <-e.p.done:
		return nil, fmt.Errorf("pipe closed")
	}
}
func (e *end) WritePacket(b []byte) error {
	select {
	case e.wr <- b:
		return nil
	case <-e.p.done:
		return fmt.Errorf("pipe closed")
	}
}
func (e *end) RemoteAddr() net.Addr    { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 19132} }
func (e *end) Close() error            { e.p.once.Do(func() { close(e.p.done) }); return nil }
func (e *end) DisableEncryption() bool { return true }
func (e *end) BatchHeader() []byte     { return nil }

// ---- 假客户端 ----

// Client 是假客户端。
type Client struct {
	tr      Transport
	codec   *batch.Codec
	pending [][]byte

	mu             sync.Mutex
	Chunks         map[[2]int32]bool // 收到的 LevelChunk 坐标
	SubChunks      int               // 收到的 SubChunk 包数
	Flying         *bool             // 最近一次 UpdateAbilities 的飞行位
	SawSpawn       bool              // 收到 PlayStatus=3
	Moved          bool              // 收到 MovePlayer(19)
	Time           *int32            // 最近一次 SetTime 值
	LastText       string            // 最近一次 Text 消息
	Health         *float32          // 最近一次血量属性值
	Drops          int               // 收到的 AddItemActor 数
	PlayersAdded   int               // 收到的 AddPlayer(12) 数
	PlayersRemoved int               // 收到的 RemoveActor(14) 数
	PlayerListAdds int               // 收到的 PlayerList(63) 数
	Takes          int               // 收到的 TakeItemActor(17) 数
	Dump           string            // 非空时把收到的每个包按 序号-ID.bin 写入该目录（诊断用）
	dumpSeq        int
	Hotbar0        *int16 // 最近一次 InventoryContent 窗口0 的首槽物品 ID
	stop           chan struct{}
}

// New 创建假客户端。
func New(tr Transport) *Client {
	return &Client{tr: tr, codec: batch.NewStream(), Chunks: map[[2]int32]bool{}, stop: make(chan struct{})}
}

func (c *Client) send(id uint32, body []byte) error {
	p := wire.PutHeader(nil, id, 0, 0)
	data, err := c.codec.Encode([][]byte{append(p, body...)})
	if err != nil {
		return err
	}
	return c.tr.WritePacket(data)
}

func (c *Client) next() (uint32, []byte, error) {
	for len(c.pending) == 0 {
		data, err := c.tr.ReadPacket()
		if err != nil {
			return 0, nil, err
		}
		if c.pending, err = c.codec.Decode(data); err != nil {
			return 0, nil, err
		}
	}
	p := c.pending[0]
	c.pending = c.pending[1:]
	id, sender, target, body, err := wire.Header(p)
	if err != nil {
		return 0, nil, err
	}
	if sender != 0 || target != 0 {
		return 0, nil, fmt.Errorf("子客户端编号非零")
	}
	if c.Dump != "" {
		c.dumpSeq++
		_ = os.WriteFile(fmt.Sprintf("%s/ours-%03d-%d.bin", c.Dump, c.dumpSeq, id), body, 0o644)
	}
	return id, body, nil
}

// Login 走 网络设置→登录。
func (c *Client) Login() error {
	if err := c.send(193, be32(protocol.CurrentProtocol)); err != nil {
		return err
	}
	for {
		id, body, err := c.next()
		if err != nil {
			return err
		}
		if id == 143 {
			thr := binary.LittleEndian.Uint16(body[0:2])
			alg := binary.LittleEndian.Uint16(body[2:4])
			if err := c.codec.EnableCompression(alg, int(thr)); err != nil {
				return err
			}
			break
		}
	}
	req, err := buildLoginRequest()
	if err != nil {
		return err
	}
	login := be32(protocol.CurrentProtocol)
	login = wire.PutBytes(login, req)
	if err := c.send(1, login); err != nil {
		return err
	}
	for {
		id, body, err := c.next()
		if err != nil {
			return err
		}
		if id == 2 {
			if len(body) >= 4 && binary.BigEndian.Uint32(body) != 0 {
				return fmt.Errorf("登录失败 status=%d", binary.BigEndian.Uint32(body))
			}
			return nil
		}
	}
}

// ResourcePacks 走资源包协商；cache 决定客户端是否启用 blob 缓存。
func (c *Client) ResourcePacks(cache bool) error {
	for {
		id, _, err := c.next()
		if err != nil {
			return err
		}
		if id == 6 {
			break
		}
	}
	cs := byte(0)
	if cache {
		cs = 1
	}
	if err := c.send(129, []byte{cs}); err != nil {
		return err
	}
	if err := c.send(8, append(wire.PutUint32(nil, 2), wire.PutString(nil, "")...)); err != nil {
		return err
	}
	for {
		id, _, err := c.next()
		if err != nil {
			return err
		}
		if id == 7 {
			break
		}
	}
	return c.send(8, append(wire.PutUint32(nil, 3), wire.PutString(nil, "")...))
}

// EnterWorld 读到 StartGame 后请求视距、等出生状态、宣告本地玩家初始化。
func (c *Client) EnterWorld(radius uint32) error {
	return c.EnterWorldWithHook(radius, nil)
}

// EnterWorldWithHook 与 EnterWorld 相同，但在发送 SetLocalPlayerAsInitialised 前调用 hook，
// 用于模拟真机在进世界完成前就请求子区块/回复 blob 缓存状态的行为。
func (c *Client) EnterWorldWithHook(radius uint32, hook func() error) error {
	for {
		id, _, err := c.next()
		if err != nil {
			return err
		}
		if id == protocol.PacketStartGame {
			break
		}
	}
	if err := c.send(protocol.PacketRequestChunkRadius, wire.PutUint32(nil, radius)); err != nil {
		return err
	}
	for {
		id, body, err := c.next()
		if err != nil {
			return err
		}
		if id == 2 && len(body) >= 4 && binary.BigEndian.Uint32(body) == 3 {
			break
		}
	}
	if hook != nil {
		if err := hook(); err != nil {
			return err
		}
	}
	return c.send(protocol.PacketSetLocalPlayerAsInitialised, nil)
}

// StartReader 启动后台读包 goroutine，记录区块/飞行/出生状态。
func (c *Client) StartReader() {
	go func() {
		for {
			select {
			case <-c.stop:
				return
			default:
			}
			id, body, err := c.next()
			if err != nil {
				return
			}
			c.mu.Lock()
			switch id {
			case protocol.PacketLevelChunk:
				if cx, n := z32(body); n > 0 {
					if cz, n2 := z32(body[n:]); n2 > 0 {
						c.Chunks[[2]int32{cx, cz}] = true
					}
				}
			case protocol.PacketSubChunk:
				c.SubChunks++
			case protocol.PacketUpdateAbilities:
				if len(body) >= 16 {
					v := binary.LittleEndian.Uint32(body[len(body)-16 : len(body)-12])
					f := v&(1<<9) != 0
					c.Flying = &f
				}
			case 2:
				if len(body) >= 4 && binary.BigEndian.Uint32(body) == 3 {
					c.SawSpawn = true
				}
			case protocol.PacketMovePlayer:
				c.Moved = true
			case protocol.PacketSetTime:
				if v, n := z32(body); n > 0 {
					c.Time = &v
				}
			case protocol.PacketText:
				if len(body) > 3 {
					if msg, _, err := wire.String(body[3:]); err == nil {
						c.LastText = msg
					}
				}
			case protocol.PacketUpdateAttributes:
				if _, n := binary.Uvarint(body); n > 0 && len(body) >= n+4+12 {
					v := math.Float32frombits(binary.LittleEndian.Uint32(body[n+4+8 : n+4+12]))
					c.Health = &v
				}
			case protocol.PacketAddItemActor:
				c.Drops++
			case protocol.PacketAddPlayer:
				c.PlayersAdded++
			case protocol.PacketRemoveActor:
				c.PlayersRemoved++
			case protocol.PacketPlayerList:
				c.PlayerListAdds++
			case protocol.PacketTakeItemActor:
				c.Takes++
			case protocol.PacketInventoryContent:
				if w, n := binary.Uvarint(body); n > 0 && w == 0 {
					if cnt, n2 := binary.Uvarint(body[n:]); n2 > 0 && cnt > 0 && len(body) >= n+n2+2 {
						id := int16(binary.LittleEndian.Uint16(body[n+n2:]))
						c.Hotbar0 = &id
					}
				}
			}
			c.mu.Unlock()
		}
	}()
}

// HotbarFirst 返回最近一次背包窗口0首槽物品 ID（nil 表示未收到）。
func (c *Client) HotbarFirst() *int16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Hotbar0
}

// TakeCount 返回收到的 TakeItemActor(17) 数（拾取）。
func (c *Client) TakeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Takes
}

// MoveSeen 返回是否收到过 MovePlayer(19)。
func (c *Client) MoveSeen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Moved
}

// PresenceStats 返回玩家可见性计数（AddPlayer/RemoveActor/PlayerList）。
func (c *Client) PresenceStats() (added, removed, list int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.PlayersAdded, c.PlayersRemoved, c.PlayerListAdds
}

// Stop 停止读包。
func (c *Client) Stop() { close(c.stop) }

// Stats 返回当前统计快照。
func (c *Client) Stats() (chunks int, sub int, flying *bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.Chunks), c.SubChunks, c.Flying
}

// ItemStackDrop 发送一个 ItemStackRequest(147) Drop 动作：从容器0的 slot 丢出 count 个。
func (c *Client) ItemStackDrop(slot uint8, count uint8) error {
	b := appendUvarint(nil, 1)                 // 请求数
	b = appendUvarint(b, 1<<1)                 // RequestID=1 (zigzag)
	b = appendUvarint(b, 1)                    // 动作数
	b = appendUvarint(b, 3)                    // Drop variant=3
	b = append(b, 3)                           // legacyID
	b = append(b, count)                       // 数量
	b = append(b, 0)                           // ContainerID=0
	b = append(b, 0)                           // 无动态容器ID
	b = append(b, slot)                        // 槽位
	b = binary.LittleEndian.AppendUint32(b, 0) // StackNetworkID
	b = append(b, 0)                           // Randomly
	b = appendUvarint(b, 0)                    // 过滤串数
	b = binary.LittleEndian.AppendUint32(b, 0) // FilterCause
	return c.send(147, b)
}

// AuthInput 发送一帧 PlayerAuthInput（位置 + 稀疏输入标志）。
func (c *Client) AuthInput(pos [3]float32, flags ...int32) error {
	b := make([]byte, 0, 48)
	b = putF32(b, 0) // pitch
	b = putF32(b, 0) // yaw
	for _, v := range pos {
		b = putF32(b, v)
	}
	b = append(b, make([]byte, 12)...) // 到偏移 32
	b = appendUvarint(b, uint64(len(flags)))
	for _, f := range flags {
		b = appendUvarint(b, uint64(f<<1)) // 正数 zigzag
	}
	return c.send(144, b)
}

// Ability 发送 RequestAbility 飞行开关。
func (c *Client) Ability(flying bool) error {
	b := appendUvarint(nil, uint64(protocol.AbilityFlyingIndex<<1))
	b = append(b, 1)
	v := byte(0)
	if flying {
		v = 1
	}
	b = append(b, v)
	return c.send(protocol.PacketRequestAbility, b)
}

// Command 发送 CommandRequest(77)。
func (c *Client) Command(line string) error {
	return c.send(77, wire.PutString(nil, line))
}

// Chat 发送一条客户端聊天 Text(9)。
func (c *Client) Chat(msg string) error {
	b := []byte{0, 0, 1} // NeedsTranslation=false, 分类0, 类型Chat
	b = wire.PutString(b, "FakeClient")
	b = wire.PutString(b, msg)
	b = wire.PutString(b, "")
	b = wire.PutString(b, "")
	b = append(b, 0)
	return c.send(protocol.PacketText, b)
}

// Text 返回最近收到的 Text 消息。
func (c *Client) Text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.LastText
}

// HealthVal 返回最近血量。
func (c *Client) HealthVal() *float32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Health
}

// DropsCount 返回收到的掉落物数。
func (c *Client) DropsCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Drops
}

// BreakBlock 发送 UseItem 破坏方块交易（InventoryTransaction 30）。
func (c *Client) BreakBlock(pos [3]int32, rid uint32) error {
	b := appendZ32(nil, 0)  // LegacyRequestID
	b = append(b, 0)        // hasLegacySetItemSlots=false
	b = appendUvarint(b, 2) // txType=UseItem
	b = appendUvarint(b, 0) // actions=0
	b = appendZ32(b, 2)     // ActionType=BreakBlock
	b = append(b, 0)        // TriggerType
	for _, v := range pos {
		b = appendZ32(b, v)
	}
	b = append(b, 0)                   // BlockFace
	b = appendZ32(b, 0)                // HotBarSlot
	b = append(b, 0)                   // Hand
	b = append(b, 0, 0)                // held int16 networkID=0
	b = append(b, 0, 0)                // count=0
	b = appendUvarint(b, 0)            // metadata
	b = append(b, 0)                   // hasStack=false
	b = appendUvarint(b, 0)            // blockRuntime
	b = appendUvarint(b, 0)            // userdata len0
	b = append(b, make([]byte, 24)...) // Position+ClickedPosition
	b = appendUvarint(b, uint64(rid))  // BlockRuntimeID
	b = append(b, 0, 0)                // prediction+cooldown
	return c.send(protocol.PacketInventoryTransaction, b)
}

func appendZ32(b []byte, v int32) []byte {
	return appendUvarint(b, uint64((v<<1)^(v>>31)))
}

// CmdStats 返回传送/时间快照。
func (c *Client) CmdStats() (moved bool, time *int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Moved, c.Time
}

// ---- 登录身份（离线自签 ES384） ----

func buildLoginRequest() ([]byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, err
	}
	pub := base64.StdEncoding.EncodeToString(der)
	now := time.Now().Unix()
	mp, err := sign(priv, pub, map[string]any{
		"cpk": pub, "xname": "FakeClient", "leguuid": "97020f84-ceaf-30d4-81e7-f9104c9de18b",
		"nbf": now - 60, "exp": now + 3600,
	})
	if err != nil {
		return nil, err
	}
	cd, err := sign(priv, pub, map[string]any{
		"ServerAddress": "127.0.0.1:19132", "DeviceOS": 7, "DeviceId": "fake-device",
		"GameVersion": protocol.CurrentVersion, "LanguageCode": "zh_CN", "SelfSignedId": "97020f84-ceaf-30d4-81e7-f9104c9de18b",
		"ClientRandomId": 1, "UIProfile": 0, "GuiScale": 0, "MaxViewDistance": 16,
	})
	if err != nil {
		return nil, err
	}
	env, _ := json.Marshal(map[string]any{"AuthenticationType": 0, "Token": mp})
	out := binary.LittleEndian.AppendUint32(nil, uint32(len(env)))
	out = append(out, env...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(cd)))
	out = append(out, cd...)
	return out, nil
}

func sign(priv *ecdsa.PrivateKey, pub string, claims any) (string, error) {
	h, _ := json.Marshal(map[string]string{"alg": "ES384", "x5u": pub})
	c, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	d := sha512.Sum384([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, priv, d[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 96)
	r.FillBytes(sig[:48])
	s.FillBytes(sig[48:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ---- 小工具 ----

func be32(v int32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	return b[:]
}
func putF32(b []byte, v float32) []byte {
	return binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
}
func appendUvarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}
func z32(b []byte) (int32, int) {
	u, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, n
	}
	return int32(u>>1) ^ -int32(u&1), n
}

// SubChunkRequest 发送 SubChunkRequest(175)：请求中心 chunk 及若干子区块偏移。
func (c *Client) SubChunkRequest(centre [3]int32, offsets [][3]int8) error {
	body := make([]byte, 0, 16+len(offsets)*3)
	body = binary.AppendVarint(body, 0)
	body = appendUvarint(body, uint64(len(offsets)))
	for _, o := range offsets {
		body = append(body, byte(o[0]), byte(o[1]), byte(o[2]))
	}
	for _, v := range centre {
		body = binary.LittleEndian.AppendUint32(body, uint32(v))
	}
	return c.send(175, body)
}
