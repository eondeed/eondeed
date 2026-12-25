package consensus

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/types"
)

const (
	// maxRoundAhead 限制接受的消息比当前轮超前多少，防止用遥远轮次的消息撑大内存。
	maxRoundAhead = 100
	// maxFuturePerValidator 限制为下一个高度暂存的消息里每个验证者占几条。
	maxFuturePerValidator = 6
	// signAttempts 是签名记录写不进磁盘时一共试几次。都失败就停下状态机。
	signAttempts = 3
)

// blockEntry 是当前高度上一个候选区块的正文和校验结果。
type blockEntry struct {
	block   *types.Block
	checked bool
	valid   bool
	err     error // 校验没有通过时的原因
}

// voteSet 是一轮里某个阶段的全部投票。
//
// 诚实的验证者在一个位置只投一张票。作恶的验证者可能对不同的节点投不同的票，
// 这时各节点手里它的“第一张票”并不相同。论文的模型是每张票各自计入它支持的
// 区块，这里照此处理，但只在有人拿它当证明时才收下第二张：见 add 的 proof 参数。
type voteSet struct {
	// byVal 是每个验证者的第一张票。
	byVal map[types.Address]*types.Vote
	// extra 是同一验证者后来被当作证明收下的、内容不同的票。
	extra map[types.Address][]*types.Vote
	// reported 记录已经报告过矛盾投票的验证者，同一位置只报告一次。
	reported map[types.Address]bool
	power    map[codec.Hash]uint64
	// total 是投过票的验证者的投票权之和，每个验证者只计一次。
	total uint64
}

func newVoteSet() *voteSet {
	return &voteSet{
		byVal: map[types.Address]*types.Vote{}, extra: map[types.Address][]*types.Vote{},
		reported: map[types.Address]bool{}, power: map[codec.Hash]uint64{},
	}
}

// has 报告这张票是否已经计入。
func (vs *voteSet) has(v *types.Vote) bool {
	if old := vs.byVal[v.Validator]; old != nil && old.BlockID == v.BlockID {
		return true
	}
	for _, e := range vs.extra[v.Validator] {
		if e.BlockID == v.BlockID {
			return true
		}
	}
	return false
}

// add 记下一张票，返回它是否是该验证者的第一张票，以及与它矛盾的旧票。
//
// 同一验证者已有一张不同的票时，新票只有在 proof 为 true 时才计入它支持的区块。
// proof 表示这张票是提议附带的证明的一部分：提议者声称这个区块在某一轮得到过
// 足够的预投票。不这样做的话，作恶节点只要给提议者和其他节点投不同的票，
// 其他节点就永远凑不出这份证明，锁在这个区块上的节点也就永远等不到别人跟上。
// 这不影响安全性：任何两组超过三分之二的票仍然至少共有一个诚实的验证者。
func (vs *voteSet) add(v *types.Vote, power uint64, proof bool) (first bool, conflict *types.Vote) {
	old := vs.byVal[v.Validator]
	if old == nil {
		vs.byVal[v.Validator] = v
		vs.power[v.BlockID] += power
		vs.total += power
		return true, nil
	}
	if vs.has(v) {
		return false, nil
	}
	if proof {
		vs.extra[v.Validator] = append(vs.extra[v.Validator], v)
		vs.power[v.BlockID] += power
	}
	if vs.reported[v.Validator] {
		return false, nil
	}
	vs.reported[v.Validator] = true
	return false, old
}

// votesFor 返回支持某个区块的全部票，按验证者地址排序。
func (vs *voteSet) votesFor(id codec.Hash) []*types.Vote {
	var out []*types.Vote
	for _, v := range vs.byVal {
		if v.BlockID == id {
			out = append(out, v)
		}
	}
	for _, list := range vs.extra {
		for _, v := range list {
			if v.BlockID == id {
				out = append(out, v)
			}
		}
	}
	sortVotes(out)
	return out
}

// all 返回这一阶段收到的全部票，按验证者地址排序。
func (vs *voteSet) all() []*types.Vote {
	out := make([]*types.Vote, 0, len(vs.byVal))
	for _, v := range vs.byVal {
		out = append(out, v)
	}
	sortVotes(out)
	var extra []*types.Vote
	for _, list := range vs.extra {
		extra = append(extra, list...)
	}
	sort.SliceStable(extra, func(i, j int) bool {
		if c := bytes.Compare(extra[i].Validator[:], extra[j].Validator[:]); c != 0 {
			return c < 0
		}
		return bytes.Compare(extra[i].BlockID[:], extra[j].BlockID[:]) < 0
	})
	return append(out, extra...)
}

// quorum 返回得到超过三分之二投票权的区块 ID。全零的 ID 表示空票过了三分之二。
// 作恶的投票权不到三分之一时，最多只有一个 ID 能达到。
func (vs *voteSet) quorum(vals *types.ValidatorSet) (codec.Hash, bool) {
	var best codec.Hash
	found := false
	for id, p := range vs.power {
		if vals.HasQuorum(p) && (!found || bytes.Compare(id[:], best[:]) < 0) {
			best, found = id, true
		}
	}
	return best, found
}

// roundState 是一轮里收到的全部消息。
type roundState struct {
	proposal   *types.Proposal
	prevotes   *voteSet
	precommits *voteSet
	// senders 是在这一轮发过任何消息的验证者，用来判断是否该跳到这一轮。
	senders map[types.Address]bool
	// 下面三个标记对应论文里的“第一次”：每轮只触发一次。
	prevoteTimer   bool
	precommitTimer bool
	polDone        bool
	// lastHelp 是上一次给停在这一轮的节点补发投票的时刻，helps 是补发过几次。
	lastHelp time.Time
	helps    int
}

