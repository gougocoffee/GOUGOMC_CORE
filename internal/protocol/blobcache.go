package protocol

import "encoding/binary"

// blob 缓存系列包 ID（协议 2225）。
const (
	PacketClientCacheBlobStatus   = 135
	PacketClientCacheMissResponse = 136
)

// CacheBlob 是一个 blob 缓存项：哈希 + 负载。
type CacheBlob struct {
	Hash    uint64
	Payload []byte
}

// ParseClientCacheBlobStatus 解析客户端 blob 状态：varuint32 缺失数+缺失哈希列表，
// varuint32 命中数+命中哈希列表（缺失在前）。
func ParseClientCacheBlobStatus(body []byte) (miss, hit []uint64, ok bool) {
	r := &txReader{b: body, ok: true}
	miss = readHashes(r)
	hit = readHashes(r)
	if !r.ok {
		return nil, nil, false
	}
	return miss, hit, true
}

func readHashes(r *txReader) []uint64 {
	n := r.varuint32()
	out := make([]uint64, 0, n)
	for i := uint32(0); i < n && r.ok; i++ {
		s := r.take(8)
		if s == nil {
			break
		}
		out = append(out, binary.LittleEndian.Uint64(s))
	}
	return out
}

// ClientCacheMissResponseBody 生成 ClientCacheMissResponse 负载：varuint32 数量 +
// 每项（uint64LE 哈希 + byteslice 负载）。
func ClientCacheMissResponseBody(blobs []CacheBlob) []byte {
	b := putUvar32(nil, uint32(len(blobs)))
	for _, bl := range blobs {
		b = binary.LittleEndian.AppendUint64(b, bl.Hash)
		b = putByteSlice(b, bl.Payload)
	}
	return b
}

// LevelChunkBlobBody 生成 blob 缓存路径的 LevelChunk 负载：SubChunkCount=0、
// CacheEnabled=true、BlobHashes 列表、RawPayload=[0]，子区块/群系数据随后经
// SubChunk 与 ClientCacheMissResponse 下发。
func LevelChunkBlobBody(x, z, limit int32, hashes []uint64) []byte {
	b := putZ32(nil, x)
	b = putZ32(b, z)
	b = putZ32(b, 0)    // Dimension
	b = putUvar32(b, 0) // SubChunkCount: 0
	b = append(b, 1)    // SubChunkLimit 可选：存在
	b = putZ32(b, limit)
	b = append(b, 1) // CacheEnabled: 是
	b = putUvar32(b, uint32(len(hashes)))
	for _, h := range hashes {
		b = binary.LittleEndian.AppendUint64(b, h)
	}
	b = putByteSlice(b, []byte{0}) // RawPayload: 边界方块计数 0
	return append(b, 0)            // ClientBiomeUpdate
}
