package consensus_test

// 本文件是共识测试用的内存仿真网络。
//
// 每个节点是一个真实的状态机，配真实的 ML-DSA-65 密钥和签名记录。
// 网络、时钟和磁盘是假的：消息按可配置的延迟、丢包率和分区规则投递，
// 时间是虚拟的，只在事件之间跳动。同一个随机种子总是得到同一次运行。
//
// 仿真全程检查两条性质，任何一条被破坏都立刻让测试失败：
//   - 一致性：同一高度，任何两个诚实节点确认的区块相同。
//   - 不双投：诚实节点在同一高度、同一轮、同一阶段不签出两份不同的内容，
//     包括崩溃重启前后。

import (
	"bytes"
	"container/heap"
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/privval"
	"eondeed/internal/types"
)

const simChainID = "rwa-sim-1"

// fakeApp 是一条只有区块头和提交证书的最小链，用来代替真实的链。
type fakeApp struct {
	name    string
	vals    *types.ValidatorSet
	genesis codec.Hash
	blocks  []*types.Block
	commits []*types.Commit
	seq     int
	// reject 不为空时，它返回 true 的区块被判为无效。
	reject func(b *types.Block) bool
}

func (a *fakeApp) Head() (uint64, codec.Hash) {
	if len(a.blocks) == 0 {
		return 0, a.genesis
	}
	last := a.blocks[len(a.blocks)-1]
	return last.Header.Height, last.Header.ID()
}

func (a *fakeApp) headTime() int64 {
	if len(a.blocks) == 0 {
		return 0
	}
	return a.blocks[len(a.blocks)-1].Header.TimeMs
}

func (a *fakeApp) BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error) {
	h, id := a.Head()
	var lastCommit []byte
	if h > 0 {
		lastCommit = a.commits[h-1].Encode()
	}
	a.seq++
	txs := [][]byte{[]byte(fmt.Sprintf("%s/%d/%d", a.name, h+1, a.seq))}
	if nowMs <= a.headTime() {
		nowMs = a.headTime() + 1
	}
	return &types.Block{
		Header: types.Header{
			Version: types.BlockVersion, ChainID: simChainID, Height: h + 1, TimeMs: nowMs,
			PrevHash: id, TxRoot: types.TxRoot(txs),
			ValidatorsHash: a.vals.Hash(), NextValidatorsHash: a.vals.Hash(),
			LastCommitHash: types.CommitHash(lastCommit), Proposer: proposer,
		},
		Txs:        txs,
		LastCommit: lastCommit,
	}, nil
}

func (a *fakeApp) CheckBlock(b *types.Block) error {
	h, id := a.Head()
	hd := &b.Header
	switch {
	case hd.ChainID != simChainID:
		return errors.New("链 ID 不符")
	case hd.Height != h+1:
		return errors.New("高度不连续")
	case hd.PrevHash != id:
		return errors.New("前块哈希不符")
	case hd.TimeMs <= a.headTime():
		return errors.New("时间戳没有递增")
	case types.TxRoot(b.Txs) != hd.TxRoot:
		return errors.New("交易根不符")
	case types.CommitHash(b.LastCommit) != hd.LastCommitHash:
		return errors.New("证书哈希不符")
	}
	if _, ok := a.vals.Get(hd.Proposer); !ok {
		return errors.New("提议者不是验证者")
	}
	if h == 0 {
		if len(b.LastCommit) != 0 {
			return errors.New("第 1 块不应带证书")
		}
	} else {
		lc, err := types.DecodeCommit(b.LastCommit)
		if err != nil {
			return err
		}
		if err := a.vals.VerifyCommit(simChainID, lc, h, id); err != nil {
			return err
		}
	}
	if a.reject != nil && a.reject(b) {
		return errors.New("测试指定为无效")
	}
	return nil
}

