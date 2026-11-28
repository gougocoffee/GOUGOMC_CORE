package protocol

import (
	"encoding/binary"
	"testing"
)

func TestParseSubChunkRequest(t *testing.T) {
	var b []byte
	b = binary.AppendVarint(b, 0)      // dimension
	b = binary.AppendUvarint(b, 2)     // 2 offsets
	b = append(b, 0, 0, 0, 1, 2, 0xff) // offsets {0,0,0},{1,2,-1}
	// center 3×定宽小端 int32: 2, -4, -3
	neg4, neg3 := int32(-4), int32(-3)
	b = binary.LittleEndian.AppendUint32(b, 2)
	b = binary.LittleEndian.AppendUint32(b, uint32(neg4))
	b = binary.LittleEndian.AppendUint32(b, uint32(neg3))
	req, ok := ParseSubChunkRequest(b)
	if !ok || req.Dimension != 0 || req.Center != [3]int32{2, -4, -3} || len(req.Offsets) != 2 {
		t.Fatalf("解析错误: ok=%v req=%+v", ok, req)
	}
	if req.Offsets[1] != [3]int8{1, 2, -1} {
		t.Fatalf("偏移错误: %v", req.Offsets[1])
	}
}

func TestSubChunkBodyHeader(t *testing.T) {
	e := SubChunkEntry{Offset: [3]int8{0, 0, 0}, Result: SubChunkResultSuccessAllAir, HeightMapType: HeightMapTooLow, RenderHeightMapType: HeightMapTooLow}
	b := SubChunkBody(0, [3]int32{0, -4, 0}, false, []SubChunkEntry{e})
	// cache(0) dim(0) pos(3×4字节LE: 0,-4,0) count(1)
	if b[0] != 0 || b[1] != 0 {
		t.Fatalf("cache/dim 错误: % x", b[:2])
	}
	if int32(binary.LittleEndian.Uint32(b[6:10])) != -4 {
		t.Fatalf("pos.y 应为定宽 -4: % x", b[2:14])
	}
	if b[14] != 1 {
		t.Fatalf("条目数应为 1: %d", b[14])
	}
}
