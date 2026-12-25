// Package consensus 是共识的核心：一个不碰网络、时钟和磁盘的状态机。
//
// 算法是 Tendermint（Buchman、Kwon、Milosevic，arXiv 1807.04938）的算法 1。
// 每个高度分若干轮，每轮三步：提议、预投票、预提交。一个区块在同一轮得到
// 严格超过三分之二投票权的预提交就被确认。作恶的投票权不到三分之一时，
// 两个诚实节点不会在同一高度确认不同的区块。
//
// 状态机的输入是提议、区块正文、投票、到期的定时器和已确认的区块，都由调用方
// 传进来，同时传入当前时刻。输出是要发出的消息、要设置的定时器和确认结果，
// 由调用方执行。所以同一串输入总是得到同一串输出，可以在内存里的仿真网络上
// 反复重放各种故障场景，再接到真实网络上。
//
// 与论文的几点差别：
//   - 提议只带区块 ID，正文另行传输。确认一个区块需要的是它的正文和足够的
//     预提交，不要求持有提议者的签名。
//   - 重新提议一个更早轮次里得到过足够预投票的区块时，提议附带那些预投票，
//     没收到它们的节点也能跟上。
//   - 提议的区块时间戳比本机时钟超前太多时预投空票，见 Config.MaxClockDrift。
//   - 论文假设消息终将送达，而且一个诚实节点收到的消息，别的诚实节点迟早也会
//     收到。广播网络不保证这两点，所以这里在长时间没有进展时重发自己的消息；
//     看到别的验证者停在更早的一轮时，把自己手里那一轮的全部投票（包括别人投的）
//     和上一轮结束的依据转发给它。只转发自己的票是不够的：一张票可能只到了
//     一个节点，投票的验证者随后离线，这个节点靠它进了下一轮，别的节点却永远
//     凑不够数。
//
// 论文没有讨论进程重启。这里的规则是：重启后的节点回到它签过消息的最靠后的
// 一轮，处在它在那一轮已经走到的阶段，锁是它最近一次对非空区块的预提交。
// 轮次从不后退，所以节点不会在更早的轮次里再签出任何消息；锁也从不后退到
// 更早的轮次。这样重启前后签出的全部消息，与一个从未重启、只是停顿了一阵的
// 节点签出的没有区别。
//
// 一轮没有确认区块而结束时，本节点把让它结束的那些预提交写进签名记录，再进入
// 下一轮。重启之后它在下一轮里，这些预提交是它能带别的节点跟上来的唯一依据。
package consensus

import (
	"errors"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/types"
)

// Step 是一轮之内的阶段。
type Step uint8

const (
	// StepNewHeight 表示上一块已确认，正在等本高度的开始时刻。
	StepNewHeight Step = iota
	// StepPropose 表示在等这一轮的提议。
	StepPropose
	// StepPrevote 表示已预投票，在等预投票的结果。
	StepPrevote
	// StepPrecommit 表示已预提交，在等预提交的结果。
	StepPrecommit
)

// String 返回阶段名称。
func (s Step) String() string {
	switch s {
	case StepNewHeight:
		return "new-height"
	case StepPropose:
		return "propose"
	case StepPrevote:
		return "prevote"
	case StepPrecommit:
		return "precommit"
	default:
		return "unknown"
	}
}

// Config 是共识的时间参数。它们只影响活性，不影响安全性，各节点可以不同。
type Config struct {
	ChainID string
	// BlockInterval 是目标出块间隔：一个高度的第 0 轮最早在上一个高度的
	// 第 0 轮开始之后这么久才开始。
	BlockInterval time.Duration
	// 三个阶段的等待时间。第 r 轮的等待时间是基础值加 r 倍的增量，
	// 网络越慢，轮次越靠后，等得越久。
	TimeoutPropose        time.Duration
	TimeoutProposeDelta   time.Duration
	TimeoutPrevote        time.Duration
	TimeoutPrevoteDelta   time.Duration
	TimeoutPrecommit      time.Duration
	TimeoutPrecommitDelta time.Duration
	// Rebroadcast 是没有进展时重发自己消息的间隔。
	Rebroadcast time.Duration
	// MaxClockDrift 是提议的区块时间戳最多可以比本机时钟超前多少。超过的提议，
	// 本节点预投空票。为 0 时不检查。
	//
	// 区块的时间戳由提议者填，协议只要求它比上一块大。不设上限的话，一个作恶的
	// 提议者填进 64 位整数的最大值，这个区块一旦确认，之后再也组不出时间戳更大
	// 的区块，链就永久停了。这个检查只在预投票时做，依据各节点自己的时钟，
	// 不是区块有效性的一部分：已经确认的区块不论时间戳是多少都照常接受。
	MaxClockDrift time.Duration
}

