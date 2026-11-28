package block

import "testing"

func TestKnownRuntimeIDs(t *testing.T) {
	if err := Err(); err != nil {
		t.Fatal(err)
	}
	if Count() != 23960 {
		t.Fatalf("状态总数 = %d，期望 23960", Count())
	}
	cases := map[string]uint32{
		"minecraft:air":         18894,
		"minecraft:stone":       3317,
		"minecraft:dirt":        14825,
		"minecraft:grass_block": 16313,
		"minecraft:bedrock":     19770,
	}
	for name, want := range cases {
		got, ok := StateToRuntimeID(name, nil)
		if !ok || got != want {
			t.Fatalf("%s 默认状态 runtimeID = %d(ok=%v)，期望 %d", name, got, ok, want)
		}
	}
	if AirRuntimeID() != 18894 {
		t.Fatalf("AirRuntimeID = %d", AirRuntimeID())
	}
}

func TestRoundTrip(t *testing.T) {
	for _, rid := range []uint32{0, 1, 3317, 16313, 18894, 19770, 23959} {
		s, ok := RuntimeIDToState(rid)
		if !ok {
			t.Fatalf("rid %d 无状态", rid)
		}
		got, ok := StateToRuntimeID(s.Name, s.Properties)
		if !ok || got != rid {
			t.Fatalf("rid %d (%s) 往返 = %d(ok=%v)", rid, s.Name, got, ok)
		}
	}
}

func TestFillDefaults(t *testing.T) {
	// oak_log 默认 pillar_axis=y（rid 1899）；缺字段时应补齐默认值并命中。
	got, ok := StateToRuntimeID("minecraft:oak_log", map[string]any{})
	if !ok || got != 1899 {
		t.Fatalf("补齐默认 = %d(ok=%v)，期望 1899", got, ok)
	}
	// 显式 pillar_axis=x 应是另一个 runtimeID。
	xAxis, ok := StateToRuntimeID("minecraft:oak_log", map[string]any{"pillar_axis": "x"})
	if !ok || xAxis == 1899 {
		t.Fatalf("pillar_axis=x = %d(ok=%v)，应不同于 1899", xAxis, ok)
	}
	// 未知方块返回 false。
	if _, ok := StateToRuntimeID("minecraft:not_a_real_block", nil); ok {
		t.Fatal("未知方块不应命中")
	}
}
