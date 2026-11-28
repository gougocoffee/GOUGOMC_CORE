package nethernet

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"
)

func nopTrace(string, ...any) {}

// 真机客户端的 INIT（44 字节，含小端 CRC32c a1cdbfb0）。
const realInitHex = "1388138800000000a1cdbfb00100001e3c48eb2a00500000ffffffffaa0c5f1fc00000048008000682c00000"

func TestCRC32cKnownAnswers(t *testing.T) {
	if got := crc32c([]byte("123456789")); got != 0xE3069283 {
		t.Errorf("CRC32c 检查值 = %08x", got)
	}
	init, _ := hex.DecodeString(realInitHex)
	zeroed := append([]byte(nil), init...)
	binary.LittleEndian.PutUint32(zeroed[8:12], 0)
	if got := crc32c(zeroed); got != 0xb0bfcda1 {
		t.Errorf("真机 INIT 的 CRC32c = %08x，期望 b0bfcda1", got)
	}
}

func TestParseRealInit(t *testing.T) {
	init, _ := hex.DecodeString(realInitHex)
	src, dst, vtag, chunks, err := parseSCTP(init)
	if err != nil || src != 5000 || dst != 5000 || vtag != 0 || len(chunks) != 1 || chunks[0].typ != sctpChunkInit {
		t.Fatalf("解析真机 INIT: src=%d dst=%d vtag=%d chunks=%d err=%v", src, dst, vtag, len(chunks), err)
	}
	v := chunks[0].value
	if binary.BigEndian.Uint32(v[0:4]) != 0x3c48eb2a || binary.BigEndian.Uint32(v[12:16]) != 0xaa0c5f1f {
		t.Errorf("INIT 标签/初始TSN 不对: %x", v[:16])
	}
}

// 用真机 INIT 走四次握手，再收乱序分片、重复块，检查交付与 SACK。
func TestAssociationHandshakeAndDelivery(t *testing.T) {
	a := newSCTPAssoc(5000, nopTrace)
	init, _ := hex.DecodeString(realInitHex)
	var out [][]byte
	if _, err := a.handle(init, &out); err != nil || len(out) != 1 {
		t.Fatalf("INIT: err=%v out=%d", err, len(out))
	}
	_, _, vtag, chunks, err := parseSCTP(out[0])
	if err != nil || len(chunks) != 1 || chunks[0].typ != sctpChunkInitAck || vtag != 0x3c48eb2a {
		t.Fatalf("INIT-ACK: vtag=%08x chunks=%v err=%v", vtag, chunks, err)
	}
	body := chunks[0].value
	aTag := binary.BigEndian.Uint32(body[0:4])
	// 取状态 cookie 参数
	var cookie []byte
	for r := body[16:]; len(r) >= 4; {
		n := int(binary.BigEndian.Uint16(r[2:4]))
		if binary.BigEndian.Uint16(r[0:2]) == sctpParamStateCookie {
			cookie = r[4:n]
		}
		r = r[(n+3)&^3:]
	}
	if len(cookie) == 0 {
		t.Fatal("INIT-ACK 里没有状态 cookie")
	}
	// 篡改 cookie 必须被拒（在正式 COOKIE-ECHO 之前）
	bad := append([]byte(nil), cookie...)
	bad[0] ^= 1
	out = nil
	ce2 := buildSCTP(nil, 5000, 5000, aTag, [][]byte{appendSCTPChunk(nil, sctpChunkCookieEcho, 0, bad)})
	if _, err := a.handle(ce2, &out); err == nil {
		t.Errorf("篡改的 cookie 应当被拒")
	}
	out = nil
	ce := buildSCTP(nil, 5000, 5000, aTag, [][]byte{appendSCTPChunk(nil, sctpChunkCookieEcho, 0, cookie)})
	if _, err := a.handle(ce, &out); err != nil || len(out) != 1 || !a.established() {
		t.Fatalf("COOKIE-ECHO: err=%v out=%d established=%v", err, len(out), a.established())
	}
	_, _, _, ck, _ := parseSCTP(out[0])
	if len(ck) != 1 || ck[0].typ != sctpChunkCookieAck {
		t.Fatalf("期望 COOKIE-ACK，得到 %v", ck)
	}

	base := uint32(0xaa0c5f1f)
	dataChunk := func(tsn uint32, stream, ssn uint16, ppid uint32, flags byte, payload string) []byte {
		var v []byte
		v = binary.BigEndian.AppendUint32(v, tsn)
		v = binary.BigEndian.AppendUint16(v, stream)
		v = binary.BigEndian.AppendUint16(v, ssn)
		v = binary.BigEndian.AppendUint32(v, ppid)
		v = append(v, payload...)
		return appendSCTPChunk(nil, sctpChunkData, flags, v)
	}
	pkt := func(cs ...[]byte) []byte { return buildSCTP(nil, 5000, 5000, aTag, cs) }
	// 消息0（ssn0 单块）；消息1（ssn1 两块），先发第二块制造空洞
	out = nil
	msgs, err := a.handle(pkt(dataChunk(base+2, 0, 1, sctpPPIDBinary, 0x01, "ment")), &out)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("空洞分片不应交付: %v %v", msgs, err)
	}
	_, _, _, sc, _ := parseSCTP(out[0])
	sack := sc[0].value
	if binary.BigEndian.Uint32(sack[0:4]) != base-1 || binary.BigEndian.Uint16(sack[8:10]) != 1 ||
		binary.BigEndian.Uint16(sack[12:14]) != 3 || binary.BigEndian.Uint16(sack[14:16]) != 3 {
		t.Errorf("SACK 应报 cum=%d 且间隙块 [3,3]: %x", base-1, sack)
	}
	out = nil
	msgs, err = a.handle(pkt(dataChunk(base, 0, 0, sctpPPIDBinary, 0x03, "hello"), dataChunk(base+1, 0, 1, sctpPPIDBinary, 0x02, "frag-")), &out)
	if err != nil || len(msgs) != 2 || string(msgs[0].Data) != "hello" || string(msgs[1].Data) != "frag-ment" {
		t.Fatalf("交付顺序/内容不对: %v err=%v", msgs, err)
	}
	// 重复块不再交付
	out = nil
	msgs, _ = a.handle(pkt(dataChunk(base, 0, 0, sctpPPIDBinary, 0x03, "hello")), &out)
	if len(msgs) != 0 {
		t.Errorf("重复 DATA 不应再交付")
	}
	// 服务端发一条，客户端 SACK 销账
	out = nil
	a.send(0, sctpPPIDBinary, []byte("server-msg"), &out)
	if len(out) != 1 {
		t.Fatalf("send 应产出 1 个包")
	}
	_, _, _, dc, _ := parseSCTP(out[0])
	myTSN := binary.BigEndian.Uint32(dc[0].value[0:4])
	var sv []byte
	sv = binary.BigEndian.AppendUint32(sv, myTSN)
	sv = binary.BigEndian.AppendUint32(sv, 1<<20)
	sv = binary.BigEndian.AppendUint16(sv, 0)
	sv = binary.BigEndian.AppendUint16(sv, 0)
	out = nil
	if _, err := a.handle(pkt(appendSCTPChunk(nil, sctpChunkSack, 0, sv)), &out); err != nil {
		t.Fatal(err)
	}
	if len(a.outQueue) != 0 {
		t.Errorf("SACK 后发送队列应清空，剩 %d", len(a.outQueue))
	}
	// 重传：未确认的包超过时限会再发
	out = nil
	a.send(0, sctpPPIDBinary, []byte("again"), &out)
	out = nil
	a.retransmit(time.Now().Add(2*time.Second), &out)
	if len(out) != 1 {
		t.Errorf("超时应重传 1 个包，得 %d", len(out))
	}
}

