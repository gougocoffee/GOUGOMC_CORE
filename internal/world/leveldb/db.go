package leveldb

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// internalKey = user_key + 8 字节 LE (seq<<8 | type)。type: 1=value 0=deletion。
const (
	typeDel = 0
	typeVal = 1
)

func encodeInternalKey(user []byte, seq uint64, typ byte) []byte {
	b := append([]byte(nil), user...)
	return binary.LittleEndian.AppendUint64(b, seq<<8|uint64(typ))
}

func splitInternalKey(ik []byte) (user []byte, seq uint64, typ byte) {
	if len(ik) < 8 {
		return ik, 0, 0
	}
	t := binary.LittleEndian.Uint64(ik[len(ik)-8:])
	return ik[:len(ik)-8], t >> 8, byte(t & 0xff)
}

// VersionEdit 标签。
const (
	tagComparator = 1
	tagLogNumber  = 2
	tagNextFile   = 3
	tagLastSeq    = 4
	tagDeleted    = 6
	tagNewFile    = 7
)

type fileMeta struct {
	number uint64
	size   uint64
	small  []byte
	large  []byte
}

type versionEdit struct {
	comparator string
	logNumber  uint64
	nextFile   uint64
	lastSeq    uint64
	deleted    map[uint64]bool
	newFiles   []fileMeta
	hasLog     bool
	hasNext    bool
	hasSeq     bool
}

func encodeEdit(e versionEdit) []byte {
	var b []byte
	if e.comparator != "" {
		b = append(b, tagComparator)
		b = appendVarint32(b, uint32(len(e.comparator)))
		b = append(b, e.comparator...)
	}
	if e.hasLog {
		b = append(b, tagLogNumber)
		b = appendVarint64(b, e.logNumber)
	}
	if e.hasNext {
		b = append(b, tagNextFile)
		b = appendVarint64(b, e.nextFile)
	}
	if e.hasSeq {
		b = append(b, tagLastSeq)
		b = appendVarint64(b, e.lastSeq)
	}
	for n := range e.deleted {
		b = append(b, tagDeleted)
		b = appendVarint32(b, 0)
		b = appendVarint64(b, n)
	}
	for _, f := range e.newFiles {
		b = append(b, tagNewFile)
		b = appendVarint32(b, 0)
		b = appendVarint64(b, f.number)
		b = appendVarint64(b, f.size)
		b = appendVarint32(b, uint32(len(f.small)))
		b = append(b, f.small...)
		b = appendVarint32(b, uint32(len(f.large)))
		b = append(b, f.large...)
	}
	return b
}

func decodeEdit(b []byte) (versionEdit, error) {
	e := versionEdit{deleted: map[uint64]bool{}}
	p := 0
	for p < len(b) {
		tag := b[p]
		p++
		switch tag {
		case tagComparator:
			l, n := decodeVarint32(b[p:])
			p += n + int(l)
			e.comparator = string(b[p-int(l) : p])
		case tagLogNumber:
			v, n := decodeVarint64(b[p:])
			p += n
			e.logNumber, e.hasLog = v, true
		case tagNextFile:
			v, n := decodeVarint64(b[p:])
			p += n
			e.nextFile, e.hasNext = v, true
		case tagLastSeq:
			v, n := decodeVarint64(b[p:])
			p += n
			e.lastSeq, e.hasSeq = v, true
		case 5: // compact pointer: level varint32 + internal key
			_, n1 := decodeVarint32(b[p:])
			l, n2 := decodeVarint32(b[p+n1:])
			p += n1 + n2 + int(l)
		case 9: // prev log number
			_, n := decodeVarint64(b[p:])
			p += n
		case tagDeleted:
			_, n1 := decodeVarint32(b[p:])
			v, n2 := decodeVarint64(b[p+n1:])
			p += n1 + n2
			e.deleted[v] = true
		case tagNewFile:
			_, n1 := decodeVarint32(b[p:])
			num, n2 := decodeVarint64(b[p+n1:])
			size, n3 := decodeVarint64(b[p+n1+n2:])
			p += n1 + n2 + n3
			sl, n4 := decodeVarint32(b[p:])
			p += n4
			small := append([]byte(nil), b[p:p+int(sl)]...)
			p += int(sl)
			ll, n5 := decodeVarint32(b[p:])
			p += n5
			large := append([]byte(nil), b[p:p+int(ll)]...)
			p += int(ll)
			e.newFiles = append(e.newFiles, fileMeta{num, size, small, large})
		default:
			return e, fmt.Errorf("leveldb: 未知 edit 标签 %d", tag)
		}
	}
	return e, nil
}