func (rs *roundState) set(t types.VoteType) *voteSet {
	if t == types.VotePrevote {
		return rs.prevotes
	}
	return rs.precommits
}

// futureMsg 是一条属于下一个高度、暂时用不上的消息。
type futureMsg struct {
	from     types.Address
	proposal *types.Proposal
	pol      []*types.Vote
	vote     *types.Vote
}

// State 是一个节点的共识状态机。它不是并发安全的，调用方要串行调用。
type State struct {
	cfg    Config
	vals   *types.ValidatorSet
	app    App
	signer Signer // 不是验证者时为 nil：只跟随，不提议也不投票

	height uint64
	round  uint32
	step   Step
	// heightStart 是本高度第 0 轮开始（或计划开始）的时刻，用来给下一个高度定节奏。
	heightStart time.Time

	// 锁：本节点预提交过的最近一个区块。之后的轮次里，除非看到更晚一轮里
	// 另一个区块得到了足够的预投票，否则只给这个区块预投票。
	// 轮次只增不减，锁所在的轮次因此也只增不减，重启前后都是如此。
	lockedRound int32
	lockedID    codec.Hash
	// 本节点见过的、得到足够预投票的最近一个区块。轮到自己提议时重新提议它。
	validRound int32
	validID    codec.Hash

	rounds map[uint32]*roundState
	blocks map[codec.Hash]*blockEntry
	wanted map[codec.Hash]bool
	future []futureMsg
	// lastJump 是上一次转发“上一轮的预提交”的时刻，见 help。
	lastJump time.Time

	lastProgress time.Time
	out          []Output
	err          error
}

// New 建立状态机并进入链头之后的那个高度。signer 为 nil 或不在验证者集合里时，
// 节点只跟随共识。返回的输出要由调用方执行。
func New(cfg Config, vals *types.ValidatorSet, app App, signer Signer, now time.Time) (*State, []Output, error) {
	if signer != nil {
		if _, ok := vals.Get(signer.Address()); !ok {
			signer = nil
		}
	}
	s := &State{cfg: cfg, vals: vals, app: app, signer: signer}
	s.enterHeight(now, time.Time{})
	s.advance(now)
	return s, s.take(), s.err
}

// Height 返回正在进行共识的高度。
func (s *State) Height() uint64 { return s.height }

// Err 返回让状态机停下来的错误。出现之后状态机不再产生任何输出。
func (s *State) Err() error { return s.err }

// IsValidator 报告本节点是否参与投票。
func (s *State) IsValidator() bool { return s.signer != nil }

// Block 返回当前高度上本节点持有的一个候选区块的正文，没有时返回 nil。
func (s *State) Block(id codec.Hash) *types.Block {
	if e := s.blocks[id]; e != nil {
		return e.block
	}
	return nil
}

// Snapshot 返回当前状态的摘要。
func (s *State) Snapshot() Snapshot {
	rs := s.roundState(s.round)
	return Snapshot{
		Height:         s.height,
		Round:          s.round,
		Step:           s.step.String(),
		Proposer:       s.vals.Proposer(s.height, s.round),
		LockedRound:    s.lockedRound,
		LockedBlock:    s.lockedID,
		ValidRound:     s.validRound,
		ValidBlock:     s.validID,
		PrevotePower:   rs.prevotes.total,
		PrecommitPower: rs.precommits.total,
		TotalPower:     s.vals.TotalPower(),
	}
}

func (s *State) emit(o Output) { s.out = append(s.out, o) }

func (s *State) take() []Output {
	out := s.out
	s.out = nil
	return out
}

func (s *State) fail(err error) {
	if s.err == nil {
		s.err = err
	}
}

func (s *State) me() (types.Address, bool) {
	if s.signer == nil {
		return types.Address{}, false
	}
	return s.signer.Address(), true
}

func (s *State) roundState(r uint32) *roundState {
	rs := s.rounds[r]
	if rs == nil {
		rs = &roundState{prevotes: newVoteSet(), precommits: newVoteSet(), senders: map[types.Address]bool{}}
		s.rounds[r] = rs
	}
	return rs
}

func (s *State) setStep(step Step, now time.Time) {
	s.step = step
	s.lastProgress = now
}

// enterHeight 进入链头之后的那个高度。prevStart 是上一个高度第 0 轮开始的时刻，
// 为零值时立即开始。
func (s *State) enterHeight(now, prevStart time.Time) {
	head, _ := s.app.Head()
	s.height = head + 1
	s.round = 0
	s.step = StepNewHeight
	s.lockedRound, s.lockedID = -1, codec.Hash{}
	s.validRound, s.validID = -1, codec.Hash{}
	s.rounds = map[uint32]*roundState{}
	s.lastJump = time.Time{}
	s.blocks = map[codec.Hash]*blockEntry{}
	s.wanted = map[codec.Hash]bool{}
	s.lastProgress = now

	at := s.recover()
	if s.err != nil {
		return
	}

	s.emit(StartTimer{Timer: Timer{Height: s.height, Kind: TimerRebroadcast}, After: s.cfg.Rebroadcast})
	if at != nil {
		// 重启之前已经在这个高度签过消息，接着那时的位置走。
		s.heightStart = now
		s.resume(at, now)
	} else {
		startAt := now
		if !prevStart.IsZero() {
			// 上一个高度在它计划的开始时刻之前就结束了：从别的节点取回已确认的
			// 区块时就是这样。这时从现在起算，不从那个还没到的时刻起算。否则每追
			// 一个区块，计划时刻就往后推一个出块间隔，追完几十个区块后要白等
			// 几十个间隔才开始下一个高度。
			if prevStart.After(now) {
				prevStart = now
			}
			if t := prevStart.Add(s.cfg.BlockInterval); t.After(now) {
				startAt = t
			}
		}
		s.heightStart = startAt
		if startAt.After(now) {
			s.emit(StartTimer{Timer: Timer{Height: s.height, Kind: TimerNewHeight}, After: startAt.Sub(now)})
		} else {
			s.startRound(0, now)
		}
	}

	// 上一个高度期间收到的、属于本高度的消息现在可以处理了。
	pending := s.future
	s.future = nil
	for _, m := range pending {
		switch {
		case m.proposal != nil:
			_ = s.acceptProposal(m.proposal, m.pol, now)
		case m.vote != nil:
			_ = s.acceptVote(m.vote, false, now)
		}
	}
}

