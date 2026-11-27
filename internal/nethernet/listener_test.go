package nethernet

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestListener(t *testing.T) *Listener {
	t.Helper()
	// 后台的读循环和超时协程可能在测试结束后还打日志，那时不能再调用 t.Logf。
	var mu sync.Mutex
	finished := false
	l, err := NewListener(filepath.Join(t.TempDir(), "id"), func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		if !finished {
			t.Logf(format, a...)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		finished = true
		mu.Unlock()
		l.Close()
	})
	return l
}

func realOffer(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/offer.sdp")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// signedRealOffer 在真机提议样本的基础上，换上一份现场签出的有效身份
// （样本里的身份是占位内容，真实令牌不入库）。
func signedRealOffer(t *testing.T) []byte {
	t.Helper()
	offer, err := ParseOffer(realOffer(t))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	encoded, _ := buildClientIdentity(t, key, offer.Fingerprint, "jwk", time.Now().Add(time.Hour))
	return replaceIdentity(realOffer(t), encoded)
}

// replaceIdentity 把提议里的身份行换成 encoded，encoded 为 nil 时删掉这一行。
func replaceIdentity(offer []byte, encoded []byte) []byte {
	line := ""
	if encoded != nil {
		line = "a=identity:" + string(encoded) + "\r\n"
	}
	return []byte(regexp.MustCompile(`a=identity:[^\r\n]*\r\n`).ReplaceAllString(string(offer), regexp.QuoteMeta(line)))
}

// onlyPeer 取出监听器里当前唯一的协商。
func onlyPeer(t *testing.T, l *Listener) *Peer {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		var found *Peer
		for p := range l.peers {
			found = p
		}
		l.mu.Unlock()
		if found != nil {
			return found
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("监听器里没有协商")
	return nil
}

func TestNegotiateWithRealOffer(t *testing.T) {
	l := newTestListener(t)
	answer, err := l.Negotiate("15011170430053002380", signedRealOffer(t))
	if err != nil {
		t.Fatalf("协商失败: %v", err)
	}
	// 应答的各个字段都能被解析出来。
	d, err := ParseOffer(answer)
	if err != nil {
		t.Fatalf("应答不是合法的 SDP: %v\n%s", err, answer)
	}
	if d.Setup != "passive" || d.SCTPPort != 5000 || d.MaxMessageSize != maxMessageSize {
		t.Errorf("setup=%q sctp-port=%d max-message-size=%d", d.Setup, d.SCTPPort, d.MaxMessageSize)
	}
	if d.Fingerprint != l.Fingerprint() || d.FingerprintAlgo != "sha-256" {
		t.Errorf("应答指纹 = %s（%s），监听器指纹 = %s", d.Fingerprint, d.FingerprintAlgo, l.Fingerprint())
	}
	if len(d.Candidates) == 0 {
		t.Fatal("应答里没有候选地址")
	}
	p := onlyPeer(t, l)
	port := p.LocalAddr().Port
	for _, c := range d.Candidates {
		if c.Port != port || c.Type != "host" || c.Transport != "udp" {
			t.Errorf("候选 %+v 的端口应为 %d", c, port)
		}
		if ip := net.ParseIP(c.Address); ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			t.Errorf("不应公布地址 %s", c.Address)
		}
	}
	// 应答以 CRLF 分行，结尾也是 CRLF。
	if !bytes.HasSuffix(answer, []byte("\r\n")) || strings.Contains(strings.ReplaceAll(string(answer), "\r\n", ""), "\n") {
		t.Errorf("应答的换行应为 CRLF")
	}

	// 用验客户端身份的同一套代码来验我们自己的身份：客户端就是这样验服务端的。
	if d.Identity == nil {
		t.Fatal("应答里没有身份")
	}
	if _, err := verifyClientIdentity(d.Identity, d.Fingerprint, time.Now()); err != nil {
		t.Fatalf("应答里的身份无法验证: %v", err)
	}
}

func TestNegotiateRejectsProblematicOffers(t *testing.T) {
	l := newTestListener(t)
	base := realOffer(t)
	// 提议里的指纹被改了，身份断言就对不上。
	tampered := bytes.Replace(base, []byte("BC:C1:27"), []byte("BC:C1:28"), 1)
	signed := signedRealOffer(t)
	if _, err := l.Negotiate("1", replaceIdentity(tampered, lastIdentity(signed))); err == nil {
		t.Error("指纹被改动的提议应当被拒绝")
	}
	anonymous := replaceIdentity(signed, nil)
	if _, err := l.Negotiate("1", anonymous); err == nil {
		t.Error("不允许匿名时，没有身份的提议应当被拒绝")
	}
	l.SetAllowAnonymous(true)
	if _, err := l.Negotiate("1", anonymous); err != nil {
		t.Errorf("允许匿名后应当可以协商: %v", err)
	} else if onlyPeer(t, l).client != nil {
		t.Error("匿名协商不应有客户端身份")
	}
	if _, err := l.Negotiate("1", []byte("v=0\r\n")); err == nil {
		t.Error("残缺的提议应当被拒绝")
	}
	active := bytes.Replace(signed, []byte("a=setup:actpass"), []byte("a=setup:passive"), 1)
	if _, err := l.Negotiate("1", active); err == nil {
		t.Error("要求服务端先发起 DTLS 的提议暂不支持，应当被拒绝")
	}
	l.Close()
	if _, err := l.Negotiate("1", realOffer(t)); err == nil {
		t.Error("监听器关闭后不应再协商")
	}
}

// lastIdentity 取出提议里 a=identity 的 base64 取值。
func lastIdentity(offer []byte) []byte {
	m := regexp.MustCompile(`a=identity:([^\r\n]*)`).FindSubmatch(offer)
	if m == nil {
		return nil
	}
	return m[1]
}

// sendBinding 用客户端的口吻发一条绑定请求，返回收到的应答。
func sendBinding(t *testing.T, p *Peer, client *net.UDPConn, password string) []byte {
	t.Helper()
	var txid [12]byte
	for i := range txid {
		txid[i] = byte(i + 1)
	}
	req := newStunBuilder()
	req.attr(attrUsername, []byte(p.local.ICEUfrag+":"+p.offer.ICEUfrag))
	req.attr(attrPriority, []byte{0x6e, 0xe7, 0xff, 0x7f})
	req.attr(attrICEControlling, make([]byte, 8))
	packet := req.finish(stunBindingRequest, txid, []byte(password))
	if _, err := client.WriteToUDP(packet, peerV4Addr(p)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := client.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("没有收到绑定应答: %v", err)
	}
	return buf[:n]
}

func TestPeerAnswersBindingRequest(t *testing.T) {
	l := newTestListener(t)
	if _, err := l.Negotiate("1", signedRealOffer(t)); err != nil {
		t.Fatal(err)
	}
	p := onlyPeer(t, l)
	client, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// 密码不对的请求得不到应答，也不会被当成客户端。
	if _, err := tryBinding(t, p, client, "wrong-password"); err == nil {
		t.Error("密码不对时不应有应答")
	}
	if p.RemoteAddr() != nil {
		t.Error("校验失败的请求不应打通 ICE")
	}

	resp := sendBinding(t, p, client, p.local.ICEPwd)
	if !isSTUN(resp) {
		t.Fatalf("应答不是 STUN: % x", resp[:min(len(resp), 32)])
	}
	m, ok := parseSTUN(resp)
	if !ok || m.typ != stunBindingSuccess {
		t.Fatalf("应答类型 = 0x%04x", m.typ)
	}
	if !bytes.Equal(m.txid[:], []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}) {
		t.Errorf("事务 ID 不一致: %x", m.txid)
	}
	if !m.checkIntegrity(resp, []byte(p.local.ICEPwd)) {
		t.Error("应答的完整性校验失败")
	}
	if present, valid := m.checkFingerprint(resp); !present || !valid {
		t.Errorf("应答指纹: 带=%v 有效=%v", present, valid)
	}
	mapped, ok := decodeXORAddress(m.txid, m.attrs[attrXORMappedAddress])
	local := client.LocalAddr().(*net.UDPAddr)
	if !ok || !mapped.IP.Equal(local.IP) || mapped.Port != local.Port {
		t.Errorf("映射地址 = %v，期望 %v", mapped, local)
	}
	if r := p.RemoteAddr(); r == nil || !r.IP.Equal(local.IP) || r.Port != local.Port {
		t.Errorf("ICE 打通后的客户端地址 = %v，期望 %v", r, local)
	}

	// 打通之后，来自别的地址的 DTLS 记录被丢弃；来自确认地址的会被记录为握手开始。
	other, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer other.Close()
	hello := append([]byte{0x16, 0xfe, 0xfd, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, make([]byte, 32)...)
	_, _ = other.WriteToUDP(hello, peerV4Addr(p))
	time.Sleep(50 * time.Millisecond)
	if p.dtlsStarted.Load() {
		t.Error("未确认地址发来的 DTLS 记录不应被接受")
	}
	_, _ = client.WriteToUDP(hello, peerV4Addr(p))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !p.dtlsStarted.Load() {
		time.Sleep(5 * time.Millisecond)
	}
	if !p.dtlsStarted.Load() {
		t.Error("确认地址发来的 DTLS 记录应被记录为握手开始")
	}

	p.close("测试结束")
	select {
	case <-p.Closed():
	case <-time.After(time.Second):
		t.Fatal("协商没有结束")
	}
	if p.CloseReason() != "测试结束" {
		t.Errorf("结束原因 = %q", p.CloseReason())
	}
	l.mu.Lock()
	_, still := l.peers[p]
	l.mu.Unlock()
	if still {
		t.Error("结束后应从监听器移除")
	}
}

// peerV4Addr 是协商套接字的 IPv4 形式地址。套接字监听在双栈的 [::] 上，
// IPv4 客户端按候选地址（IPv4）发包，这里用回环地址代替，同时验证它能收到 IPv4 的包。
func peerV4Addr(p *Peer) *net.UDPAddr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.LocalAddr().Port}
}

