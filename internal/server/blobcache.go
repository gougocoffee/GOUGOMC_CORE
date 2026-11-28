package server

import (
	"gougomc/core/internal/protocol"
	"gougomc/core/internal/world"
)

// hashBlob 计算 blob 哈希。客户端用 xxHash64 重算校验，必须用同算法（经与
// dragonfly cespare/xxhash 逐向量对照一致）。
func hashBlob(b []byte) uint64 { return world.XXHash64(b) }

func (s *Session) trackBlob(hash uint64, data []byte) {
	if s.blobs == nil {
		s.blobs = map[uint64][]byte{}
	}
	s.blobs[hash] = data
}

// handleClientCacheStatus 记录客户端是否启用 blob 缓存。
func (s *Session) handleClientCacheStatus(body []byte) {
	if len(body) > 0 {
		s.clientCache = body[0] != 0
	}
}

// handleClientCacheBlobStatus 响应客户端 blob 状态：命中的删除，缺失的回
// ClientCacheMissResponse 携带真实数据。
func (s *Session) handleClientCacheBlobStatus(body []byte) error {
	miss, hit, ok := protocol.ParseClientCacheBlobStatus(body)
	if !ok {
		return nil
	}
	s.logf("%s BlobStatus 缺失=%d 命中=%d 待跟踪=%d", s.remote, len(miss), len(hit), len(s.blobs))
	for _, h := range hit {
		delete(s.blobs, h)
	}
	var blobs []protocol.CacheBlob
	for _, h := range miss {
		if data, exists := s.blobs[h]; exists {
			blobs = append(blobs, protocol.CacheBlob{Hash: h, Payload: data})
		}
	}
	if len(blobs) == 0 {
		return nil
	}
	return s.send(protocol.PacketClientCacheMissResponse, protocol.ClientCacheMissResponseBody(blobs))
}
