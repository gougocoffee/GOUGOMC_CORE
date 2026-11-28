package world

import "encoding/binary"

// 主世界竖直范围 [-64, 320)，共 24 个子区块。
const (
	MinY          = -64
	Height        = 384
	SubChunkCount = Height / 16 // 24
)

// 存档键前缀（对照参考实现 mcdb/keys.go 核实）。
const (
	keySubChunkData = '/' // 子区块数据：x,z 前缀 + '/' + 绝对Y索引
	keyVersion      = ',' // 区块版本：单字节
	keyVersionOld   = 'v' // 旧版本键
	key3DData       = '+' // 群系：512 字节高度图 + 24 个群系存储
	keyFinalisation = '6' // 生成状态：LE uint32，2=已完成
)

// chunkIndex 返回主世界区块键前缀：x int32LE + z int32LE（8 字节）。
func chunkIndex(x, z int32) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint32(b[0:4], uint32(x))
	binary.LittleEndian.PutUint32(b[4:8], uint32(z))
	return b
}

// subChunkKey 返回子区块键：前缀 + '/' + 绝对子区块Y坐标（int8）。
func subChunkKey(x, z int32, absY int8) []byte {
	return append(chunkIndex(x, z), keySubChunkData, byte(absY))
}

// chunkKey 返回区块级键：前缀 + 单字节标签。
func chunkKey(x, z int32, tag byte) []byte {
	return append(chunkIndex(x, z), tag)
}

// absYToIndex 把绝对子区块Y坐标换算为数组索引（0..23）。
func absYToIndex(absY int8) int { return int(absY) - (MinY >> 4) }

// indexToAbsY 把数组索引换算为绝对子区块Y坐标。
func indexToAbsY(i int) int8 { return int8(i + (MinY >> 4)) }
