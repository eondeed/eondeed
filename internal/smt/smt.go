// Package smt 实现一棵紧凑的稀疏默克尔树。
//
// 键是 384 位路径，从根开始逐位向下走。树的形状遵守一条规则：
// 只含一个叶子的子树就由这个叶子本身表示，不含叶子的子树是空。
// 所以内部节点下面至少有两个叶子，树高约为 log2(叶子数)，而不是 384。
// 这条规则也保证了同一组键值只有一种树形，状态根与写入顺序无关。
//
// 节点按哈希存储，旧节点从不删除，任何历史状态根都能读取和出证明。
package smt

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"eondeed/internal/codec"
)

// Depth 是路径的位数。
const Depth = codec.HashSize * 8

const (
	kindLeaf  byte = 0x00
	kindInner byte = 0x01
)

// ErrNodeMissing 表示树引用的节点在存储里找不到，说明数据损坏。
var ErrNodeMissing = errors.New("smt: 节点缺失")

// NodeReader 按哈希读取已持久化的节点。找不到时返回 (nil, nil)。
type NodeReader interface {
	GetNode(h codec.Hash) ([]byte, error)
}

// Update 是一次写入。Value 为空表示删除。
type Update struct {
	Path  codec.Hash
	Value []byte
}

// Tree 在只读存储之上累积新节点。新节点先放在内存里，由调用方通过
// Pending 取出并与区块一起原子写入。一个 Tree 实例只应由一个协程使用。
type Tree struct {
	r       NodeReader
	pending map[codec.Hash][]byte
}

// New 创建一棵以 r 为底层存储的树。
func New(r NodeReader) *Tree {
	return &Tree{r: r, pending: map[codec.Hash][]byte{}}
}

// Pending 返回自创建以来新产生的节点。
func (t *Tree) Pending() map[codec.Hash][]byte { return t.pending }

type node struct {
	leaf        bool
	path        codec.Hash
	value       []byte
	left, right codec.Hash
}

// LeafHash 返回叶子节点的哈希。
func LeafHash(path codec.Hash, value []byte) codec.Hash {
	vh := codec.Sum(codec.TagSMTVal, value)
	return leafHashFromValueHash(path, vh)
}

func leafHashFromValueHash(path, valueHash codec.Hash) codec.Hash {
	return codec.Sum(codec.TagSMTLeaf, path[:], valueHash[:])
}

func innerHash(l, r codec.Hash) codec.Hash {
	return codec.Sum(codec.TagSMTNode, l[:], r[:])
}

// bit 返回路径的第 depth 位，最高位在前。
func bit(path codec.Hash, depth int) int {
	return int(path[depth/8]>>(7-uint(depth%8))) & 1
}

func (t *Tree) load(h codec.Hash) (*node, error) {
	if h.IsZero() {
		return nil, nil
	}
	raw, ok := t.pending[h]
	if !ok {
		var err error
		raw, err = t.r.GetNode(h)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return nil, fmt.Errorf("%w: %s", ErrNodeMissing, h.Short())
		}
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("smt: 节点 %s 为空", h.Short())
	}
	switch raw[0] {
	case kindLeaf:
		if len(raw) <= 1+codec.HashSize {
			return nil, fmt.Errorf("smt: 叶子节点 %s 长度无效", h.Short())
		}
		n := &node{leaf: true, value: raw[1+codec.HashSize:]}
		copy(n.path[:], raw[1:1+codec.HashSize])
		return n, nil
	case kindInner:
		if len(raw) != 1+2*codec.HashSize {
			return nil, fmt.Errorf("smt: 内部节点 %s 长度无效", h.Short())
		}
		n := &node{}
		copy(n.left[:], raw[1:1+codec.HashSize])
		copy(n.right[:], raw[1+codec.HashSize:])
		return n, nil
	default:
		return nil, fmt.Errorf("smt: 节点 %s 类型未知", h.Short())
	}
}

func (t *Tree) putLeaf(path codec.Hash, value []byte) codec.Hash {
	h := LeafHash(path, value)
	raw := make([]byte, 0, 1+codec.HashSize+len(value))
	raw = append(raw, kindLeaf)
	raw = append(raw, path[:]...)
	raw = append(raw, value...)
	t.pending[h] = raw
	return h
}

func (t *Tree) putInner(l, r codec.Hash) codec.Hash {
	h := innerHash(l, r)
	raw := make([]byte, 0, 1+2*codec.HashSize)
	raw = append(raw, kindInner)
	raw = append(raw, l[:]...)
	raw = append(raw, r[:]...)
	t.pending[h] = raw
	return h
}

