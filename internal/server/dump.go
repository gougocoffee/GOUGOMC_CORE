package server

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
)

// 下行/上行包落盘序号（全局自增，保证文件名顺序即发送顺序）。
var (
	dumpInSeq  int64
	dumpOutSeq int64
)

// dumpInbound 在上行落盘目录（环境变量 GOUGO_DUMP_IN）非空时，把收到的包负载写成
// <目录>/in-<序号>-<包ID>.bin，事后再用 gophertunnel 反射解码逐字段核对客户端上报。
func dumpInbound(id uint32, body []byte) {
	dir := os.Getenv("GOUGO_DUMP_IN")
	if dir == "" {
		return
	}
	n := atomic.AddInt64(&dumpInSeq, 1)
	name := filepath.Join(dir, fmt.Sprintf("in-%05d-%d.bin", n, id))
	_ = os.WriteFile(name, body, 0o644)
}

// dumpOutbound 在下行落盘目录（环境变量 GOUGO_DUMP_OUT）非空时，把发出的包负载写成
// <目录>/out-<序号>-<包ID>.bin。
func dumpOutbound(id uint32, body []byte) {
	dir := os.Getenv("GOUGO_DUMP_OUT")
	if dir == "" {
		return
	}
	n := atomic.AddInt64(&dumpOutSeq, 1)
	name := filepath.Join(dir, fmt.Sprintf("out-%05d-%d.bin", n, id))
	_ = os.WriteFile(name, body, 0o644)
}
