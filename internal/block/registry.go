// Package block 提供 vanilla 方块状态注册表：runtimeID ↔ (name, states) 双向映射。
// 数据固化自参考实现的一次性导出（block_states.nbt，网络 varint NBT 流，
// 第 N 个 compound 的 runtimeID 即 N），非运行时第三方依赖。
package block

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"sync"

	"gougomc/core/internal/nbt"
)

//go:embed data/block_states.nbt
var stateData []byte

// State 是一个方块状态：名称、属性、版本。
type State struct {
	Name       string
	Properties map[string]any
	Version    int32
}

type stateHash struct {
	name, properties string
}

var (
	once     sync.Once
	states   []State
	byHash   map[stateHash]uint32
	defaults map[string]map[string]any
	loadErr  error
)

func load() {
	once.Do(func() {
		byHash = map[stateHash]uint32{}
		defaults = map[string]map[string]any{}
		off := 0
		for off < len(stateData) {
			v, n, err := nbt.Decode(stateData[off:], nbt.NetworkLittleEndian)
			if err != nil {
				loadErr = err
				return
			}
			m, ok := v.(map[string]any)
			if !ok {
				loadErr = fmt.Errorf("block: 第 %d 个状态不是 compound", len(states))
				return
			}
			name, _ := m["name"].(string)
			version, _ := m["version"].(int32)
			props, _ := m["states"].(map[string]any)
			if props == nil {
				props = map[string]any{}
			}
			rid := uint32(len(states))
			states = append(states, State{Name: name, Properties: props, Version: version})
			byHash[stateHash{name, hashProperties(props)}] = rid
			if _, exists := defaults[name]; !exists {
				defaults[name] = props
			}
			off += n
		}
	})
}

// hashProperties 与参考实现一致：按键排序后拼接值的规范字节。
func hashProperties(props map[string]any) string {
	if len(props) == 0 {
		return ""
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		switch v := props[k].(type) {
		case bool:
			if v {
				b.WriteByte(1)
			} else {
				b.WriteByte(0)
			}
		case uint8:
			b.WriteByte(v)
		case int32:
			var a [4]byte
			binary.LittleEndian.PutUint32(a[:], uint32(v))
			b.Write(a[:])
		case string:
			b.WriteString(v)
		}
	}
	return b.String()
}

// Count 返回注册表中的方块状态总数。
func Count() int { load(); return len(states) }

// Err 返回加载错误（数据固化正常时为 nil）。
func Err() error { load(); return loadErr }

// RuntimeIDToState 把 runtimeID 解析为方块状态。
func RuntimeIDToState(rid uint32) (State, bool) {
	load()
	if rid >= uint32(len(states)) {
		return State{}, false
	}
	return states[rid], true
}

// DefaultProperties 返回某名称方块默认状态（首个注册状态）的属性。
func DefaultProperties(name string) (map[string]any, bool) {
	load()
	p, ok := defaults[name]
	return p, ok
}

// StateToRuntimeID 把 (name, properties) 解析为 runtimeID。
// 先精确匹配；不中时用默认属性补齐缺失字段再匹配（与游戏加载旧存档的行为一致）。
func StateToRuntimeID(name string, properties map[string]any) (uint32, bool) {
	load()
	if properties == nil {
		properties = map[string]any{}
	}
	if rid, ok := byHash[stateHash{name, hashProperties(properties)}]; ok {
		return rid, true
	}
	if def, ok := defaults[name]; ok {
		filled := make(map[string]any, len(def))
		for k, v := range properties {
			filled[k] = v
		}
		for k, v := range def {
			if _, exists := filled[k]; !exists {
				filled[k] = v
			}
		}
		if rid, ok := byHash[stateHash{name, hashProperties(filled)}]; ok {
			return rid, true
		}
	}
	return 0, false
}

// AirRuntimeID 返回 minecraft:air 默认状态的 runtimeID。
func AirRuntimeID() uint32 {
	load()
	rid, _ := StateToRuntimeID("minecraft:air", nil)
	return rid
}
