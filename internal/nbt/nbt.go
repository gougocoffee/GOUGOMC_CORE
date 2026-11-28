// Package nbt 实现标准库 NBT（Named Binary Tag）编解码，支持三种字节序：
// BigEndian（Java 定宽大端）、LittleEndian（基岩版存档定宽小端）、
// NetworkLittleEndian（基岩版网络变长：int32/int64 为 zigzag varint，
// 字符串长度与数组/列表计数为 varint，int16/float/double 仍定宽小端）。
// 值表示：compound=map[string]any、list=[]any、byte=uint8、short=int16、
// int=int32、long=int64、float=float32、double=float64、string=string、
// byteArray=[]byte、intArray=[]int32、longArray=[]int64。
package nbt

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
)

// Encoding 是 NBT 字节序变体。
type Encoding int

const (
	BigEndian           Encoding = iota // Java 定宽大端
	LittleEndian                        // 基岩版存档定宽小端
	NetworkLittleEndian                 // 基岩版网络变长小端
)

// 标签类型 ID。
const (
	TagEnd       = 0
	TagByte      = 1
	TagShort     = 2
	TagInt       = 3
	TagLong      = 4
	TagFloat     = 5
	TagDouble    = 6
	TagByteArray = 7
	TagString    = 8
	TagList      = 9
	TagCompound  = 10
	TagIntArray  = 11
	TagLongArray = 12
)

const maxDepth = 512

// Decode 从 data 解码一个完整命名标签，返回值、消耗字节数。
func Decode(data []byte, e Encoding) (any, int, error) {
	r := &reader{b: data, e: e}
	v, err := r.namedTag(0)
	if err != nil {
		return nil, 0, err
	}
	return v, r.p, nil
}

// Encode 把 v 编码为一个根名称为空的命名标签。
func Encode(v any, e Encoding) ([]byte, error) {
	w := &writer{e: e}
	t, err := typeOf(v)
	if err != nil {
		return nil, err
	}
	w.byte(t)
	w.str("")
	if err := w.value(t, v, 0); err != nil {
		return nil, err
	}
	return w.b, nil
}

type reader struct {
	b []byte
	p int
	e Encoding
}

func (r *reader) take(n int) ([]byte, error) {
	if n < 0 || r.p+n > len(r.b) {
		return nil, fmt.Errorf("nbt: 数据不足（需 %d 字节，余 %d）", n, len(r.b)-r.p)
	}
	s := r.b[r.p : r.p+n]
	r.p += n
	return s, nil
}

func (r *reader) byte() (byte, error) {
	s, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return s[0], nil
}

func (r *reader) u16() (uint16, error) {
	s, err := r.take(2)
	if err != nil {
		return 0, err
	}
	if r.e == BigEndian {
		return binary.BigEndian.Uint16(s), nil
	}
	return binary.LittleEndian.Uint16(s), nil
}

func (r *reader) i32() (int32, error) {
	if r.e == NetworkLittleEndian {
		v, n := binary.Varint(r.b[r.p:])
		if n <= 0 {
			return 0, fmt.Errorf("nbt: varint32 读取失败")
		}
		r.p += n
		return int32(v), nil
	}
	s, err := r.take(4)
	if err != nil {
		return 0, err
	}
	if r.e == BigEndian {
		return int32(binary.BigEndian.Uint32(s)), nil
	}
	return int32(binary.LittleEndian.Uint32(s)), nil
}

func (r *reader) i64() (int64, error) {
	if r.e == NetworkLittleEndian {
		v, n := binary.Varint(r.b[r.p:])
		if n <= 0 {
			return 0, fmt.Errorf("nbt: varint64 读取失败")
		}
		r.p += n
		return v, nil
	}
	s, err := r.take(8)
	if err != nil {
		return 0, err
	}
	if r.e == BigEndian {
		return int64(binary.BigEndian.Uint64(s)), nil
	}
	return int64(binary.LittleEndian.Uint64(s)), nil
}