// DefaultConfig 返回默认时间参数。
func DefaultConfig(chainID string, blockInterval time.Duration) Config {
	return Config{
		ChainID:               chainID,
		BlockInterval:         blockInterval,
		TimeoutPropose:        3 * time.Second,
		TimeoutProposeDelta:   time.Second,
		TimeoutPrevote:        time.Second,
		TimeoutPrevoteDelta:   500 * time.Millisecond,
		TimeoutPrecommit:      time.Second,
		TimeoutPrecommitDelta: 500 * time.Millisecond,
		Rebroadcast:           2 * time.Second,
		MaxClockDrift:         30 * time.Second,
	}
}

func scaled(base, delta time.Duration, round uint32) time.Duration {
	return base + time.Duration(round)*delta
}

// App 是共识对链的全部要求。
type App interface {
	// Head 返回已确认的链头高度和区块 ID。
	Head() (uint64, codec.Hash)
	// BuildBlock 在链头之上组一个候选区块。
	BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error)
	// CheckBlock 校验一个候选区块能否接在链头之后。
	CheckBlock(b *types.Block) error
	// CommitBlock 把区块连同它的提交证书接到链头并落盘。
	CommitBlock(b *types.Block, c *types.Commit) error
}

// ErrConflict 表示本节点在同一个位置已经签过不同的内容。
var ErrConflict = errors.New("consensus: 同一位置已签过不同的内容")

// ErrRegress 表示本节点在这个高度已经在更靠后的轮次签过消息，签名器不再为
// 更早的轮次签新的内容。状态机重启后回到签过的最靠后一轮，正常情况下不会遇到
// 这个错误；遇到了说明状态机和签名记录对不上，节点停下来。
var ErrRegress = errors.New("consensus: 已在更靠后的轮次签过消息")

// Signer 替本节点签署共识消息。
//
// 它必须保证两件事：签名返回之前，这条消息已经同步写到磁盘上；同一个位置
// （同一高度、同一轮、同一阶段）不会签出两份不同的内容，包括进程重启之后。
// 同一位置再次请求相同的内容时返回原来的签名，请求不同的内容时返回 ErrConflict。
// 它还不为比已签消息更早的轮次签新的内容（ErrRegress）：回到更早的轮次再投票，
// 可能与自己在后面轮次的锁相矛盾，而两张票位置不同，只比位置发现不了。
// 其他错误都表示签名记录写不进磁盘，这条消息不能发出去。
type Signer interface {
	// Address 返回本节点的验证者地址。
	Address() types.Address
	// SignVote 给投票签名并填入 Signature。对一个区块的预提交要用 SignPrecommit。
	SignVote(v *types.Vote) error
	// SignPrecommit 给一张支持某个区块的预提交签名。lock 是这张票的依据：
	// 区块正文，和让它在这一轮得到足够预投票的那些票。它们与这张票在同一次
	// 写入里落盘。
	//
	// 预提交一旦发出，这个区块就可能凑够票数被确认，而确认需要正文。全部节点
	// 同时重启、提议者又没能回来时，正文只能从预提交过它的节点的磁盘上找回。
	// 那些预投票则让重启后的节点能向别人证明这个区块得到过足够的票，
	// 不依赖当时投票的节点都还在。
	SignPrecommit(v *types.Vote, lock *Lock) error
	// SignProposal 给提议签名并填入 Signature。b 是被提议的区块，
	// 与提议一起保存：只有一个验证者时，重启后没有别处可以取回它。
	SignProposal(p *types.Proposal, b *types.Block) error
	// SaveRoundEnd 把一轮结束的依据写进签名记录：这一轮里投票权之和超过
	// 三分之二的预提交。返回之前必须已经同步写到磁盘上。同一轮再次保存时
	// 保留已有的记录。
	SaveRoundEnd(height uint64, round uint32, precommits []*types.Vote) error
	// Recover 返回本节点在该高度签过的全部消息，重启后用来恢复状态。
	Recover(height uint64) (*Recovered, error)
}

// Lock 是本节点预提交一个区块时的依据。
type Lock struct {
	Round uint32
	Block *types.Block
	// Prevotes 是这一轮里支持这个区块的预投票，投票权之和超过三分之二。
	Prevotes []*types.Vote
}

// RoundEnd 是一轮没有确认区块而结束的依据。
type RoundEnd struct {
	Round uint32
	// Precommits 是这一轮的预提交，投票权之和超过三分之二。
	Precommits []*types.Vote
}

// Recovered 是本节点在一个高度上签过的消息，以及预提交和换轮时一并保存的依据。
type Recovered struct {
	Votes     []*types.Vote
	Proposals []SignedProposal
	Locks     []*Lock
	RoundEnds []*RoundEnd
}