func (a *fakeApp) CommitBlock(b *types.Block, c *types.Commit) error {
	if err := a.vals.VerifyCommit(simChainID, c, b.Header.Height, b.Header.ID()); err != nil {
		return err
	}
	if err := a.CheckBlock(b); err != nil {
		return err
	}
	a.blocks = append(a.blocks, b)
	a.commits = append(a.commits, c)
	return nil
}

// simNode 是仿真里的一个节点。
type simNode struct {
	idx     int
	addr    types.Address
	key     *crypto.Signer
	app     *fakeApp
	journal *privval.MemJournal
	core    *consensus.State
	alive   bool
	// epoch 每次重启加一，重启之前设的定时器因此作废。
	epoch int
	// held 是本节点能提供给别人的候选区块正文。
	held map[codec.Hash]*types.Block
	// volatile 为 true 时，重启会丢掉签名记录。用来确认检查确实能发现问题。
	volatile bool
	// byzantine 为 true 时，节点对不同的对象发出互相矛盾的提议和投票。
	byzantine bool
}

type simEvent struct {
	at  time.Time
	seq uint64
	fn  func()
}

type eventHeap []*simEvent

func (h eventHeap) Len() int { return len(h) }
func (h eventHeap) Less(i, j int) bool {
	if !h[i].at.Equal(h[j].at) {
		return h[i].at.Before(h[j].at)
	}
	return h[i].seq < h[j].seq
}
func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *eventHeap) Push(x any)   { *h = append(*h, x.(*simEvent)) }
func (h *eventHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	*h = old[:len(old)-1]
	return e
}

// signKey 标识一个签名位置。
type signKey struct {
	val    types.Address
	height uint64
	round  uint32
	kind   string
}

// 仿真里在网络上传递的三种消息。
type (
	proposalMsg struct {
		p   *types.Proposal
		pol []*types.Vote
	}
	voteMsg  struct{ v *types.Vote }
	blockMsg struct{ b *types.Block }
)

type sim struct {
	t     *testing.T
	rng   *rand.Rand
	cfg   consensus.Config
	vals  *types.ValidatorSet
	nodes []*simNode
	now   time.Time
	seq   uint64
	queue eventHeap

	// 网络模型。
	minDelay, maxDelay time.Duration
	dropRate           float64
	group              []int // 分区：组号不同的节点互相不通
	// filter 返回 false 时这条消息不投递。
	filter func(from, to int, msg any) bool

	// 记录与检查。
	signed       map[signKey]codec.Hash
	decided      map[uint64]map[int]codec.Hash
	commitRound  map[uint64]uint32
	misbehaviors int
	// relayed 是各节点转发别的验证者的票的次数。
	relayed int
	// futureBlocks 是各节点报告“提议的时间戳超前太多”的次数。
	futureBlocks int
	// rechecked 是各节点报告“先前校验没有通过的区块重新校验通过了”的次数。
	rechecked int
	// onSigned 在节点每签出一条消息时调用，测试用它来在特定时刻制造故障。
	onSigned func(n *simNode, k signKey, id codec.Hash)
	// tolerateEquivocation 为 true 时，发现双投只记数，不让测试失败。
	tolerateEquivocation bool
	equivocations        int
	// byzProposal 和 byzVote 不为空时，代替作恶节点默认的随机行为。
	byzProposal func(n *simNode, o consensus.SendProposal)
	byzVote     func(n *simNode, v *types.Vote)
}

func simConfig() consensus.Config {
	return consensus.Config{
		ChainID:               simChainID,
		BlockInterval:         time.Second,
		TimeoutPropose:        time.Second,
		TimeoutProposeDelta:   500 * time.Millisecond,
		TimeoutPrevote:        500 * time.Millisecond,
		TimeoutPrevoteDelta:   250 * time.Millisecond,
		TimeoutPrecommit:      500 * time.Millisecond,
		TimeoutPrecommitDelta: 250 * time.Millisecond,
		Rebroadcast:           time.Second,
	}
}

