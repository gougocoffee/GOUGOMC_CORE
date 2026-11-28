package server_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"gougomc/core/internal/server"
	"gougomc/core/internal/testclient"
	"gougomc/core/internal/world"
)

// runSession 起一个进程内服务端会话，返回假客户端与世界。
func runSession(t *testing.T, cache bool, radius uint32) (*testclient.Client, *world.Provider) {
	t.Helper()
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return runSessionWith(t, wp, cache, radius), wp
}

// runSessionWith 用共享世界起一个会话（多人测试共用一个 Provider）。
func runSessionWith(t *testing.T, wp *world.Provider, cache bool, radius uint32) *testclient.Client {
	t.Helper()
	srv, cli := testclient.NewPipe()
	go func() {
		sess, err := server.Login(srv, func(string, ...any) {})
		if err != nil {
			return
		}
		sess.SetWorld(wp)
		_ = sess.Serve()
	}()
	c := testclient.New(cli)
	if err := c.Login(); err != nil {
		t.Fatal("login:", err)
	}
	if err := c.ResourcePacks(cache); err != nil {
		t.Fatal("resourcepacks:", err)
	}
	if err := c.EnterWorld(radius); err != nil {
		t.Fatal("enterworld:", err)
	}
	c.StartReader()
	return c
}

func idleFor(c *testclient.Client, pos [3]float32, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		_ = c.AuthInput(pos)
		time.Sleep(20 * time.Millisecond)
	}
}

// TestEarlySubChunkRequestBeforeInitialised 真机会在本地玩家初始化前请求子区块，
// 服务端必须即时应答，不能把这些首批请求当进世界杂包丢弃。
func TestEarlySubChunkRequestBeforeInitialised(t *testing.T) {
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, pipe := testclient.NewPipe()
	go func() {
		sess, err := server.Login(srv, func(string, ...any) {})
		if err != nil {
			return
		}
		sess.SetWorld(wp)
		_ = sess.Serve()
	}()
	c := testclient.New(pipe)
	defer c.Stop()
	if err := c.Login(); err != nil {
		t.Fatal("login:", err)
	}
	if err := c.ResourcePacks(true); err != nil {
		t.Fatal("resourcepacks:", err)
	}
	if err := c.EnterWorldWithHook(8, func() error {
		return c.SubChunkRequest([3]int32{0, 0, 0}, [][3]int8{{0, -4, 0}, {1, -4, 0}, {0, -4, 1}})
	}); err != nil {
		t.Fatal("enterworld:", err)
	}
	c.StartReader()
	sp := wp.Spawn()
	idleFor(c, [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}, 100*time.Millisecond)
	_, sub, _ := c.Stats()
	if sub == 0 {
		t.Fatal("初始化前的 SubChunkRequest 被丢弃，没有收到 SubChunk 应答")
	}
}

func TestFakeClientChunksFillRadius(t *testing.T) {
	c, wp := runSession(t, false, 8)
	defer c.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(c, pos, 2*time.Second)
	n, sub, _ := c.Stats()
	t.Logf("内联模式 收到 LevelChunk=%d SubChunk=%d", n, sub)
	if n < 40 {
		t.Fatalf("区块只加载出生点一小撮: %d 个（视距8 应≈200）", n)
	}
}

// TestFakeClientChunksBlobCache  真机启用 blob 缓存时区块也应铺满视距。
func TestFakeClientChunksBlobCache(t *testing.T) {
	c, wp := runSession(t, true, 8)
	defer c.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(c, pos, 2*time.Second)
	n, sub, _ := c.Stats()
	t.Logf("blob缓存模式 收到 LevelChunk=%d SubChunk=%d", n, sub)
	if n < 40 {
		t.Fatalf("blob缓存模式区块只加载出生点一小撮: %d 个", n)
	}
}

// TestFakeClientFlightToggle  双击起飞/取消飞行应正确切换能力位，取消后不残留飞行。
func TestFakeClientFlightToggle(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(c, pos, 300*time.Millisecond)

	_ = c.AuthInput(pos, 42) // StartFlying
	waitFlying(t, c, true)
	_ = c.AuthInput(pos, 43) // StopFlying
	waitFlying(t, c, false)
}

// TestFakeClientFlightAbility  真机另一主路径 RequestAbility(184) 起飞/取消。
func TestFakeClientFlightAbility(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(c, pos, 300*time.Millisecond)
	_ = c.Ability(true)
	waitFlying(t, c, true)
	_ = c.Ability(false)
	waitFlying(t, c, false)
}

