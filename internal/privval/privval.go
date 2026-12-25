// Package privval 保管验证者的共识私钥，并保证它不会双投。
//
// 双投是指同一个验证者在同一高度、同一轮、同一阶段签出两份不同的内容。
// 它是唯一能让诚实节点确认出两条不同的链的行为，所以防线设在签名这一步：
// 每条消息在签名返回之前同步写进签名记录，进程在任何时刻被杀掉，
// 重启后都能查到自己签过什么。同一位置再次签名时：
//   - 内容相同：返回原来的签名。
//   - 内容不同：拒绝。
//
// 对一个区块的预提交还带着它的依据一起落盘：区块正文，和让它得到足够预投票的
// 那些票。预提交发出去之后这个区块就可能被确认，确认需要正文；全部节点同时
// 重启时，正文只能从磁盘上找回来。
//
// 一轮没有确认区块而结束时，让它结束的那些预提交也写进来（SaveRoundEnd）。
// 它们是别的验证者签的，本节点只是保管：重启之后要靠它们带落后的节点换轮。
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

// Journal 是签名记录的存储。两个写入方法都必须在返回之前把数据同步写到磁盘上。
// PutJournalBatch 写入的几条记录要么都在，要么都不在。
type Journal interface {
	PutJournal(height uint64, name string, value []byte) error
	PutJournalBatch(height uint64, names []string, values [][]byte) error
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
	locks     map[uint32]*savedLock
	ends      map[uint32]*savedRoundEnd
	// top 是当前高度签过消息的最靠后一轮，没签过时是 -1。
	top int64
}

// savedLock 是签名记录里一张预提交的依据。
type savedLock struct {
	_       struct{} `cbor:",toarray"`
	Round   uint32
	BlockID codec.Hash
	// Block 是区块的编码。本节点提议过这个区块时为空：正文已经在提议的记录里。
	Block    []byte
	Prevotes []types.Vote
}

// savedRoundEnd 是签名记录里一轮结束的依据。
type savedRoundEnd struct {
	_          struct{} `cbor:",toarray"`
	Round      uint32
	Precommits []types.Vote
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

func lockName(round uint32) string {
	return fmt.Sprintf("l/%08x", round)
}

func roundEndName(round uint32) string {
	return fmt.Sprintf("e/%08x", round)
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
	locks := map[uint32]*savedLock{}
	ends := map[uint32]*savedRoundEnd{}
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
		case strings.HasPrefix(name, "l/"):
			var sl savedLock
			if err := codec.Unmarshal(values[i], &sl); err != nil {
				return fmt.Errorf("签名记录 %s 损坏: %w", name, err)
			}
			locks[sl.Round] = &sl
		case strings.HasPrefix(name, "e/"):
			var se savedRoundEnd
			if err := codec.Unmarshal(values[i], &se); err != nil {
				return fmt.Errorf("签名记录 %s 损坏: %w", name, err)
			}
			ends[se.Round] = &se
		}
	}
	pv.height, pv.loaded, pv.votes, pv.proposals, pv.locks, pv.ends = height, true, votes, proposals, locks, ends
	pv.top = -1
	for _, v := range votes {
		pv.signedAt(v.Round)
	}
	for round := range proposals {
		pv.signedAt(round)
	}
	return nil
}

// signedAt 记下在某一轮签过消息。
func (pv *PV) signedAt(round uint32) {
	if int64(round) > pv.top {
		pv.top = int64(round)
	}
}

// regress 报告在这一轮签新内容是不是回到了已签消息之前的轮次。
func (pv *PV) regress(round uint32) bool { return int64(round) < pv.top }

// proposedBlock 返回本节点在当前高度提议过的某个区块的编码，没有时返回 nil。
func (pv *PV) proposedBlock(id codec.Hash) []byte {
	for _, sp := range pv.proposals {
		if sp.Proposal.BlockID == id {
			return sp.Block
		}
	}
	return nil
}

// SignVote 实现 consensus.Signer。
func (pv *PV) SignVote(v *types.Vote) error {
	if v.Type == types.VotePrecommit && !v.IsNil() {
		return errors.New("支持区块的预提交要带着依据，用 SignPrecommit")
	}
	return pv.signVote(v, nil)
}