// newSim 建立 n 个等权验证者的仿真网络，节点尚未启动。
func newSim(t *testing.T, n int, seed int64) *sim {
	t.Helper()
	s := &sim{
		t: t, rng: rand.New(rand.NewSource(seed)), cfg: simConfig(),
		now:      time.UnixMilli(1_700_000_000_000),
		minDelay: 5 * time.Millisecond, maxDelay: 40 * time.Millisecond,
		group:  make([]int, n),
		signed: map[signKey]codec.Hash{}, decided: map[uint64]map[int]codec.Hash{},
		commitRound: map[uint64]uint32{},
	}
	var vals []types.Validator
	for i := 0; i < n; i++ {
		// 密钥由种子算出，不用系统随机数：验证者的地址决定了提议的次序，
		// 密钥每次不同的话，同一个种子就复现不了同一次运行。
		keySeed := codec.Sum("test/validator-key", fmt.Appendf(nil, "%d/%d", seed, i))
		key, err := crypto.NewSigner(crypto.AlgMLDSA65, keySeed[:crypto.MLDSASeedSize])
		if err != nil {
			t.Fatal(err)
		}
		addr := types.Address(codec.Sum("test/validator", []byte{byte(i)}, key.Public()))
		vals = append(vals, types.Validator{Operator: addr, ConsensusPub: key.Public(), Power: 1})
		s.nodes = append(s.nodes, &simNode{idx: i, addr: addr, key: key, journal: privval.NewMemJournal()})
	}
	s.vals = types.NewValidatorSet(vals)
	genesis := codec.Sum("test/genesis", []byte(simChainID))
	for _, nd := range s.nodes {
		nd.app = &fakeApp{name: fmt.Sprintf("n%d", nd.idx), vals: s.vals, genesis: genesis}
	}
	// 落后的节点定期向能连上的节点要已确认的区块。
	for i := range s.nodes {
		s.scheduleSync(i)
	}
	return s
}

// byAddr 返回地址对应的节点。
func (s *sim) byAddr(addr types.Address) *simNode {
	for _, n := range s.nodes {
		if n.addr == addr {
			return n
		}
	}
	return nil
}

// proposer 返回某高度某轮的提议者节点。
func (s *sim) proposer(height uint64, round uint32) *simNode {
	return s.byAddr(s.vals.Proposer(height, round))
}

func (s *sim) at(after time.Duration, fn func()) {
	s.seq++
	heap.Push(&s.queue, &simEvent{at: s.now.Add(after), seq: s.seq, fn: fn})
}

func (s *sim) delay() time.Duration {
	if s.maxDelay <= s.minDelay {
		return s.minDelay
	}
	return s.minDelay + time.Duration(s.rng.Int63n(int64(s.maxDelay-s.minDelay)))
}

func (s *sim) connected(a, b int) bool { return s.group[a] == s.group[b] }

// start 启动（或重启）一个节点。
func (s *sim) start(i int) {
	n := s.nodes[i]
	if n.alive {
		s.t.Fatalf("节点 %d 已在运行", i)
	}
	if n.volatile {
		n.journal.Wipe()
	}
	pv, err := privval.New(simChainID, n.addr, n.key, n.journal)
	if err != nil {
		s.t.Fatal(err)
	}
	n.epoch++
	n.alive = true
	n.held = map[codec.Hash]*types.Block{}
	core, outs, err := consensus.New(s.cfg, s.vals, n.app, pv, s.now)
	if err != nil {
		s.t.Fatalf("节点 %d 启动失败: %v", i, err)
	}
	n.core = core
	s.exec(n, outs)
}

func (s *sim) startAll() {
	for i := range s.nodes {
		s.start(i)
	}
}

// crash 让节点立刻停下：内存里的状态全部丢失，链和签名记录留在“磁盘”上。
func (s *sim) crash(i int) {
	n := s.nodes[i]
	n.alive = false
	n.epoch++
	n.core = nil
}