// TestFakeClientCommands  /tp 触发 MovePlayer、/time set 触发 SetTime、/save 回确认。
func TestFakeClientCommands(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(c, pos, 200*time.Millisecond)

	_ = c.Command("/tp 32 -60 32")
	_ = c.Command("/time set day")
	_ = c.Command("/save")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		moved, tm := c.CmdStats()
		if moved && tm != nil && *tm == 1000 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	moved, tm := c.CmdStats()
	t.Fatalf("命令未生效 moved=%v time=%v", moved, tm)
}

// TestFakeClientMultiplayerChat  两个会话共享世界，A 的聊天应广播到 B。
func TestFakeClientMultiplayerChat(t *testing.T) {
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := runSessionWith(t, wp, false, 4)
	b := runSessionWith(t, wp, false, 4)
	defer a.Stop()
	defer b.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(a, pos, 200*time.Millisecond)
	idleFor(b, pos, 200*time.Millisecond)

	_ = a.Chat("hello-mp")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.Text(), "hello-mp") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("B 未收到 A 的聊天广播, B.Text=%q", b.Text())
}

// TestFakeClientPlayerVisibility  B 进世界后，A 应收到 PlayerList+AddPlayer（互相可见前置）。
func TestFakeClientPlayerVisibility(t *testing.T) {
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := runSessionWith(t, wp, false, 4)
	defer a.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(a, pos, 200*time.Millisecond)

	b := runSessionWith(t, wp, false, 4)
	defer b.Stop()
	idleFor(b, pos, 200*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		added, _, list := a.PresenceStats()
		if added >= 1 && list >= 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	added, removed, list := a.PresenceStats()
	t.Fatalf("A 未看见 B added=%d removed=%d list=%d", added, removed, list)
}

// TestFakeClientMoveBroadcast  B 走动后，A 应收到 MovePlayer(19)（互相看到移动）。
func TestFakeClientMoveBroadcast(t *testing.T) {
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := runSessionWith(t, wp, false, 4)
	defer a.Stop()
	sp := wp.Spawn()
	pos := [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}
	idleFor(a, pos, 200*time.Millisecond)

	b := runSessionWith(t, wp, false, 4)
	defer b.Stop()
	pos2 := [3]float32{pos[0] + 6, pos[1], pos[2] + 6}
	idleFor(b, pos2, 300*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if a.MoveSeen() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("A 未收到 B 的移动广播 MovePlayer")
}

// TestFakeClientFallDamage  生存模式摔落 5 格应扣 2 血（20→18）。
func TestFakeClientFallDamage(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/gamemode 0")
	time.Sleep(200 * time.Millisecond)
	sp := wp.Spawn()
	x, z := float32(sp[0])+0.5, float32(sp[2])+0.5
	_ = c.AuthInput([3]float32{x, -55, z})
	time.Sleep(50 * time.Millisecond)
	_ = c.AuthInput([3]float32{x, -60, z})
	time.Sleep(50 * time.Millisecond)
	_ = c.AuthInput([3]float32{x, -60, z})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h := c.HealthVal(); h != nil && *h < 19.5 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("摔落未扣血, health=%v", c.HealthVal())
}

// TestFakeClientBlockDrop  生存挖泥土应生成掉落物 AddItemActor。
func TestFakeClientBlockDrop(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/gamemode 0")
	time.Sleep(200 * time.Millisecond)
	pos := [3]int32{0, -62, 0}
	rid := wp.Block(pos[0], pos[1], pos[2])
	if rid == 0 {
		t.Fatal("测试位置不是方块")
	}
	_ = c.BreakBlock(pos, rid)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.DropsCount() > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("挖块未生成掉落物")
}

// TestFakeClientBlockPickup  挖块生成掉落物后，走到掉落物位置应触发拾取 TakeItemActor。
func TestFakeClientBlockPickup(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/gamemode 0")
	time.Sleep(200 * time.Millisecond)
	pos := [3]int32{0, -62, 0}
	rid := wp.Block(pos[0], pos[1], pos[2])
	if rid == 0 {
		t.Fatal("测试位置不是方块")
	}
	_ = c.BreakBlock(pos, rid)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && c.DropsCount() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if c.DropsCount() == 0 {
		t.Fatal("挖块未生成掉落物")
	}
	// 走到掉落物中心（方块中心 +0.5，掉落物 y=方块+0.25）。
	dropPos := [3]float32{float32(pos[0]) + 0.5, float32(pos[1]) + 0.25, float32(pos[2]) + 0.5}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = c.AuthInput(dropPos)
		if c.TakeCount() > 0 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("走到掉落物未触发拾取, takes=%d", c.TakeCount())
}

// TestFakeClientPickupInventory  拾取泥土后，权威背包窗口0首槽应为泥土(id=3)。
func TestFakeClientPickupInventory(t *testing.T) {
	c, wp := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/gamemode 0")
	time.Sleep(200 * time.Millisecond)
	pos := [3]int32{0, -62, 0}
	rid := wp.Block(pos[0], pos[1], pos[2])
	if rid == 0 {
		t.Fatal("测试位置不是方块")
	}
	_ = c.BreakBlock(pos, rid)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && c.DropsCount() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	dropPos := [3]float32{float32(pos[0]) + 0.5, float32(pos[1]) + 0.25, float32(pos[2]) + 0.5}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = c.AuthInput(dropPos)
		if h := c.HotbarFirst(); h != nil && *h == 3 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("拾取后背包首槽非泥土, hotbar=%v", c.HotbarFirst())
}

// TestFakeClientGiveClear  /give 泥土应进背包首槽，/clear 应清空。
func TestFakeClientGiveClear(t *testing.T) {
	c, _ := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/give dirt 5")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h := c.HotbarFirst(); h != nil && *h == 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h := c.HotbarFirst(); h == nil || *h != 3 {
		t.Fatalf("/give 后首槽非泥土, hotbar=%v", h)
	}
	_ = c.Command("/clear")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h := c.HotbarFirst(); h != nil && *h == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("/clear 后首槽未清空, hotbar=%v", c.HotbarFirst())
}

// TestFakeClientDropItem  客户端 Drop 请求应扣减权威背包并生成掉落物。
func TestFakeClientDropItem(t *testing.T) {
	c, _ := runSession(t, false, 4)
	defer c.Stop()
	_ = c.Command("/give dirt 5")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h := c.HotbarFirst(); h != nil && *h == 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = c.ItemStackDrop(0, 5)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.DropsCount() > 0 {
			if h := c.HotbarFirst(); h != nil && *h == 0 {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("丢弃未生成掉落物或未扣减背包, drops=%d hotbar=%v", c.DropsCount(), c.HotbarFirst())
}

func waitFlying(t *testing.T, c *testclient.Client, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, f := c.Stats()
		if f != nil && *f == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, _, f := c.Stats()
	t.Fatalf("飞行位期望 %v, 实际 %v", want, f)
}

// TestDumpAllPackets 诊断用：GOUGO_DUMP=/tmp/xxx 时把进世界前后的全部下行包落盘，
// 以便与 dragonfly+真机抓包逐包对比。
func TestDumpAllPackets(t *testing.T) {
	dir := os.Getenv("GOUGO_DUMP")
	if dir == "" {
		t.Skip("set GOUGO_DUMP to dump packets")
	}
	_ = os.MkdirAll(dir, 0o755)
	wp, err := world.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, pipe := testclient.NewPipe()
	go func() {
		sess, err := server.Login(srv, func(f string, a ...any) { t.Logf(f, a...) })
		if err != nil {
			return
		}
		sess.SetWorld(wp)
		_ = sess.Serve()
	}()
	c := testclient.New(pipe)
	c.Dump = dir
	if err := c.Login(); err != nil {
		t.Fatal("login:", err)
	}
	if err := c.ResourcePacks(true); err != nil {
		t.Fatal("resourcepacks:", err)
	}
	if err := c.EnterWorld(4); err != nil {
		t.Fatal("enterworld:", err)
	}
	c.StartReader()
	defer c.Stop()
	sp := wp.Spawn()
	idleFor(c, [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}, 300*time.Millisecond)
	if err := c.SubChunkRequest([3]int32{0, 0, 0}, [][3]int8{{0, -4, 0}}); err != nil {
		t.Fatal("subchunk request:", err)
	}
	idleFor(c, [3]float32{float32(sp[0]) + 0.5, float32(sp[1]) + 1.62, float32(sp[2]) + 0.5}, 500*time.Millisecond)
}