// SignPrecommit 实现 consensus.Signer。
func (pv *PV) SignPrecommit(v *types.Vote, lock *consensus.Lock) error {
	if v.Type != types.VotePrecommit || v.IsNil() {
		return errors.New("SignPrecommit 只用于支持区块的预提交")
	}
	if lock == nil || lock.Block == nil || lock.Round != v.Round ||
		lock.Block.Header.Height != v.Height || lock.Block.Header.ID() != v.BlockID {
		return errors.New("预提交的依据与投票不符")
	}
	return pv.signVote(v, lock)
}

func (pv *PV) signVote(v *types.Vote, lock *consensus.Lock) error {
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
	if pv.regress(v.Round) {
		return consensus.ErrRegress
	}
	if err := v.Sign(pv.chainID, pv.key); err != nil {
		return err
	}
	// 先落盘，再把签名交出去。
	names, values := []string{name}, [][]byte{codec.MustMarshal(v)}
	var sl *savedLock
	if lock != nil {
		sl = &savedLock{Round: lock.Round, BlockID: v.BlockID}
		if pv.proposedBlock(v.BlockID) == nil {
			sl.Block = lock.Block.Encode()
		}
		for _, pvote := range lock.Prevotes {
			sl.Prevotes = append(sl.Prevotes, *pvote)
		}
		// 依据排在前面。两条在同一次写入里，顺序只影响读的人。
		names = []string{lockName(lock.Round), name}
		values = [][]byte{codec.MustMarshal(sl), values[0]}
	}
	var err error
	if len(names) == 1 {
		err = pv.journal.PutJournal(v.Height, names[0], values[0])
	} else {
		err = pv.journal.PutJournalBatch(v.Height, names, values)
	}
	if err != nil {
		v.Signature = nil
		return err
	}
	saved := *v
	pv.votes[name] = &saved
	pv.signedAt(v.Round)
	if sl != nil {
		pv.locks[sl.Round] = sl
	}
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
	if pv.regress(p.Round) {
		return consensus.ErrRegress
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
	pv.signedAt(p.Round)
	return nil
}

// SaveRoundEnd 实现 consensus.Signer。
//
// 这里不核对这些预提交：它们不是本节点签的，写进来也不构成本节点的任何表态。
// 读出来用之前由状态机逐张验签。
func (pv *PV) SaveRoundEnd(height uint64, round uint32, precommits []*types.Vote) error {
	if err := pv.load(height); err != nil {
		return err
	}
	if _, ok := pv.ends[round]; ok {
		return nil
	}
	se := &savedRoundEnd{Round: round}
	for _, v := range precommits {
		if v == nil || v.Type != types.VotePrecommit || v.Height != height || v.Round != round {
			return errors.New("换轮的依据里有不属于这一轮的票")
		}
		se.Precommits = append(se.Precommits, *v)
	}
	if err := pv.journal.PutJournal(height, roundEndName(round), codec.MustMarshal(se)); err != nil {
		return err
	}
	pv.ends[round] = se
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
	for _, sl := range pv.locks {
		raw := sl.Block
		if len(raw) == 0 {
			raw = pv.proposedBlock(sl.BlockID)
		}
		lock := &consensus.Lock{Round: sl.Round}
		if len(raw) > 0 {
			b, err := types.DecodeBlock(raw)
			if err != nil {
				return nil, fmt.Errorf("签名记录里的区块损坏: %w", err)
			}
			if b.Header.ID() != sl.BlockID {
				return nil, errors.New("签名记录里的区块与预提交的不是同一个")
			}
			lock.Block = b
		}
		for i := range sl.Prevotes {
			vote := sl.Prevotes[i]
			lock.Prevotes = append(lock.Prevotes, &vote)
		}
		rec.Locks = append(rec.Locks, lock)
	}
	for _, se := range pv.ends {
		end := &consensus.RoundEnd{Round: se.Round}
		for i := range se.Precommits {
			vote := se.Precommits[i]
			end.Precommits = append(end.Precommits, &vote)
		}
		rec.RoundEnds = append(rec.RoundEnds, end)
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

// PutJournalBatch 实现 Journal。
func (m *MemJournal) PutJournalBatch(height uint64, names []string, values [][]byte) error {
	for i, name := range names {
		if err := m.PutJournal(height, name, values[i]); err != nil {
			return err
		}
	}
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
