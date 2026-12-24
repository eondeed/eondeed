package types

import (
	"errors"
	"fmt"

	"eondeed/internal/codec"
)

// BlockVersion 是当前区块格式版本。
const BlockVersion = 1

// Header 是区块头。区块 ID 是它的规范编码的哈希。
//
// LastCommitHash 是区块携带的上一块提交证书的哈希。ValidatorsHash 和
// NextValidatorsHash 目前总是相等：验证者集合在创世时固定。两个字段都放进
// 区块头，是为了以后加入验证者集合变更时不必改区块格式。
type Header struct {
	_                  struct{}   `cbor:",toarray"`
	Version            uint8      `json:"version"`
	ChainID            string     `json:"chain_id"`
	Height             uint64     `json:"height"`
	TimeMs             int64      `json:"time_ms"`
	PrevHash           codec.Hash `json:"prev_hash"`
	TxRoot             codec.Hash `json:"tx_root"`
	StateRoot          codec.Hash `json:"state_root"`
	ValidatorsHash     codec.Hash `json:"validators_hash"`
	NextValidatorsHash codec.Hash `json:"next_validators_hash"`
	LastCommitHash     codec.Hash `json:"last_commit_hash"`
	Proposer           Address    `json:"proposer"`
}

// ID 返回区块 ID。
func (h *Header) ID() codec.Hash {
	return codec.Sum(codec.TagBlock, codec.MustMarshal(h))
}

// Block 是完整区块。Txs 保存每笔交易的原始字节，LastCommit 是上一块的
// 提交证书（单节点阶段为空）。
type Block struct {
	_          struct{} `cbor:",toarray"`
	Header     Header
	Txs        [][]byte
	LastCommit []byte
}

// Encode 返回区块的规范编码。
func (b *Block) Encode() []byte { return codec.MustMarshal(b) }

// TxBytes 返回区块内交易字节数之和，这是区块大小限额的口径。
func (b *Block) TxBytes() uint64 {
	var n uint64
	for _, t := range b.Txs {
		n += uint64(len(t))
	}
	return n
}

// DecodeBlock 严格解码区块并检查版本。
func DecodeBlock(raw []byte) (*Block, error) {
	var b Block
	if err := codec.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if b.Header.Version != BlockVersion {
		return nil, fmt.Errorf("不支持的区块版本 %d", b.Header.Version)
	}
	return &b, nil
}

// CommitHash 返回提交证书的哈希。证书为空时返回全零。
func CommitHash(commit []byte) codec.Hash {
	if len(commit) == 0 {
		return codec.Hash{}
	}
	return codec.Sum(codec.TagCommit, commit)
}

// TxRoot 计算一组交易的默克尔根。叶子是每笔交易的 WID。
// 树形与 RFC 6962 相同：n 个叶子在小于 n 的最大 2 的幂处一分为二。
func TxRoot(rawTxs [][]byte) codec.Hash {
	return merkleRoot(txLeaves(rawTxs))
}

// TxProof 返回第 index 笔交易的包含证明，由叶子到根排列。
func TxProof(rawTxs [][]byte, index int) ([]codec.Hash, error) {
	if index < 0 || index >= len(rawTxs) {
		return nil, errors.New("交易下标越界")
	}
	return merklePath(txLeaves(rawTxs), index), nil
}

// VerifyTxProof 检查 wid 是否是根为 root、共 total 个叶子的树的第 index 个叶子。
func VerifyTxProof(root, wid codec.Hash, index, total int, proof []codec.Hash) bool {
	if index < 0 || index >= total {
		return false
	}
	got, ok := rootFromPath(wid, index, total, proof)
	return ok && got == root
}

func txLeaves(rawTxs [][]byte) []codec.Hash {
	leaves := make([]codec.Hash, len(rawTxs))
	for i, raw := range rawTxs {
		leaves[i] = codec.Sum(codec.TagWTx, raw)
	}
	return leaves
}

func merkleNode(l, r codec.Hash) codec.Hash {
	return codec.Sum(codec.TagTxNode, l[:], r[:])
}

// splitPoint 返回严格小于 n 的最大 2 的幂，n 至少为 2。
func splitPoint(n int) int {
	k := 1
	for k*2 < n {
		k *= 2
	}
	return k
}

func merkleRoot(leaves []codec.Hash) codec.Hash {
	switch len(leaves) {
	case 0:
		return codec.Sum(codec.TagTxEmpty)
	case 1:
		return leaves[0]
	}
	k := splitPoint(len(leaves))
	return merkleNode(merkleRoot(leaves[:k]), merkleRoot(leaves[k:]))
}

func merklePath(leaves []codec.Hash, index int) []codec.Hash {
	if len(leaves) <= 1 {
		return nil
	}
	k := splitPoint(len(leaves))
	if index < k {
		return append(merklePath(leaves[:k], index), merkleRoot(leaves[k:]))
	}
	return append(merklePath(leaves[k:], index-k), merkleRoot(leaves[:k]))
}

func rootFromPath(h codec.Hash, index, n int, path []codec.Hash) (codec.Hash, bool) {
	if n == 1 {
		return h, len(path) == 0
	}
	if len(path) == 0 {
		return codec.Hash{}, false
	}
	k := splitPoint(n)
	last, rest := path[len(path)-1], path[:len(path)-1]
	if index < k {
		sub, ok := rootFromPath(h, index, k, rest)
		return merkleNode(sub, last), ok
	}
	sub, ok := rootFromPath(h, index-k, n-k, rest)
	return merkleNode(last, sub), ok
}
