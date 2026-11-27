// GOUGOMC_CORE 程序入口。
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"

	"gougomc/core/internal/protocol"
	"gougomc/core/internal/transport/raknet"
)

// Version 是当前服务端版本。
const Version = "0.2.0"

// online 是当前完成 RakNet 握手的连接数，显示在服务器列表里。
var online atomic.Int32

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	var (
		addr     = flag.String("addr", ":19132", "RakNet 监听地址")
		name     = flag.String("name", "GOUGOMC", "服务器列表里显示的名称")
		subName  = flag.String("sub", "GOUGOMC_CORE", "服务器列表里显示的副标题")
		max      = flag.Int("max", 20, "服务器列表里显示的最大人数")
		gameMode = flag.String("gamemode", "Survival", "服务器列表里显示的游戏模式")
	)
	flag.Parse()
	log.Printf("GOUGOMC_CORE %s (bedrock %s, protocol %d, %s %s/%s)",
		Version, protocol.CurrentVersion, protocol.CurrentProtocol, runtime.Version(), runtime.GOOS, runtime.GOARCH)

	listener, err := raknet.Listen(*addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}
	listener.SetLogFunc(log.Printf)
	refresh := func() {
		listener.SetPongData(protocol.PongData(*name, int(online.Load()), *max, listener.ID(), *subName, *gameMode, listener.Port()))
	}
	refresh()

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		listener.Close()
	}()

	log.Printf("监听 %s（当前只有 RakNet 传输层，入服流程尚未实现）", listener.Addr())
	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Fatalf("监听结束: %v", err)
		}
		online.Add(1)
		refresh()
		go handle(conn, func() {
			online.Add(-1)
			refresh()
		})
	}
}

// handle 在一条连接上循环读取上层数据包。传输层之上的入服流程尚未实现，这里只做记录。
func handle(conn *raknet.Conn, onClosed func()) {
	remote := conn.RemoteAddr()
	log.Printf("连接建立 %s guid=%d mtu=%d", remote, conn.ID(), conn.MTU())
	defer func() {
		conn.Close()
		onClosed()
		log.Printf("连接断开 %s", remote)
	}()
	for {
		b, err := conn.ReadPacket()
		if err != nil {
			return
		}
		log.Printf("收到上层包 %s id=0x%02x 长度=%d 头部=% x", remote, b[0], len(b), head(b))
	}
}

// head 返回包的前 24 字节，用于日志。
func head(b []byte) []byte {
	if len(b) > 24 {
		return b[:24]
	}
	return b
}
