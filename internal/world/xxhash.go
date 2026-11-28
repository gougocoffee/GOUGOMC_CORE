package world

import "encoding/binary"

// xxHash64 常量（与参考实现 cespare/xxhash 一致，种子 0）。
const (
	p1 uint64 = 11400714785074694791
	p2 uint64 = 14029467366897019727
	p3 uint64 = 1609587929392839161
	p4 uint64 = 9650029242287828579
	p5 uint64 = 2870177450012600261
)

func rotl(x uint64, r uint) uint64 { return (x << r) | (x >> (64 - r)) }

func xxRound(acc, input uint64) uint64 {
	acc += input * p2
	acc = rotl(acc, 31)
	acc *= p1
	return acc
}

func xxMerge(h, val uint64) uint64 {
	val = xxRound(0, val)
	h ^= val
	h = h*p1 + p4
	return h
}

// XXHash64 计算 xxHash64（种子 0）。blob 缓存哈希必须用此算法，客户端会重算校验。
func XXHash64(b []byte) uint64 {
	n := len(b)
	var h uint64
	if n >= 32 {
		v1 := p1
		v1 += p2
		v2 := p2
		v3 := uint64(0)
		v4 := uint64(0)
		v4 -= p1
		for len(b) >= 32 {
			v1 = xxRound(v1, binary.LittleEndian.Uint64(b[0:8]))
			v2 = xxRound(v2, binary.LittleEndian.Uint64(b[8:16]))
			v3 = xxRound(v3, binary.LittleEndian.Uint64(b[16:24]))
			v4 = xxRound(v4, binary.LittleEndian.Uint64(b[24:32]))
			b = b[32:]
		}
		h = rotl(v1, 1) + rotl(v2, 7) + rotl(v3, 12) + rotl(v4, 18)
		h = xxMerge(h, v1)
		h = xxMerge(h, v2)
		h = xxMerge(h, v3)
		h = xxMerge(h, v4)
	} else {
		h = p5
	}
	h += uint64(n)
	for len(b) >= 8 {
		h ^= xxRound(0, binary.LittleEndian.Uint64(b[0:8]))
		h = rotl(h, 27)*p1 + p4
		b = b[8:]
	}
	if len(b) >= 4 {
		h ^= uint64(binary.LittleEndian.Uint32(b[0:4])) * p1
		h = rotl(h, 23)*p2 + p3
		b = b[4:]
	}
	for _, c := range b {
		h ^= uint64(c) * p5
		h = rotl(h, 11) * p1
	}
	h ^= h >> 33
	h *= p2
	h ^= h >> 29
	h *= p3
	h ^= h >> 32
	return h
}