// resumePoint 是重启前本节点在这个高度走到的位置：签过消息的最靠后的一轮，
// 以及在那一轮里签过哪些票。
type resumePoint struct {
	round     uint32
	prevote   bool
	precommit bool
}

// recover 把本节点在这个高度签过的消息装回来，返回重启前走到的位置。
// 这个高度上什么都没签过时返回 nil。
//
// 进程重启后内存里什么都没有，但签过的票已经发出去了。把它们装回来有三个作用：
// 锁定状态得以恢复，不会给与锁冲突的区块投票；回到签过消息的最靠后的一轮，
// 不会在更早的轮次里再签出新的消息；预提交过的区块的正文和当时的预投票都在，
// 即使别的节点都丢了正文，这个高度也能走完。
func (s *State) recover() *resumePoint {
	me, ok := s.me()
	if !ok {
		return nil
	}
	rec, err := s.signer.Recover(s.height)
	if err != nil {
		s.fail(fmt.Errorf("读取签名记录失败: %w", err))
		return nil
	}
	if rec == nil {
		return nil
	}
	var at *resumePoint
	// seen 记下在某一轮签过消息，返回那一轮是不是目前最靠后的一轮。
	seen := func(round uint32) bool {
		if at == nil || round > at.round {
			at = &resumePoint{round: round}
		}
		return round == at.round
	}
	hold := func(b *types.Block) {
		id := b.Header.ID()
		// 区块 ID 只覆盖区块头。磁盘上的正文和区块头对不上的不要：留着它会占住
		// 这个位置，正确的正文就再也收不进来了。
		if types.TxRoot(b.Txs) != b.Header.TxRoot || types.CommitHash(b.LastCommit) != b.Header.LastCommitHash {
			return
		}
		if e := s.blocks[id]; e == nil || e.block == nil {
			// 正文重新校验一遍，不沿用重启前的结论。
			s.blocks[id] = &blockEntry{block: b}
			s.emit(HaveBlock{Block: b})
		}
	}
	for _, sp := range rec.Proposals {
		p := sp.Proposal
		if p == nil || p.Height != s.height || p.Proposer != me {
			continue
		}
		rs := s.roundState(p.Round)
		rs.proposal = p
		rs.senders[me] = true
		seen(p.Round)
		if sp.Block != nil && sp.Block.Header.ID() == p.BlockID {
			hold(sp.Block)
		}
	}
	for _, v := range rec.Votes {
		if v == nil || v.Height != s.height || v.Validator != me {
			continue
		}
		s.addVote(v, false)
		if seen(v.Round) {
			if v.Type == types.VotePrevote {
				at.prevote = true
			} else {
				at.precommit = true
			}
		}
		// 锁只在预提交一个区块时才会变，所以最靠后的一次对非空区块的预提交就是锁。
		if v.Type == types.VotePrecommit && !v.IsNil() && int32(v.Round) > s.lockedRound {
			s.lockedRound, s.lockedID = int32(v.Round), v.BlockID
		}
	}
	for _, l := range rec.Locks {
		if l == nil {
			continue
		}
		if b := l.Block; b != nil && b.Header.Height == s.height {
			hold(b)
		}
		// 这些票在保存之前验过签名。磁盘上的东西再验一遍，坏了的丢掉。
		for _, v := range l.Prevotes {
			if v == nil || v.Type != types.VotePrevote || v.Height != s.height || v.Round != l.Round {
				continue
			}
			if s.vals.VerifyVote(s.cfg.ChainID, v) != nil {
				continue
			}
			s.addVote(v, true)
		}
	}
	for _, e := range rec.RoundEnds {
		if e == nil {
			continue
		}
		// 同样再验一遍。这些预提交是别的验证者投的，装回来之后可以转发给
		// 还停在那一轮的节点。
		for _, v := range e.Precommits {
			if v == nil || v.Type != types.VotePrecommit || v.Height != s.height || v.Round != e.Round {
				continue
			}
			if s.vals.VerifyVote(s.cfg.ChainID, v) != nil {
				continue
			}
			s.addVote(v, false)
		}
	}
	if s.lockedRound >= 0 {
		// 锁定的那一刻，这个区块也是本节点见过的、得到足够预投票的最近一个区块。
		s.validRound, s.validID = s.lockedRound, s.lockedID
		if e := s.blocks[s.lockedID]; e == nil || e.block == nil {
			// 预提交时正文是一起落盘的，走到这里说明签名记录不完整。向别的节点要。
			s.want(s.lockedID)
		}
	}
	return at
}

// resume 回到重启前的位置。
//
// 回到的是签过消息的最靠后的一轮，而不是第 0 轮。从第 0 轮重新走的话，
// 迟到的旧轮次消息会让节点在那些轮次里再签出新的票：它在后面的轮次里已经
// 预提交过另一个区块，这等于同一个节点先后支持了两个区块，足以让两个区块
// 都凑够票数。
func (s *State) resume(at *resumePoint, now time.Time) {
	if !at.prevote && !at.precommit {
		// 这一轮只签过提议：从这一轮的开头接着走，提议会原样重发。
		s.startRound(at.round, now)
		return
	}
	s.round = at.round
	if at.precommit {
		s.setStep(StepPrecommit, now)
	} else {
		s.setStep(StepPrevote, now)
	}
	// 重启前发出的消息别的节点不一定收到了，马上再发一遍。
	s.resendOwn(at.round)
}

