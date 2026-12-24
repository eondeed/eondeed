// Package store 是节点的持久化层，底层为 Pebble。
//
// 一个区块带来的所有写入（区块本体、提交证书、交易索引、新的状态树节点、
// 新登记的公钥、仓单索引、链头记录）放在同一个批次里同步落盘。进程在任何时刻
// 被杀掉，重启后看到的要么是提交前的完整状态，要么是提交后的完整状态。
//
// 共识签名记录（前缀 w）不走批次：每条记录在对应的消息发出之前单独同步落盘。
package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/bloom"
	"github.com/cockroachdb/pebble/v2/vfs"

	"eondeed/internal/codec"
	"eondeed/internal/types"
)

// 键空间前缀。
const (
	prefixMeta      = 'm' // m + 名称
	prefixBlock     = 'b' // b + 高度(8) -> 区块字节
	prefixBlockHash = 'h' // h + 区块 ID -> 高度(8)
	prefixTx        = 't' // t + 交易 ID -> 高度(8) + 下标(4)
	prefixNode      = 'n' // n + 节点哈希 -> 状态树节点
	prefixKeys      = 'k' // k + 地址 -> 账户公钥
	prefixAssetHist = 'r' // r + 资产 ID + 版本(8) -> 交易 ID
	prefixHolding   = 'o' // o + 持有人地址 + 资产 ID -> 空
	prefixCommit    = 'c' // c + 高度(8) -> 该高度区块的提交证书
	prefixJournal   = 'w' // w + 高度(8) + 名称 -> 本节点在该高度签过的共识消息
)

var (
	keyHead    = []byte{prefixMeta, 'h', 'e', 'a', 'd'}
	keyGenesis = []byte{prefixMeta, 'g', 'e', 'n', 'e', 's', 'i', 's'}
)

// Head 是链头记录。高度 0 表示只有创世状态、还没有区块。
type Head struct {
	_         struct{} `cbor:",toarray"`
	Height    uint64
	BlockID   codec.Hash
	StateRoot codec.Hash
	TimeMs    int64
}

// TxLocation 是一笔已确认交易的位置。
type TxLocation struct {
	Height uint64
	Index  uint32
}

// Store 包装一个 Pebble 数据库。
type Store struct {
	db  *pebble.DB
	log atomic.Pointer[slog.Logger]

	// 同步写入和暂停写入的统计，见 IOStats。
	syncs, syncNanos, syncMaxNanos atomic.Uint64
	stalls, stallNanos             atomic.Uint64
	stallSince                     atomic.Int64
}

// slowWrite 是一次同步写入的耗时警戒线。共识在发出每张投票前都要等一次
// 同步写入，写入慢了，这个节点的投票就晚了。
const slowWrite = 500 * time.Millisecond

// IOStats 是进程启动以来的磁盘写入统计。
type IOStats struct {
	// Syncs 是同步写入的次数：每个区块一次，每条共识签名记录一次。
	Syncs uint64
	// SyncTime 是这些写入一共等了多久，SyncMax 是其中最久的一次。
	SyncTime time.Duration
	SyncMax  time.Duration
	// Stalls 是数据库暂停接受写入的次数，StallTime 是暂停的总时长。
	// 落盘跟不上写入时数据库会这样做。
	Stalls    uint64
	StallTime time.Duration
}

// 数据库参数。Pebble 的默认值（4 MB 内存表、8 MB 缓存、不建布隆过滤器）
// 是为小数据库准备的，不适合这条链的读写方式：
//
//   - 状态树节点按哈希存取，读哪个节点完全随机。执行一个区块要读几千个节点，
//     没有布隆过滤器时每次读取都要到每一层的文件里各找一遍。
//   - 一个区块的正文可以有 2 MiB，读一次就占掉默认缓存的四分之一，把状态树
//     节点所在的数据块挤出去。
//   - 一个区块的写入就能填满半个默认大小的内存表，内存表不断落盘，
//     最近写入的节点也要到文件里去读。
//
// 用默认值时，区块装满后校验一个区块偶尔要用 3 秒，超过了等提议的时间。
const (
	cacheBytes    = 256 << 20
	memTableBytes = 64 << 20
	// 每个键 10 位的布隆过滤器，误判率约 1%。
	bloomBitsPerKey = 10
)

