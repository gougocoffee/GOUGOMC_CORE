package world

import "testing"

// 向量与 dragonfly 使用的 cespare/xxhash v2.3.0（种子 0）逐一对齐。
func TestXXHash64(t *testing.T) {
	cases := []struct {
		in   []byte
		want uint64
	}{
		{nil, 0xef46db3751d8e999},
		{[]byte{1, 2, 3}, 0x743e13ee0c4ee5a5},
	}
	for _, c := range cases {
		if got := XXHash64(c.in); got != c.want {
			t.Fatalf("XXHash64(%v)=%016x 期望 %016x", c.in, got, c.want)
		}
	}
}
