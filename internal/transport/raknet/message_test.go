package raknet

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"strings"
	"testing"
)

// hexBytes 解析去掉空白后的十六进制串。
func hexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatalf("测试用十六进制有误: %v", err)
	}
	return b
}

const magicHex = "00ffff00fefefefefdfdfdfd12345678"

func TestEncodeUnconnectedPong(t *testing.T) {
	// ID，时间，GUID，魔数，长度，数据
	want := "1c" + "0000000000000001" + "0000000000000002" + magicHex + "0002" + "6869"
	got := encodeUnconnectedPong(1, 2, []byte("hi"))
	if !bytes.Equal(got, hexBytes(t, want)) {
		t.Fatalf("pong 编码不符\n got %x\nwant %s", got, want)
	}
}

func TestDecodeUnconnectedPing(t *testing.T) {
	// ID，时间，魔数，客户端 GUID
	b := hexBytes(t, "01"+"0000000000000009"+magicHex+"ffffffffffffffff")
	p, ok := decodeUnconnectedPing(b)
	if !ok || p.time != 9 || p.guid != -1 {
		t.Fatalf("ping 解析不符: %+v ok=%v", p, ok)
	}
	if _, ok := decodeUnconnectedPing(hexBytes(t, "01"+magicHex+"0000000000000009"+"0000000000000001")); ok {
		t.Fatal("魔数位置不对的 ping 不应解析成功")
	}
}

func TestOpenConnectionRequest1(t *testing.T) {
	// 客户端把请求填充到 MTU-28 = 1464 字节，MTU 应协商为 1492。
	b := append(hexBytes(t, "05"+magicHex+"0b"), make([]byte, 1464-18)...)
	protocol, ok := decodeOpenConnectionRequest1(b)
	if !ok || protocol != 11 {
		t.Fatalf("OCR1 解析不符: protocol=%d ok=%v", protocol, ok)
	}
	if mtu := clampMTU(len(b) + ipUDPHeader); mtu != 1492 {
		t.Fatalf("MTU 应为 1492，得到 %d", mtu)
	}
	// 协议号是 10 的请求不应被当成本版本。
	if p, _ := decodeOpenConnectionRequest1(append(hexBytes(t, "05"+magicHex+"0a"), make([]byte, 100)...)); p == ProtocolVersion {
		t.Fatal("协议号 10 不应匹配")
	}

	// Reply1：ID，魔数，GUID，加密标志 0，MTU
	want := "06" + magicHex + "0000000000000002" + "00" + "05d4"
	if got := encodeOpenConnectionReply1(2, 1492); !bytes.Equal(got, hexBytes(t, want)) {
		t.Fatalf("Reply1 编码不符\n got %x\nwant %s", got, want)
	}
	// 协议不匹配：ID，协议号，魔数，GUID
	want = "19" + "0a" + magicHex + "0000000000000002"
	if got := encodeIncompatibleProtocolVersion(10, 2); !bytes.Equal(got, hexBytes(t, want)) {
		t.Fatalf("版本不匹配应答编码不符\n got %x\nwant %s", got, want)
	}
}

func TestOpenConnectionRequest2(t *testing.T) {
	// ID，魔数，服务器地址(127.0.0.1:19132)，MTU 1400，客户端 GUID
	b := hexBytes(t, "07"+magicHex+"04"+"80fffffe"+"4abc"+"0578"+"0000000000000007")
	req, ok := decodeOpenConnectionRequest2(b)
	if !ok || req.mtu != 1400 || req.guid != 7 {
		t.Fatalf("OCR2 解析不符: %+v ok=%v", req, ok)
	}
	// Reply2：ID，魔数，GUID，客户端地址，MTU，加密标志 0
	want := "08" + magicHex + "0000000000000002" + "0480fffffe4abc" + "0578" + "00"
	client := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 19132)
	if got := encodeOpenConnectionReply2(2, client, 1400); !bytes.Equal(got, hexBytes(t, want)) {
		t.Fatalf("Reply2 编码不符\n got %x\nwant %s", got, want)
	}
}

func TestConnectionRequest(t *testing.T) {
	// 负载：客户端 GUID，请求时间，安全标志
	body := hexBytes(t, "0000000000000007"+"000000000000002a"+"00")
	if ts, ok := decodeConnectionRequest(body); !ok || ts != 42 {
		t.Fatalf("ConnectionRequest 解析不符: %d %v", ts, ok)
	}
	if _, ok := decodeConnectionRequest(body[:15]); ok {
		t.Fatal("截断的 ConnectionRequest 不应解析成功")
	}

	// 连接接受：ID，客户端地址，系统序号 0，20 个系统地址，请求时间，应答时间
	var want strings.Builder
	want.WriteString("10")
	want.WriteString("0480fffffe4abc") // 127.0.0.1:19132
	want.WriteString("0000")
	want.WriteString("0480fffffe4abc") // 第 0 项是客户端地址
	for i := 1; i < 20; i++ {
		want.WriteString("04ffffffff4abc") // 其余为未指定地址
	}
	want.WriteString("000000000000002a")
	want.WriteString("0000000000000063")
	client := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 19132)
	if got := encodeConnectionRequestAccepted(client, 42, 99); !bytes.Equal(got, hexBytes(t, want.String())) {
		t.Fatalf("连接接受编码不符\n got %x\nwant %s", got, want.String())
	}
}

func TestAddressRoundTrip(t *testing.T) {
	v4 := netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 1, 2, 3}), 25565)
	// 端口 25565 = 0x63dd
	if got := hex.EncodeToString(appendAddr(nil, v4)); got != "04f5fefdfc63dd" {
		t.Fatalf("IPv4 地址编码不符: %s", got)
	}
	// newReader 会剥掉首字节的报文 ID，这里垫一个占位字节，让地址从正文开头读起。
	addrReader := func(b []byte) *reader { return newReader(append([]byte{0}, b...), 0) }
	r := addrReader(appendAddr(nil, v4))
	if ap := r.addr(); !r.ok() || ap != v4 {
		t.Fatalf("IPv4 地址回读不符: %v", ap)
	}
	v6 := netip.AddrPortFrom(netip.MustParseAddr("2001:db8::1"), 19132)
	r = addrReader(appendAddr(nil, v6))
	if ap := r.addr(); !r.ok() || ap != v6 {
		t.Fatalf("IPv6 地址回读不符: %v", ap)
	}
	// IPv4 映射地址应按 IPv4 写出。
	mapped := netip.AddrPortFrom(netip.MustParseAddr("::ffff:10.1.2.3"), 25565)
	if got := hex.EncodeToString(appendAddr(nil, mapped)); got != "04f5fefdfc63dd" {
		t.Fatalf("映射地址应按 IPv4 编码: %s", got)
	}
}

func TestPongDataLayout(t *testing.T) {
	// 公告串在 protocol 包里拼装，这里只确认它经过 pong 不会被改动。
	data := []byte("MCPE;x;2225;1.26.60;0;20;2;s;Survival;1;19132;19132;0;0;")
	pong := encodeUnconnectedPong(0, 2, data)
	if string(pong[35:]) != string(data) || binary16(pong[33:]) != uint16(len(data)) {
		t.Fatal("pong 没有原样携带公告串")
	}
}

func binary16(b []byte) uint16 { return uint16(b[0])<<8 | uint16(b[1]) }