func (s *sim) partition(groups ...[]int) {
	for g, members := range groups {
		for _, i := range members {
			s.group[i] = g
		}
	}
}

func (s *sim) heal() {
	for i := range s.group {
		s.group[i] = 0
	}
}

// broadcast 把一条消息发给其他所有节点。
func (s *sim) broadcast(from int, msg any) {
	for to := range s.nodes {
		if to != from {
			s.sendTo(from, to, msg)
		}
	}
}

func (s *sim) sendTo(from, to int, msg any) {
	if !s.connected(from, to) {
		return
	}
	if s.filter != nil && !s.filter(from, to, msg) {
		return
	}
	if s.dropRate > 0 && s.rng.Float64() < s.dropRate {
		return
	}
	s.at(s.delay(), func() {
		n := s.nodes[to]
		if !n.alive || !s.connected(from, to) {
			return
		}
		s.deliver(n, msg)
	})
}

func (s *sim) deliver(n *simNode, msg any) {
	var outs []consensus.Output
	switch m := msg.(type) {
	case proposalMsg:
		outs, _ = n.core.HandleProposal(m.p, m.pol, s.now)
	case voteMsg:
		outs, _ = n.core.HandleVote(m.v, s.now)
	case blockMsg:
		n.held[m.b.Header.ID()] = m.b
		outs, _ = n.core.HandleBlock(m.b, s.now)
	}
	s.exec(n, outs)
}

// record 记下节点签出的一条消息，并检查它有没有在同一位置签过别的内容。
func (s *sim) record(n *simNode, k signKey, id codec.Hash) {
	if !n.byzantine {
		if old, ok := s.signed[k]; ok && old != id {
			s.equivocations++
			if !s.tolerateEquivocation {
				s.t.Fatalf("节点 %d 双投：高度 %d 第 %d 轮 %s，先签了 %s，又签了 %s",
					n.idx, k.height, k.round, k.kind, old.Short(), id.Short())
			}
		}
		s.signed[k] = id
	}
	if s.onSigned != nil {
		s.onSigned(n, k, id)
	}
}

// exec 执行状态机的输出。
func (s *sim) exec(n *simNode, outs []consensus.Output) {
	if n.core != nil {
		if err := n.core.Err(); err != nil {
			s.t.Fatalf("节点 %d 的状态机停止: %v", n.idx, err)
		}
	}
	epoch := n.epoch
	for _, out := range outs {
		if !n.alive || n.epoch != epoch {
			return // 执行输出的过程中节点被测试弄崩了
		}
		switch o := out.(type) {
		case consensus.SendProposal:
			n.held[o.Proposal.BlockID] = o.Block
			s.record(n, signKey{n.addr, o.Proposal.Height, o.Proposal.Round, "proposal"}, o.Proposal.BlockID)
			switch {
			case n.byzantine && s.byzProposal != nil:
				s.byzProposal(n, o)
			case n.byzantine:
				s.byzantineProposal(n, o)
			default:
				s.broadcast(n.idx, proposalMsg{o.Proposal, o.POL})
			}
		case consensus.SendVote:
			if o.Vote.Validator != n.addr {
				// 转发别的验证者的票：不是这个节点签的，不计入它签过的消息。
				s.relayed++
				s.broadcast(n.idx, voteMsg{o.Vote})
				break
			}
			s.record(n, signKey{n.addr, o.Vote.Height, o.Vote.Round, o.Vote.Type.String()}, o.Vote.BlockID)
			switch {
			case n.byzantine && s.byzVote != nil:
				s.byzVote(n, o.Vote)
			case n.byzantine:
				s.byzantineVote(n, o.Vote)
			default:
				s.broadcast(n.idx, voteMsg{o.Vote})
			}
		case consensus.StartTimer:
			timer := o.Timer
			s.at(o.After, func() {
				if n.alive && n.epoch == epoch {
					s.exec(n, n.core.HandleTimeout(timer, s.now))
				}
			})
		case consensus.Decided:
			s.onDecided(n, o)
		case consensus.HaveBlock:
			n.held[o.Block.Header.ID()] = o.Block
		case consensus.WantBlock:
			s.fetch(n, o.BlockID)
		case consensus.Misbehavior:
			s.misbehaviors++
		case consensus.FutureBlock:
			s.futureBlocks++
		case consensus.Rechecked:
			s.rechecked++
		}
	}
}

