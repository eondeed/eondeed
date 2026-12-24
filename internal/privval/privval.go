// Package privval 保管验证者的共识私钥，并保证它不会双投。
//
// 双投是指同一个验证者在同一高度、同一轮、同一阶段签出两份不同的内容。
// 它是唯一能让诚实节点确认出两条不同的链的行为，所以防线设在签名这一步：
// 每条消息在签名返回之前同步写进签名记录，进程在任何时刻被杀掉，
// 重启后都能查到自己签过什么。同一位置再次签名时：
//   - 内容相同：返回原来的签名。
//   - 内容不同：拒绝。
//
// 签名记录按高度保存。一个高度的区块提交之后，链在同一个写入批次里
// 把这个高度的记录删掉。
package privval

import (
	"errors"
	"fmt"
	"strings"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// Journal 是签名记录的存储。PutJournal 必须在返回之前把数据同步写到磁盘上。
type Journal interface {
	PutJournal(height uint64, name string, value []byte) error
	Journal(height uint64) (names []string, values [][]byte, err error)
}

// PV 是一个验证者的签名器，实现 consensus.Signer。
type PV struct {
	chainID string
	key     *crypto.Signer
	addr    types.Address
	journal Journal

	// 当前高度的签名记录在内存里的副本。
	height    uint64
	loaded    bool
	votes     map[string]*types.Vote
	proposals map[uint32]*savedProposal
}

// savedProposal 是签名记录里的一份提议和它的区块。
type savedProposal struct {
	_        struct{} `cbor:",toarray"`
	Proposal types.Proposal
	Block    []byte
}

// New 建立签名器。addr 是验证者的操作账户地址，key 是它的 ML-DSA-65 共识私钥。
func New(chainID string, addr types.Address, key *crypto.Signer, journal Journal) (*PV, error) {
	if key.Alg() != crypto.AlgMLDSA65 {
		return nil, errors.New("共识密钥必须是 ML-DSA-65")
	}
	return &PV{chainID: chainID, key: key, addr: addr, journal: journal}, nil
}

// Address 实现 consensus.Signer。
func (pv *PV) Address() types.Address { return pv.addr }

func voteName(round uint32, t types.VoteType) string {
	return fmt.Sprintf("v/%08x/%d", round, t)
}

func proposalName(round uint32) string {
	return fmt.Sprintf("p/%08x", round)
}

// load 把某个高度的签名记录读进内存。
func (pv *PV) load(height uint64) error {
	if pv.loaded && pv.height == height {
		return nil
	}
	names, values, err := pv.journal.Journal(height)
	if err != nil {
		return err
	}
	votes := map[string]*types.Vote{}
	proposals := map[uint32]*savedProposal{}
	for i, name := range names {
		switch {
		case strings.HasPrefix(name, "v/"):
			var v types.Vote
			if err := codec.Unmarshal(values[i], &v); err != nil {
				return fmt.Errorf("签名记录 %s 损坏: %w", name, err)
			}
			votes[voteName(v.Round, v.Type)] = &v
		case strings.HasPrefix(name, "p/"):
			var sp savedProposal
			if err := codec.Unmarshal(values[i], &sp); err != nil {
				return fmt.Errorf("签名记录 %s 损坏: %w", name, err)
			}
			proposals[sp.Proposal.Round] = &sp
		}
	}
	pv.height, pv.loaded, pv.votes, pv.proposals = height, true, votes, proposals
	return nil
}

// SignVote 实现 consensus.Signer。
func (pv *PV) SignVote(v *types.Vote) error {
	if v.Validator != pv.addr {
		return errors.New("投票的验证者不是本节点")
	}
	if err := pv.load(v.Height); err != nil {
		return err
	}
	name := voteName(v.Round, v.Type)
	if old, ok := pv.votes[name]; ok {
		if old.BlockID != v.BlockID {
			return consensus.ErrConflict
		}
		v.Signature = append(codec.HexBytes(nil), old.Signature...)
		return nil
	}
	if err := v.Sign(pv.chainID, pv.key); err != nil {
		return err
	}
	// 先落盘，再把签名交出去。
	if err := pv.journal.PutJournal(v.Height, name, codec.MustMarshal(v)); err != nil {
		v.Signature = nil
		return err
	}
	saved := *v
	pv.votes[name] = &saved
	return nil
}

// SignProposal 实现 consensus.Signer。
func (pv *PV) SignProposal(p *types.Proposal, b *types.Block) error {
	if p.Proposer != pv.addr {
		return errors.New("提议者不是本节点")
	}
	if b == nil || b.Header.ID() != p.BlockID {
		return errors.New("提议与区块不符")
	}
	if err := pv.load(p.Height); err != nil {
		return err
	}
	if old, ok := pv.proposals[p.Round]; ok {
		if old.Proposal.BlockID != p.BlockID || old.Proposal.ValidRound != p.ValidRound {
			return consensus.ErrConflict
		}
		p.Signature = append(codec.HexBytes(nil), old.Proposal.Signature...)
		return nil
	}
	if err := p.Sign(pv.chainID, pv.key); err != nil {
		return err
	}
	sp := &savedProposal{Proposal: *p, Block: b.Encode()}
	if err := pv.journal.PutJournal(p.Height, proposalName(p.Round), codec.MustMarshal(sp)); err != nil {
		p.Signature = nil
		return err
	}
	pv.proposals[p.Round] = sp
	return nil
}

// Recover 实现 consensus.Signer。
func (pv *PV) Recover(height uint64) (*consensus.Recovered, error) {
	if err := pv.load(height); err != nil {
		return nil, err
	}
	rec := &consensus.Recovered{}
	for _, v := range pv.votes {
		cp := *v
		rec.Votes = append(rec.Votes, &cp)
	}
	for _, sp := range pv.proposals {
		p := sp.Proposal
		b, err := types.DecodeBlock(sp.Block)
		if err != nil {
			return nil, fmt.Errorf("签名记录里的区块损坏: %w", err)
		}
		rec.Proposals = append(rec.Proposals, consensus.SignedProposal{Proposal: &p, Block: b})
	}
	return rec, nil
}

// MemJournal 是放在内存里的签名记录，供测试和仿真使用。
// 仿真里“重启”一个节点时保留它，相当于磁盘上的记录还在。
type MemJournal struct {
	data map[uint64]map[string][]byte
}

// NewMemJournal 返回一份空的内存签名记录。
func NewMemJournal() *MemJournal {
	return &MemJournal{data: map[uint64]map[string][]byte{}}
}

// PutJournal 实现 Journal。
func (m *MemJournal) PutJournal(height uint64, name string, value []byte) error {
	if m.data[height] == nil {
		m.data[height] = map[string][]byte{}
	}
	m.data[height][name] = append([]byte(nil), value...)
	return nil
}

// Journal 实现 Journal。
func (m *MemJournal) Journal(height uint64) ([]string, [][]byte, error) {
	var names []string
	var values [][]byte
	for name, v := range m.data[height] {
		names = append(names, name)
		values = append(values, v)
	}
	return names, values, nil
}

// Wipe 清空全部记录，用来在测试里模拟签名记录丢失。
func (m *MemJournal) Wipe() { m.data = map[uint64]map[string][]byte{} }
