package server

import (
	"io"
	"net"
	"testing"

	"gougomc/core/internal/batch"
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/wire"
)

func TestChunkCoord(t *testing.T) {
	cases := []struct {
		v    float32
		want int32
	}{
		{0, 0}, {15.9, 0}, {16, 1}, {31.9, 1},
		{-0.1, -1}, {-1, -1}, {-16, -1}, {-17, -2},
	}
	for _, c := range cases {
		if got := chunkCoord(c.v); got != c.want {
			t.Errorf("chunkCoord(%v)=%d，期望 %d", c.v, got, c.want)
		}
	}
}

// recTransport 记录所有写出的批次，供流式补发测试断言。
type recTransport struct{ writes [][]byte }

func (r *recTransport) ReadPacket() ([]byte, error) { return nil, io.EOF }
func (r *recTransport) WritePacket(b []byte) error  { r.writes = append(r.writes, b); return nil }
func (r *recTransport) RemoteAddr() net.Addr        { return pipeAddr{} }

func (r *recTransport) packetIDs(t *testing.T) []uint32 {
	t.Helper()
	codec := batch.NewStream()
	var ids []uint32
	for _, w := range r.writes {
		ps, err := codec.Decode(w)
		if err != nil {
			t.Fatalf("解码写出批次: %v", err)
		}
		for _, p := range ps {
			id, _, _, _, err := wire.Header(p)
			if err != nil {
				t.Fatalf("读包头: %v", err)
			}
			ids = append(ids, id)
		}
	}
	return ids
}

func TestStreamChunksBudgetAndCircle(t *testing.T) {
	rec := &recTransport{}
	s := &Session{
		conn: rec, codec: batch.NewStream(), logf: func(string, ...any) {},
		sentChunks: map[[2]int32]bool{}, viewRadius: 2, lastCenter: [2]int32{0, 0},
	}
	if err := s.streamChunks(0, 0, [3]int32{0, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if len(s.sentChunks) != chunksPerTick {
		t.Fatalf("首 tick 补发 %d 个区块，期望限流 %d", len(s.sentChunks), chunksPerTick)
	}
	if !s.sentChunks[[2]int32{0, 0}] {
		t.Fatal("应优先补发玩家所在区块 (0,0)")
	}
	// 中心未变，不应更新发布范围。
	for _, id := range rec.packetIDs(t) {
		if id == protocol.PacketNetworkChunkPublisherUpdate {
			t.Fatal("中心区块未变时不应发送发布范围更新")
		}
	}
	// 圆外区块 (2,2)：dx²+dz²=8 > r²=4，连发多 tick 也不应出现。
	for i := 0; i < 10; i++ {
		if err := s.streamChunks(0, 0, [3]int32{0, 6, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if s.sentChunks[[2]int32{2, 2}] {
		t.Fatal("圆外区块 (2,2) 不应被补发")
	}
	if !s.sentChunks[[2]int32{2, 0}] || !s.sentChunks[[2]int32{0, 2}] {
		t.Fatal("圆内轴向区块 (2,0)/(0,2) 应被补发")
	}
}

func TestStreamChunksPublisherOnMove(t *testing.T) {
	rec := &recTransport{}
	s := &Session{
		conn: rec, codec: batch.NewStream(), logf: func(string, ...any) {},
		sentChunks: map[[2]int32]bool{}, viewRadius: 2, lastCenter: [2]int32{0, 0},
	}
	if err := s.streamChunks(1, 0, [3]int32{16, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if s.lastCenter != [2]int32{1, 0} {
		t.Fatalf("跨区块后中心应更新为 (1,0)，实际 %v", s.lastCenter)
	}
	var publishers int
	for _, id := range rec.packetIDs(t) {
		if id == protocol.PacketNetworkChunkPublisherUpdate {
			publishers++
		}
	}
	if publishers != 1 {
		t.Fatalf("跨区块应发送 1 次发布范围更新，实际 %d", publishers)
	}
}