func (s *Store) options() *pebble.Options {
	opts := s.baseOptions()
	opts.CacheSize = cacheBytes
	opts.MemTableSize = memTableBytes
	opts.MemTableStopWritesThreshold = 4
	// 第 0 层设了之后，其余各层沿用同一个过滤器。
	opts.Levels[0].FilterPolicy = bloom.FilterPolicy(bloomBitsPerKey)
	return opts
}

func (s *Store) baseOptions() *pebble.Options {
	return &pebble.Options{
		Logger: quietLogger{},
		EventListener: &pebble.EventListener{
			WriteStallBegin: func(info pebble.WriteStallBeginInfo) {
				s.stalls.Add(1)
				s.stallSince.Store(time.Now().UnixNano())
				if l := s.log.Load(); l != nil {
					l.Warn("数据库暂停写入", "reason", info.Reason)
				}
			},
			WriteStallEnd: func() {
				since := s.stallSince.Swap(0)
				if since == 0 {
					return
				}
				d := time.Duration(time.Now().UnixNano() - since)
				s.stallNanos.Add(uint64(d))
				if l := s.log.Load(); l != nil {
					l.Warn("数据库恢复写入", "stalled_ms", d.Milliseconds())
				}
			},
		},
	}
}

// Open 打开目录下的数据库，不存在时创建。
func Open(dir string) (*Store, error) {
	s := &Store{}
	db, err := pebble.Open(dir, s.options())
	if err != nil {
		return nil, fmt.Errorf("store: 打开数据库失败: %w", err)
	}
	s.db = db
	return s, nil
}

// OpenMem 打开一个纯内存数据库，供测试使用。
func OpenMem() (*Store, error) {
	s := &Store{}
	opts := s.options()
	opts.FS = vfs.NewMem()
	db, err := pebble.Open("", opts)
	if err != nil {
		return nil, err
	}
	s.db = db
	return s, nil
}

// SetLogger 指定记录慢写入和暂停写入的日志。不指定时只计数，不记日志。
func (s *Store) SetLogger(l *slog.Logger) { s.log.Store(l) }

// IOStats 返回磁盘写入统计。
func (s *Store) IOStats() IOStats {
	return IOStats{
		Syncs:     s.syncs.Load(),
		SyncTime:  time.Duration(s.syncNanos.Load()),
		SyncMax:   time.Duration(s.syncMaxNanos.Load()),
		Stalls:    s.stalls.Load(),
		StallTime: time.Duration(s.stallNanos.Load()),
	}
}

// synced 记下一次同步写入的耗时。
func (s *Store) synced(what string, start time.Time) {
	d := time.Since(start)
	s.syncs.Add(1)
	s.syncNanos.Add(uint64(d))
	for {
		old := s.syncMaxNanos.Load()
		if uint64(d) <= old || s.syncMaxNanos.CompareAndSwap(old, uint64(d)) {
			break
		}
	}
	if d >= slowWrite {
		if l := s.log.Load(); l != nil {
			l.Warn("同步写入用了很久", "what", what, "ms", d.Milliseconds())
		}
	}
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// DiskUsage 返回数据库在磁盘上占用的字节数，包括预写日志和还没清理的旧文件。
func (s *Store) DiskUsage() uint64 { return s.db.Metrics().DiskSpaceUsage() }

type quietLogger struct{}

func (quietLogger) Infof(string, ...any)  {}
func (quietLogger) Errorf(string, ...any) {}
func (quietLogger) Fatalf(format string, args ...any) {
	panic(fmt.Sprintf("pebble: "+format, args...))
}

func (s *Store) get(key []byte) ([]byte, error) {
	v, closer, err := s.db.Get(key)
	if errors.Is(err, pebble.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), v...)
	_ = closer.Close()
	return out, nil
}