// Get 读取 root 下 path 的值。不存在时返回 (nil, nil)。
func (t *Tree) Get(root, path codec.Hash) ([]byte, error) {
	h := root
	for depth := 0; ; depth++ {
		n, err := t.load(h)
		if err != nil {
			return nil, err
		}
		if n == nil {
			return nil, nil
		}
		if n.leaf {
			if n.path == path {
				return n.value, nil
			}
			return nil, nil
		}
		if depth >= Depth {
			return nil, errors.New("smt: 树深超过路径长度")
		}
		if bit(path, depth) == 0 {
			h = n.left
		} else {
			h = n.right
		}
	}
}

// Update 把一批写入应用到 root，返回新的根。同一路径在一批里只能出现一次。
// 整批一次完成，只产生最终树形需要的节点。
func (t *Tree) Update(root codec.Hash, updates []Update) (codec.Hash, error) {
	if len(updates) == 0 {
		return root, nil
	}
	ups := append([]Update(nil), updates...)
	sort.Slice(ups, func(i, j int) bool {
		return bytes.Compare(ups[i].Path[:], ups[j].Path[:]) < 0
	})
	for i := 1; i < len(ups); i++ {
		if ups[i].Path == ups[i-1].Path {
			return codec.Hash{}, errors.New("smt: 同一批写入里路径重复")
		}
	}
	return t.batch(root, 0, ups)
}

// batch 把已排序、共享前 depth 位的写入应用到以 h 为根的子树。
func (t *Tree) batch(h codec.Hash, depth int, ups []Update) (codec.Hash, error) {
	if len(ups) == 0 {
		return h, nil
	}
	n, err := t.load(h)
	if err != nil {
		return codec.Hash{}, err
	}
	if n == nil {
		return t.build(depth, nonDeletes(ups, nil))
	}
	if n.leaf {
		return t.build(depth, nonDeletes(ups, n))
	}
	if depth >= Depth {
		return codec.Hash{}, errors.New("smt: 树深超过路径长度")
	}
	k := sort.Search(len(ups), func(i int) bool { return bit(ups[i].Path, depth) == 1 })
	l, err := t.batch(n.left, depth+1, ups[:k])
	if err != nil {
		return codec.Hash{}, err
	}
	r, err := t.batch(n.right, depth+1, ups[k:])
	if err != nil {
		return codec.Hash{}, err
	}
	return t.join(l, r)
}

// nonDeletes 返回 ups 里的非删除项。existing 非空且未被 ups 覆盖时，
// 把这个已有叶子按顺序并入结果。
func nonDeletes(ups []Update, existing *node) []Update {
	out := make([]Update, 0, len(ups)+1)
	placed := existing == nil
	for _, u := range ups {
		if !placed {
			switch c := bytes.Compare(existing.path[:], u.Path[:]); {
			case c == 0:
				placed = true // 已有叶子被这次写入覆盖或删除
			case c < 0:
				out = append(out, Update{Path: existing.path, Value: existing.value})
				placed = true
			}
		}
		if len(u.Value) > 0 {
			out = append(out, u)
		}
	}
	if !placed {
		out = append(out, Update{Path: existing.path, Value: existing.value})
	}
	return out
}

// build 用已排序、共享前 depth 位的叶子从空白建出一棵子树。
func (t *Tree) build(depth int, items []Update) (codec.Hash, error) {
	switch len(items) {
	case 0:
		return codec.Hash{}, nil
	case 1:
		return t.putLeaf(items[0].Path, items[0].Value), nil
	}
	if depth >= Depth {
		return codec.Hash{}, errors.New("smt: 路径重复")
	}
	k := sort.Search(len(items), func(i int) bool { return bit(items[i].Path, depth) == 1 })
	l, err := t.build(depth+1, items[:k])
	if err != nil {
		return codec.Hash{}, err
	}
	r, err := t.build(depth+1, items[k:])
	if err != nil {
		return codec.Hash{}, err
	}
	return t.putInner(l, r), nil
}

// join 把两个子树合成父节点，并维持“单叶子子树由叶子本身表示”的规则。
func (t *Tree) join(l, r codec.Hash) (codec.Hash, error) {
	if l.IsZero() && r.IsZero() {
		return codec.Hash{}, nil
	}
	if l.IsZero() || r.IsZero() {
		only := l
		if l.IsZero() {
			only = r
		}
		n, err := t.load(only)
		if err != nil {
			return codec.Hash{}, err
		}
		if n.leaf {
			return only, nil
		}
	}
	return t.putInner(l, r), nil
}