// DB 是一个仅标准库的 LevelDB。
type DB struct {
	dir      string
	manifest string
	logNum   uint64
	nextFile uint64
	seq      uint64
	mem      map[string][]byte // internalKey -> value(含删除标记为空)
	memDel   map[string]bool
	tables   []*tableReader
	tableNum []uint64
	wal      *os.File
	closed   bool
}

func fileName(dir string, num uint64, ext string) string {
	return filepath.Join(dir, fmt.Sprintf("%06d.%s", num, ext))
}

// Open 打开（或创建）目录中的 LevelDB。
func Open(dir string) (*DB, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	d := &DB{dir: dir, mem: map[string][]byte{}, memDel: map[string]bool{}, nextFile: 2, logNum: 1}
	cur, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil {
		// 新建。
		d.manifest = "MANIFEST-000000"
		d.nextFile = 2
		d.logNum = 1
		if err := d.writeManifestHeader(); err != nil {
			return nil, err
		}
		if err := d.newWAL(); err != nil {
			return nil, err
		}
		return d, nil
	}
	d.manifest = strings.TrimSpace(string(cur))
	live := map[uint64]fileMeta{}
	mf, err := os.Open(filepath.Join(dir, d.manifest))
	if err != nil {
		return nil, err
	}
	lr := newLogReader(mf)
	for {
		rec, err := lr.readRecord()
		if err != nil {
			break
		}
		e, err := decodeEdit(rec)
		if err != nil {
			mf.Close()
			return nil, err
		}
		if e.hasLog {
			d.logNum = e.logNumber
		}
		if e.hasNext {
			d.nextFile = e.nextFile
		}
		if e.hasSeq {
			d.seq = e.lastSeq
		}
		for n := range e.deleted {
			delete(live, n)
		}
		for _, f := range e.newFiles {
			live[f.number] = f
		}
	}
	mf.Close()
	// 打开 live tables（按 number 降序，新优先）。
	var nums []uint64
	for n := range live {
		nums = append(nums, n)
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] > nums[j] })
	for _, n := range nums {
		f, err := os.Open(fileName(dir, n, "ldb"))
		if err != nil {
			continue
		}
		st, _ := f.Stat()
		tr, err := openTable(f, st.Size())
		if err != nil {
			f.Close()
			continue
		}
		d.tables = append(d.tables, tr)
		d.tableNum = append(d.tableNum, n)
	}
	// 回放当前 WAL。
	if wf, err := os.Open(fileName(dir, d.logNum, "log")); err == nil {
		wr := newLogReader(wf)
		for {
			rec, err := wr.readRecord()
			if err != nil {
				break
			}
			d.applyBatch(rec)
		}
		wf.Close()
	}
	// 以追加模式打开当前 WAL。
	d.wal, err = os.OpenFile(fileName(dir, d.logNum, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (d *DB) writeManifestHeader() error {
	mf, err := os.Create(filepath.Join(d.dir, d.manifest))
	if err != nil {
		return err
	}
	defer mf.Close()
	e := versionEdit{comparator: "leveldb.BytewiseComparator", logNumber: d.logNum, nextFile: d.nextFile, lastSeq: 0, hasLog: true, hasNext: true, hasSeq: true}
	if err := writeLogRecord(mf, encodeEdit(e)); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d.dir, "CURRENT"), []byte(d.manifest+"\n"), 0o644)
}