func heightKey(prefix byte, height uint64) []byte {
	k := make([]byte, 9)
	k[0] = prefix
	binary.BigEndian.PutUint64(k[1:], height)
	return k
}

func hashKey(prefix byte, h []byte) []byte {
	k := make([]byte, 0, 1+len(h))
	k = append(k, prefix)
	return append(k, h...)
}

// Head 返回链头记录。数据库为空时第二个返回值为 false。
func (s *Store) Head() (Head, bool, error) {
	raw, err := s.get(keyHead)
	if err != nil || raw == nil {
		return Head{}, false, err
	}
	var h Head
	if err := codec.Unmarshal(raw, &h); err != nil {
		return Head{}, false, fmt.Errorf("store: 链头记录损坏: %w", err)
	}
	return h, true, nil
}

// Genesis 返回保存的创世配置的规范编码，没有时返回 nil。
func (s *Store) Genesis() ([]byte, error) { return s.get(keyGenesis) }

// Block 返回指定高度的区块字节，没有时返回 nil。
func (s *Store) Block(height uint64) ([]byte, error) {
	return s.get(heightKey(prefixBlock, height))
}

// Commit 返回指定高度区块的提交证书字节，没有时返回 nil。
func (s *Store) Commit(height uint64) ([]byte, error) {
	return s.get(heightKey(prefixCommit, height))
}

func journalKey(height uint64, name string) []byte {
	return append(heightKey(prefixJournal, height), name...)
}

// PutJournal 同步写入一条共识签名记录。返回后记录已在磁盘上。
// 调用方必须在把对应的消息发到网络之前调用它。
func (s *Store) PutJournal(height uint64, name string, value []byte) error {
	defer s.synced("签名记录", time.Now())
	if err := s.db.Set(journalKey(height, name), value, pebble.Sync); err != nil {
		return fmt.Errorf("store: 写入签名记录失败: %w", err)
	}
	return nil
}

// PutJournalBatch 在一次同步写入里写下同一高度的几条共识签名记录。
// 它们要么都在磁盘上，要么都不在。
func (s *Store) PutJournalBatch(height uint64, names []string, values [][]byte) error {
	if len(names) != len(values) {
		return errors.New("store: 签名记录的名称和内容个数不同")
	}
	defer s.synced("签名记录", time.Now())
	b := s.db.NewBatch()
	defer b.Close()
	for i, name := range names {
		if err := b.Set(journalKey(height, name), values[i], nil); err != nil {
			return fmt.Errorf("store: 写入签名记录失败: %w", err)
		}
	}
	if err := b.Commit(pebble.Sync); err != nil {
		return fmt.Errorf("store: 写入签名记录失败: %w", err)
	}
	return nil
}

// Journal 返回本节点在指定高度的全部签名记录，按名称排序。
func (s *Store) Journal(height uint64) (names []string, values [][]byte, err error) {
	lower := heightKey(prefixJournal, height)
	err = s.scan(lower, prefixEnd(lower), func(key, value []byte) bool {
		names = append(names, string(key[len(lower):]))
		values = append(values, append([]byte(nil), value...))
		return true
	})
	return names, values, err
}

// BlockHeight 按区块 ID 查高度。
func (s *Store) BlockHeight(id codec.Hash) (uint64, bool, error) {
	raw, err := s.get(hashKey(prefixBlockHash, id[:]))
	if err != nil || raw == nil {
		return 0, false, err
	}
	if len(raw) != 8 {
		return 0, false, errors.New("store: 区块索引损坏")
	}
	return binary.BigEndian.Uint64(raw), true, nil
}

// TxLocation 按交易 ID 查位置。
func (s *Store) TxLocation(id codec.Hash) (TxLocation, bool, error) {
	raw, err := s.get(hashKey(prefixTx, id[:]))
	if err != nil || raw == nil {
		return TxLocation{}, false, err
	}
	if len(raw) != 12 {
		return TxLocation{}, false, errors.New("store: 交易索引损坏")
	}
	return TxLocation{
		Height: binary.BigEndian.Uint64(raw[:8]),
		Index:  binary.BigEndian.Uint32(raw[8:]),
	}, true, nil
}

