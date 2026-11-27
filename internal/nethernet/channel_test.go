package nethernet

import (
	"bytes"
	"testing"
)

func TestFeedReliableSegments(t *testing.T) {
	p := &Peer{listener: &Listener{}, inbox: make(chan []byte, 4)}
	payload := bytes.Repeat([]byte{0x77}, 25000)
	segs, err := segmentForChannel(payload, channelSegmentSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 3 {
		t.Fatalf("25000 字节应切 3 段，实得 %d", len(segs))
	}
	for i, seg := range segs {
		if int(seg[0]) != len(segs)-1-i {
			t.Fatalf("段 %d 剩余段数=%d，期望 %d", i, seg[0], len(segs)-1-i)
		}
		p.feedReliable(seg)
	}
	select {
	case got := <-p.inbox:
		if !bytes.Equal(got, payload) {
			t.Fatal("重组结果与原文不一致")
		}
	default:
		t.Fatal("重组完成后收件箱应有消息")
	}
	// 单段消息：剩余段数 0，直接交付。
	p.feedReliable([]byte{0x00, 0x06, 0xc1, 0x01})
	if got := <-p.inbox; !bytes.Equal(got, []byte{0x06, 0xc1, 0x01}) {
		t.Fatalf("单段交付错误: % x", got)
	}
	// 段数不连续：丢弃整条，不应交付半成品。
	p.feedReliable([]byte{0x02, 0xaa})
	p.feedReliable([]byte{0x00, 0xbb}) // 期望 1 实得 0
	select {
	case got := <-p.inbox:
		t.Fatalf("不连续分段不应交付: % x", got)
	default:
	}
}

func TestSegmentForChannelTooLarge(t *testing.T) {
	if _, err := segmentForChannel(make([]byte, 256*channelSegmentSize), channelSegmentSize); err == nil {
		t.Fatal("超过 255 段应报错")
	}
	if _, err := segmentForChannel(nil, channelSegmentSize); err == nil {
		t.Fatal("空批次应报错")
	}
}
