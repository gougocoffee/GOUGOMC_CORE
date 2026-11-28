package protocol

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestStartGameBodyPrefix(t *testing.T) {
	b := StartGameBody("GougoMC", "world-1", [3]int32{0, 6, 0}, [3]float32{0.5, 6, 0.5}, 2)
	want := []byte{0x02, 0x01, 0x02, 0x00, 0x00, 0x00, 0x3f}
	if !bytes.Equal(b[:7], want) {
		t.Fatalf("StartGame 开头: % x，期望 % x", b[:7], want)
	}
}

func TestLevelChunkBodyPrefix(t *testing.T) {
	b := LevelChunkBody(0, -1, 4, []byte{9, 1, 0})
	want := []byte{0x00, 0x01, 0x00, 0x04, 0x00, 0x00, 0x00}
	if !bytes.Equal(b[:7], want) {
		t.Fatalf("LevelChunk 开头: % x，期望 % x", b[:7], want)
	}
}

func TestModeAbilities(t *testing.T) {
	cases := []struct {
		mode   int32
		flying bool
		want   uint32
	}{
		{GameModeSurvival, false, 0x3F},
		{GameModeCreative, false, 0xD3F},
		{GameModeCreative, true, 0xF3F},
		{GameModeAdventure, false, 0x3C},
		{GameModeSpectator, true, 0x3F},
	}
	for _, c := range cases {
		if got := ModeAbilities(c.mode, c.flying); got != c.want {
			t.Errorf("ModeAbilities(%d,%v)=0x%X, 期望 0x%X", c.mode, c.flying, got, c.want)
		}
	}
}

func TestParseChatMessage(t *testing.T) {
	b := []byte{0, 1, TextTypeChat}
	b = putString(b, "Steve")
	b = putString(b, "/gamemode creative")
	b = putString(b, "")
	b = putString(b, "")
	b = append(b, 0)
	msg, ok := ParseChatMessage(b)
	if !ok || msg != "/gamemode creative" {
		t.Fatalf("ParseChatMessage = %q,%v, 期望 /gamemode creative,true", msg, ok)
	}
	// 非聊天类型不解析。
	sys := TextSystemBody("你好")
	if _, ok := ParseChatMessage(sys); ok {
		t.Fatal("系统消息不应被当作聊天解析")
	}
}

// TestSetActorDataMatchesDragonfly 用真机抓包（dragonfly v0.11.6 + 协议 2225，
// 100 字节）做基准，逐字节校验本地玩家元数据编码。此前只发 flags=0 与名字两项，
// 缺 HasGravity/HasCollision，导致取消飞行后客户端不落地。
func TestSetActorDataMatchesDragonfly(t *testing.T) {
	// 抓包内容：runtimeID=1，17 项元数据，flags=844459290443776
	// （ShowName|AlwaysShowName|Climb|Breathing|HasCollision|HasGravity）。
	const wantHex = "01110007078080c680808280030300000004040407474f55474f4d430701012c0108020200090000000f0202001a0000" +
		"002603030000803f2a01012c013503039a99193f3603036666e63f51000001540404005c070700810100000083010707" +
		"00000000"
	want, err := hex.DecodeString(wantHex)
	if err != nil {
		t.Fatalf("基准数据解码失败: %v", err)
	}
	got := SetActorDataBody(1, "GOUGOMC", true)
	if len(got) != len(want) {
		t.Fatalf("长度 %d，期望 %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 字节 %02x，期望 %02x（整段 %x）", i, got[i], want[i], got)
		}
	}
	// 旁观模式不参与碰撞：清掉 HasCollision 位。
	if flags := LocalPlayerFlags(false); flags&EntityDataFlagHasCollision != 0 {
		t.Fatalf("旁观模式标志仍含碰撞位: 0x%X", flags)
	}
	// 创造模式必须同时带重力与碰撞。
	if flags := LocalPlayerFlags(true); flags&EntityDataFlagHasGravity == 0 || flags&EntityDataFlagHasCollision == 0 {
		t.Fatalf("创造模式标志缺重力或碰撞: 0x%X", flags)
	}
}
