package server

import (
	"io"
	"net"
	"testing"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
	"gougomc/core/internal/world"
)

// testWorld 打开一个临时超平坦世界供测试绑定。
func testWorld(t *testing.T) *world.Provider {
	t.Helper()
	p, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试世界: %v", err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func TestChunkCoord(t *testing.T) {
	cases := []struct {
		v    float32
		want int32
	}{
		{0, 0}, {15.9, 0}, {16, 1}, {31.9, 1},
		{-0.1, -1}, {-1, -1}, {-16, -1}, {-17, -2},
	}
	for _, c := range cases {
		if got := chunkCoord(c.v); got != c.want {
			t.Errorf("chunkCoord(%v)=%d，期望 %d", c.v, got, c.want)
		}
	}
}

// recTransport 记录所有写出的批次，供流式补发测试断言。
type recTransport struct{ writes [][]byte }

func (r *recTransport) ReadPacket() ([]byte, error) { return nil, io.EOF }
func (r *recTransport) WritePacket(b []byte) error  { r.writes = append(r.writes, b); return nil }
func (r *recTransport) RemoteAddr() net.Addr        { return pipeAddr{} }

func (r *recTransport) packetIDs(t *testing.T) []uint32 {
	t.Helper()
	codec := batch.NewStream()
	var ids []uint32
	for _, w := range r.writes {
		ps, err := codec.Decode(w)
		if err != nil {
			t.Fatalf("解码写出批次: %v", err)
		}
		for _, p := range ps {
			id, _, _, _, err := wire.Header(p)
			if err != nil {
				t.Fatalf("读包头: %v", err)
			}
			ids = append(ids, id)
		}
	}
	return ids
}