// startRound 进入新的一轮（论文第 11 行）。
func (s *State) startRound(round uint32, now time.Time) {
	s.round = round
	s.setStep(StepPropose, now)
	if round == 0 {
		s.heightStart = now
	}
	if me, ok := s.me(); ok && s.vals.Proposer(s.height, round) == me {
		s.propose(now)
	}
	s.emit(StartTimer{
		Timer: Timer{Height: s.height, Round: round, Kind: TimerPropose},
		After: scaled(s.cfg.TimeoutPropose, s.cfg.TimeoutProposeDelta, round),
	})
}

// propose 以这一轮提议者的身份发出提议。
func (s *State) propose(now time.Time) {
	me, _ := s.me()
	rs := s.roundState(s.round)
	if p := rs.proposal; p != nil {
		// 重启之前已经在这一轮提议过，原样重发。
		if e := s.blocks[p.BlockID]; e != nil && e.block != nil {
			s.emit(SendProposal{Proposal: p, Block: e.block, POL: s.pol(p)})
		}
		return
	}
	var block *types.Block
	validRound := types.NoValidRound
	if e := s.blocks[s.validID]; s.validRound >= 0 && e != nil && e.block != nil {
		// 之前某一轮里已经有区块得到过足够的预投票，重新提议它，
		// 而不是换一个新的：可能已经有节点锁在它上面。
		block, validRound = e.block, s.validRound
	} else {
		b, err := s.app.BuildBlock(me, now.UnixMilli())
		if err != nil {
			return // 组不出块就不提议，其他节点等到超时后换轮
		}
		block = b
		s.blocks[b.Header.ID()] = &blockEntry{block: b, checked: true, valid: true}
	}
	p := &types.Proposal{
		Height: s.height, Round: s.round, ValidRound: validRound,
		BlockID: block.Header.ID(), Proposer: me,
	}
	if err := s.sign(func() error { return s.signer.SignProposal(p, block) }); err != nil {
		if !errors.Is(err, ErrConflict) {
			s.fail(signFailure(fmt.Sprintf("高度 %d 第 %d 轮的提议", s.height, s.round), err))
		}
		return
	}
	rs.proposal = p
	rs.senders[me] = true
	s.emit(SendProposal{Proposal: p, Block: block, POL: s.pol(p)})
}

// pol 返回提议所指那一轮里支持该区块的预投票。
func (s *State) pol(p *types.Proposal) []*types.Vote {
	if p.ValidRound < 0 {
		return nil
	}
	rs := s.rounds[uint32(p.ValidRound)]
	if rs == nil {
		return nil
	}
	return rs.prevotes.votesFor(p.BlockID)
}

func sortVotes(vs []*types.Vote) {
	sort.Slice(vs, func(i, j int) bool {
		return bytes.Compare(vs[i].Validator[:], vs[j].Validator[:]) < 0
	})
}

// signFailure 说明一条消息为什么没能签出来。
func signFailure(what string, err error) error {
	if errors.Is(err, ErrRegress) {
		return fmt.Errorf("%s被签名器拒绝，状态机与签名记录对不上: %w", what, err)
	}
	return fmt.Errorf("%s没能写进签名记录: %w", what, err)
}

// sign 调用签名器。签名记录写不进磁盘时再试几次：每次的内容相同，
// 重复写没有害处。返回 ErrConflict 或 ErrRegress 时不重试。
func (s *State) sign(fn func() error) error {
	var err error
	for i := 0; i < signAttempts; i++ {
		if err = fn(); err == nil || errors.Is(err, ErrConflict) || errors.Is(err, ErrRegress) {
			return err
		}
	}
	return err
}

func voteLabel(t types.VoteType) string {
	if t == types.VotePrevote {
		return "预投票"
	}
	return "预提交"
}

// vote 在当前轮投一张票，返回它有没有签出来。lock 不为空时这是一张支持
// 区块的预提交，lock 是它的依据，与它一起落盘。
//
// 签不出来有两种情况。这个位置在重启之前签过别的内容：那张票已经由 recover
// 装回来，这里什么都不发。签名记录写不进磁盘：票不能发，状态机停下并报错。
// 不停下的话节点会一直占着这个阶段却没有票，只有一个验证者时链就无声地停了。
func (s *State) vote(t types.VoteType, id codec.Hash, lock *Lock) bool {
	me, ok := s.me()
	if !ok {
		return false
	}
	v := &types.Vote{Type: t, Height: s.height, Round: s.round, BlockID: id, Validator: me}
	err := s.sign(func() error {
		if lock != nil {
			return s.signer.SignPrecommit(v, lock)
		}
		return s.signer.SignVote(v)
	})
	if err != nil {
		if !errors.Is(err, ErrConflict) {
			s.fail(signFailure(fmt.Sprintf("高度 %d 第 %d 轮的%s", s.height, s.round, voteLabel(t)), err))
		}
		return false
	}
	s.addVote(v, false)
	s.emit(SendVote{Vote: v})
	return true
}

// addVote 把一张已经验过签名的票计入。proof 的含义见 voteSet.add。
func (s *State) addVote(v *types.Vote, proof bool) {
	rs := s.roundState(v.Round)
	first, conflict := rs.set(v.Type).add(v, s.vals.Power(v.Validator), proof)
	if conflict != nil {
		s.emit(Misbehavior{
			Validator: v.Validator, Height: v.Height, Round: v.Round, Kind: v.Type.String(),
			First: conflict.BlockID, Second: v.BlockID,
		})
	}
	if first {
		rs.senders[v.Validator] = true
	}
}

