package nbt

import (
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	v := map[string]any{
		"name":    "minecraft:grass_block",
		"version": int32(18168865),
		"states": map[string]any{
			"snowy":    byte(0),
			"priority": int32(3),
			"label":    "abc",
			"flag":     byte(1),
		},
		"list":  []any{int32(1), int32(2), int32(3)},
		"empty": []any{},
		"ba":    []byte{1, 2, 3},
		"ia":    []int32{4, 5},
		"la":    []int64{6, 7},
		"f":     float32(1.5),
		"d":     float64(2.5),
		"nested": map[string]any{
			"x": int16(-3),
			"y": int64(-99),
		},
	}
	for _, e := range []Encoding{BigEndian, LittleEndian, NetworkLittleEndian} {
		b, err := Encode(v, e)
		if err != nil {
			t.Fatalf("e=%v encode: %v", e, err)
		}
		got, n, err := Decode(b, e)
		if err != nil {
			t.Fatalf("e=%v decode: %v", e, err)
		}
		if n != len(b) {
			t.Fatalf("e=%v consumed %d/%d", e, n, len(b))
		}
		if !reflect.DeepEqual(got, v) {
			t.Fatalf("e=%v mismatch:\n got %#v\nwant %#v", e, got, v)
		}
	}
}

func TestDecodeTruncated(t *testing.T) {
	for _, e := range []Encoding{BigEndian, LittleEndian, NetworkLittleEndian} {
		b, _ := Encode(map[string]any{"a": int32(1)}, e)
		for i := 0; i < len(b); i++ {
			if _, _, err := Decode(b[:i], e); err == nil {
				t.Fatalf("e=%v 截断到 %d 字节应报错", e, i)
			}
		}
	}
}

func TestNetworkVarint(t *testing.T) {
	// 网络模式 int32 为 zigzag varint：18168865 → c2 f0 a9 11（与 dragonfly 表一致）。
	b, err := Encode(map[string]any{"version": int32(18168865)}, NetworkLittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x0a, 0x00, 0x03, 0x07, 'v', 'e', 'r', 's', 'i', 'o', 'n', 0xc2, 0xf0, 0xa9, 0x11, 0x00}
	if !reflect.DeepEqual(b, want) {
		t.Fatalf("网络编码字节不符:\n got %x\nwant %x", b, want)
	}
}

func TestLevelDatHeader(t *testing.T) {
	// level.dat = 8 字节头（版本 int32 + 长度 int32，LE）+ 定宽小端 NBT。
	body, err := Encode(map[string]any{"SpawnX": int32(1), "SpawnY": int32(-60), "SpawnZ": int32(2), "LevelName": "w"}, LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	v, n, err := Decode(body, LittleEndian)
	if err != nil || n != len(body) {
		t.Fatalf("decode: %v n=%d/%d", err, n, len(body))
	}
	m := v.(map[string]any)
	if m["SpawnY"].(int32) != -60 || m["LevelName"].(string) != "w" {
		t.Fatalf("字段错误: %#v", m)
	}
}
