package types

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"sort"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

// VoteType 区分共识的两个投票阶段。
type VoteType uint8

const (
	// VotePrevote 是预投票。
	VotePrevote VoteType = 1
	// VotePrecommit 是预提交。足够多的预提交构成提交证书。
	VotePrecommit VoteType = 2
)

// String 返回阶段名称。
func (t VoteType) String() string {
	switch t {
	case VotePrevote:
		return "prevote"
	case VotePrecommit:
		return "precommit"
	default:
		return fmt.Sprintf("vote(%d)", uint8(t))
	}
}

// Vote 是一个验证者在某个高度、某一轮对某个区块的投票。
// BlockID 全零表示空票：这一轮不支持任何区块。
type Vote struct {
	_         struct{}       `cbor:",toarray"`
	Type      VoteType       `json:"type"`
	Height    uint64         `json:"height"`
	Round     uint32         `json:"round"`
	BlockID   codec.Hash     `json:"block_id"`
	Validator Address        `json:"validator"`
	Signature codec.HexBytes `json:"signature"`
}

// IsNil 报告是否是空票。
func (v *Vote) IsNil() bool { return v.BlockID.IsZero() }

type voteSignDoc struct {
	_       struct{} `cbor:",toarray"`
	ChainID string
	Type    VoteType
	Height  uint64
	Round   uint32
	BlockID codec.Hash
}

// VoteSignBytes 返回投票被签名的字节。它绑定链 ID、阶段、高度、轮次和区块 ID，
// 不含验证者地址：签名用的密钥已经确定了是谁。
func VoteSignBytes(chainID string, t VoteType, height uint64, round uint32, blockID codec.Hash) []byte {
	return codec.MustMarshal(voteSignDoc{ChainID: chainID, Type: t, Height: height, Round: round, BlockID: blockID})
}

// SignBytes 返回这张票被签名的字节。
func (v *Vote) SignBytes(chainID string) []byte {
	return VoteSignBytes(chainID, v.Type, v.Height, v.Round, v.BlockID)
}

// Sign 用共识密钥给投票签名。
func (v *Vote) Sign(chainID string, key *crypto.Signer) error {
	if key.Alg() != crypto.AlgMLDSA65 {
		return errors.New("共识签名必须用 ML-DSA-65")
	}
	sig, err := key.Sign(v.SignBytes(chainID), codec.CtxVote)
	if err != nil {
		return err
	}
	v.Signature = sig
	return nil
}

// SamePosition 报告两张票是否处在同一个投票位置：同一验证者、同一高度、
// 同一轮、同一阶段。同一位置上内容不同的两张票就是双投。
func (v *Vote) SamePosition(o *Vote) bool {
	return v.Validator == o.Validator && v.Height == o.Height && v.Round == o.Round && v.Type == o.Type
}

// NoValidRound 是提议里 ValidRound 字段表示“没有”的取值。
const NoValidRound int32 = -1

// Proposal 是某一轮的提议者对一个区块的提议。它只带区块 ID，
// 区块正文另行传输。
//
// ValidRound 不为 NoValidRound 时，表示这个区块在更早的某一轮已经得到过
// 超过三分之二的预投票，提议者是在重新提议它。
type Proposal struct {
	_          struct{}       `cbor:",toarray"`
	Height     uint64         `json:"height"`
	Round      uint32         `json:"round"`
	ValidRound int32          `json:"valid_round"`
	BlockID    codec.Hash     `json:"block_id"`
	Proposer   Address        `json:"proposer"`
	Signature  codec.HexBytes `json:"signature"`
}

type proposalSignDoc struct {
	_          struct{} `cbor:",toarray"`
	ChainID    string
	Height     uint64
	Round      uint32
	ValidRound int32
	BlockID    codec.Hash
}

// SignBytes 返回提议被签名的字节。
func (p *Proposal) SignBytes(chainID string) []byte {
	return codec.MustMarshal(proposalSignDoc{
		ChainID: chainID, Height: p.Height, Round: p.Round, ValidRound: p.ValidRound, BlockID: p.BlockID,
	})
}

// Sign 用共识密钥给提议签名。
func (p *Proposal) Sign(chainID string, key *crypto.Signer) error {
	if key.Alg() != crypto.AlgMLDSA65 {
		return errors.New("共识签名必须用 ML-DSA-65")
	}
	sig, err := key.Sign(p.SignBytes(chainID), codec.CtxProposal)
	if err != nil {
		return err
	}
	p.Signature = sig
	return nil
}

// CommitSig 是提交证书里一个验证者的预提交签名。
type CommitSig struct {
	_         struct{}       `cbor:",toarray"`
	Validator Address        `json:"validator"`
	Signature codec.HexBytes `json:"signature"`
}

// Commit 是提交证书：同一高度、同一轮、对同一区块的一组预提交签名，
// 签名者的投票权合计严格超过三分之二。
//
// Sigs 按验证者地址升序排列且不重复，所以同一组签名只有一种编码。
type Commit struct {
	_       struct{}    `cbor:",toarray"`
	Height  uint64      `json:"height"`
	Round   uint32      `json:"round"`
	BlockID codec.Hash  `json:"block_id"`
	Sigs    []CommitSig `json:"signatures"`
}