// want 请调用方取回一个区块的正文。
func (s *State) want(id codec.Hash) {
	if s.wanted[id] {
		return
	}
	s.wanted[id] = true
	s.emit(WantBlock{Height: s.height, BlockID: id, Holders: s.holders(id)})
}

// holders 返回已知持有某个区块的验证者：提议过它的和给它投过票的。
func (s *State) holders(id codec.Hash) []types.Address {
	seen := map[types.Address]bool{}
	for _, rs := range s.rounds {
		if rs.proposal != nil && rs.proposal.BlockID == id {
			seen[rs.proposal.Proposer] = true
		}
		for _, set := range []*voteSet{rs.prevotes, rs.precommits} {
			for _, v := range set.votesFor(id) {
				seen[v.Validator] = true
			}
		}
	}
	if me, ok := s.me(); ok {
		delete(seen, me)
	}
	out := make([]types.Address, 0, len(seen))
	for addr := range seen {
		out = append(out, addr)
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][:], out[j][:]) < 0 })
	return out
}

// valid 报告一个候选区块能否接在链头之后。每个区块只校验一次，没有通过的记下原因。
// 唯一的例外在确认区块的那条规则里：见 stepOnce。
func (s *State) valid(e *blockEntry) bool {
	if !e.checked {
		e.checked = true
		e.err = s.app.CheckBlock(e.block)
		e.valid = e.err == nil
	}
	return e.valid
}

// timely 报告一个区块的时间戳有没有比本机时钟超前太多。
func (s *State) timely(b *types.Block, now time.Time) bool {
	return s.cfg.MaxClockDrift <= 0 || b.Header.TimeMs <= now.Add(s.cfg.MaxClockDrift).UnixMilli()
}

// buffer 暂存一条属于下一个高度的消息。
//
// 提议者可能比本节点早一点确认上一块并发出下一个高度的提议。
// 丢掉它的话本节点要等到超时才知道这一轮有提议。
func (s *State) buffer(m futureMsg) {
	n := 0
	for _, f := range s.future {
		if f.from == m.from {
			n++
		}
	}
	if n < maxFuturePerValidator {
		s.future = append(s.future, m)
	}
}

// HandleProposal 处理收到的提议。pol 是提议附带的预投票，可以为空。
// 返回的错误说明这条消息为什么无效，不影响状态机继续运行。
func (s *State) HandleProposal(p *types.Proposal, pol []*types.Vote, now time.Time) ([]Output, error) {
	if s.err != nil {
		return nil, s.err
	}
	err := s.acceptProposal(p, pol, now)
	s.advance(now)
	return s.take(), err
}

func (s *State) acceptProposal(p *types.Proposal, pol []*types.Vote, now time.Time) error {
	if p.Height != s.height && p.Height != s.height+1 {
		return nil // 过时的，或者超前太多：追块由调用方负责
	}
	if p.Height == s.height && p.Round > s.round+maxRoundAhead {
		return errors.New("提议的轮次超前太多")
	}
	if len(pol) > s.vals.Len() {
		return errors.New("提议附带的预投票多于验证者个数")
	}
	if err := s.vals.VerifyProposal(s.cfg.ChainID, p); err != nil {
		return err
	}
	if p.Height == s.height+1 {
		s.buffer(futureMsg{from: p.Proposer, proposal: p, pol: pol})
		return nil
	}
	rs := s.roundState(p.Round)
	if old := rs.proposal; old == nil {
		rs.proposal = p
		rs.senders[p.Proposer] = true
	} else if old.BlockID != p.BlockID || old.ValidRound != p.ValidRound {
		s.emit(Misbehavior{
			Validator: p.Proposer, Height: p.Height, Round: p.Round, Kind: "proposal",
			First: old.BlockID, Second: p.BlockID,
		})
		return nil
	}
	for _, v := range pol {
		if v.Type == types.VotePrevote && v.Height == s.height &&
			int64(v.Round) == int64(p.ValidRound) && v.BlockID == p.BlockID {
			_ = s.acceptVote(v, true, now)
		}
	}
	if e := s.blocks[p.BlockID]; e == nil || e.block == nil {
		s.want(p.BlockID)
	}
	return nil
}

// HandleBlock 处理取回的区块正文。只接受状态机要过的区块。
func (s *State) HandleBlock(b *types.Block, now time.Time) ([]Output, error) {
	if s.err != nil {
		return nil, s.err
	}
	if b.Header.Height != s.height {
		return nil, nil
	}
	id := b.Header.ID()
	if !s.wanted[id] {
		return nil, nil
	}
	// 区块 ID 只覆盖区块头。正文必须与区块头承诺的一致才收下，否则一份错误的
	// 正文会让本节点把一个本来有效的区块判成无效。
	if types.TxRoot(b.Txs) != b.Header.TxRoot || types.CommitHash(b.LastCommit) != b.Header.LastCommitHash {
		return nil, errors.New("区块正文与区块头不符")
	}
	s.blocks[id] = &blockEntry{block: b}
	delete(s.wanted, id)
	s.advance(now)
	return s.take(), nil
}

// HandleVote 处理收到的投票。
func (s *State) HandleVote(v *types.Vote, now time.Time) ([]Output, error) {
	if s.err != nil {
		return nil, s.err
	}
	err := s.acceptVote(v, false, now)
	s.advance(now)
	return s.take(), err
}

