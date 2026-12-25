// Package engine 把共识状态机接到真实的链、时钟和网络上。
//
// 共识核心（internal/consensus）是纯状态机：不读时钟、不起协程、不碰网络。
// 本包是它外面的那一层：一个事件循环串行地把收到的消息和到期的定时器喂给
// 状态机，再把状态机的输出变成广播、定时器和取块请求。
//
// 只有一个验证者时不需要网络，状态机靠自己的票就能确认区块；单节点模式
// 就是这样运行的，没有另一套出块逻辑。
package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/types"
)

// Network 是引擎对网络层的全部要求。这些方法都不能阻塞。
type Network interface {
	// SendProposal 广播本节点的提议。区块正文不随提议广播，由对方来取。
	SendProposal(p *types.Proposal, pol []*types.Vote)
	// SendVote 广播一张投票：本节点自己的，或者转发别的验证者的。
	SendVote(v *types.Vote)
	// FetchBlock 向其他节点索取一个候选区块的正文，取到后交给 DeliverBlock。
	// holders 是已知持有它的验证者。
	FetchBlock(height uint64, id codec.Hash, holders []types.Address)
	// Committed 在本节点提交一个区块之后调用。
	Committed(height uint64)
}

// nopNetwork 用于单节点模式。
type nopNetwork struct{}

func (nopNetwork) SendProposal(*types.Proposal, []*types.Vote)    {}
func (nopNetwork) SendVote(*types.Vote)                           {}
func (nopNetwork) FetchBlock(uint64, codec.Hash, []types.Address) {}
func (nopNetwork) Committed(uint64)                               {}

// chainApp 让链满足 consensus.App。
type chainApp struct{ c *chain.Chain }

func (a chainApp) Head() (uint64, codec.Hash) {
	h := a.c.Head()
	return h.Height, h.BlockID
}
func (a chainApp) BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error) {
	return a.c.BuildBlock(proposer, nowMs)
}
func (a chainApp) CheckBlock(b *types.Block) error { return a.c.CheckBlock(b) }
func (a chainApp) CommitBlock(b *types.Block, c *types.Commit) error {
	return a.c.CommitBlock(b, c)
}

// event 是送进事件循环的一件事。
type event struct {
	proposal *types.Proposal
	pol      []*types.Vote
	vote     *types.Vote
	block    *types.Block
	commit   *types.Commit // 与 block 一起出现时表示一个已确认的区块
	timer    *consensus.Timer
	reply    chan error
}

// maxQueue 是事件队列的长度。队列满时新到的广播消息被丢弃：
// 广播本来就不保证送达，共识靠重发补上。
const maxQueue = 4096

// Engine 驱动一个节点的共识。
type Engine struct {
	chain  *chain.Chain
	signer consensus.Signer
	net    Network
	cfg    consensus.Config
	log    *slog.Logger

	events chan event
	done   chan struct{}
	once   sync.Once

	core *consensus.State // 只在事件循环里访问

	mu    sync.RWMutex
	cands map[codec.Hash]*types.Block // 当前高度上可以提供给别的节点的候选区块

	snap atomic.Pointer[consensus.Snapshot]
	// heightStart 是上一个区块确认的时刻，只在事件循环里读写。
	heightStart time.Time
	dropped     atomic.Uint64
}

// New 创建引擎。signer 为 nil 时节点只跟随，不参与投票。net 为 nil 时不联网。
func New(c *chain.Chain, signer consensus.Signer, net Network, cfg consensus.Config, log *slog.Logger) *Engine {
	if net == nil {
		net = nopNetwork{}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{
		chain: c, signer: signer, net: net, cfg: cfg, log: log,
		events: make(chan event, maxQueue),
		done:   make(chan struct{}),
		cands:  map[codec.Hash]*types.Block{},
	}
}

// SetNetwork 在启动之前接上网络层。网络层和引擎互相引用，所以分两步。
func (e *Engine) SetNetwork(net Network) { e.net = net }

// offer 把一条广播消息放进队列，队列满时丢弃。
func (e *Engine) offer(ev event) {
	select {
	case e.events <- ev:
	default:
		e.dropped.Add(1)
	}
}

// DeliverProposal 交给引擎一份收到的提议。
func (e *Engine) DeliverProposal(p *types.Proposal, pol []*types.Vote) {
	e.offer(event{proposal: p, pol: pol})
}

// DeliverVote 交给引擎一张收到的投票。
func (e *Engine) DeliverVote(v *types.Vote) { e.offer(event{vote: v}) }

// DeliverBlock 交给引擎一个取回的候选区块正文。
func (e *Engine) DeliverBlock(b *types.Block) {
	select {
	case e.events <- event{block: b}:
	case <-e.done:
	}
}

// ErrStopped 表示引擎已经停止。
var ErrStopped = errors.New("引擎已停止")

// DeliverCommitted 交给引擎一个从别的节点取回的已确认区块和它的提交证书，
// 等它处理完再返回。区块不是本节点正在等的那个高度时什么也不做。
func (e *Engine) DeliverCommitted(b *types.Block, c *types.Commit) error {
	reply := make(chan error, 1)
	select {
	case e.events <- event{block: b, commit: c, reply: reply}:
	case <-e.done:
		return ErrStopped
	}
	select {
	case err := <-reply:
		return err
	case <-e.done:
		return ErrStopped
	}
}

// Candidate 返回当前高度上本节点持有的一个候选区块，没有时返回 nil。
func (e *Engine) Candidate(id codec.Hash) *types.Block {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cands[id]
}

// Snapshot 返回共识状态的摘要。引擎尚未启动时返回 nil。
func (e *Engine) Snapshot() *consensus.Snapshot { return e.snap.Load() }

// IsValidator 报告本节点是否参与投票。
func (e *Engine) IsValidator() bool {
	if e.signer == nil {
		return false
	}
	_, ok := e.chain.Validators().Get(e.signer.Address())
	return ok
}

// Run 运行事件循环，直到 ctx 取消或状态机遇到无法继续的错误。
func (e *Engine) Run(ctx context.Context) error {
	defer e.once.Do(func() { close(e.done) })
	core, outs, err := consensus.New(e.cfg, e.chain.Validators(), chainApp{e.chain}, e.signer, time.Now())
	if err != nil {
		return err
	}
	e.core = core
	e.heightStart = time.Now()
	e.execute(outs)
	e.publish()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-e.events:
			e.handle(ev)
			if err := core.Err(); err != nil {
				return err
			}
			e.publish()
		}
	}
}