// Encode 返回证书的规范编码。
func (c *Commit) Encode() []byte { return codec.MustMarshal(c) }

// DecodeCommit 严格解码提交证书。
func DecodeCommit(raw []byte) (*Commit, error) {
	var c Commit
	if err := codec.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("提交证书无法解码: %w", err)
	}
	return &c, nil
}

// NewCommit 用一组预提交组成证书。votes 必须都是对同一高度、同一轮、
// 同一区块的预提交，顺序不限。
func NewCommit(votes []*Vote) (*Commit, error) {
	if len(votes) == 0 {
		return nil, errors.New("没有预提交")
	}
	first := votes[0]
	if first.IsNil() {
		return nil, errors.New("空票不能组成证书")
	}
	c := &Commit{Height: first.Height, Round: first.Round, BlockID: first.BlockID}
	for _, v := range votes {
		if v.Type != VotePrecommit || v.Height != c.Height || v.Round != c.Round || v.BlockID != c.BlockID {
			return nil, errors.New("预提交不属于同一个位置和区块")
		}
		c.Sigs = append(c.Sigs, CommitSig{Validator: v.Validator, Signature: v.Signature})
	}
	sort.Slice(c.Sigs, func(i, j int) bool {
		return bytes.Compare(c.Sigs[i].Validator[:], c.Sigs[j].Validator[:]) < 0
	})
	return c, nil
}

// SignCommit 让一组验证者各签一张预提交并组成证书。keys 的键是验证者的
// 操作账户地址。供测试和重放工具使用，共识运行时证书由收到的预提交组成。
func SignCommit(chainID string, height uint64, round uint32, blockID codec.Hash, keys map[Address]*crypto.Signer) (*Commit, error) {
	votes := make([]*Vote, 0, len(keys))
	for addr, key := range keys {
		v := &Vote{Type: VotePrecommit, Height: height, Round: round, BlockID: blockID, Validator: addr}
		if err := v.Sign(chainID, key); err != nil {
			return nil, err
		}
		votes = append(votes, v)
	}
	return NewCommit(votes)
}

// ValidatorSet 是一个高度上的验证者集合，按操作账户地址排序。
type ValidatorSet struct {
	vals  []Validator
	index map[Address]int
	total uint64
	hash  codec.Hash
	// unit 是各验证者投票权的最大公约数，排提议者时先把投票权除以它。
	unit uint64
}

// NewValidatorSet 由验证者列表建立集合。列表必须已经过创世配置的检查：
// 非空、地址不重复、投票权为正且总和不溢出。
func NewValidatorSet(vals []Validator) *ValidatorSet {
	sorted := append([]Validator(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].Operator[:], sorted[j].Operator[:]) < 0
	})
	s := &ValidatorSet{vals: sorted, index: make(map[Address]int, len(sorted)), hash: ValidatorSetHash(sorted)}
	for i, v := range sorted {
		s.index[v.Operator] = i
		s.total += v.Power
		s.unit = gcd(s.unit, v.Power)
	}
	if s.unit == 0 {
		s.unit = 1 // 空集合或投票权为 0，创世检查不会放过；这里只是不让除法出错
	}
	return s
}

func gcd(a, b uint64) uint64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// Len 返回验证者个数。
func (s *ValidatorSet) Len() int { return len(s.vals) }

// TotalPower 返回投票权总和。
func (s *ValidatorSet) TotalPower() uint64 { return s.total }

// Hash 返回集合哈希，即区块头里的 ValidatorsHash。
func (s *ValidatorSet) Hash() codec.Hash { return s.hash }

// Validators 返回按地址排序的验证者列表的副本。
func (s *ValidatorSet) Validators() []Validator { return append([]Validator(nil), s.vals...) }

// Get 按操作账户地址查验证者。
func (s *ValidatorSet) Get(addr Address) (Validator, bool) {
	i, ok := s.index[addr]
	if !ok {
		return Validator{}, false
	}
	return s.vals[i], true
}

// Power 返回验证者的投票权，不在集合里时返回 0。
func (s *ValidatorSet) Power(addr Address) uint64 {
	v, _ := s.Get(addr)
	return v.Power
}

// ByConsensusKey 按共识公钥查验证者。
func (s *ValidatorSet) ByConsensusKey(pub []byte) (Validator, bool) {
	for _, v := range s.vals {
		if bytes.Equal(v.ConsensusPub, pub) {
			return v, true
		}
	}
	return Validator{}, false
}

// moreThan 报告 power 是否严格大于 total 的 num/den，用 128 位乘法避免溢出。
func moreThan(power, total, num, den uint64) bool {
	lh, ll := bits.Mul64(power, den)
	rh, rl := bits.Mul64(total, num)
	return lh > rh || (lh == rh && ll > rl)
}