// acceptVote 验证并计入一张票。proof 为 true 表示它是提议附带的证明的一部分。
func (s *State) acceptVote(v *types.Vote, proof bool, now time.Time) error {
	if v.Height != s.height && v.Height != s.height+1 {
		return nil
	}
	if v.Type != types.VotePrevote && v.Type != types.VotePrecommit {
		return errors.New("未知的投票类型")
	}
	if v.Height == s.height {
		if v.Round > s.round+maxRoundAhead {
			return errors.New("投票的轮次超前太多")
		}
		// 已经有这张票了，不必再验一次签名。落后的节点会反复重发它的票，
		// 这正是要给它补发的信号。提议附带的证明不是：那是提议者发来的旧票。
		if rs := s.rounds[v.Round]; rs != nil && rs.set(v.Type).has(v) {
			if !proof {
				s.help(v, now)
			}
			return nil
		}
	}
	if err := s.vals.VerifyVote(s.cfg.ChainID, v); err != nil {
		return err
	}
	if v.Height == s.height+1 {
		s.buffer(futureMsg{from: v.Validator, vote: v})
		return nil
	}
	s.addVote(v, proof)
	if !proof {
		s.help(v, now)
	}
	return nil
}

// help 在看到别的验证者还停在更早的一轮时，把它可能缺的票转发过去：
//
//   - 本节点手里那一轮的全部预投票和预提交，不只是自己投的。一张票可能只到了
//     本节点，投它的验证者随后离线；本节点靠它凑够了数、进了后面的轮次，
//     停在那一轮的节点却还差这一张。
//   - 本节点上一轮结束的依据，也就是上一轮的预提交。落后的节点看到超过三分之一
//     的投票权已经在那一轮，会跳过去，再凭这些预提交进入本节点所在的这一轮。
//     本节点跳过了中间几轮、手里没有那几轮的票时，靠的是这一条。
//
// 每张票都带着投票者的签名，收到的节点逐张验证，转发的节点动不了手脚。
//
// 转发的量要有个限度：一轮有两倍于验证者个数的票，人人都转发的话，一次就是
// 验证者个数平方那么多条消息，每条又要被每个节点验一次签名。所以：
//
//   - 只有“看上去停在那一轮”的验证者的票才算信号：见过它在更靠后的轮次里发过
//     消息，这张票就只是迟到的，或者是别人转发来的，不必理会。
//   - 对停在同一轮的节点，每个重发间隔至多动作一次。自己在那一轮的票每次都补发；
//     别人的票轮着转发，每次大约 relayFanout 个节点，见 relayTurn。
//   - 上一轮的预提交不论为哪一轮补发，每个重发间隔至多转发一次。
func (s *State) help(v *types.Vote, now time.Time) {
	me, ok := s.me()
	if !ok || v.Validator == me || v.Round >= s.round || s.seenAfter(v.Validator, v.Round) {
		return
	}
	rs := s.rounds[v.Round]
	if rs == nil {
		return
	}
	if !rs.lastHelp.IsZero() && now.Sub(rs.lastHelp) < s.cfg.Rebroadcast {
		return
	}
	rs.lastHelp = now
	rs.helps++
	s.resendVotes(v.Round)
	if !s.relayTurn(me, rs.helps) {
		return
	}
	for _, set := range []*voteSet{rs.prevotes, rs.precommits} {
		for _, held := range set.all() {
			if held.Validator != me {
				s.emit(SendVote{Vote: held})
			}
		}
	}
	if prev := s.round - 1; prev != v.Round && (s.lastJump.IsZero() || now.Sub(s.lastJump) >= s.cfg.Rebroadcast) {
		if prs := s.rounds[prev]; prs != nil && s.vals.HasQuorum(prs.precommits.total) {
			s.lastJump = now
			for _, held := range prs.precommits.all() {
				s.emit(SendVote{Vote: held})
			}
		}
	}
}

// seenAfter 报告是否见过一个验证者在比 round 更靠后的轮次里发过消息。
func (s *State) seenAfter(addr types.Address, round uint32) bool {
	for r, rs := range s.rounds {
		if r > round && rs.senders[addr] {
			return true
		}
	}
	return false
}

// relayFanout 是每个重发间隔里大约有几个节点转发别人的票。
const relayFanout = 4

// relayTurn 报告第 n 次为某一轮补发时，轮不轮得到本节点转发别人的票。
//
// 验证者不超过 relayFanout 个时每次都转发。再多就分成若干组轮流，组数是验证者
// 个数除以 relayFanout（向上取整），本节点按自己在验证者集合里的位置错开：
// 每个间隔大约 relayFanout 个节点在转发，每个节点隔“组数”次轮到一回。
// 只到了某一个节点的票因此最多晚“组数减一”个重发间隔才被转发出去。
func (s *State) relayTurn(me types.Address, n int) bool {
	vals := s.vals.Validators()
	groups := (len(vals) + relayFanout - 1) / relayFanout
	if groups <= 1 {
		return true
	}
	for i, v := range vals {
		if v.Operator == me {
			return (i+n)%groups == 0
		}
	}
	return false
}

func (s *State) resendVotes(round uint32) {
	me, ok := s.me()
	if !ok {
		return
	}
	rs := s.rounds[round]
	if rs == nil {
		return
	}
	for _, set := range []*voteSet{rs.prevotes, rs.precommits} {
		if v := set.byVal[me]; v != nil {
			s.emit(SendVote{Vote: v})
		}
	}
}

// resendOwn 重发自己在某一轮的提议和投票。
func (s *State) resendOwn(round uint32) {
	me, ok := s.me()
	if !ok {
		return
	}
	rs := s.rounds[round]
	if rs != nil && rs.proposal != nil && rs.proposal.Proposer == me {
		if e := s.blocks[rs.proposal.BlockID]; e != nil && e.block != nil {
			s.emit(SendProposal{Proposal: rs.proposal, Block: e.block, POL: s.pol(rs.proposal)})
		}
	}
	s.resendVotes(round)
}

