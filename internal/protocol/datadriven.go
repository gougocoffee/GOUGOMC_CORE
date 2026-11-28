package protocol

import (
	_ "embed"
	"sync"

	"gougomc/core/internal/nbt"
)

// 数据驱动方块表（固化自参考实现）。1.26.60 客户端需要这些条目建立完整方块表，
// 缺失会导致方块 runtimeID 映射错乱、地形渲染异常。
//
//go:embed data/data_driven_blocks.nbt
var dataDrivenBlocksData []byte

var (
	ddOnce sync.Once
	ddBody []byte
)

// dataDrivenBlocksBody 返回 StartGame 的 Blocks 段：varuint32 计数 + 每项
// （String 名 + NetworkLittleEndian NBT 组件），对照参考实现 BlockEntry 编码。
func dataDrivenBlocksBody() []byte {
	ddOnce.Do(func() {
		v, _, err := nbt.Decode(dataDrivenBlocksData, nbt.LittleEndian)
		if err != nil {
			ddBody = putUvar32(nil, 0)
			return
		}
		blocks, _ := v.(map[string]any)["blocks"].([]any)
		b := putUvar32(nil, uint32(len(blocks)))
		for _, blk := range blocks {
			bm, _ := blk.(map[string]any)
			name, _ := bm["name"].(string)
			components, _ := bm["components"].(map[string]any)
			b = putString(b, name)
			nb, err := nbt.Encode(components, nbt.NetworkLittleEndian)
			if err != nil {
				nb = []byte{0x0a, 0x00, 0x00}
			}
			b = append(b, nb...)
		}
		ddBody = b
	})
	return ddBody
}