// GetNode 实现 smt.NodeReader。
func (s *Store) GetNode(h codec.Hash) ([]byte, error) {
	return s.get(hashKey(prefixNode, h[:]))
}

// AccountKeys 返回账户登记的公钥，未登记时返回 nil。
func (s *Store) AccountKeys(addr types.Address) (*types.AccountKeys, error) {
	raw, err := s.get(hashKey(prefixKeys, addr[:]))
	if err != nil || raw == nil {
		return nil, err
	}
	var k types.AccountKeys
	if err := codec.Unmarshal(raw, &k); err != nil {
		return nil, fmt.Errorf("store: 公钥记录损坏: %w", err)
	}
	return &k, nil
}

// AssetStep 是仓单历史里的一步：哪笔交易把它带到了哪个版本。
type AssetStep struct {
	Version uint64
	TxID    codec.Hash
}

func assetHistKey(id codec.Hash, version uint64) []byte {
	k := make([]byte, 1+codec.HashSize+8)
	k[0] = prefixAssetHist
	copy(k[1:], id[:])
	binary.BigEndian.PutUint64(k[1+codec.HashSize:], version)
	return k
}

func holdingKey(holder types.Address, id codec.Hash) []byte {
	k := make([]byte, 0, 1+2*codec.HashSize)
	k = append(k, prefixHolding)
	k = append(k, holder[:]...)
	return append(k, id[:]...)
}

// prefixEnd 返回所有以 p 开头的键的上界（不含）。
func prefixEnd(p []byte) []byte {
	end := append([]byte(nil), p...)
	for i := len(end) - 1; i >= 0; i-- {
		end[i]++
		if end[i] != 0 {
			return end[:i+1]
		}
	}
	return nil // p 全是 0xff，没有上界
}

// scan 按键的顺序遍历 [lower, upper) 之间的条目，fn 返回 false 时停止。
func (s *Store) scan(lower, upper []byte, fn func(key, value []byte) bool) error {
	it, err := s.db.NewIter(&pebble.IterOptions{LowerBound: lower, UpperBound: upper})
	if err != nil {
		return err
	}
	for ok := it.First(); ok; ok = it.Next() {
		if !fn(it.Key(), it.Value()) {
			break
		}
	}
	if err := it.Error(); err != nil {
		_ = it.Close()
		return err
	}
	return it.Close()
}

// AssetHistory 返回仓单从版本 from 起的历史，按版本升序，最多 limit 步。
func (s *Store) AssetHistory(id codec.Hash, from uint64, limit int) ([]AssetStep, error) {
	prefix := assetHistKey(id, 0)[:1+codec.HashSize]
	var out []AssetStep
	var bad bool
	err := s.scan(assetHistKey(id, from), prefixEnd(prefix), func(key, value []byte) bool {
		if len(key) != 1+codec.HashSize+8 || len(value) != codec.HashSize {
			bad = true
			return false
		}
		step := AssetStep{Version: binary.BigEndian.Uint64(key[1+codec.HashSize:])}
		copy(step.TxID[:], value)
		out = append(out, step)
		return len(out) < limit
	})
	if err != nil {
		return nil, err
	}
	if bad {
		return nil, errors.New("store: 仓单历史索引损坏")
	}
	return out, nil
}

// Holdings 返回账户当前持有的仓单的资产 ID（含已核销的），按资产 ID 升序，
// 最多 limit 个。after 不为 nil 时从它之后开始，用于翻页。
func (s *Store) Holdings(holder types.Address, after *codec.Hash, limit int) ([]codec.Hash, error) {
	prefix := hashKey(prefixHolding, holder[:])
	lower := prefix
	if after != nil {
		// 紧跟在 after 这一条之后的键。
		lower = append(append(append([]byte(nil), prefix...), after[:]...), 0)
	}
	var out []codec.Hash
	var bad bool
	err := s.scan(lower, prefixEnd(prefix), func(key, _ []byte) bool {
		if len(key) != 1+2*codec.HashSize {
			bad = true
			return false
		}
		var id codec.Hash
		copy(id[:], key[1+codec.HashSize:])
		out = append(out, id)
		return len(out) < limit
	})
	if err != nil {
		return nil, err
	}
	if bad {
		return nil, errors.New("store: 持有索引损坏")
	}
	return out, nil
}

