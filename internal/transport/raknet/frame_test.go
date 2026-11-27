package raknet

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

// 上面 message_test.go 里的 hexBytes 在同一个包里，这里直接复用。

func TestFrameEncodeOrdered(t *testing.T) {
	// 标志(可靠有序=0x60)，长度(2 字节=16 位)，消息序号 5，排序序号 2，通道 0，负载 "AB"
	want := "60" + "0010" + "050000" + "020000" + "00" + "4142"
	f := frame{reliability: reliableOrdered, messageIndex: 5, orderIndex: 2, payload: []byte("AB")}
	if got := hex.EncodeToString(f.encode(nil)); got != want {
		t.Fatalf("帧编码不符\n got %s\nwant %s", got, want)
	}
}

func TestFrameEncodeSplit(t *testing.T) {
	// 标志(可靠有序+分片=0x70)，长度 8 位，消息序号 1，排序序号 0，通道 0，
	// 分片总数 2，分片组 7，分片序号 1，负载 "A"
	want := "70" + "0008" + "010000" + "000000" + "00" + "00000002" + "0007" + "00000001" + "41"
	f := frame{reliability: reliableOrdered, messageIndex: 1, split: true, splitCount: 2, splitID: 7, splitIndex: 1, payload: []byte("A")}
	if got := hex.EncodeToString(f.encode(nil)); got != want {
		t.Fatalf("分片帧编码不符\n got %s\nwant %s", got, want)
	}
}

func TestFrameEncodeUnreliable(t *testing.T) {
	// 不可靠帧只有标志与长度：0x00，8 位，负载 0x01
	want := "00" + "0008" + "01"
	f := frame{reliability: unreliable, payload: []byte{1}}
	if got := hex.EncodeToString(f.encode(nil)); got != want {
		t.Fatalf("不可靠帧编码不符: %s", got)
	}
}

func TestFrameDecode(t *testing.T) {
	// 两个帧连在一起，解析后应各自还原，并消费完全部字节。
	data := hexBytes(t,
		"60"+"0010"+"050000"+"020000"+"00"+"4142"+ // 有序帧 "AB"
			"00"+"0008"+"01") // 不可靠帧 0x01
	f1, n1, err := decodeFrame(data)
	if err != nil || n1 != 12 {
		t.Fatalf("第一帧解析失败: n=%d err=%v", n1, err)
	}
	if f1.reliability != reliableOrdered || f1.messageIndex != 5 || f1.orderIndex != 2 || string(f1.payload) != "AB" {
		t.Fatalf("第一帧字段不符: %+v", f1)
	}
	f2, n2, err := decodeFrame(data[n1:])
	if err != nil || n2 != len(data)-n1 || f2.reliability != unreliable || f2.payload[0] != 1 {
		t.Fatalf("第二帧解析失败: %+v n=%d err=%v", f2, n2, err)
	}
	if _, _, err := decodeFrame(data[:5]); err == nil {
		t.Fatal("截断的帧不应解析成功")
	}
	bad := hexBytes(t, "e0"+"0008"+"01") // 可靠性 7 但负载只有 1 字节，字段不足
	if _, _, err := decodeFrame(bad); err == nil {
		t.Fatal("字段不足的帧不应解析成功")
	}
	if _, _, err := decodeFrame(hexBytes(t, "00"+"0000")); err == nil {
		t.Fatal("长度为 0 的帧不应解析成功")
	}
}

func TestDatagramHeader(t *testing.T) {
	// 标志 0x84，序号 0x030201 按小端三字节存放
	if got := hex.EncodeToString(datagramHeader(0x030201)); got != "84010203" {
		t.Fatalf("数据报头编码不符: %s", got)
	}
	if got := hex.EncodeToString(datagramHeader(0xa5)); got != "84a50000" {
		t.Fatalf("小序号的数据报头不符: %s", got)
	}
	// 生成后追加内容不能改动头部
	buf := append(datagramHeader(7), 0x60, 0x00, 0x08)
	if hex.EncodeToString(buf) != "84070000600008" {
		t.Fatalf("数据报头被后续写入破坏: %x", buf)
	}
}

