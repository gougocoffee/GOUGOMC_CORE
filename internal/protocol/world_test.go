package protocol

import (
	"bytes"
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