// strLen 读字符串长度：网络模式为 varuint32，其余为 uint16。
func (r *reader) strLen() (int, error) {
	if r.e == NetworkLittleEndian {
		v, n := binary.Uvarint(r.b[r.p:])
		if n <= 0 {
			return 0, fmt.Errorf("nbt: 字符串长度 varuint 读取失败")
		}
		r.p += n
		return int(v), nil
	}
	v, err := r.u16()
	return int(v), err
}

func (r *reader) str() (string, error) {
	n, err := r.strLen()
	if err != nil {
		return "", err
	}
	s, err := r.take(n)
	if err != nil {
		return "", err
	}
	return string(s), nil
}

// namedTag 读一个「类型 + 名称 + 负载」的完整标签，返回负载值。
func (r *reader) namedTag(depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("nbt: 嵌套超过 %d 层", maxDepth)
	}
	t, err := r.byte()
	if err != nil {
		return nil, err
	}
	if t == TagEnd {
		return nil, nil
	}
	if _, err := r.str(); err != nil {
		return nil, err
	}
	return r.value(t, depth)
}

func (r *reader) value(t byte, depth int) (any, error) {
	switch t {
	case TagByte:
		return r.byte()
	case TagShort:
		v, err := r.u16()
		return int16(v), err
	case TagInt:
		return r.i32()
	case TagLong:
		return r.i64()
	case TagFloat:
		s, err := r.take(4)
		if err != nil {
			return nil, err
		}
		if r.e == BigEndian {
			return math.Float32frombits(binary.BigEndian.Uint32(s)), nil
		}
		return math.Float32frombits(binary.LittleEndian.Uint32(s)), nil
	case TagDouble:
		s, err := r.take(8)
		if err != nil {
			return nil, err
		}
		if r.e == BigEndian {
			return math.Float64frombits(binary.BigEndian.Uint64(s)), nil
		}
		return math.Float64frombits(binary.LittleEndian.Uint64(s)), nil
	case TagByteArray:
		n, err := r.i32()
		if err != nil {
			return nil, err
		}
		s, err := r.take(int(n))
		if err != nil {
			return nil, err
		}
		return append([]byte(nil), s...), nil
	case TagString:
		return r.str()
	case TagList:
		et, err := r.byte()
		if err != nil {
			return nil, err
		}
		n, err := r.i32()
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, fmt.Errorf("nbt: 列表长度 %d 为负", n)
		}
		if et == TagEnd && n > 0 {
			return nil, fmt.Errorf("nbt: End 类型列表长度 %d 非零", n)
		}
		list := make([]any, 0, n)
		for i := int32(0); i < n; i++ {
			v, err := r.value(et, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, nil
	case TagCompound:
		m := map[string]any{}
		for {
			t, err := r.byte()
			if err != nil {
				return nil, err
			}
			if t == TagEnd {
				return m, nil
			}
			name, err := r.str()
			if err != nil {
				return nil, err
			}
			v, err := r.value(t, depth+1)
			if err != nil {
				return nil, err
			}
			m[name] = v
		}
	case TagIntArray:
		n, err := r.i32()
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, fmt.Errorf("nbt: int 数组长度 %d 为负", n)
		}
		a := make([]int32, 0, n)
		for i := int32(0); i < n; i++ {
			v, err := r.i32()
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		return a, nil
	case TagLongArray:
		n, err := r.i32()
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, fmt.Errorf("nbt: long 数组长度 %d 为负", n)
		}
		a := make([]int64, 0, n)
		for i := int32(0); i < n; i++ {
			v, err := r.i64()
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		return a, nil
	}
	return nil, fmt.Errorf("nbt: 未知标签类型 %d", t)
}

type writer struct {
	b []byte
	e Encoding
}

func (w *writer) byte(v byte) { w.b = append(w.b, v) }

func (w *writer) u16(v uint16) {
	if w.e == BigEndian {
		w.b = binary.BigEndian.AppendUint16(w.b, v)
	} else {
		w.b = binary.LittleEndian.AppendUint16(w.b, v)
	}
}

func (w *writer) i32(v int32) {
	switch w.e {
	case NetworkLittleEndian:
		w.b = binary.AppendVarint(w.b, int64(v))
	case BigEndian:
		w.b = binary.BigEndian.AppendUint32(w.b, uint32(v))
	default:
		w.b = binary.LittleEndian.AppendUint32(w.b, uint32(v))
	}
}

func (w *writer) i64(v int64) {
	switch w.e {
	case NetworkLittleEndian:
		w.b = binary.AppendVarint(w.b, v)
	case BigEndian:
		w.b = binary.BigEndian.AppendUint64(w.b, uint64(v))
	default:
		w.b = binary.LittleEndian.AppendUint64(w.b, uint64(v))
	}
}

func (w *writer) str(s string) {
	if w.e == NetworkLittleEndian {
		w.b = binary.AppendUvarint(w.b, uint64(len(s)))
	} else {
		w.u16(uint16(len(s)))
	}
	w.b = append(w.b, s...)
}

func typeOf(v any) (byte, error) {
	switch v.(type) {
	case bool, uint8:
		return TagByte, nil
	case int16:
		return TagShort, nil
	case int32:
		return TagInt, nil
	case int64:
		return TagLong, nil
	case float32:
		return TagFloat, nil
	case float64:
		return TagDouble, nil
	case []byte:
		return TagByteArray, nil
	case string:
		return TagString, nil
	case []any:
		return TagList, nil
	case map[string]any:
		return TagCompound, nil
	case []int32:
		return TagIntArray, nil
	case []int64:
		return TagLongArray, nil
	}
	return 0, fmt.Errorf("nbt: 不支持的值类型 %T", v)
}

func (w *writer) value(t byte, v any, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("nbt: 嵌套超过 %d 层", maxDepth)
	}
	switch t {
	case TagByte:
		switch x := v.(type) {
		case bool:
			if x {
				w.byte(1)
			} else {
				w.byte(0)
			}
		case byte:
			w.byte(x)
		default:
			return fmt.Errorf("nbt: byte 标签得到 %T", v)
		}
	case TagShort:
		w.u16(uint16(v.(int16)))
	case TagInt:
		w.i32(v.(int32))
	case TagLong:
		w.i64(v.(int64))
	case TagFloat:
		if w.e == BigEndian {
			w.b = binary.BigEndian.AppendUint32(w.b, math.Float32bits(v.(float32)))
		} else {
			w.b = binary.LittleEndian.AppendUint32(w.b, math.Float32bits(v.(float32)))
		}
	case TagDouble:
		if w.e == BigEndian {
			w.b = binary.BigEndian.AppendUint64(w.b, math.Float64bits(v.(float64)))
		} else {
			w.b = binary.LittleEndian.AppendUint64(w.b, math.Float64bits(v.(float64)))
		}
	case TagByteArray:
		a := v.([]byte)
		w.i32(int32(len(a)))
		w.b = append(w.b, a...)
	case TagString:
		w.str(v.(string))
	case TagList:
		list := v.([]any)
		et := byte(TagEnd)
		if len(list) > 0 {
			var err error
			et, err = typeOf(list[0])
			if err != nil {
				return err
			}
		}
		w.byte(et)
		w.i32(int32(len(list)))
		for _, e := range list {
			if err := w.value(et, e, depth+1); err != nil {
				return err
			}
		}
	case TagCompound:
		m := v.(map[string]any)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			et, err := typeOf(m[k])
			if err != nil {
				return err
			}
			w.byte(et)
			w.str(k)
			if err := w.value(et, m[k], depth+1); err != nil {
				return err
			}
		}
		w.byte(TagEnd)
	case TagIntArray:
		a := v.([]int32)
		w.i32(int32(len(a)))
		for _, e := range a {
			w.i32(e)
		}
	case TagLongArray:
		a := v.([]int64)
		w.i32(int32(len(a)))
		for _, e := range a {
			w.i64(e)
		}
	default:
		return fmt.Errorf("nbt: 未知标签类型 %d", t)
	}
	return nil
}