// SignedProposal 是本节点签过的一份提议和它的区块。
type SignedProposal struct {
	Proposal *types.Proposal
	Block    *types.Block
}

// TimerKind 区分定时器的用途。
type TimerKind uint8

const (
	// TimerNewHeight 到期时开始本高度的第 0 轮。
	TimerNewHeight TimerKind = iota + 1
	// TimerPropose 到期时还没收到提议，就投空的预投票。
	TimerPropose
	// TimerPrevote 到期时预投票还没有结果，就投空的预提交。
	TimerPrevote
	// TimerPrecommit 到期时这一轮没有确认区块，进入下一轮。
	TimerPrecommit
	// TimerRebroadcast 周期性到期，用来在没有进展时重发消息。
	TimerRebroadcast
)

// Timer 标识一个定时器。到期时调用方把它原样交回 HandleTimeout，
// 状态机靠高度和轮次判断它是否已经过时。
type Timer struct {
	Height uint64
	Round  uint32
	Kind   TimerKind
}

// Output 是状态机要求调用方执行的一个动作。
type Output interface{ isOutput() }

// SendProposal 要求广播一份提议。Block 是它的正文，调用方要能把正文
// 提供给来取的节点。POL 是重新提议时附带的预投票。
type SendProposal struct {
	Proposal *types.Proposal
	Block    *types.Block
	POL      []*types.Vote
}

// SendVote 要求广播一张投票。它通常是本节点自己的票；给落后的节点补票时，
// 也可能是本节点收到的、别的验证者签的票，原样转发。
type SendVote struct{ Vote *types.Vote }

// StartTimer 要求在 After 之后把 Timer 交回 HandleTimeout。
type StartTimer struct {
	Timer Timer
	After time.Duration
}

// Decided 通知一个区块已确认并已提交到链上。
type Decided struct {
	Block  *types.Block
	Commit *types.Commit
}

// HaveBlock 通知调用方本节点持有一个候选区块的正文，调用方要能把它提供给
// 来取的节点。重启后从签名记录里找回正文时发出。
type HaveBlock struct{ Block *types.Block }

// WantBlock 要求取回一个区块的正文，取到后交给 HandleBlock。
// Holders 是已知持有它的验证者（提议者和给它投过票的）。
type WantBlock struct {
	Height  uint64
	BlockID codec.Hash
	Holders []types.Address
}

// Misbehavior 报告观察到一个验证者在同一位置发出了两份不同的消息。
// 目前只记录，不处罚。
type Misbehavior struct {
	Validator types.Address
	Height    uint64
	Round     uint32
	Kind      string // "proposal"、"prevote" 或 "precommit"
	First     codec.Hash
	Second    codec.Hash
}

// FutureBlock 报告本节点因为一个提议的区块时间戳超前本机时钟太多而预投了空票。
// 只要时钟的差距还在，换多少轮都是这个结果，所以要让运维的人看得见原因：
// 不是提议者的时钟快了，就是本机的时钟慢了。
type FutureBlock struct {
	Height   uint64
	Round    uint32
	Proposer types.Address
	Ahead    time.Duration // 区块时间戳比本机时钟超前多少
	Limit    time.Duration // 允许的上限，即 Config.MaxClockDrift
}

// Rechecked 报告一个区块在本节点校验没有通过，可是它得到了足够的预提交，重新
// 校验时通过了，本节点照常确认了它。Err 是先前没有通过的原因。区块没有变，前后
// 两次结论不同，多半是本机读状态时出过错，要让运维的人看得见。
type Rechecked struct {
	Height  uint64
	Round   uint32 // 预提交达到法定人数的那一轮
	BlockID codec.Hash
	Err     error
}

func (SendProposal) isOutput() {}
func (SendVote) isOutput()     {}
func (StartTimer) isOutput()   {}
func (Decided) isOutput()      {}
func (HaveBlock) isOutput()    {}
func (WantBlock) isOutput()    {}
func (Misbehavior) isOutput()  {}
func (FutureBlock) isOutput()  {}
func (Rechecked) isOutput()    {}

// Snapshot 是状态机当前状态的只读摘要，供查询和日志使用。
type Snapshot struct {
	Height      uint64        `json:"height"`
	Round       uint32        `json:"round"`
	Step        string        `json:"step"`
	Proposer    types.Address `json:"proposer"`
	LockedRound int32         `json:"locked_round"`
	LockedBlock codec.Hash    `json:"locked_block"`
	ValidRound  int32         `json:"valid_round"`
	ValidBlock  codec.Hash    `json:"valid_block"`
	// 当前轮已收到的预投票和预提交的投票权。
	PrevotePower   uint64 `json:"prevote_power"`
	PrecommitPower uint64 `json:"precommit_power"`
	TotalPower     uint64 `json:"total_power"`
}