func (s *sim) onDecided(n *simNode, d consensus.Decided) {
	h, id := d.Block.Header.Height, d.Block.Header.ID()
	if s.decided[h] == nil {
		s.decided[h] = map[int]codec.Hash{}
	}
	for other, oid := range s.decided[h] {
		if oid != id && !s.nodes[other].byzantine && !n.byzantine {
			s.t.Fatalf("高度 %d 分叉：节点 %d 确认了 %s，节点 %d 确认了 %s", h, other, oid.Short(), n.idx, id.Short())
		}
	}
	s.decided[h][n.idx] = id
	if d.Commit.Round > s.commitRound[h] {
		s.commitRound[h] = d.Commit.Round
	}
}

// fetch 模拟向别的节点取区块正文：找一个连得上、活着、手里有这个区块的节点。
func (s *sim) fetch(n *simNode, id codec.Hash) {
	s.at(s.delay(), func() {
		for _, peer := range s.nodes {
			if peer.idx == n.idx || !peer.alive || !s.connected(n.idx, peer.idx) {
				continue
			}
			if b := peer.held[id]; b != nil {
				s.sendTo(peer.idx, n.idx, blockMsg{b})
				return
			}
		}
	})
}

// scheduleSync 让节点每隔一会儿看看有没有连得上的节点比自己高，有就取下一块。
func (s *sim) scheduleSync(i int) {
	s.at(300*time.Millisecond, func() {
		defer s.scheduleSync(i)
		n := s.nodes[i]
		if !n.alive {
			return
		}
		want := n.core.Height()
		for _, peer := range s.nodes {
			if peer.idx == i || !peer.alive || !s.connected(i, peer.idx) {
				continue
			}
			if h, _ := peer.app.Head(); h >= want {
				b, c := peer.app.blocks[want-1], peer.app.commits[want-1]
				s.at(s.delay(), func() {
					if !n.alive || !s.connected(i, peer.idx) {
						return
					}
					outs, _ := n.core.HandleCommit(b, c, s.now)
					s.exec(n, outs)
				})
				return
			}
		}
	})
}

// byzantineProposal 让作恶的提议者对不同的节点提议不同的区块。
func (s *sim) byzantineProposal(n *simNode, o consensus.SendProposal) {
	alt, err := n.app.BuildBlock(n.addr, s.now.UnixMilli())
	if err != nil {
		s.t.Fatal(err)
	}
	p2 := &types.Proposal{
		Height: o.Proposal.Height, Round: o.Proposal.Round, ValidRound: types.NoValidRound,
		BlockID: alt.Header.ID(), Proposer: n.addr,
	}
	if err := p2.Sign(simChainID, n.key); err != nil {
		s.t.Fatal(err)
	}
	n.held[alt.Header.ID()] = alt
	for to := range s.nodes {
		if to == n.idx {
			continue
		}
		if s.rng.Intn(2) == 0 {
			s.sendTo(n.idx, to, proposalMsg{o.Proposal, o.POL})
		} else {
			s.sendTo(n.idx, to, proposalMsg{p2, nil})
		}
	}
}