func (d *DB) newWAL() error {
	var err error
	d.wal, err = os.Create(fileName(d.dir, d.logNum, "log"))
	return err
}

// applyBatch 解析 WAL batch：12 字节头(seq8+count4) + 记录。
func (d *DB) applyBatch(rec []byte) {
	if len(rec) < 12 {
		return
	}
	seq := binary.LittleEndian.Uint64(rec[0:8])
	count := binary.LittleEndian.Uint32(rec[8:12])
	p := 12
	for i := uint32(0); i < count && p < len(rec); i++ {
		typ := rec[p]
		p++
		kl, n := decodeVarint32(rec[p:])
		p += n
		key := rec[p : p+int(kl)]
		p += int(kl)
		ik := string(encodeInternalKey(key, seq+uint64(i), typ))
		if typ == typeVal {
			vl, n2 := decodeVarint32(rec[p:])
			p += n2
			d.mem[ik] = append([]byte(nil), rec[p:p+int(vl)]...)
			p += int(vl)
			delete(d.memDel, ik)
		} else {
			d.memDel[ik] = true
			delete(d.mem, ik)
		}
	}
	if seq+uint64(count) > d.seq {
		d.seq = seq + uint64(count)
	}
}

// Put 写入键值。
func (d *DB) Put(key, val []byte) error {
	d.seq++
	var batch []byte
	batch = binary.LittleEndian.AppendUint64(batch, d.seq)
	batch = binary.LittleEndian.AppendUint32(batch, 1)
	batch = append(batch, typeVal)
	batch = appendVarint32(batch, uint32(len(key)))
	batch = append(batch, key...)
	batch = appendVarint32(batch, uint32(len(val)))
	batch = append(batch, val...)
	if err := writeLogRecord(d.wal, batch); err != nil {
		return err
	}
	d.mem[string(encodeInternalKey(key, d.seq, typeVal))] = append([]byte(nil), val...)
	return nil
}

// Get 读取键；不存在返回 false。
func (d *DB) Get(key []byte) ([]byte, bool) {
	// memtable：找该 user key 的最大 seq。
	var best uint64
	var bestVal []byte
	found := false
	del := false
	prefix := string(key)
	for ik, v := range d.mem {
		u, s, _ := splitInternalKey([]byte(ik))
		if string(u) == prefix && s >= best {
			best, bestVal, found, del = s, v, true, false
		}
	}
	for ik := range d.memDel {
		u, s, _ := splitInternalKey([]byte(ik))
		if string(u) == prefix && s >= best {
			best, found, del = s, true, true
		}
	}
	if found {
		return bestVal, !del
	}
	for _, t := range d.tables {
		if val, ok := d.tableGet(t, key); ok {
			return val, true
		}
	}
	return nil, false
}

// tableGet 在表内找 user key 的最新 internal key。
func (d *DB) tableGet(t *tableReader, key []byte) ([]byte, bool) {
	// 用 index 定位可能包含的块，扫描 entries。
	for _, ie := range t.index {
		iu, _, _ := splitInternalKey(ie.key)
		if string(iu) >= string(key) {
			h, n := decodeHandle(ie.val)
			if n == 0 {
				return nil, false
			}
			content, err := readBlock(t.r, h)
			if err != nil {
				return nil, false
			}
			entries, err := parseBlock(content)
			if err != nil {
				return nil, false
			}
			var best uint64
			var bestVal []byte
			found, del := false, false
			for _, e := range entries {
				u, s, typ := splitInternalKey(e.key)
				if string(u) == string(key) && s >= best {
					best, bestVal, found = s, e.val, true
					del = typ == typeDel
				}
			}
			if found {
				return bestVal, !del
			}
			return nil, false
		}
	}
	return nil, false
}