func TestParseDCEPOpen(t *testing.T) {
	label := "ReliableDataChannel"
	var b []byte
	b = append(b, dcepOpen, 0x00)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint16(b, 256)
	b = binary.BigEndian.AppendUint16(b, uint16(len(label)))
	b = binary.BigEndian.AppendUint16(b, 0)
	b = append(b, label...)
	ch, err := parseDCEPOpen(b)
	if err != nil || ch.Label != label || ch.ChannelType != 0 || ch.Priority != 256 {
		t.Fatalf("DCEP OPEN: %+v err=%v", ch, err)
	}
	if _, err := parseDCEPOpen(b[:len(b)-3]); err == nil {
		t.Errorf("截断的 OPEN 应当报错")
	}
}

func TestSCTPRoundTripChecksum(t *testing.T) {
	p := buildSCTP(nil, 5000, 5000, 7, [][]byte{appendSCTPChunk(nil, sctpChunkCookieAck, 0, nil)})
	if _, _, _, _, err := parseSCTP(p); err != nil {
		t.Fatal(err)
	}
	p[13] ^= 1
	if _, _, _, _, err := parseSCTP(p); err == nil {
		t.Errorf("改动载荷后校验和应当失败")
	}
	_ = bytes.Equal
}

// 发送窗口：大消息受 cwnd 节流，SACK 推进窗口后继续交付，全部确认后 pending 清空。
func TestSCTPSendWindow(t *testing.T) {
	a := newSCTPAssoc(5000, nopTrace)
	init, _ := hex.DecodeString(realInitHex)
	var out [][]byte
	if _, err := a.handle(init, &out); err != nil {
		t.Fatal(err)
	}
	_, _, _, chunks, _ := parseSCTP(out[0])
	body := chunks[0].value
	aTag := binary.BigEndian.Uint32(body[0:4])
	var cookie []byte
	for r := body[16:]; len(r) >= 4; {
		n := int(binary.BigEndian.Uint16(r[2:4]))
		if binary.BigEndian.Uint16(r[0:2]) == sctpParamStateCookie {
			cookie = r[4:n]
		}
		r = r[(n+3)&^3:]
	}
	out = nil
	ce := buildSCTP(nil, 5000, 5000, aTag, [][]byte{appendSCTPChunk(nil, sctpChunkCookieEcho, 0, cookie)})
	if _, err := a.handle(ce, &out); err != nil || !a.established() {
		t.Fatalf("握手: err=%v established=%v", err, a.established())
	}
	_, _, _, ck, _ := parseSCTP(out[0])
	if len(ck) != 1 || ck[0].typ != sctpChunkCookieAck {
		t.Fatal("期望 COOKIE-ACK")
	}

	firstTSN := a.myNextTSN
	maxSent := firstTSN - 1
	payload := make([]byte, 600*1024)
	out = nil
	a.send(0, sctpPPIDBinary, payload, &out)
	for _, p := range out {
		_, _, _, dc, _ := parseSCTP(p)
		for _, c := range dc {
			if c.typ == sctpChunkData {
				if tsn := binary.BigEndian.Uint32(c.value[0:4]); tsn > maxSent {
					maxSent = tsn
				}
			}
		}
	}
	if a.flightBytes > a.cwnd+sctpMaxChunkPayload+24 {
		t.Errorf("在途字节 %d 超过窗口 %d（允许超出一个段）", a.flightBytes, a.cwnd)
	}
	if len(a.pending) == 0 {
		t.Fatal("大消息应被窗口节流，pending 不应为空")
	}
	if len(out) == 0 || len(out) >= 546 {
		t.Errorf("首批应只发窗口内的段（约 30），实发 %d", len(out))
	}

	// 逐轮确认已发出的段（发送顺序即 TSN 顺序，cum 直接取已发最大值），直到全部交付。
	for rounds := 0; len(a.pending) > 0 || len(a.outQueue) > 0; rounds++ {
		if rounds > 3000 {
			t.Fatalf("窗口推进未收敛: pending=%d outQueue=%d flight=%d cwnd=%d maxSent-firstTSN=%d", len(a.pending), len(a.outQueue), a.flightBytes, a.cwnd, maxSent-firstTSN+1)
		}
		if rounds < 8 {
			t.Logf("round %d: pending=%d outQueue=%d flight=%d cwnd=%d maxSent-firstTSN=%d", rounds, len(a.pending), len(a.outQueue), a.flightBytes, a.cwnd, maxSent-firstTSN+1)
		}
		out = nil
		a.flush(&out)
		for _, p := range out {
			_, _, _, dc, perr := parseSCTP(p)
			if perr != nil {
				t.Logf("round %d parse err: %v 头: % x", rounds, perr, p[:min(len(p), 20)])
			}
			for _, c := range dc {
				if c.typ == sctpChunkData {
					if tsn := binary.BigEndian.Uint32(c.value[0:4]); tsn > maxSent {
						maxSent = tsn
					}
				}
			}
		}
		var sv []byte
		sv = binary.BigEndian.AppendUint32(sv, maxSent)
		sv = binary.BigEndian.AppendUint32(sv, 1<<20)
		sv = binary.BigEndian.AppendUint16(sv, 0)
		sv = binary.BigEndian.AppendUint16(sv, 0)
		pkt := buildSCTP(nil, 5000, 5000, aTag, [][]byte{appendSCTPChunk(nil, sctpChunkSack, 0, sv)})
		if _, err := a.handle(pkt, &out); err != nil {
			t.Fatal(err)
		}
		// handle 内 flush 放行的新段也要计入已发，下一轮 SACK 才能确认它们。
		for _, p := range out {
			_, _, _, dc, _ := parseSCTP(p)
			for _, c := range dc {
				if c.typ == sctpChunkData {
					if tsn := binary.BigEndian.Uint32(c.value[0:4]); tsn > maxSent {
						maxSent = tsn
					}
				}
			}
		}
	}
	if a.flightBytes != 0 {
		t.Errorf("全部确认后 flightBytes = %d", a.flightBytes)
	}

	// 超时重传：未确认的段在时限后重发，且重传伴随窗口收缩。
	out = nil
	a.send(0, sctpPPIDBinary, []byte("retransmit-me"), &out)
	out = nil
	a.retransmit(time.Now().Add(2*time.Second), &out)
	if len(out) != 1 {
		t.Errorf("超时应重传 1 个包，得 %d", len(out))
	}
	if a.cwnd < sctpInitCwnd {
		t.Errorf("重传后窗口 %d 不应低于初始值 %d", a.cwnd, sctpInitCwnd)
	}
}