// byzantineVote 让作恶的节点对一部分节点投这张票，对另一部分投相反的票。
func (s *sim) byzantineVote(n *simNode, v *types.Vote) {
	other := &types.Vote{Type: v.Type, Height: v.Height, Round: v.Round, Validator: n.addr}
	if v.IsNil() {
		// 原本是空票：另一张投给它见过的一个区块。取 ID 最小的，保证同一个
		// 种子每次运行都一样。
		for id := range n.held {
			if other.BlockID.IsZero() || bytes.Compare(id[:], other.BlockID[:]) < 0 {
				other.BlockID = id
			}
		}
	}
	if err := other.Sign(simChainID, n.key); err != nil {
		s.t.Fatal(err)
	}
	for to := range s.nodes {
		if to == n.idx {
			continue
		}
		switch s.rng.Intn(3) {
		case 0:
			s.sendTo(n.idx, to, voteMsg{v})
		case 1:
			s.sendTo(n.idx, to, voteMsg{other})
		default:
			s.sendTo(n.idx, to, voteMsg{v})
			s.sendTo(n.idx, to, voteMsg{other})
		}
	}
}

// step 执行队列里最早的一个事件。
func (s *sim) step() {
	e := heap.Pop(&s.queue).(*simEvent)
	if e.at.After(s.now) {
		s.now = e.at
	}
	e.fn()
}

// runFor 让仿真前进一段虚拟时间。
func (s *sim) runFor(d time.Duration) {
	end := s.now.Add(d)
	for s.queue.Len() > 0 && !s.queue[0].at.After(end) {
		s.step()
	}
	s.now = end
}

// runUntil 让仿真前进到 cond 成立，最多 limit 这么久的虚拟时间。返回是否成立。
func (s *sim) runUntil(limit time.Duration, cond func() bool) bool {
	end := s.now.Add(limit)
	for !cond() {
		if s.queue.Len() == 0 || s.queue[0].at.After(end) {
			return false
		}
		s.step()
	}
	return true
}

// height 返回节点已确认的高度。
func (s *sim) height(i int) uint64 {
	h, _ := s.nodes[i].app.Head()
	return h
}

func (s *sim) maxHeight() uint64 {
	var m uint64
	for i := range s.nodes {
		if h := s.height(i); h > m {
			m = h
		}
	}
	return m
}

// allReached 报告 nodes（为空表示全部）是否都已确认到 height。
func (s *sim) allReached(height uint64, nodes ...int) func() bool {
	return func() bool {
		if len(nodes) == 0 {
			for i := range s.nodes {
				if s.height(i) < height {
					return false
				}
			}
			return true
		}
		for _, i := range nodes {
			if s.height(i) < height {
				return false
			}
		}
		return true
	}
}

// mustReach 要求指定节点在 limit 之内都确认到 height。
func (s *sim) mustReach(height uint64, limit time.Duration, nodes ...int) {
	s.t.Helper()
	if !s.runUntil(limit, s.allReached(height, nodes...)) {
		var hs []uint64
		for i := range s.nodes {
			hs = append(hs, s.height(i))
		}
		var snaps []string
		for _, n := range s.nodes {
			if n.alive {
				sn := n.core.Snapshot()
				snaps = append(snaps, fmt.Sprintf("节点%d: 高度 %d 轮 %d %s 预投票 %d 预提交 %d",
					n.idx, sn.Height, sn.Round, sn.Step, sn.PrevotePower, sn.PrecommitPower))
			} else {
				snaps = append(snaps, fmt.Sprintf("节点%d: 已停止", n.idx))
			}
		}
		s.t.Fatalf("%s 之内没有确认到高度 %d，各节点高度 %v\n%v", limit, height, hs, snaps)
	}
}

// checkChains 确认所有诚实节点的链在共同的高度范围内完全相同。
func (s *sim) checkChains() {
	s.t.Helper()
	for h := uint64(1); h <= s.maxHeight(); h++ {
		var ref codec.Hash
		for _, n := range s.nodes {
			if n.byzantine || uint64(len(n.app.blocks)) < h {
				continue
			}
			id := n.app.blocks[h-1].Header.ID()
			if ref.IsZero() {
				ref = id
			} else if id != ref {
				s.t.Fatalf("高度 %d：各节点链上的区块不同", h)
			}
		}
	}
}
