// Package protocol 定义 GOUGOMC_CORE 针对的基岩版游戏版本与协议号。
package protocol

const (
	// CurrentProtocol 是目标版本使用的游戏协议号，客户端在 RequestNetworkSettings 里携带。
	CurrentProtocol = 2225
	// CurrentVersion 是目标游戏版本。
	CurrentVersion = "1.26.60"
)
