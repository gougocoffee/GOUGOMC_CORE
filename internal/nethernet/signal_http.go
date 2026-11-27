// Package nethernet 实现 NetherNet 通道：客户端通过 HTTP 信令协商一条 WebRTC 连接，
// 再在数据通道里收发 RakNet 报文。本文件是 HTTP 信令端点。
package nethernet

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
)

// Status 是客户端在服务器列表里看到的服务器状态。
type Status struct {
	ServerName     string `json:"name"`
	Protocol       int    `json:"protocol"`
	Version        string `json:"version"`
	LevelName      string `json:"level"`
	PlayerCount    int    `json:"players"`
	MaxPlayerCount int    `json:"maxPlayers"`
	GameType       int    `json:"gameType"`
}

// 游戏模式的数值，与服务器状态里的 gameType 一致。
const (
	GameTypeSurvival int = iota
	GameTypeCreative
	GameTypeAdventure
)

// GameType 把服务器列表公告里用的游戏模式名称换成数值，未知名称按生存处理。
func GameType(name string) int {
	switch name {
	case "Creative":
		return GameTypeCreative
	case "Adventure":
		return GameTypeAdventure
	}
	return GameTypeSurvival
}

// maxOfferBytes 是 SDP 提议允许的最大体积。
const maxOfferBytes = 1 << 20

// Negotiate 用客户端的 SDP 提议生成 SDP 应答。networkID 是路径里的网络编号。
type Negotiate func(networkID string, offer []byte) (answer []byte, err error)

// ErrNoNegotiator 表示当前没有可以处理协商的组件。
var ErrNoNegotiator = errors.New("尚无协商组件")

// Endpoint 处理 NetherNet 的 HTTP 信令请求：
//
//	GET  /v1/join              返回服务器状态
//	POST /v1/join/{networkID}  请求体为 SDP 提议，应答体为 SDP 应答
type Endpoint struct {
	status    atomic.Pointer[[]byte]
	negotiate atomic.Pointer[Negotiate]
	logf      func(string, ...any)
	handler   http.Handler
}

// NewEndpoint 创建端点。logf 可以为 nil。
func NewEndpoint(logf func(string, ...any)) *Endpoint {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	e := &Endpoint{logf: logf}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/join", e.handlePing)
	mux.HandleFunc("POST /v1/join/{networkID}", e.handleOffer)
	e.handler = mux
	return e
}

// SetStatus 更新对外公布的服务器状态。
func (e *Endpoint) SetStatus(s Status) {
	b, err := marshalJSON(s)
	if err != nil {
		e.logf("生成服务器状态失败: %v", err)
		return
	}
	e.status.Store(&b)
}

// SetNegotiate 设置处理 SDP 协商的函数。传 nil 表示暂不处理协商。
func (e *Endpoint) SetNegotiate(n Negotiate) {
	if n == nil {
		e.negotiate.Store(nil)
		return
	}
	e.negotiate.Store(&n)
}

// Handler 返回可以交给 http.Server 的处理器。
func (e *Endpoint) Handler() http.Handler { return e.handler }

func (e *Endpoint) handlePing(w http.ResponseWriter, _ *http.Request) {
	// 不复用连接：客户端每次探测都会新建连接。
	w.Header().Set("Connection", "close")
	status := e.status.Load()
	if status == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(*status)
}

func (e *Endpoint) handleOffer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	networkID := r.PathValue("networkID")
	if _, err := strconv.ParseUint(networkID, 10, 64); err != nil {
		writeText(w, http.StatusBadRequest, "Expected /v1/join/{networkID}")
		return
	}
	offer, err := io.ReadAll(io.LimitReader(r.Body, maxOfferBytes+1))
	if err != nil || len(offer) == 0 || len(offer) > maxOfferBytes {
		writeText(w, http.StatusBadRequest, "Missing SDP offer in request body")
		return
	}
	n := e.negotiate.Load()
	if n == nil {
		e.logf("收到 SDP 提议（网络编号 %s，%d 字节），但协商尚未实现:\n%s", networkID, len(offer), offer)
		writeText(w, http.StatusServiceUnavailable, "Service unavailable")
		return
	}
	answer, err := (*n)(networkID, offer)
	if err != nil {
		e.logf("处理 SDP 提议失败（网络编号 %s）: %v", networkID, err)
		writeText(w, http.StatusInternalServerError, "An error has occurred while handling this request")
		return
	}
	w.Header().Set("Content-Type", "application/sdp")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(answer)
}

func writeText(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(text))
}

func marshalJSON(s Status) ([]byte, error) {
	return json.Marshal(s)
}
