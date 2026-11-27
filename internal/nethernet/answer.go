package nethernet

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// localDescription 是应答里要写给客户端的本端参数。
type localDescription struct {
	ICEUfrag    string
	ICEPwd      string
	Fingerprint string // 本端 DTLS 证书的 SHA-256 指纹
	Setup       string // passive 表示等客户端先发 DTLS ClientHello
	Candidates  []localCandidate
	Identity    string // a=identity 的取值，已 base64
}

// localCandidate 是本端的一个主机候选地址。
type localCandidate struct {
	Address string
	Port    int
}

const (
	// maxMessageSize 是数据通道单条消息的上限，与客户端一致。
	maxMessageSize = 262144
	sctpPort       = 5000
	// hostCandidatePriority 是主机候选的优先级：类型 126、本地偏好 65535、组件 1。
	// 客户端按它排序尝试候选，数值只需合理。
	hostCandidatePriority = 126<<24 | 65535<<8 | (256 - 1)
)

// encodeAnswer 把本端参数写成 SDP 应答。字段与顺序和参考实现一致，行尾用 CRLF。
func encodeAnswer(d localDescription) ([]byte, error) {
	if len(d.Candidates) == 0 {
		return nil, fmt.Errorf("没有可用的本端候选地址")
	}
	if d.Setup != "passive" && d.Setup != "active" {
		return nil, fmt.Errorf("不支持的 DTLS 角色 %q", d.Setup)
	}
	var sessionID [8]byte
	if _, err := rand.Read(sessionID[:]); err != nil {
		return nil, err
	}

	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteString("\r\n") }
	line("v=0")
	line("o=- " + strconv.FormatUint(binary.LittleEndian.Uint64(sessionID[:]), 10) + " 2 IN IP4 127.0.0.1")
	line("s=-")
	line("t=0 0")
	line("a=group:BUNDLE 0")
	line("a=extmap-allow-mixed")
	line("a=msid-semantic: WMS")
	if d.Identity != "" {
		line("a=identity:" + d.Identity)
	}

	// 媒体描述的端口与连接地址取默认候选：优先 IPv4。
	def := d.Candidates[0]
	for _, c := range d.Candidates {
		if ip := net.ParseIP(c.Address); ip != nil && ip.To4() != nil {
			def = c
			break
		}
	}
	addrType := "IP4"
	if ip := net.ParseIP(def.Address); ip != nil && ip.To4() == nil {
		addrType = "IP6"
	}
	line(fmt.Sprintf("m=application %d UDP/DTLS/SCTP webrtc-datachannel", def.Port))
	line("c=IN " + addrType + " " + def.Address)
	for i, c := range d.Candidates {
		var foundation [4]byte
		if _, err := rand.Read(foundation[:]); err != nil {
			return nil, err
		}
		line(fmt.Sprintf("a=candidate:%d 1 udp %d %s %d typ host generation 0 network-id %d",
			binary.BigEndian.Uint32(foundation[:]), hostCandidatePriority, c.Address, c.Port, i+1))
	}
	line("a=ice-ufrag:" + d.ICEUfrag)
	line("a=ice-pwd:" + d.ICEPwd)
	line("a=ice-options:trickle")
	line("a=fingerprint:sha-256 " + d.Fingerprint)
	line("a=setup:" + d.Setup)
	line("a=mid:0")
	line("a=sctp-port:" + strconv.Itoa(sctpPort))
	line("a=max-message-size:" + strconv.Itoa(maxMessageSize))
	return []byte(b.String()), nil
}

// gatherHostCandidates 收集本机所有接口上端口为 port 的主机候选地址。
// 回环、链路本地、组播地址不列：客户端在模拟器或别的机器上，够不着这些地址。
// IPv4 排在前面，客户端会优先尝试。
func gatherHostCandidates(port int) []localCandidate {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var v4, v6 []localCandidate
	seen := make(map[string]bool)
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP
		if v := ip.To4(); v != nil {
			ip = v
		}
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsInterfaceLocalMulticast() {
			continue
		}
		s := ip.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		if ip.To4() != nil {
			v4 = append(v4, localCandidate{Address: s, Port: port})
		} else {
			v6 = append(v6, localCandidate{Address: s, Port: port})
		}
	}
	return append(v4, v6...)
}

// randomICECredentials 生成 ICE 的用户名片段与密码，字符集为 base64 的 64 个字符。两者取自各自的随机字节。
func randomICECredentials() (ufrag, pwd string, err error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	pick := func(n int) (string, error) {
		raw := make([]byte, n)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		var sb strings.Builder
		for _, v := range raw {
			// 256 是 64 的整数倍，直接取余不会有偏差。
			sb.WriteByte(alphabet[int(v)%len(alphabet)])
		}
		return sb.String(), nil
	}
	if ufrag, err = pick(8); err != nil {
		return "", "", err
	}
	pwd, err = pick(24)
	return ufrag, pwd, err
}
