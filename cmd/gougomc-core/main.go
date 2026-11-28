// GOUGOMC_CORE 程序入口。
package main

import (
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"gougomc/core/internal/nethernet"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/server"
	"gougomc/core/internal/transport/raknet"
	"gougomc/core/internal/world"
)

// Version 是当前服务端版本。
const Version = "0.14.0"

// online 是当前完成登录的玩家数，显示在服务器列表里。
var online atomic.Int32

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	var (
		addr      = flag.String("addr", ":19132", "RakNet 监听地址")
		name      = flag.String("name", "GOUGOMC", "服务器列表里显示的名称")
		subName   = flag.String("sub", "GOUGOMC_CORE", "服务器列表里显示的副标题")
		max       = flag.Int("max", 20, "服务器列表里显示的最大人数")
		gameMode  = flag.String("gamemode", "Survival", "服务器列表里显示的游戏模式")
		debug     = flag.Bool("debug", false, "记录每个来自未知地址的数据报与 NetherNet 协商细节，用于排查连接问题")
		identity  = flag.String("identity", "data/nethernet", "NetherNet 身份文件路径前缀（证书与签名密钥，不存在时生成）")
		anonymous = flag.Bool("allow-anonymous", false, "允许不带身份的 NetherNet 连接")
		worldDir  = flag.String("world", "data/world", "世界文件夹路径（含 db/ 与 level.dat，不存在时新建超平坦世界）")
	)
	flag.Parse()
	log.Printf("GOUGOMC_CORE %s (bedrock %s, protocol %d, %s %s/%s)",
		Version, protocol.CurrentVersion, protocol.CurrentProtocol, runtime.Version(), runtime.GOOS, runtime.GOARCH)

	wp, err := world.Open(*worldDir)
	if err != nil {
		log.Fatalf("打开世界 %s 失败: %v", *worldDir, err)
	}
	log.Printf("世界已就绪 名称=%q 出生点=%v 新建=%v", wp.Name(), wp.Spawn(), wp.IsNew())

	listener, err := raknet.Listen(*addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}
	listener.SetLogFunc(log.Printf)
	if *debug {
		listener.SetTraceFunc(log.Printf)
	}
	endpoint := nethernet.NewEndpoint(log.Printf)
	// NetherNet 协商：每个协商单独开一个随机端口的 UDP 套接字，不与上面的 RakNet 端口冲突。
	nether, err := nethernet.NewListener(*identity, log.Printf)
	if err != nil {
		log.Fatalf("加载 NetherNet 身份失败: %v", err)
	}
	nether.SetAllowAnonymous(*anonymous)
	nether.SetWorld(wp)
	if *debug {
		nether.SetTraceFunc(log.Printf)
	}
	endpoint.SetNegotiate(nether.Negotiate)
	log.Printf("NetherNet 身份已就绪 证书指纹=%s", nether.Fingerprint())
	refresh := func() {
		listener.SetPongData(protocol.PongData(*name, int(online.Load()), *max, listener.ID(), *subName, *gameMode, listener.Port()))
		endpoint.SetStatus(nethernet.Status{
			ServerName:     *name,
			Protocol:       protocol.CurrentProtocol,
			Version:        protocol.CurrentVersion,
			LevelName:      *subName,
			PlayerCount:    int(online.Load()),
			MaxPlayerCount: *max,
			GameType:       nethernet.GameType(*gameMode),
		})
	}
	refresh()

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		if err := wp.Close(); err != nil {
			log.Printf("关闭世界失败: %v", err)
		}
		listener.Close()
		nether.Close()
	}()

	// 定时刷写脏区块，限制崩溃时的编辑丢失。
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for range t.C {
			if err := wp.Save(); err != nil {
				log.Printf("定时保存世界失败: %v", err)
			}
		}
	}()

	// NetherNet 信令：与 UDP 共用端口号，客户端先探测这里的 HTTP，再决定走哪条通道。
	tcpAddr, err := net.ResolveTCPAddr("tcp", listener.Addr().String())
	if err != nil {
		log.Fatalf("解析 TCP 地址 %s 失败: %v", listener.Addr(), err)
	}
	tcpListener, err := net.ListenTCP("tcp", tcpAddr)
	if err != nil {
		log.Printf("NetherNet 信令未启动（监听 %s 失败: %v），客户端可能无法连接", tcpAddr, err)
	} else {
		httpServer := &http.Server{
			Handler:           endpoint.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			IdleTimeout:       30 * time.Second,
		}
		go func() {
			log.Printf("NetherNet 信令监听 %s（协商到 ICE 为止，DTLS 握手尚未实现）", tcpListener.Addr())
			if err := httpServer.Serve(tcpListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("NetherNet 信令结束: %v", err)
			}
		}()
	}

	log.Printf("监听 %s（已支持登录、加密与进入世界）", listener.Addr())
	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Fatalf("监听结束: %v", err)
		}
		online.Add(1)
		refresh()
		go handle(conn, wp, func() {
			online.Add(-1)
			refresh()
		})
	}
}

// handle 在一条连接上完成登录与进入世界，然后持续读取客户端的数据包。
func handle(conn *raknet.Conn, wp *world.Provider, onClosed func()) {
	remote := conn.RemoteAddr()
	log.Printf("连接建立 %s guid=%d mtu=%d", remote, conn.ID(), conn.MTU())
	defer func() {
		conn.Close()
		onClosed()
		log.Printf("连接断开 %s", remote)
	}()
	s, err := server.Login(conn, log.Printf)
	if err != nil {
		log.Printf("登录失败 %s: %v", remote, err)
		return
	}
	s.SetWorld(wp)
	id := s.Identity
	auth := "离线"
	switch {
	case id.Authenticated:
		auth = "Xbox Live 已验证"
	case id.Unverified:
		auth = "新式令牌，未校验"
	}
	log.Printf("登录成功 %s 名称=%q XUID=%q 身份=%s 认证=%s 设备=%d 版本=%s 地址=%q",
		remote, id.DisplayName, id.XUID, id.UUID, auth, s.Client.DeviceOS, s.Client.GameVersion, s.Client.ServerAddress)
	if err := s.Serve(); err != nil {
		log.Printf("会话结束 %s: %v", remote, err)
	}
	if err := wp.Save(); err != nil {
		log.Printf("会话结束保存世界失败: %v", err)
	}
}