// HasQuorum 报告 power 是否严格超过总投票权的三分之二。
// 这是确认一个区块所需的票数，离线的验证者仍计入分母。
func (s *ValidatorSet) HasQuorum(power uint64) bool { return moreThan(power, s.total, 2, 3) }

// HasOneThird 报告 power 是否严格超过总投票权的三分之一。
// 作恶的投票权不到三分之一时，这么多票里至少有一张来自诚实的验证者。
func (s *ValidatorSet) HasOneThird(power uint64) bool { return moreThan(power, s.total, 1, 3) }

// Proposer 返回某个高度、某一轮的提议者。
//
// 第 0 轮按投票权加权：各人的投票权先除以它们的最大公约数，得到各自的份数；
// 把份数总和看作同样多个槽位，按地址顺序分给各验证者，第
// (高度 mod 份数总和) 个槽位属于谁，谁就是这个高度第 0 轮的提议者。
// 之后每换一轮，按地址顺序换成下一个验证者。
//
// 这样一个高度里连续的各轮总是不同的人：某个验证者掉线时，只耽误一轮。
// 如果轮次也去占槽位，投票权是 100 的验证者掉线，要连着空等 100 轮。
// 投票权都相等时（不论数值），结果就是按 (高度 + 轮次) 逐个轮流。
//
// 结果只取决于集合、高度和轮次，任何节点都能独立算出，不需要保存轮转状态。
func (s *ValidatorSet) Proposer(height uint64, round uint32) Address {
	slot := height % (s.total / s.unit)
	first := len(s.vals) - 1
	for i, v := range s.vals {
		share := v.Power / s.unit
		if slot < share {
			first = i
			break
		}
		slot -= share
	}
	n := uint64(len(s.vals))
	return s.vals[(uint64(first)+uint64(round)%n)%n].Operator
}

// VerifyVote 检查投票来自集合里的验证者且签名有效。
func (s *ValidatorSet) VerifyVote(chainID string, v *Vote) error {
	if v.Type != VotePrevote && v.Type != VotePrecommit {
		return errors.New("未知的投票阶段")
	}
	val, ok := s.Get(v.Validator)
	if !ok {
		return errors.New("投票者不在验证者集合中")
	}
	return crypto.Verify(crypto.AlgMLDSA65, val.ConsensusPub, v.SignBytes(chainID), v.Signature, codec.CtxVote)
}

// VerifyProposal 检查提议来自该高度、该轮的提议者且签名有效。
func (s *ValidatorSet) VerifyProposal(chainID string, p *Proposal) error {
	if p.BlockID.IsZero() {
		return errors.New("提议没有区块 ID")
	}
	if p.ValidRound < NoValidRound || (p.ValidRound >= 0 && uint32(p.ValidRound) >= p.Round) {
		return errors.New("提议的 ValidRound 无效")
	}
	if p.Proposer != s.Proposer(p.Height, p.Round) {
		return errors.New("提议者不是这一轮的提议者")
	}
	val, _ := s.Get(p.Proposer)
	return crypto.Verify(crypto.AlgMLDSA65, val.ConsensusPub, p.SignBytes(chainID), p.Signature, codec.CtxProposal)
}

// VerifyCommit 检查 c 是不是高度 height、区块 blockID 的有效提交证书：
// 签名者都在集合里、按地址升序且不重复、每个签名都有效、
// 投票权合计严格超过三分之二。
func (s *ValidatorSet) VerifyCommit(chainID string, c *Commit, height uint64, blockID codec.Hash) error {
	if c.Height != height {
		return fmt.Errorf("证书的高度是 %d，应为 %d", c.Height, height)
	}
	if blockID.IsZero() || c.BlockID != blockID {
		return errors.New("证书不是这个区块的")
	}
	msg := VoteSignBytes(chainID, VotePrecommit, c.Height, c.Round, c.BlockID)
	var power uint64
	for i, sig := range c.Sigs {
		if i > 0 && bytes.Compare(c.Sigs[i-1].Validator[:], sig.Validator[:]) >= 0 {
			return errors.New("证书里的签名没有按验证者地址升序排列，或有重复")
		}
		val, ok := s.Get(sig.Validator)
		if !ok {
			return errors.New("证书里的签名者不在验证者集合中")
		}
		if err := crypto.Verify(crypto.AlgMLDSA65, val.ConsensusPub, msg, sig.Signature, codec.CtxVote); err != nil {
			return fmt.Errorf("验证者 %s 的预提交签名无效: %w", sig.Validator.Short(), err)
		}
		power += val.Power // 总和不超过集合的总投票权，不会溢出
	}
	if !s.HasQuorum(power) {
		return fmt.Errorf("证书的投票权为 %d，没有超过总投票权 %d 的三分之二", power, s.total)
	}
	return nil
}

// Power 返回证书里签名者的投票权合计。不检查签名。
func (c *Commit) Power(s *ValidatorSet) uint64 {
	var power uint64
	for _, sig := range c.Sigs {
		power += s.Power(sig.Validator)
	}
	return power
}
