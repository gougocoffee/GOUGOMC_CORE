package leveldb

import (
	"fmt"
	"testing"
)

func TestDBRoundTrip(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		if err := d.Put([]byte(fmt.Sprintf("k%03d", i)), []byte(fmt.Sprintf("v%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// 重新打开（memtable 已刷成 table）。
	d2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	for i := 0; i < 300; i++ {
		v, ok := d2.Get([]byte(fmt.Sprintf("k%03d", i)))
		if !ok || string(v) != fmt.Sprintf("v%d", i) {
			t.Fatalf("get k%03d: %q ok=%v", i, v, ok)
		}
	}
	// 覆盖写 + 再开。
	if err := d2.Put([]byte("k000"), []byte("updated")); err != nil {
		t.Fatal(err)
	}
	d2.Close()
	d3, _ := Open(dir)
	defer d3.Close()
	if v, ok := d3.Get([]byte("k000")); !ok || string(v) != "updated" {
		t.Fatalf("覆盖写: %q ok=%v", v, ok)
	}
}
