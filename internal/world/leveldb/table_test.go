package leveldb

import (
	"fmt"
	"testing"
)

// memFile 实现 io.Writer + io.ReaderAt，用于 SSTable 往返测试。
type memFile struct{ b []byte }

func (m *memFile) Write(p []byte) (int, error) { m.b = append(m.b, p...); return len(p), nil }
func (m *memFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || int(off) > len(m.b) {
		return 0, fmt.Errorf("offset 越界")
	}
	n := copy(p, m.b[off:])
	if n < len(p) {
		return n, fmt.Errorf("短读")
	}
	return n, nil
}

func TestTableRoundTrip(t *testing.T) {
	var entries []kv
	for i := 0; i < 500; i++ {
		entries = append(entries, kv{[]byte(fmt.Sprintf("key%04d", i)), []byte(fmt.Sprintf("value-%d", i))})
	}
	var f memFile
	if err := writeTable(&f, entries); err != nil {
		t.Fatal(err)
	}
	tr, err := openTable(&f, int64(len(f.b)))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		got, ok, err := tr.get(e.key)
		if err != nil || !ok || string(got) != string(e.val) {
			t.Fatalf("get %q: %q ok=%v err=%v", e.key, got, ok, err)
		}
	}
	if _, ok, _ := tr.get([]byte("missing")); ok {
		t.Fatal("missing 不应存在")
	}
}
