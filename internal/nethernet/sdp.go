package nethernet

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Offer 是客户端 SDP 提议里服务端协商时要用到的部分。
type Offer struct {
	ICEUfrag        string      // ICE 用户名片段
	ICEPwd          string      // ICE 密码
	FingerprintAlgo string      // 客户端 DTLS 证书指纹的算法，例如 sha-256
	Fingerprint     string      // 指纹，冒号分隔的大写十六进制
	Setup           string      // 客户端的 DTLS 角色意愿：actpass、active 或 passive
	Candidates      []Candidate // 客户端的网络地址
	SCTPPort        int         // 客户端的 SCTP 端口
	MaxMessageSize  int         // 客户端允许的单条最大消息字节数，未给出时为 0
	Identity        []byte      // a=identity 的原文，客户端匿名时为 nil
}

// Candidate 是一个 ICE 候选地址。本实现只处理 UDP 主机候选。
type Candidate struct {
	Foundation string
	Component  int    // 1 表示 RTP/数据所在的传输组件
	Transport  string // udp
	Address    string
	Port       int
	Type       string // host、srflx 等
}

var errBadSDP = errors.New("SDP 格式错误")

// ParseOffer 解析客户端发来的 SDP 提议。只读取协商需要的字段，其余忽略。
func ParseOffer(b []byte) (Offer, error) {
	var o Offer
	seenMedia := false
	for _, raw := range bytes.Split(b, []byte{'\n'}) {
		line := strings.TrimSuffix(string(raw), "\r")
		if line == "" {
			continue
		}
		if len(line) < 2 || line[1] != '=' {
			return o, fmt.Errorf("%w: 无法识别的行 %q", errBadSDP, line)
		}
		key, value := line[0], line[2:]
		switch key {
		case 'm':
			// m=application <port> UDP/DTLS/SCTP webrtc-datachannel
			if seenMedia {
				return o, fmt.Errorf("%w: 只支持一个媒体描述", errBadSDP)
			}
			seenMedia = true
			fields := strings.Fields(value)
			if len(fields) < 3 || fields[0] != "application" || fields[2] != "UDP/DTLS/SCTP" {
				return o, fmt.Errorf("%w: 不支持的媒体描述 %q", errBadSDP, value)
			}
		case 'a':
			name, arg, _ := strings.Cut(value, ":")
			switch name {
			case "candidate":
				c, err := parseCandidate(arg)
				if err != nil {
					return o, err
				}
				o.Candidates = append(o.Candidates, c)
			case "ice-ufrag":
				o.ICEUfrag = arg
			case "ice-pwd":
				o.ICEPwd = arg
			case "fingerprint":
				algo, fp, ok := strings.Cut(arg, " ")
				if !ok {
					return o, fmt.Errorf("%w: fingerprint %q 无效", errBadSDP, arg)
				}
				o.FingerprintAlgo, o.Fingerprint = strings.ToLower(algo), fp
			case "setup":
				o.Setup = arg
			case "sctp-port":
				port, err := strconv.Atoi(arg)
				if err != nil || port <= 0 || port > 65535 {
					return o, fmt.Errorf("%w: sctp-port %q 无效", errBadSDP, arg)
				}
				o.SCTPPort = port
			case "max-message-size":
				size, err := strconv.ParseUint(arg, 10, 32)
				if err != nil {
					return o, fmt.Errorf("%w: max-message-size %q 无效", errBadSDP, arg)
				}
				o.MaxMessageSize = int(size)
			case "identity":
				o.Identity = []byte(arg)
			}
		}
	}
	switch {
	case !seenMedia:
		return o, fmt.Errorf("%w: 缺少媒体描述", errBadSDP)
	case o.ICEUfrag == "":
		return o, fmt.Errorf("%w: 缺少 ice-ufrag", errBadSDP)
	case o.ICEPwd == "":
		return o, fmt.Errorf("%w: 缺少 ice-pwd", errBadSDP)
	case o.Fingerprint == "":
		return o, fmt.Errorf("%w: 缺少 fingerprint", errBadSDP)
	case o.FingerprintAlgo != "sha-256":
		return o, fmt.Errorf("%w: 只支持 sha-256 指纹，收到 %q", errBadSDP, o.FingerprintAlgo)
	case o.SCTPPort == 0:
		return o, fmt.Errorf("%w: 缺少 sctp-port", errBadSDP)
	case len(o.Candidates) == 0:
		return o, fmt.Errorf("%w: 没有候选地址", errBadSDP)
	}
	switch o.Setup {
	case "actpass", "active", "passive":
	default:
		return o, fmt.Errorf("%w: 不支持的 setup %q", errBadSDP, o.Setup)
	}
	return o, nil
}

// parseCandidate 解析 a=candidate 的参数部分。
//
//	candidate:<foundation> <component-id> <transport> <priority> <address> <port> typ <type> [其余忽略]
func parseCandidate(arg string) (Candidate, error) {
	f := strings.Fields(arg)
	if len(f) < 8 || f[6] != "typ" {
		return Candidate{}, fmt.Errorf("%w: 无法识别的候选 %q", errBadSDP, arg)
	}
	component, err := strconv.Atoi(f[1])
	if err != nil || component != 1 {
		return Candidate{}, fmt.Errorf("%w: 只支持组件 1 的候选 %q", errBadSDP, arg)
	}
	if f[2] != "udp" {
		return Candidate{}, fmt.Errorf("%w: 只支持 UDP 候选 %q", errBadSDP, arg)
	}
	port, err := strconv.Atoi(f[5])
	if err != nil || port <= 0 || port > 65535 {
		return Candidate{}, fmt.Errorf("%w: 候选端口无效 %q", errBadSDP, arg)
	}
	return Candidate{Foundation: f[0], Component: component, Transport: f[2], Address: f[4], Port: port, Type: f[7]}, nil
}

// AnswerSetup 根据客户端的角色意愿决定服务端在应答里声明的 DTLS 角色。
// 客户端愿意当主动方时由它先发 ClientHello，服务端当被动方；
// 只有客户端明确要当被动方时，服务端才当主动方。
func AnswerSetup(offerSetup string) (string, error) {
	switch offerSetup {
	case "actpass", "active":
		return "passive", nil
	case "passive":
		return "active", nil
	}
	return "", fmt.Errorf("不支持的 setup %q", offerSetup)
}
