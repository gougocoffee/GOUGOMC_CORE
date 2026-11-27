package nethernet

import (
	"bytes"
	"encoding/hex"
	"net"
	"testing"
)

// 测试向量由 Python 的 hmac 与 zlib 独立算出，不经过本包的编码器；同一份脚本能复算出
// 下方 RFC 5769 官方样本的完整性值与指纹值，可确认脚本本身的算法是对的。
const (
	stunTestTxid   = "b7e7a701bc34d686fa87dfae"
	stunTestPwd    = "eyy1w7hY/U0H5WbmMogrrqVn"
	stunTestReqHex = "000100482112a442b7e7a701bc34d686fa87dfae" +
		"0006000f737675667261673a636c756672616700" + // USERNAME svufrag:clufrag
		"002400046ee7ff7f" + // PRIORITY
		"80290008000000009329f6b9" + // ICE-CONTROLLED
		"0008001497c4282200215181dcb621fd557fd3d8830464d1" + // MESSAGE-INTEGRITY
		"8028000400858dd3" // FINGERPRINT
	stunTestRespHex = "0101002c2112a442b7e7a701bc34d686fa87dfae" +
		"0020000800015ef3e1baa54b" + // XOR-MAPPED-ADDRESS 192.168.1.9:32737
		"00080014e27c957663d37fedd5fe0f0585b84c367cadbfda" +
		"80280004955045ff"

	// 规范 RFC 5769 第 2.1、2.2 节印出的样本（短 term 凭据，密码 VOkJxbRl1RmTxUk/WvJxBt），
	// 字节逐个抄自规范原文，不经过本包，也不经过我写的任何脚本。
	rfc5769Pwd    = "VOkJxbRl1RmTxUk/WvJxBt"
	rfc5769ReqHex = "000100582112a442b7e7a701bc34d686fa87dfae" +
		"802200105354554e207465737420636c69656e74" + // SOFTWARE "STUN test client"
		"002400046e0001ff" + // PRIORITY
		"80290008932ff9b151263b36" + // ICE-CONTROLLED
		"000600096576746a3a68367659202020" + // USERNAME "evtj:h6vY" + 3 字节填充
		"000800149aeaa70cbfd8cb56781ef2b5b2d3f249c1b571a2" + // MESSAGE-INTEGRITY
		"80280004e57a3bcf" // FINGERPRINT
	rfc5769RespHex = "0101003c2112a442b7e7a701bc34d686fa87dfae" +
		"8022000b7465737420766563746f7220" + // SOFTWARE "test vector" + 1 字节填充
		"002000080001a147e112a643" + // XOR-MAPPED-ADDRESS 192.0.2.1:32853
		"000800142b91f599fd9e90c38c7489f92af9ba53f06be7d7" + // MESSAGE-INTEGRITY
		"80280004c07d4c96" // FINGERPRINT
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func txidFromHex(t *testing.T, s string) [12]byte {
	t.Helper()
	var id [12]byte
	copy(id[:], mustHex(t, s))
	return id
}

func TestParseBindingRequest(t *testing.T) {
	b := mustHex(t, stunTestReqHex)
	if !isSTUN(b) {
		t.Fatal("应识别为 STUN")
	}
	m, ok := parseSTUN(b)
	if !ok || m.typ != stunBindingRequest {
		t.Fatalf("解析: ok=%v 类型=0x%04x", ok, m.typ)
	}
	if !bytes.Equal(m.txid[:], mustHex(t, stunTestTxid)) {
		t.Errorf("事务 ID = %x", m.txid)
	}
	if string(m.attrs[attrUsername]) != "svufrag:clufrag" {
		t.Errorf("USERNAME = %q", m.attrs[attrUsername])
	}
	if !m.checkIntegrity(b, []byte(stunTestPwd)) {
		t.Errorf("MESSAGE-INTEGRITY 应当通过")
	}
	if present, ok := m.checkFingerprint(b); !present || !ok {
		t.Errorf("FINGERPRINT: 带=%v 通过=%v", present, ok)
	}
}

func TestIntegrityRejectsWrongKeyAndTampering(t *testing.T) {
	b := mustHex(t, stunTestReqHex)
	m, ok := parseSTUN(b)
	if !ok {
		t.Fatal("解析测试请求失败")
	}
	if m.checkIntegrity(b, []byte("another-password")) {
		t.Errorf("密码不对时不应通过")
	}
	// 改动完整性属性之前的一个字节（优先级），校验必须失败。
	tampered := append([]byte(nil), b...)
	tampered[30] ^= 0x01
	m2, _ := parseSTUN(tampered)
	if m2.checkIntegrity(tampered, []byte(stunTestPwd)) {
		t.Errorf("报文被改动时不应通过")
	}
	// 去掉 MESSAGE-INTEGRITY 属性后无法校验。
	stripped := append([]byte(nil), b[:m.integrityAt]...)
	s := newStunBuilder()
	s.buf = append(s.buf, stripped[20:]...)
	noMI := s.finish(stunBindingRequest, m.txid, nil)
	m3, ok3 := parseSTUN(noMI)
	if !ok3 || m3.integrityAt != -1 || m3.checkIntegrity(noMI, []byte(stunTestPwd)) {
		t.Errorf("没有完整性属性时不应通过: ok=%v at=%d", ok3, m3.integrityAt)
	}
}

func TestFingerprintDetectsTampering(t *testing.T) {
	b := mustHex(t, stunTestRespHex)
	tampered := append([]byte(nil), b...)
	tampered[len(tampered)-1] ^= 0x01
	m, _ := parseSTUN(tampered)
	if present, ok := m.checkFingerprint(tampered); !present || ok {
		t.Errorf("指纹被改动: 带=%v 通过=%v", present, ok)
	}
}

func TestOfficialVectorsFromRFC5769(t *testing.T) {
	pwd := []byte(rfc5769Pwd)

	req := mustHex(t, rfc5769ReqHex)
	if !isSTUN(req) {
		t.Fatal("官方请求应识别为 STUN")
	}
	m, ok := parseSTUN(req)
	if !ok || m.typ != stunBindingRequest {
		t.Fatalf("官方请求: ok=%v 类型=0x%04x", ok, m.typ)
	}
	if string(m.attrs[attrUsername]) != "evtj:h6vY" {
		t.Errorf("USERNAME = %q", m.attrs[attrUsername])
	}
	if !m.checkIntegrity(req, pwd) {
		t.Errorf("官方请求的 MESSAGE-INTEGRITY 应当通过")
	}
	// 修复前这里一直报「没有指纹」：属性编号写成了 SOFTWARE 的 0x8022，真实的指纹从未被找到。
	if present, valid := m.checkFingerprint(req); !present || !valid {
		t.Errorf("官方请求的 FINGERPRINT: 带=%v 通过=%v", present, valid)
	}

	resp := mustHex(t, rfc5769RespHex)
	r, ok := parseSTUN(resp)
	if !ok || r.typ != stunBindingSuccess {
		t.Fatalf("官方应答: ok=%v 类型=0x%04x", ok, r.typ)
	}
	if !r.checkIntegrity(resp, pwd) {
		t.Errorf("官方应答的 MESSAGE-INTEGRITY 应当通过")
	}
	if present, valid := r.checkFingerprint(resp); !present || !valid {
		t.Errorf("官方应答的 FINGERPRINT: 带=%v 通过=%v", present, valid)
	}
	ma, ok := decodeXORAddress(r.txid, r.attrs[attrXORMappedAddress])
	if !ok || ma.IP.String() != "192.0.2.1" || ma.Port != 32853 {
		t.Errorf("官方应答的映射地址 = %v（ok=%v），期望 192.0.2.1:32853", ma, ok)
	}

	// 只留 XOR-MAPPED-ADDRESS 一个属性来构造应答时，除了 SOFTWARE 带来的差异外，
	// 指纹属性必须出现在报文末尾且类型为 0x8028——客户端就是靠这个找到指纹的。
	s := newStunBuilder()
	s.attr(attrXORMappedAddress, xorAddress(r.txid, &net.UDPAddr{IP: net.ParseIP("192.0.2.1").To4(), Port: 32853}))
	got := s.finish(stunBindingSuccess, r.txid, pwd)
	if len(got) < 28 || got[len(got)-8] != 0x80 || got[len(got)-7] != 0x28 {
		t.Fatalf("应答末尾的指纹属性类型不对: % x", got[len(got)-8:])
	}
}

func TestBuildSuccessResponseMatchesIndependentVector(t *testing.T) {
	ip := net.ParseIP("192.168.1.9").To4()
	s := newStunBuilder()
	s.attr(attrXORMappedAddress, xorAddress(txidFromHex(t, stunTestTxid), &net.UDPAddr{IP: ip, Port: 32737}))
	got := s.finish(stunBindingSuccess, txidFromHex(t, stunTestTxid), []byte(stunTestPwd))
	if want := mustHex(t, stunTestRespHex); !bytes.Equal(got, want) {
		t.Fatalf("应答与独立向量不一致\n得到 %x\n期望 %x", got, want)
	}
}

func TestXORAddressRoundTrip(t *testing.T) {
	txid := txidFromHex(t, stunTestTxid)
	addrs := []*net.UDPAddr{
		{IP: net.ParseIP("192.168.1.9"), Port: 32737},
		{IP: net.ParseIP("10.0.2.15"), Port: 44703},
		{IP: net.ParseIP("fec0::54fb:ae27:e9a6:5c3c"), Port: 39337},
		{IP: net.ParseIP("::1"), Port: 65535},
	}
	for _, a := range addrs {
		v := xorAddress(txid, a)
		wantLen := 8
		if a.IP.To4() == nil {
			wantLen = 20
		}
		if len(v) != wantLen {
			t.Errorf("%v: 编码长度 %d，期望 %d", a, len(v), wantLen)
		}
		back, ok := decodeXORAddress(txid, v)
		if !ok || !back.IP.Equal(a.IP) || back.Port != a.Port {
			t.Errorf("%v 往返得到 %v（ok=%v）", a, back, ok)
		}
	}
	// 独立算一个值核对：RFC 5389 的示例地址 192.0.2.1:32853 应编码为 0001a147e112a643（与事务 ID 无关的 IPv4）。
	v := xorAddress(txid, &net.UDPAddr{IP: net.ParseIP("192.0.2.1"), Port: 32853})
	if hex.EncodeToString(v) != "0001a147e112a643" {
		t.Errorf("192.0.2.1:32853 编码 = %x", v)
	}
}

func TestIsSTUNRejectsOtherDatagrams(t *testing.T) {
	cases := map[string][]byte{
		"空":           {},
		"太短":          make([]byte, 19),
		"魔术字不对":       {0, 1, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"长度与报文不符":     {0, 1, 0, 9, 0x21, 0x12, 0xa4, 0x42, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"RakNet 发现请求": {0x01, 0, 0, 0, 0, 0, 0, 0, 0x21, 0x12, 0xa4, 0x42, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"DTLS 记录":     {0x16, 0xfe, 0xfd, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"最高两位不为零":     {0xc0, 0, 0, 0, 0x21, 0x12, 0xa4, 0x42, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	for name, b := range cases {
		if isSTUN(b) {
			t.Errorf("%s: 不应识别为 STUN", name)
		}
	}
}

func TestParseSTUNRejectsTruncatedAttributes(t *testing.T) {
	b := mustHex(t, stunTestReqHex)
	// 声明长度与实际不符时不是一条完整的 STUN 消息。
	c := append([]byte(nil), b...)
	c[3]--
	if isSTUN(c) {
		t.Errorf("长度不符时不应识别为 STUN")
	}
	// 属性长度越界时解析失败。
	d := append([]byte(nil), b...)
	d[23] = 0xff
	if _, ok := parseSTUN(d); ok {
		t.Errorf("属性长度越界时应解析失败")
	}
}
