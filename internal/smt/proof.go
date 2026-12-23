package smt

import (
	"errors"
	"math/bits"

	"eondeed/internal/codec"
)

// 证明终点的三种情况。
const (
	// ProofEmpty：沿路径走到一个空位，键不存在。
	ProofEmpty uint8 = 0
	// ProofMatch：沿路径走到键自己的叶子，键存在。
	ProofMatch uint8 = 1
	// ProofOther：沿路径走到另一个键的叶子，键不存在。
	ProofOther uint8 = 2
)

// Proof 是存在证明或不存在证明。
//
// 从根到终点一共经过 Depth 个内部节点，每层有一个兄弟节点。
// 空的兄弟不写进 Siblings，由 Bitmap 标出哪些层的兄弟非空。
type Proof struct {
	_ struct{} `cbor:",toarray"`
	// Depth 是终点所在的深度，即经过的内部节点数。
	Depth uint16 `json:"depth"`
	// Bitmap 的第 i 位（最高位在前）为 1 表示第 i 层的兄弟非空。
	Bitmap codec.HexBytes `json:"bitmap"`
	// Siblings 按从根到终点的顺序列出非空兄弟的哈希。
	Siblings []codec.Hash `json:"siblings"`
	// Kind 是终点类型。
	Kind uint8 `json:"kind"`
	// OtherPath 和 OtherValueHash 只在 Kind 为 ProofOther 时填写，
	// 是终点处那个叶子的路径和值哈希。
	OtherPath      codec.HexBytes `json:"other_path"`
	OtherValueHash codec.HexBytes `json:"other_value_hash"`
}

// Prove 生成 path 在 root 下的证明。
func (t *Tree) Prove(root, path codec.Hash) (*Proof, error) {
	p := &Proof{}
	var bitmap []byte
	h := root
	for depth := 0; ; depth++ {
		n, err := t.load(h)
		if err != nil {
			return nil, err
		}
		if n == nil || n.leaf {
			p.Depth = uint16(depth)
			p.Bitmap = bitmap
			switch {
			case n == nil:
				p.Kind = ProofEmpty
			case n.path == path:
				p.Kind = ProofMatch
			default:
				p.Kind = ProofOther
				p.OtherPath = append([]byte(nil), n.path[:]...)
				vh := codec.Sum(codec.TagSMTVal, n.value)
				p.OtherValueHash = vh[:]
			}
			return p, nil
		}
		if depth >= Depth {
			return nil, errors.New("smt: 树深超过路径长度")
		}
		next, sibling := n.left, n.right
		if bit(path, depth) == 1 {
			next, sibling = n.right, n.left
		}
		if depth%8 == 0 {
			bitmap = append(bitmap, 0)
		}
		if !sibling.IsZero() {
			bitmap[depth/8] |= 1 << (7 - uint(depth%8))
			p.Siblings = append(p.Siblings, sibling)
		}
		h = next
	}
}

// VerifyProof 检查证明。value 非空时证明 path 的值是 value；
// value 为空时证明 path 不存在。不需要访问存储。
func VerifyProof(root, path codec.Hash, value []byte, p *Proof) error {
	if p == nil {
		return errors.New("smt: 证明为空")
	}
	depth := int(p.Depth)
	if depth > Depth {
		return errors.New("smt: 证明深度超过路径长度")
	}
	if len(p.Bitmap) != (depth+7)/8 {
		return errors.New("smt: 位图长度与深度不符")
	}
	set := 0
	for _, b := range p.Bitmap {
		set += bits.OnesCount8(b)
	}
	if set != len(p.Siblings) {
		return errors.New("smt: 兄弟节点数量与位图不符")
	}
	// 深度之外的位必须为 0，保证同一证明只有一种编码。
	if depth%8 != 0 && p.Bitmap[len(p.Bitmap)-1]&(0xff>>uint(depth%8)) != 0 {
		return errors.New("smt: 位图含多余的位")
	}

	var h codec.Hash
	switch p.Kind {
	case ProofEmpty:
		if len(value) != 0 {
			return errors.New("smt: 证明显示键不存在")
		}
		if len(p.OtherPath) != 0 || len(p.OtherValueHash) != 0 {
			return errors.New("smt: 证明含多余字段")
		}
	case ProofMatch:
		if len(value) == 0 {
			return errors.New("smt: 证明显示键存在")
		}
		if len(p.OtherPath) != 0 || len(p.OtherValueHash) != 0 {
			return errors.New("smt: 证明含多余字段")
		}
		h = LeafHash(path, value)
	case ProofOther:
		if len(value) != 0 {
			return errors.New("smt: 证明显示键不存在")
		}
		if len(p.OtherPath) != codec.HashSize || len(p.OtherValueHash) != codec.HashSize {
			return errors.New("smt: 另一叶子的字段长度无效")
		}
		var other, otherVH codec.Hash
		copy(other[:], p.OtherPath)
		copy(otherVH[:], p.OtherValueHash)
		if other == path {
			return errors.New("smt: 另一叶子的路径与被查询的键相同")
		}
		for i := 0; i < depth; i++ {
			if bit(other, i) != bit(path, i) {
				return errors.New("smt: 另一叶子不在被查询键的路径上")
			}
		}
		h = leafHashFromValueHash(other, otherVH)
	default:
		return errors.New("smt: 证明类型未知")
	}

	next := len(p.Siblings) - 1
	for i := depth - 1; i >= 0; i-- {
		var sibling codec.Hash
		if p.Bitmap[i/8]&(1<<(7-uint(i%8))) != 0 {
			sibling = p.Siblings[next]
			next--
		}
		if bit(path, i) == 0 {
			h = innerHash(h, sibling)
		} else {
			h = innerHash(sibling, h)
		}
	}
	if h != root {
		return errors.New("smt: 证明与状态根不符")
	}
	return nil
}
