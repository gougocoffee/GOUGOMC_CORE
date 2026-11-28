package protocol

import "encoding/binary"

// 子区块请求系统包 ID 与结果/高度图常量（协议 2225，1.18.10+ 现代区块下发路径）。
const (
	PacketSubChunk          = 174
	PacketSubChunkRequest   = 175
	PacketClientCacheStatus = 129

	SubChunkResultSuccess          = 1
	SubChunkResultChunkNotFound    = 2
	SubChunkResultIndexOutOfBounds = 5
	SubChunkResultSuccessAllAir    = 6

	HeightMapHasData = 1
	HeightMapTooHigh = 2
	HeightMapTooLow  = 3
)

// SubChunkRequest 是客户端请求子区块的解析结果。Center 为绝对子区块中心
// （X/Z 是区块坐标，Y 是绝对子区块索引），Offsets 为相对中心的偏移。
type SubChunkRequest struct {
	Dimension int32
	Center    [3]int32
	Offsets   [][3]int8
}

// ParseSubChunkRequest 解析 SubChunkRequest 负载：varint32 维度 + varuint32 偏移数 +
// 偏移（3×int8）+ 中心（3×varint32）。
func ParseSubChunkRequest(body []byte) (SubChunkRequest, bool) {
	r := &txReader{b: body, ok: true}
	var req SubChunkRequest
	req.Dimension = r.varint32()
	n := r.varuint32()
	for i := uint32(0); i < n && r.ok; i++ {
		var off [3]int8
		off[0], off[1], off[2] = int8(r.uint8()), int8(r.uint8()), int8(r.uint8())
		req.Offsets = append(req.Offsets, off)
	}
	// SubChunkPos 为 3×定宽小端 int32（非 varint）。
	req.Center = [3]int32{r.int32le(), r.int32le(), r.int32le()}
	if !r.ok {
		return SubChunkRequest{}, false
	}
	return req, true
}

// SubChunkEntry 是一个子区块响应条目。Payload 为 nil 表示无内联数据；
// HeightMapData 为 nil 表示无高度图数据（类型非 HasData 时）。
type SubChunkEntry struct {
	Offset              [3]int8
	Result              byte
	Payload             []byte
	HeightMapType       byte
	HeightMapData       *[16][16]int8
	RenderHeightMapType byte
	RenderHeightMapData *[16][16]int8
	BlobHash            *uint64
}

// SubChunkBody 生成 SubChunk 负载：bool 缓存 + varint32 维度 + 中心（3×varint32）+
// varuint32 条目数 + 条目列表。
func SubChunkBody(dim int32, center [3]int32, cache bool, entries []SubChunkEntry) []byte {
	b := []byte{0}
	if cache {
		b[0] = 1
	}
	b = putZ32(b, dim)
	// SubChunkPos 为 3×定宽小端 int32（非 varint）。
	b = binary.LittleEndian.AppendUint32(b, uint32(center[0]))
	b = binary.LittleEndian.AppendUint32(b, uint32(center[1]))
	b = binary.LittleEndian.AppendUint32(b, uint32(center[2]))
	b = putUvar32(b, uint32(len(entries)))
	for _, e := range entries {
		b = append(b, byte(e.Offset[0]), byte(e.Offset[1]), byte(e.Offset[2]))
		b = append(b, e.Result)
		if e.Payload != nil {
			b = append(b, 1)
			b = putByteSlice(b, e.Payload)
		} else {
			b = append(b, 0)
		}
		b = append(b, e.HeightMapType)
		b = appendHeightMap(b, e.HeightMapType, e.HeightMapData)
		b = append(b, e.RenderHeightMapType)
		b = appendHeightMap(b, e.RenderHeightMapType, e.RenderHeightMapData)
		if e.BlobHash != nil {
			b = append(b, 1)
			b = binary.LittleEndian.AppendUint64(b, *e.BlobHash)
		} else {
			b = append(b, 0)
		}
	}
	return b
}

// appendHeightMap 追加可选高度图：HasData 时 bool(1)+16 行（varuint32(16)+16×int8），
// 否则 bool(0)。
func appendHeightMap(b []byte, typ byte, data *[16][16]int8) []byte {
	if typ == HeightMapHasData && data != nil {
		b = append(b, 1)
		for z := 0; z < 16; z++ {
			b = putUvar32(b, 16)
			for x := 0; x < 16; x++ {
				b = append(b, byte(data[z][x]))
			}
		}
		return b
	}
	return append(b, 0)
}