func TestAcks(t *testing.T) {
	// 升序输入 0,5,10,11,12 → 单条 0；单条 5；区间 10..12
	want := []uint32{0, 5, 10, 11, 12}
	out := encodeAcks(flagAck, want)
	// 报文头：标志 0xc0，记录数 3
	wantHex := "c0" + "0003" + "01" + "000000" + "01" + "050000" + "00" + "0a0000" + "0c0000"
	if hex.EncodeToString(out) != wantHex {
		t.Fatalf("ACK 编码不符\n got %x\nwant %s", out, wantHex)
	}
	got, err := decodeAcks(out[1:])
	if err != nil || len(got) != len(want) {
		t.Fatalf("ACK 解析不符: %v %v", got, err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ACK 序号不符: 第 %d 个 got=%d want=%d", i, got[i], want[i])
		}
	}
	// 跨回绕点的区间：0xfffffe..1 展开为 0xfffffe, 0xffffff, 0, 1
	wrap := encodeAcks(flagNak, []uint32{0xfffffe, 0xffffff, 0, 1})
	seqs, err := decodeAcks(wrap[1:])
	if err != nil || len(seqs) != 4 || seqs[0] != 0xfffffe || seqs[3] != 1 {
		t.Fatalf("回绕区间解析不符: %x %v", seqs, err)
	}
	if _, err := decodeAcks(hexBytes(t, "0001"+"02"+"050000")); err == nil {
		t.Fatal("未知记录类型不应解析成功")
	}
	if _, err := decodeAcks(hexBytes(t, "0002"+"01"+"050000")); err == nil {
		t.Fatal("记录数超出实际长度不应解析成功")
	}
}

func TestRxWindowWrap(t *testing.T) {
	var w rxWindow
	w.base = 0xfffffe
	if !w.mark(0xfffffe, timeZero) {
		t.Fatal("窗口下沿标记失败")
	}
	w.mark(0xffffff, timeZero)
	if w.span != 2 {
		t.Fatalf("跨度应为 2: %d", w.span)
	}
	if w.mark(0xffffff, timeZero) {
		t.Fatal("重复序号不应再次标记")
	}
	w.mark(0, timeZero)
	if n := w.advance(); n != 3 {
		t.Fatalf("连续三个应一起推进，得到 %d", n)
	}
	if w.base != 1 || w.span != 0 {
		t.Fatalf("推进后状态不符: base=%x span=%d", w.base, w.span)
	}
	// 中间缺一个时不能越过缺口推进。
	w.mark(3, timeZero)
	w.mark(2, timeZero)
	if n := w.advance(); n != 0 {
		t.Fatalf("缺 1 时不应推进，得到 %d", n)
	}
	w.mark(1, timeZero)
	if n := w.advance(); n != 3 {
		t.Fatalf("补齐后应推进 3，得到 %d", n)
	}
	if w.mark(w.base+rxWindowLimit, timeZero) {
		t.Fatal("超出窗口上限的序号不应标记")
	}
}

func TestReorderBuf(t *testing.T) {
	var b reorderBuf
	if !b.hold(1, []byte("b")) {
		t.Fatal("乱序放入失败")
	}
	b.hold(2, []byte("c"))
	if got := b.release(); len(got) != 0 {
		t.Fatal("下沿未到不应放出")
	}
	b.hold(0, []byte("a"))
	got := b.release()
	if len(got) != 3 || string(got[0]) != "a" || string(got[2]) != "c" {
		t.Fatalf("放出顺序不符: %q", got)
	}
	if b.hold(2, []byte("late")) {
		t.Fatal("早于下沿的序号不应放入")
	}
}

func TestCutPayload(t *testing.T) {
	parts := cutPayload([]byte("abcdefgh"), 3)
	if len(parts) != 3 || string(parts[0]) != "abc" || string(parts[2]) != "gh" {
		t.Fatalf("切片不符: %q", parts)
	}
	if parts := cutPayload([]byte("ab"), 3); len(parts) != 1 || string(parts[0]) != "ab" {
		t.Fatalf("不足一片时不应拆开: %q", parts)
	}
}

var timeZero = time.Time{}

func TestMagicAndBadInput(t *testing.T) {
	if _, ok := decodeUnconnectedPing([]byte{0x02}); ok {
		t.Fatal("ID 不符不应解析成功")
	}
	if _, ok := decodeUnconnectedPing(nil); ok {
		t.Fatal("空输入不应解析成功")
	}
	if !bytes.Equal(magic[:], hexBytes(t, magicHex)) {
		t.Fatal("魔数常量与基准不符")
	}
}