// rebroadcast 在一段时间没有进展时重发自己在当前轮的消息，并重新索要还没取到的区块。
// 广播网络不保证送达：分区恢复之后，分区期间发出的消息不会自动补上。
func (s *State) rebroadcast(now time.Time) {
	if now.Sub(s.lastProgress) < s.cfg.Rebroadcast {
		return
	}
	s.resendOwn(s.round)
	ids := make([]codec.Hash, 0, len(s.wanted))
	for id := range s.wanted {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return bytes.Compare(ids[i][:], ids[j][:]) < 0 })
	for _, id := range ids {
		s.emit(WantBlock{Height: s.height, BlockID: id, Holders: s.holders(id)})
	}
}

// HandleTimeout 处理到期的定时器。
func (s *State) HandleTimeout(t Timer, now time.Time) []Output {
	if s.err != nil || t.Height != s.height {
		return nil
	}
	switch t.Kind {
	case TimerNewHeight:
		if s.step == StepNewHeight {
			s.startRound(0, now)
		}
	case TimerPropose:
		// 论文第 57 行：这一轮没等到提议。
		if t.Round == s.round && s.step == StepPropose {
			s.vote(types.VotePrevote, codec.Hash{}, nil)
			s.setStep(StepPrevote, now)
		}
	case TimerPrevote:
		// 第 61 行：预投票过了三分之二，但没有集中到一个区块上。
		if t.Round == s.round && s.step == StepPrevote {
			s.vote(types.VotePrecommit, codec.Hash{}, nil)
			s.setStep(StepPrecommit, now)
		}
	case TimerPrecommit:
		// 第 65 行：预提交过了三分之二，但这一轮没有确认区块。
		if t.Round == s.round {
			s.endRound(now)
		}
	case TimerRebroadcast:
		s.rebroadcast(now)
		s.emit(StartTimer{Timer: t, After: s.cfg.Rebroadcast})
	}
	s.advance(now)
	return s.take()
}

// endRound 结束没有确认区块的当前轮，进入下一轮。
//
// 进入下一轮之前，先把让这一轮结束的预提交写进签名记录。本节点进了下一轮、
// 在那里签过消息之后就不再回头；重启后内存里别人的票都没了，磁盘上的这一份
// 是它向还停在这一轮的节点说明“这一轮已经结束”的唯一依据。写不进去就停下：
// 带着说不清来由的轮次继续走，可能让全网停在两个轮次上谁也等不到谁。
func (s *State) endRound(now time.Time) {
	if s.signer != nil {
		precommits := s.roundState(s.round).precommits.all()
		err := s.sign(func() error { return s.signer.SaveRoundEnd(s.height, s.round, precommits) })
		if err != nil {
			s.fail(fmt.Errorf("高度 %d 第 %d 轮结束的依据没能写进签名记录: %w", s.height, s.round, err))
			return
		}
	}
	s.startRound(s.round+1, now)
}

// HandleCommit 处理从别的节点取回的已确认区块和它的提交证书。
// 落后的节点靠它追上来，不必重新经历那个高度的投票。
func (s *State) HandleCommit(b *types.Block, c *types.Commit, now time.Time) ([]Output, error) {
	if s.err != nil {
		return nil, s.err
	}
	if b.Header.Height != s.height {
		return nil, nil
	}
	if err := s.vals.VerifyCommit(s.cfg.ChainID, c, s.height, b.Header.ID()); err != nil {
		return nil, err
	}
	if err := s.app.CommitBlock(b, c); err != nil {
		return nil, err
	}
	s.emit(Decided{Block: b, Commit: c})
	s.enterHeight(now, s.heightStart)
	s.advance(now)
	return s.take(), s.err
}

// advance 反复检查各条规则，直到没有哪一条还能触发。
func (s *State) advance(now time.Time) {
	for s.err == nil && s.stepOnce(now) {
	}
}

func (s *State) sortedRounds() []uint32 {
	rounds := make([]uint32, 0, len(s.rounds))
	for r := range s.rounds {
		rounds = append(rounds, r)
	}
	sort.Slice(rounds, func(i, j int) bool { return rounds[i] < rounds[j] })
	return rounds
}

