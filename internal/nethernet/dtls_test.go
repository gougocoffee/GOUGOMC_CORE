package nethernet

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// PRF 期望值由 Python 的 hmac/hashlib 独立算出（secret=0..47，clientRandom=0..31，serverRandom=32..63，
// transcript="fake-transcript-for-test"），不经过本包。
func TestPRFAgainstIndependentVectors(t *testing.T) {
	secret := make([]byte, 48)
	for i := range secret {
		secret[i] = byte(i)
	}
	var cr, sr [32]byte
	for i := 0; i < 32; i++ {
		cr[i], sr[i] = byte(i), byte(i+32)
	}
	master := deriveMasterSecret(secret, false, nil, cr, sr)
	if hex.EncodeToString(master) != "2b7cccb6d48adb8692df640b9252502fb000fd68fb2dc4b6a8cd67d870492f38e4c5dd509ba7c4863c003c07d23f9a3b" {
		t.Errorf("主密钥 = %x", master)
	}
	seed := append(append(make([]byte, 0, 64), sr[:]...), cr[:]...)
	block := psha256(master, "key expansion", seed, keyExpansionLen)
	if hex.EncodeToString(block) != "f5f840b304807d717176e405921cf84d20b779c108bab66b62a5feaa059c612ef745c76f3d10eb90" {
		t.Errorf("密钥块 = %x", block)
	}
	transcript := []byte("fake-transcript-for-test")
	ems := deriveMasterSecret(secret, true, sha256Sum(transcript), cr, sr)
	if hex.EncodeToString(ems) != "393d6c06c81abb62a6c8449d3f8b10a3a4c1f27e8ac5100eaf613342adffe258b9ddd6f337b5bcd31b752d2d8e0b1c12" {
		t.Errorf("扩展主密钥 = %x", ems)
	}
	fin := finishedVerifyData(master, "client finished", transcript)
	if hex.EncodeToString(fin) != "f7760cbb61f882517f03d606" {
		t.Errorf("Finished 校验数据 = %x", fin)
	}
}

func TestRecordRoundTripAndReplay(t *testing.T) {
	key := make([]byte, aeadKeyLen)
	for i := range key {
		key[i] = byte(i * 7)
	}
	var w dtlsWriteState
	// 纪元 0：明文
	pkt, err := w.writeRecord(nil, recordHandshake, []byte("plain-epoch0"))
	if err != nil {
		t.Fatal(err)
	}
	h, body, rest, err := parseDTLSRecord(pkt)
	if err != nil || h.typ != recordHandshake || h.epoch != 0 || h.seq != 0 || len(rest) != 0 || string(body) != "plain-epoch0" {
		t.Fatalf("纪元 0 记录: h=%+v body=%q err=%v", h, body, err)
	}
	// 纪元 1：加密
	gcm, err := newAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	w.epoch, w.seq, w.gcm = 1, 0, gcm
	copy(w.iv[:], []byte{1, 2, 3, 4})
	var r dtlsReadState
	r.gcm = gcm
	copy(r.iv[:], w.iv[:])
	pkt, err = w.writeRecord(nil, recordApplicationData, []byte("secret-payload"))
	if err != nil {
		t.Fatal(err)
	}
	h, body, _, err = parseDTLSRecord(pkt)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 8+len("secret-payload")+aeadTagLen {
		t.Fatalf("加密记录长度 = %d", len(body))
	}
	plain, err := r.decryptRecord(h, body)
	if err != nil || string(plain) != "secret-payload" {
		t.Fatalf("解密: %q err=%v", plain, err)
	}
	// 重放同一序号必须被拒
	body2 := append([]byte(nil), body...)
	if _, err := r.decryptRecord(h, body2); err == nil {
		t.Errorf("重放的记录应当被拒绝")
	}
	// 改动密文必须解不开
	pkt2, _ := w.writeRecord(nil, recordApplicationData, []byte("another"))
	h2, body3, _, _ := parseDTLSRecord(pkt2)
	body3 = append([]byte(nil), body3...)
	body3[len(body3)-1] ^= 1
	if _, err := r.decryptRecord(h2, body3); err == nil {
		t.Errorf("被改动的记录应当解不开")
	}
}

func TestReplayWindow(t *testing.T) {
	var w dtlsReplayWindow
	cases := []struct {
		seq  uint64
		want bool // true=应判为重复/过期
	}{
		{10, false}, {10, true}, {9, false}, {9, true}, {11, false},
		{0, false}, {100, false}, {37, false}, {36, true /* 距 100 超过 64，太旧 */},
		{100, true}, {99, false},
	}
	for _, c := range cases {
		if got := w.seen(1, c.seq); got != c.want {
			t.Errorf("序号 %d: 判重=%v 期望=%v", c.seq, got, c.want)
		}
	}
	// 纪元 0 不做防重放
	if w.seen(0, 0) || w.seen(0, 0) {
		t.Errorf("纪元 0 不应判重")
	}
}

func TestHandshakeReassembly(t *testing.T) {
	body := bytes.Repeat([]byte{0xab}, 100)
	full := appendDTLSHandshakeMessage(nil, handshakeClientHello, 0, body)
	var in dtlsInbound
	// 乱序 + 重叠 + 重复分片
	frag := func(off, n int) []byte {
		h := appendDTLSHandshakeMessage(nil, handshakeClientHello, 0, body)
		h[6], h[7], h[8] = byte(off>>16), byte(off>>8), byte(off)
		h[9], h[10], h[11] = byte(n>>16), byte(n>>8), byte(n)
		return append(h[:12], body[off:off+n]...)
	}
	for _, f := range [][]byte{frag(50, 50), frag(0, 30), frag(20, 40), frag(0, 30)} {
		h, fb, _, err := parseDTLSHandshake(f)
		if err != nil {
			t.Fatal(err)
		}
		in.push(h, fb)
	}
	h, fb, _, err := parseDTLSHandshake(full)
	if err != nil {
		t.Fatal(err)
	}
	// 上面最后缺 30..50 之外都齐了？0..30、20..60、50..100 已覆盖全部，应已交付。
	// 再推一条重复的完整消息：应被忽略（序号已过期）。
	if msgs := in.push(h, fb); len(msgs) != 0 {
		t.Errorf("重复消息不应再交付")
	}
	if in.expected != 1 {
		t.Errorf("expected = %d，期望 1（消息 0 已交付）", in.expected)
	}
}