// Batch 收集一次提交的全部写入。
type Batch struct {
	s *Store
	b *pebble.Batch
}

// NewBatch 开始一个批次。
func (s *Store) NewBatch() *Batch { return &Batch{s: s, b: s.db.NewBatch()} }

// SetGenesis 保存创世配置。
func (b *Batch) SetGenesis(raw []byte) { _ = b.b.Set(keyGenesis, raw, nil) }

// SetHead 更新链头记录。
func (b *Batch) SetHead(h Head) { _ = b.b.Set(keyHead, codec.MustMarshal(h), nil) }

// PutBlock 保存区块并建立按 ID 查高度的索引。
func (b *Batch) PutBlock(height uint64, id codec.Hash, raw []byte) {
	_ = b.b.Set(heightKey(prefixBlock, height), raw, nil)
	var hb [8]byte
	binary.BigEndian.PutUint64(hb[:], height)
	_ = b.b.Set(hashKey(prefixBlockHash, id[:]), hb[:], nil)
}

// PutCommit 保存指定高度区块的提交证书。
func (b *Batch) PutCommit(height uint64, raw []byte) {
	_ = b.b.Set(heightKey(prefixCommit, height), raw, nil)
}

// DeleteJournalThrough 删除不高于 height 的全部共识签名记录。
// 区块提交之后，这个高度的签名记录不再需要。
func (b *Batch) DeleteJournalThrough(height uint64) {
	if height == ^uint64(0) {
		_ = b.b.DeleteRange([]byte{prefixJournal}, []byte{prefixJournal + 1}, nil)
		return
	}
	_ = b.b.DeleteRange([]byte{prefixJournal}, heightKey(prefixJournal, height+1), nil)
}

// PutTxLocation 记录交易所在的高度和下标。
func (b *Batch) PutTxLocation(id codec.Hash, loc TxLocation) {
	var v [12]byte
	binary.BigEndian.PutUint64(v[:8], loc.Height)
	binary.BigEndian.PutUint32(v[8:], loc.Index)
	_ = b.b.Set(hashKey(prefixTx, id[:]), v[:], nil)
}

// PutNode 保存一个状态树节点。
func (b *Batch) PutNode(h codec.Hash, raw []byte) {
	_ = b.b.Set(hashKey(prefixNode, h[:]), raw, nil)
}

// PutAccountKeys 保存账户公钥。
func (b *Batch) PutAccountKeys(addr types.Address, k *types.AccountKeys) {
	_ = b.b.Set(hashKey(prefixKeys, addr[:]), codec.MustMarshal(k), nil)
}

// PutAssetStep 记录把仓单带到某个版本的交易。
func (b *Batch) PutAssetStep(id codec.Hash, version uint64, txID codec.Hash) {
	_ = b.b.Set(assetHistKey(id, version), txID[:], nil)
}

// PutHolding 记录账户持有一张仓单。
func (b *Batch) PutHolding(holder types.Address, id codec.Hash) {
	_ = b.b.Set(holdingKey(holder, id), nil, nil)
}

// DeleteHolding 移除账户对一张仓单的持有记录。
func (b *Batch) DeleteHolding(holder types.Address, id codec.Hash) {
	_ = b.b.Delete(holdingKey(holder, id), nil)
}

// Commit 同步落盘。返回后数据已写入磁盘。
func (b *Batch) Commit() error {
	defer b.s.synced("区块", time.Now())
	if err := b.b.Commit(pebble.Sync); err != nil {
		return fmt.Errorf("store: 提交失败: %w", err)
	}
	return b.b.Close()
}

// Discard 放弃批次。
func (b *Batch) Discard() { _ = b.b.Close() }