// stepOnce 触发至多一条规则，返回是否有状态变化。
func (s *State) stepOnce(now time.Time) bool {
	// 第 49 行：任何一轮里，同一个区块的预提交超过三分之二，就确认它。
	for _, r := range s.sortedRounds() {
		id, ok := s.rounds[r].precommits.quorum(s.vals)
		if !ok || id.IsZero() {
			continue
		}
		e := s.blocks[id]
		if e == nil || e.block == nil {
			s.want(id)
			continue
		}
		if !s.valid(e) {
			// 校验没有通过不一定是区块的问题：读状态时磁盘出了一次错，同一个区块
			// 再校验就能通过。预投票和预提交照记下的结论办，最多是这一轮投了空票。
			// 这里不一样：超过三分之二的投票权已经为它预提交，别的节点会确认它，
			// 本节点凭一次可能已经过时的结论停下，就再也跟不上了。所以停下之前
			// 再校验一次，只这一次。
			first := e.err
			if err := s.app.CheckBlock(e.block); err != nil {
				// 作恶的投票权不到三分之一时不会发生。发生了说明本节点的状态
				// 与多数节点不一致，继续运行没有意义。
				reason := fmt.Errorf("高度 %d 的区块 %s 得到了足够的预提交，但本节点校验不通过: %w", s.height, id.Short(), err)
				if first != nil && first.Error() != err.Error() {
					reason = fmt.Errorf("%w（先前一次校验的原因是：%v）", reason, first)
				}
				s.fail(reason)
				return false
			}
			e.valid, e.err = true, nil
			s.emit(Rechecked{Height: s.height, Round: r, BlockID: id, Err: first})
		}
		s.decide(r, e.block, now)
		return s.err == nil
	}

	// 第 55 行：超过三分之一的投票权已经在更靠后的一轮，跟过去。
	if r, ok := s.skipTarget(); ok {
		s.startRound(r, now)
		return true
	}

	rs := s.roundState(s.round)

	if s.step == StepNewHeight {
		// 还没到本高度的开始时刻，但第 0 轮的提议已经到了：直接开始，
		// 让出块节奏跟着提议者走。
		if rs.proposal != nil {
			s.startRound(0, now)
			return true
		}
		return false
	}

	// 第 22 行和第 28 行：收到这一轮的提议，决定预投票投给它还是投空票。
	if s.step == StepPropose && rs.proposal != nil {
		p := rs.proposal
		if e := s.blocks[p.BlockID]; e != nil && e.block != nil {
			ready, unlocked := false, false
			if p.ValidRound == types.NoValidRound {
				ready = true
				unlocked = s.lockedRound == -1 || s.lockedID == p.BlockID
			} else if vr := s.rounds[uint32(p.ValidRound)]; vr != nil && s.vals.HasQuorum(vr.prevotes.power[p.BlockID]) {
				// 提议者说这个区块在第 ValidRound 轮得到过足够的预投票，
				// 本节点也确实看到了。锁在更早轮次上的节点可以解锁。
				ready = true
				unlocked = s.lockedRound <= p.ValidRound || s.lockedID == p.BlockID
			}
			if ready {
				id := codec.Hash{}
				if !s.timely(e.block, now) {
					// 换轮也治不好的事，要让运维的人看得见原因。
					s.emit(FutureBlock{
						Height: s.height, Round: s.round, Proposer: p.Proposer,
						Ahead: time.Duration(e.block.Header.TimeMs-now.UnixMilli()) * time.Millisecond,
						Limit: s.cfg.MaxClockDrift,
					})
				} else if unlocked && s.valid(e) {
					id = p.BlockID
				}
				s.vote(types.VotePrevote, id, nil)
				s.setStep(StepPrevote, now)
				return true
			}
		}
	}

	// 第 34 行：预投票过了三分之二，再等一会儿看能否集中到一个区块上。
	if s.step == StepPrevote && !rs.prevoteTimer && s.vals.HasQuorum(rs.prevotes.total) {
		rs.prevoteTimer = true
		s.emit(StartTimer{
			Timer: Timer{Height: s.height, Round: s.round, Kind: TimerPrevote},
			After: scaled(s.cfg.TimeoutPrevote, s.cfg.TimeoutPrevoteDelta, s.round),
		})
		return true
	}

	// 第 36 行：这一轮里一个区块的预投票超过三分之二。锁定它并预提交。
	if s.step >= StepPrevote && !rs.polDone {
		if id, ok := rs.prevotes.quorum(s.vals); ok && !id.IsZero() {
			e := s.blocks[id]
			if e == nil || e.block == nil {
				s.want(id)
			} else if s.valid(e) {
				rs.polDone = true
				if s.step == StepPrevote {
					// 预提交签出来了才算锁上。正文和这些预投票与预提交一起落盘，
					// 重启后锁、正文和证明要么都在，要么都不在。
					lock := &Lock{Round: s.round, Block: e.block, Prevotes: rs.prevotes.votesFor(id)}
					if s.vote(types.VotePrecommit, id, lock) && int32(s.round) >= s.lockedRound {
						s.lockedRound, s.lockedID = int32(s.round), id
					}
					s.setStep(StepPrecommit, now)
				}
				if int32(s.round) >= s.validRound {
					s.validRound, s.validID = int32(s.round), id
				}
				return true
			}
		}
	}

	// 第 44 行：这一轮的空票超过三分之二，预提交空票。
	if s.step == StepPrevote {
		if id, ok := rs.prevotes.quorum(s.vals); ok && id.IsZero() {
			s.vote(types.VotePrecommit, codec.Hash{}, nil)
			s.setStep(StepPrecommit, now)
			return true
		}
	}

	// 第 47 行：预提交过了三分之二，再等一会儿，然后进入下一轮。
	if !rs.precommitTimer && s.vals.HasQuorum(rs.precommits.total) {
		rs.precommitTimer = true
		s.emit(StartTimer{
			Timer: Timer{Height: s.height, Round: s.round, Kind: TimerPrecommit},
			After: scaled(s.cfg.TimeoutPrecommit, s.cfg.TimeoutPrecommitDelta, s.round),
		})
		return true
	}
	return false
}

// skipTarget 返回应当跳去的轮次：比当前轮靠后、且已有超过三分之一投票权在其中
// 发过消息的最大的一轮。
func (s *State) skipTarget() (uint32, bool) {
	var best uint32
	found := false
	for r, rs := range s.rounds {
		if r <= s.round || (found && r <= best) {
			continue
		}
		var power uint64
		for addr := range rs.senders {
			power += s.vals.Power(addr)
		}
		if s.vals.HasOneThird(power) {
			best, found = r, true
		}
	}
	return best, found
}

// decide 用第 round 轮的预提交组成证书，把区块提交到链上，然后进入下一个高度。
func (s *State) decide(round uint32, b *types.Block, now time.Time) {
	id := b.Header.ID()
	commit, err := types.NewCommit(s.rounds[round].precommits.votesFor(id))
	if err != nil {
		s.fail(err)
		return
	}
	if err := s.app.CommitBlock(b, commit); err != nil {
		s.fail(fmt.Errorf("提交高度 %d 的区块失败: %w", s.height, err))
		return
	}
	s.emit(Decided{Block: b, Commit: commit})
	s.enterHeight(now, s.heightStart)
}