func (e *Engine) publish() {
	snap := e.core.Snapshot()
	e.snap.Store(&snap)
}

func (e *Engine) handle(ev event) {
	now := time.Now()
	var outs []consensus.Output
	var err error
	prev := e.snap.Load()
	defer func() {
		// 进入第 0 轮以外的轮次说明上一轮没有确认区块，记下来便于事后排查。
		if cur := e.core.Snapshot(); prev != nil && cur.Round > 0 && (cur.Height != prev.Height || cur.Round != prev.Round) {
			e.log.Info("换轮", "height", cur.Height, "round", cur.Round, "proposer", cur.Proposer.Short(),
				"waited_ms", time.Since(e.heightStart).Milliseconds())
		}
		if spent := time.Since(now); spent > slowEvent {
			e.log.Warn("处理一个共识事件用了很久", "kind", ev.kind(), "ms", spent.Milliseconds())
		}
	}()
	switch {
	case ev.timer != nil:
		outs = e.core.HandleTimeout(*ev.timer, now)
	case ev.proposal != nil:
		outs, err = e.core.HandleProposal(ev.proposal, ev.pol, now)
	case ev.vote != nil:
		outs, err = e.core.HandleVote(ev.vote, now)
	case ev.block != nil && ev.commit != nil:
		outs, err = e.core.HandleCommit(ev.block, ev.commit, now)
	case ev.block != nil:
		id := ev.block.Header.ID()
		outs, err = e.core.HandleBlock(ev.block, now)
		if b := e.core.Block(id); b != nil {
			e.remember(b)
		}
	}
	if err != nil && e.core.Err() == nil {
		e.log.Debug("丢弃无效的共识消息", "err", err)
	}
	if ev.reply != nil {
		ev.reply <- err
	}
	e.execute(outs)
}

// slowEvent 是处理单个共识事件的耗时警戒线。事件是逐个处理的，一个事件慢了，
// 后面的投票和超时都要等。
const slowEvent = 500 * time.Millisecond

func (ev *event) kind() string {
	switch {
	case ev.timer != nil:
		return "超时"
	case ev.proposal != nil:
		return "提议"
	case ev.vote != nil:
		return "投票"
	case ev.block != nil && ev.commit != nil:
		return "已确认的区块"
	case ev.block != nil:
		return "区块正文"
	}
	return "未知"
}

func (e *Engine) remember(b *types.Block) {
	e.mu.Lock()
	e.cands[b.Header.ID()] = b
	e.mu.Unlock()
}

// execute 执行状态机的输出。
func (e *Engine) execute(outs []consensus.Output) {
	for _, out := range outs {
		switch o := out.(type) {
		case consensus.SendProposal:
			e.remember(o.Block)
			e.net.SendProposal(o.Proposal, o.POL)
		case consensus.SendVote:
			e.net.SendVote(o.Vote)
		case consensus.StartTimer:
			timer := o.Timer
			time.AfterFunc(o.After, func() {
				select {
				case e.events <- event{timer: &timer}:
				case <-e.done:
				}
			})
		case consensus.Decided:
			e.mu.Lock()
			e.cands = map[codec.Hash]*types.Block{}
			e.mu.Unlock()
			h := &o.Block.Header
			e.log.Info("出块",
				"height", h.Height,
				"round", o.Commit.Round,
				"txs", len(o.Block.Txs),
				"bytes", o.Block.TxBytes(),
				"id", h.ID().Short(),
				"state", h.StateRoot.Short(),
				"proposer", h.Proposer.Short(),
				"signers", len(o.Commit.Sigs))
			e.heightStart = time.Now()
			e.net.Committed(h.Height)
		case consensus.HaveBlock:
			e.remember(o.Block)
		case consensus.WantBlock:
			e.net.FetchBlock(o.Height, o.BlockID, o.Holders)
		case consensus.Misbehavior:
			e.log.Warn("验证者在同一位置发出了矛盾的消息",
				"validator", o.Validator.Short(), "height", o.Height, "round", o.Round,
				"kind", o.Kind, "first", o.First.Short(), "second", o.Second.Short())
		case consensus.FutureBlock:
			e.log.Warn("提议的区块时间戳比本机时钟超前太多，投了空票；请核对提议者和本机的时钟",
				"height", o.Height, "round", o.Round, "proposer", o.Proposer.Short(),
				"ahead", o.Ahead.Round(time.Second).String(), "limit", o.Limit.String())
		case consensus.Rechecked:
			e.log.Warn("区块先前在本节点校验没有通过，得到足够的预提交后重新校验通过，已照常确认；先前的原因见 err",
				"height", o.Height, "round", o.Round, "id", o.BlockID.Short(), "err", o.Err)
		}
	}
}
