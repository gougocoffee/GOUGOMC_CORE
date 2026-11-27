package nethernet

import (
	"os"
	"strings"
	"testing"
)

func TestParseRealOffer(t *testing.T) {
	// 样本是 1.26.60 客户端经模拟器发来的真实提议，只把身份令牌换成了占位内容。
	raw, err := os.ReadFile("testdata/offer.sdp")
	if err != nil {
		t.Fatal(err)
	}
	o, err := ParseOffer(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if o.ICEUfrag != "H+zZ" || o.ICEPwd != "eyy1w7hY/U0H5WbmMogrrqVn" {
		t.Errorf("ICE 凭据 = %q / %q", o.ICEUfrag, o.ICEPwd)
	}
	if o.FingerprintAlgo != "sha-256" {
		t.Errorf("指纹算法 = %q", o.FingerprintAlgo)
	}
	if o.Fingerprint != "BC:C1:27:DB:59:B5:96:4C:69:AE:73:60:2F:7A:19:E6:47:56:F8:3C:F6:EC:CE:8D:4E:94:57:81:4A:83:5A:C1" {
		t.Errorf("指纹 = %q", o.Fingerprint)
	}
	if o.Setup != "actpass" || o.SCTPPort != 5000 || o.MaxMessageSize != 262144 {
		t.Errorf("setup=%q sctp-port=%d max-message-size=%d", o.Setup, o.SCTPPort, o.MaxMessageSize)
	}
	if len(o.Candidates) != 2 {
		t.Fatalf("候选数 = %d，期望 2", len(o.Candidates))
	}
	v4, v6 := o.Candidates[0], o.Candidates[1]
	if v4.Address != "10.0.2.15" || v4.Port != 44703 || v4.Type != "host" || v4.Transport != "udp" || v4.Component != 1 || v4.Foundation != "3411607562" {
		t.Errorf("IPv4 候选 = %+v", v4)
	}
	if v6.Address != "fec0::54fb:ae27:e9a6:5c3c" || v6.Port != 39337 || v6.Type != "host" {
		t.Errorf("IPv6 候选 = %+v", v6)
	}
	if string(o.Identity) != "eyJhc3NlcnRpb24iOiJkZW1vIn0=" {
		t.Errorf("身份 = %q", o.Identity)
	}
}

func TestParseOfferAcceptsLFAndIgnoresUnknownLines(t *testing.T) {
	offer := strings.Join([]string{
		"v=0",
		"o=- 1 2 IN IP4 127.0.0.1",
		"s=-",
		"a=group:BUNDLE 0",
		"a=extmap-allow-mixed",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
		"c=IN IP4 0.0.0.0",
		"a=candidate:1 1 udp 2130706431 192.168.1.9 40000 typ host generation 0 network-cost 50",
		"a=ice-ufrag:abcd",
		"a=ice-pwd:efgh",
		"a=fingerprint:sha-256 AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99",
		"a=setup:passive",
		"a=mid:0",
		"a=sctp-port:5000",
		"",
	}, "\n")
	o, err := ParseOffer([]byte(offer))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if o.Identity != nil {
		t.Errorf("匿名提议的身份应为空，得到 %q", o.Identity)
	}
	setup, err := AnswerSetup(o.Setup)
	if err != nil || setup != "active" {
		t.Errorf("客户端当被动方时服务端应答 setup=active，得到 %q（%v）", setup, err)
	}
}

func TestParseOfferRejectsBadInput(t *testing.T) {
	const head = "v=0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n"
	const cand = "a=candidate:1 1 udp 2130706431 192.168.1.9 40000 typ host\r\n"
	const rest = "a=ice-ufrag:abcd\r\na=ice-pwd:efgh\r\n" +
		"a=fingerprint:sha-256 AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99\r\n" +
		"a=setup:actpass\r\na=sctp-port:5000\r\n"
	const fp = "a=fingerprint:sha-256 AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99\r\n"
	cases := map[string]string{
		"空内容":          "",
		"不是 SDP 的行":    "hello\r\n" + head + cand + rest,
		"缺少媒体描述":       cand + rest,
		"媒体类型不对":       "v=0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\n" + cand + rest,
		"缺少 ice-ufrag": head + cand + "a=ice-pwd:efgh\r\n" + fp + "a=setup:actpass\r\na=sctp-port:5000\r\n",
		"缺少 ice-pwd":   head + cand + "a=ice-ufrag:abcd\r\n" + fp + "a=setup:actpass\r\na=sctp-port:5000\r\n",
		"指纹没有值":        head + cand + "a=ice-ufrag:a\r\na=ice-pwd:b\r\na=fingerprint:sha-256\r\na=setup:actpass\r\na=sctp-port:5000\r\n",
		"指纹算法不支持":      head + cand + "a=ice-ufrag:a\r\na=ice-pwd:b\r\na=fingerprint:sha-1 AA\r\na=setup:actpass\r\na=sctp-port:5000\r\n",
		"缺少候选地址":       head + "a=ice-ufrag:a\r\na=ice-pwd:b\r\n" + fp + "a=setup:actpass\r\na=sctp-port:5000\r\n",
		"缺少 sctp-port": head + cand + "a=ice-ufrag:a\r\na=ice-pwd:b\r\n" + fp + "a=setup:actpass\r\n",
		"setup 不支持":    head + cand + "a=ice-ufrag:a\r\na=ice-pwd:b\r\n" + fp + "a=setup:holdconn\r\na=sctp-port:5000\r\n",
		"候选不是 UDP":     head + "a=candidate:1 1 tcp 2130706431 192.168.1.9 40000 typ host\r\na=ice-ufrag:a\r\na=ice-pwd:b\r\n" + fp + "a=setup:actpass\r\na=sctp-port:5000\r\n",
		"候选缺少 typ":     head + "a=candidate:1 1 udp 2130706431 192.168.1.9 40000\r\na=ice-ufrag:a\r\na=ice-pwd:b\r\n" + fp + "a=setup:actpass\r\na=sctp-port:5000\r\n",
	}
	for name, body := range cases {
		if _, err := ParseOffer([]byte(body)); err == nil {
			t.Errorf("%s: 应当报错", name)
		}
	}
}

func TestAnswerSetup(t *testing.T) {
	cases := map[string]string{"actpass": "passive", "active": "passive", "passive": "active"}
	for in, want := range cases {
		got, err := AnswerSetup(in)
		if err != nil || got != want {
			t.Errorf("AnswerSetup(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	if _, err := AnswerSetup("actpass,passive"); err == nil {
		t.Errorf("未知 setup 应当报错")
	}
}