// Close 刷写 memtable 并关闭。
func (d *DB) Close() error {
	if d.closed {
		return nil
	}
	d.closed = true
	if len(d.mem) > 0 || len(d.memDel) > 0 {
		if err := d.flush(); err != nil {
			return err
		}
	}
	if d.wal != nil {
		d.wal.Close()
	}
	return nil
}

func (d *DB) flush() error {
	var entries []kv
	for ik, v := range d.mem {
		entries = append(entries, kv{[]byte(ik), v})
	}
	for ik := range d.memDel {
		entries = append(entries, kv{[]byte(ik), nil})
	}
	sort.Slice(entries, func(i, j int) bool { return bytes.Compare(entries[i].key, entries[j].key) < 0 })
	num := d.nextFile
	f, err := os.Create(fileName(d.dir, num, "ldb"))
	if err != nil {
		return err
	}
	if err := writeTable(f, entries); err != nil {
		f.Close()
		return err
	}
	st, _ := f.Stat()
	f.Close()
	small := entries[0].key
	large := entries[len(entries)-1].key
	e := versionEdit{newFiles: []fileMeta{{num, uint64(st.Size()), small, large}}, nextFile: num + 1, lastSeq: d.seq, hasNext: true, hasSeq: true}
	mf, err := os.OpenFile(filepath.Join(d.dir, d.manifest), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if err := writeLogRecord(mf, encodeEdit(e)); err != nil {
		mf.Close()
		return err
	}
	mf.Close()
	d.nextFile = num + 1
	d.mem = map[string][]byte{}
	d.memDel = map[string]bool{}
	// 新 WAL。
	d.logNum = d.nextFile
	d.nextFile++
	if err := d.newWAL(); err != nil {
		return err
	}
	e2 := versionEdit{logNumber: d.logNum, nextFile: d.nextFile, hasLog: true, hasNext: true}
	mf2, _ := os.OpenFile(filepath.Join(d.dir, d.manifest), os.O_WRONLY|os.O_APPEND, 0o644)
	writeLogRecord(mf2, encodeEdit(e2))
	mf2.Close()
	return nil
}

// Iterate 以 user key 升序遍历最新值（删除键跳过）。
func (d *DB) Iterate(fn func(key, val []byte) bool) {
	latest := map[string]struct {
		seq uint64
		val []byte
		del bool
	}{}
	consider := func(ik, val []byte, del bool) {
		u, s, _ := splitInternalKey(ik)
		cur, ok := latest[string(u)]
		if !ok || s >= cur.seq {
			latest[string(u)] = struct {
				seq uint64
				val []byte
				del bool
			}{s, val, del}
		}
	}
	for ik, v := range d.mem {
		consider([]byte(ik), v, false)
	}
	for ik := range d.memDel {
		consider([]byte(ik), nil, true)
	}
	for _, t := range d.tables {
		for _, ie := range t.index {
			h, n := decodeHandle(ie.val)
			if n == 0 {
				continue
			}
			content, err := readBlock(t.r, h)
			if err != nil {
				continue
			}
			entries, err := parseBlock(content)
			if err != nil {
				continue
			}
			for _, e := range entries {
				_, _, typ := splitInternalKey(e.key)
				consider(e.key, e.val, typ == typeDel)
			}
		}
	}
	var keys []string
	for k, v := range latest {
		if !v.del {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !fn([]byte(k), latest[k].val) {
			return
		}
	}
}

// writeLogRecord 写一条 full WAL 记录（含 7 字节头），块对齐由调用方保证小记录。
func writeLogRecord(w *os.File, payload []byte) error {
	h := make([]byte, 7)
	binary.LittleEndian.PutUint16(h[4:6], uint16(len(payload)))
	h[6] = recFull
	binary.LittleEndian.PutUint32(h[0:4], checksum(append([]byte{recFull}, payload...)))
	if _, err := w.Write(h); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}