func TestParseClientHelloSynthetic(t *testing.T) {
	var b []byte
	b = append(b, 0xfe, 0xfd)
	random := bytes.Repeat([]byte{7}, 32)
	b = append(b, random...)
	b = append(b, 0) // 会话编号空
	b = append(b, 0) // cookie 空
	b = binary.BigEndian.AppendUint16(b, 4)
	b = binary.BigEndian.AppendUint16(b, suiteECDHEECDSAAES128GCM)
	b = binary.BigEndian.AppendUint16(b, 0x009c)
	b = append(b, 1, 0) // 压缩：无
	var ext []byte
	ext = binary.BigEndian.AppendUint16(ext, extSupportedGroups)
	ext = binary.BigEndian.AppendUint16(ext, 6)
	ext = binary.BigEndian.AppendUint16(ext, 4)
	ext = binary.BigEndian.AppendUint16(ext, namedCurveX25519)
	ext = binary.BigEndian.AppendUint16(ext, namedCurveP256)
	ext = binary.BigEndian.AppendUint16(ext, extSignatureAlgs)
	ext = binary.BigEndian.AppendUint16(ext, 4)
	ext = binary.BigEndian.AppendUint16(ext, 2)
	ext = binary.BigEndian.AppendUint16(ext, sigAlgECDSAP256SHA256)
	ext = binary.BigEndian.AppendUint16(ext, extMasterSecret)
	ext = binary.BigEndian.AppendUint16(ext, 0)
	ext = binary.BigEndian.AppendUint16(ext, extPointFormats)
	ext = binary.BigEndian.AppendUint16(ext, 2)
	ext = append(ext, 1, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(len(ext)))
	b = append(b, ext...)
	c, err := parseClientHello(b)
	if err != nil {
		t.Fatal(err)
	}
	if c.version != 0xfefd || c.random != [32]byte(random) || !c.hasSuite(suiteECDHEECDSAAES128GCM) ||
		!c.hasGroup(namedCurveX25519) || !c.extendedMasterSecret || c.pointFormats == nil {
		t.Errorf("解析结果不符: %+v", c)
	}
	if alg, ok := c.pickSignatureAlgorithm(); !ok || alg != sigAlgECDSAP256SHA256 {
		t.Errorf("签名算法 = %04x ok=%v", alg, ok)
	}
	// 截断必须报错
	for n := 0; n < len(b); n += 7 {
		if _, err := parseClientHello(b[:n]); err == nil {
			t.Errorf("截断到 %d 字节仍解析成功", n)
		}
	}
}

// 记录层已知答案：密文由 Python cryptography 的 AESGCM 独立算出
// （key=0..15，盐=01020304，纪元1 序号2，类型23，版本fefd，明文 hello-over-dtls）。
func TestRecordKnownAnswer(t *testing.T) {
	key := make([]byte, 16)
	for i := range key {
		key[i] = byte(i)
	}
	gcm, err := newAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	var w dtlsWriteState
	w.epoch, w.seq, w.gcm = 1, 2, gcm
	copy(w.iv[:], []byte{1, 2, 3, 4})
	pkt, err := w.writeRecord(nil, recordApplicationData, []byte("hello-over-dtls"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, _, err := parseDTLSRecord(pkt)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := hex.DecodeString("00010000000000028f7fd48b8315e4bef2102a121e8210350f6258487acb95f577024703a3bef9")
	if !bytes.Equal(body, want) {
		t.Errorf("记录体 = %x\n期望   = %x", body, want)
	}
	var r dtlsReadState
	r.gcm = gcm
	copy(r.iv[:], w.iv[:])
	h, body2, _, _ := parseDTLSRecord(pkt)
	plain, err := r.decryptRecord(h, body2)
	if err != nil || string(plain) != "hello-over-dtls" {
		t.Errorf("解密 = %q err=%v", plain, err)
	}
}

// 服务端第一条握手消息序号必须是 0（不发 HelloVerifyRequest 时 ServerHello 即 0），
// 否则客户端按序号取缓存会无声地一直等待。
func TestServerMessageSequenceStartsAtZero(t *testing.T) {
	s := &dtlsServer{}
	for i := 0; i < 5; i++ {
		if got := s.nextMsgSeq(); got != uint16(i) {
			t.Fatalf("第 %d 条消息序号 = %d", i, got)
		}
		s.flight1 = append(s.flight1, dtlsFlightMessage{})
	}
}

// 会话哈希与 Finished 覆盖的是带消息序号的 DTLS 十二字节握手头，不是 TLS 四字节头。
func TestTranscriptUsesDTLSHeader(t *testing.T) {
	body := []byte{1, 2, 3}
	tr := appendTranscript(nil, handshakeServerHello, 7, body)
	want := []byte{handshakeServerHello, 0, 0, 3, 0, 7, 0, 0, 0, 0, 0, 3, 1, 2, 3}
	if !bytes.Equal(tr, want) {
		t.Errorf("握手记录 = %x 期望 %x", tr, want)
	}
}
