// Package store 是节点的持久化层，底层为 Pebble。
//
// 一个区块带来的所有写入（区块本体、交易索引、新的状态树节点、新登记的
// 公钥、链头记录）放在同一个批次里同步落盘。进程在任何时刻被杀掉，
// 重启后看到的要么是提交前的完整状态，要么是提交后的完整状态。
package store

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/cockroachdb/pebble/v2"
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
	db *pebble.DB
}

// Open 打开目录下的数据库，不存在时创建。
func Open(dir string) (*Store, error) {
	db, err := pebble.Open(dir, &pebble.Options{Logger: quietLogger{}})
	if err != nil {
		return nil, fmt.Errorf("store: 打开数据库失败: %w", err)
	}
	return &Store{db: db}, nil
}

// OpenMem 打开一个纯内存数据库，供测试使用。
func OpenMem() (*Store, error) {
	db, err := pebble.Open("", &pebble.Options{FS: vfs.NewMem(), Logger: quietLogger{}})
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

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

// Batch 收集一次提交的全部写入。
type Batch struct {
	b *pebble.Batch
}

// NewBatch 开始一个批次。
func (s *Store) NewBatch() *Batch { return &Batch{b: s.db.NewBatch()} }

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

// Commit 同步落盘。返回后数据已写入磁盘。
func (b *Batch) Commit() error {
	if err := b.b.Commit(pebble.Sync); err != nil {
		return fmt.Errorf("store: 提交失败: %w", err)
	}
	return b.b.Close()
}

// Discard 放弃批次。
func (b *Batch) Discard() { _ = b.b.Close() }