func tryBinding(t *testing.T, p *Peer, client *net.UDPConn, password string) ([]byte, error) {
	t.Helper()
	var txid [12]byte
	txid[0] = 9
	req := newStunBuilder()
	req.attr(attrUsername, []byte(p.local.ICEUfrag+":"+p.offer.ICEUfrag))
	_, err := client.WriteToUDP(req.finish(stunBindingRequest, txid, []byte(password)), peerV4Addr(p))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	_ = client.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	n, _, err := client.ReadFromUDP(buf)
	_ = client.SetReadDeadline(time.Time{})
	return buf[:n], err
}

func TestAnswerIdentityLayoutMatchesClient(t *testing.T) {
	// 应答里身份 JSON 的结构与客户端发来的一致：assertion 是字符串，idp 在后，协议为 default。
	l := newTestListener(t)
	answer, err := l.Negotiate("1", signedRealOffer(t))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := ParseOffer(answer)
	raw, err := base64.StdEncoding.DecodeString(string(d.Identity))
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	var assertion string
	if err := json.Unmarshal(generic["assertion"], &assertion); err != nil {
		t.Fatalf("assertion 应为 JSON 字符串: %v", err)
	}
	var inner map[string]string
	if err := json.Unmarshal([]byte(assertion), &inner); err != nil || len(inner) != 2 {
		t.Fatalf("assertion 内容 = %s（%v）", assertion, err)
	}
	idp := string(generic["idp"])
	if !strings.Contains(idp, `"protocol":"default"`) || !strings.Contains(idp, `"domain":"self"`) {
		t.Errorf("idp = %s", idp)
	}
}
