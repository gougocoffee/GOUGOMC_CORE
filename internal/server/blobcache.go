package server

import (
	"hash/fnv"

	"gougomc/core/internal/protocol"
)

// hashBlob 计算 blob 哈希。客户端只把它当作键匹配，算法无需与参考实现一致，
// 只需对相同数据确定即可（用标准库 FNV-1a）。
func hashBlob(b []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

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