func TestStreamChunksBudgetAndCircle(t *testing.T) {
	rec := &recTransport{}
	s := &Session{
		conn: rec, codec: batch.NewStream(), logf: func(string, ...any) {},
		sentChunks: map[[2]int32]bool{}, viewRadius: 2, lastCenter: [2]int32{0, 0},
		world: testWorld(t),
	}
	if err := s.streamChunks(0, 0, [3]int32{0, 6, 0}); err != nil {
		t.Fatal(err)
	}
	// 首次调用会补发发布范围（对照 dragonfly 每跨一个方块就重发）。
	if !s.lastPublishValid() {
		t.Fatal("首次调用应发送发布范围更新")
	}
	if len(s.sentChunks) != chunksPerTick {
		t.Fatalf("首 tick 补发 %d 个区块，期望限流 %d", len(s.sentChunks), chunksPerTick)
	}
	if !s.sentChunks[[2]int32{0, 0}] {
		t.Fatal("应优先补发玩家所在区块 (0,0)")
	}
	// 方块坐标没变，就不再补发发布范围。
	before := countPackets(t, rec, protocol.PacketNetworkChunkPublisherUpdate)
	for i := 0; i < 3; i++ {
		if err := s.streamChunks(0, 0, [3]int32{0, 6, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if after := countPackets(t, rec, protocol.PacketNetworkChunkPublisherUpdate); after != before {
		t.Fatalf("方块坐标未变时不应重复发布范围更新（%d→%d）", before, after)
	}
	// 圆外区块 (4,4)：dx²+dz²=32 > r²=4（视距 2，对照 dragonfly 只铺到协商视距），连发多 tick 也不应出现。
	for i := 0; i < 10; i++ {
		if err := s.streamChunks(0, 0, [3]int32{0, 6, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if s.sentChunks[[2]int32{4, 4}] {
		t.Fatal("圆外区块 (4,4) 不应被补发")
	}
	if !s.sentChunks[[2]int32{1, 1}] || !s.sentChunks[[2]int32{2, 0}] || !s.sentChunks[[2]int32{0, 2}] {
		t.Fatal("圆内区块 (1,1)/(2,0)/(0,2) 应被补发")
	}
	if s.sentChunks[[2]int32{2, 2}] {
		t.Fatal("dx²+dz²=8 > r²=4 的 (2,2) 不应被补发")
	}
}

func TestStreamChunksPublisherOnMove(t *testing.T) {
	rec := &recTransport{}
	s := &Session{
		conn: rec, codec: batch.NewStream(), logf: func(string, ...any) {},
		sentChunks: map[[2]int32]bool{}, viewRadius: 2, lastCenter: [2]int32{0, 0},
		world: testWorld(t),
	}
	if err := s.streamChunks(1, 0, [3]int32{16, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if s.lastCenter != [2]int32{1, 0} {
		t.Fatalf("跨区块后中心应更新为 (1,0)，实际 %v", s.lastCenter)
	}
	var publishers int
	for _, id := range rec.packetIDs(t) {
		if id == protocol.PacketNetworkChunkPublisherUpdate {
			publishers++
		}
	}
	if publishers != 1 {
		t.Fatalf("跨区块应发送 1 次发布范围更新，实际 %d", publishers)
	}
}

func TestInputFlags(t *testing.T) {
	body := make([]byte, 32)
	// 偏移 32 起：计数 2 + zigzag(42)=84 + zigzag(43)=86。
	body = append(body, 0x02, 0x54, 0x56)
	got := inputFlags(body)
	if len(got) != 2 || got[0] != 42 || got[1] != 43 {
		t.Fatalf("inputFlags = %v, 期望 [42 43]", got)
	}
	if inputFlags(make([]byte, 10)) != nil {
		t.Fatal("过短负载应返回 nil")
	}
}

func TestSetFlyingCreative(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 1}
	if err := s.setFlying(true); err != nil {
		t.Fatal(err)
	}
	if !s.flying {
		t.Fatal("创造模式应允许起飞")
	}
	if len(tr.writes) != 2 {
		t.Fatalf("应回送 62/187 两包，实际 %d", len(tr.writes))
	}
	// 状态未变不再发包（守卫去重，避免飞行中每 tick 重发）。
	if err := s.setFlying(true); err != nil {
		t.Fatal(err)
	}
	if len(tr.writes) != 2 {
		t.Fatalf("状态未变不应重复发包，实际 %d", len(tr.writes))
	}
	if err := s.setFlying(false); err != nil {
		t.Fatal(err)
	}
	if s.flying {
		t.Fatal("创造模式应允许停飞")
	}
}

func TestParseGameMode(t *testing.T) {
	cases := map[string]int32{
		"0": 0, "survival": 0, "生存": 0,
		"1": 1, "c": 1, "创造": 1,
		"2": 2, "adventure": 2, "冒险": 2,
		"3": 3, "sp": 3, "旁观": 3,
	}
	for arg, want := range cases {
		got, ok := parseGameMode(arg)
		if !ok || got != want {
			t.Errorf("parseGameMode(%q)=%d,%v, 期望 %d,true", arg, got, ok, want)
		}
	}
	if _, ok := parseGameMode("xyz"); ok {
		t.Fatal("未知模式应返回 false")
	}
}

func TestSetGameModePackets(t *testing.T) {
	tr := &recTransport{}
	s := &Session{conn: tr, codec: batch.NewStream(), logf: func(string, ...any) {}, gameMode: 1}
	if err := s.setGameMode(protocol.GameModeSpectator); err != nil {
		t.Fatal(err)
	}
	if s.gameMode != protocol.GameModeSpectator || !s.flying {
		t.Fatal("旁观模式应强制飞行")
	}
	ids := tr.packetIDs(t)
	want := []uint32{protocol.PacketSetPlayerGameType, protocol.PacketUpdateAbilities, protocol.PacketSetActorData, protocol.PacketText}
	if len(ids) != len(want) {
		t.Fatalf("发包序列 %v, 期望 %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("发包序列 %v, 期望 %v", ids, want)
		}
	}
}

func TestParseUUID(t *testing.T) {
	u := parseUUID("97020f84-ceaf-30d4-81e7-f9104c9de18b")
	if u[0] != 0x97 || u[15] != 0x8b {
		t.Fatalf("parseUUID 首尾字节错误: %x", u)
	}
	if parseUUID("bad") != [16]byte{} {
		t.Fatal("非法 UUID 应返回全零")
	}
}

// TestParseChunkRadiusZigzag 锁死视距请求的 zigzag 语义：真机上报的原始字节是
// 0x0A（= 5 区块），按无符号变长解析会读成 10，发布范围随之翻倍成 160 格，
// 客户端只有 80 格的方块，80 格外就成了虚空。
func TestParseChunkRadiusZigzag(t *testing.T) {
	cases := []struct {
		body []byte
		want uint32
	}{
		{[]byte{0x0A}, 5},  // 客户端默认视距 5
		{[]byte{0x0C}, 6},  // zigzag(6)=12
		{[]byte{0x10}, 8},  // zigzag(8)=16
		{[]byte{0x04}, 4},  // 下限钳制
		{[]byte{0x50}, 16}, // zigzag(40)=80，超上限钳制到 16
	}
	for _, c := range cases {
		got, err := parseChunkRadius(c.body)
		if err != nil {
			t.Fatalf("% x 解析失败: %v", c.body, err)
		}
		if got != c.want {
			t.Fatalf("% x = %d，期望 %d", c.body, got, c.want)
		}
	}
	// 下发的 ChunkRadiusUpdated 必须与真机抓包同字节（5 → 0x0A）。
	if b := wire.PutZigzag32(nil, 5); len(b) != 1 || b[0] != 0x0A {
		t.Fatalf("PutZigzag32(5) = % x，期望 0a", b)
	}
}

// lastPublishValid 判断发布范围是否已初始化（对照 dragonfly 每方块重发）。
func (s *Session) lastPublishValid() bool { return s.lastPublish != [3]int32{} }

// countPackets 统计某类包出现次数。
func countPackets(t *testing.T, rec *recTransport, want uint32) int {
	t.Helper()
	n := 0
	for _, id := range rec.packetIDs(t) {
		if id == want {
			n++
		}
	}
	return n
}
