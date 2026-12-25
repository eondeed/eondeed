// Package mempool 是有界的交易池。
//
// 每个发送者的交易按 Nonce 排队，只有从账户当前 Nonce 起连续的那一段才
// 可以被打包，这一段之后隔着空缺的交易称为悬空的。打包顺序的规则见 Select。
//
// 交易池满了以后，悬空的交易要给马上能打包的交易让位：否则有人可以用一批
// 永远补不上空缺的交易把池子占满，别人正常的交易就进不来了。
//
// 交易进了池子之后也可能被移出而没有上链：打包时执行失败、序号被别的交易
// 用掉、池满时被挤掉、区块确认之后不再成立。最近被移出的交易和原因记在
// Dropped 里，查询交易时可以告诉提交者，不让它无声无息地消失。
//
// 只有出块的节点在打包时试执行交易。不出块的节点如果只等着交易上链或者序号被
// 用掉，一笔已经不成立的交易就会一直排在它的池里，占着发送者的序号。所以每确认
// 一个区块，各节点都按新的状态把受影响的交易重新检查一遍，见 recheck。
package mempool

import (
	"container/heap"
	"errors"
	"math/bits"
	"sort"
	"sync"

	"eondeed/internal/codec"
	"eondeed/internal/state"
	"eondeed/internal/types"
)

// 交易未能进入交易池的原因。
var (
	ErrKnown        = errors.New("交易已在交易池中")
	ErrPoolFull     = errors.New("交易池已满")
	ErrNonceTooHigh = errors.New("Nonce 超出可排队的范围")
	ErrNonceTaken   = errors.New("该 Nonce 已有一笔交易在排队")
	// ErrRegisterNonce：没登记的账户发不出别的交易，所以登记只能是它当前 Nonce 上
	// 的那一笔。排在后面的第二笔登记必然执行失败，还会连累它后面的交易。
	ErrRegisterNonce = errors.New("登记交易必须使用账户当前的 Nonce")
)

// DropKind 说明一笔交易为什么被移出交易池。
type DropKind int

const (
	// DropFailed：打包时执行失败，或者区块确认后发送者付不起它，或者同一账户排在
	// 它前面的交易因为这两种原因被移出。
	DropFailed DropKind = iota + 1
	// DropReplaced：它的 Nonce 已经被另一笔上链的交易用掉。
	DropReplaced
	// DropEvicted：池满时给能立即打包的交易让位。别的节点可能还留着它。
	DropEvicted
	// DropObsolete：它要操作的仓单已经变了（版本走过了它签署的那一个、已经核销、
	// 换了持有人），它不可能再生效。
	DropObsolete
)

// Dropped 是一笔被移出交易池的交易的记录。
type Dropped struct {
	Kind   DropKind
	Reason string
	seq    uint64
	// 这笔交易的发送者和 Nonce。查询时用来核对这个 Nonce 后来有没有被用掉。
	sender types.Address
	nonce  uint64
}

// Final 报告这笔交易是否在哪个节点上都不会再上链。序号已被别的交易用掉、要操作的
// 仓单已经变了，才能这样说：这两样看的都是已确认的状态，各个节点是一样的。
// 试执行失败和池满挤出只是本节点的事，别的节点可能还留着它，条件变了（账户收到
// 了钱，排在前面的序号被另一笔补上）它仍能上链。
func (d Dropped) Final() bool { return d.Kind == DropReplaced || d.Kind == DropObsolete }

// reasonReplaced 是序号被用掉时记下的原因。
const reasonReplaced = "它的 Nonce 已被另一笔上链的交易使用"

// droppedKept 是保留多少条被移出的记录。
const droppedKept = 4096

// Config 是交易池的容量限制。
type Config struct {
	// MaxTxs 是最多容纳的交易笔数。
	MaxTxs int
	// MaxBytes 是最多容纳的交易总字节数。
	MaxBytes int
	// MaxPerSender 是每个发送者最多排队的笔数，也是 Nonce 可以超前的范围。
	MaxPerSender int
}

// DefaultConfig 返回默认容量。
func DefaultConfig() Config {
	return Config{MaxTxs: 50_000, MaxBytes: 512 << 20, MaxPerSender: 64}
}

// StateReader 读取最新已确认的状态。
type StateReader interface {
	Account(addr types.Address) (state.Account, error)
	Keys(addr types.Address) (*types.AccountKeys, error)
	Asset(id codec.Hash) (*types.Asset, error)
}

type entry struct {
	tx   *types.Tx
	seq  uint64 // 进入交易池的先后顺序
	over uint64 // 手续费超出固定部分的数额
	size uint64

	// 以下几项记录这笔交易错过了多少个本可以带上它的区块，见 noteMissed。
	readyAt  uint64 // 第一次被看到排得上、区块里也有位置时的区块计数，0 表示还没有
	missed   uint32 // 那之后又错过了几个区块
	patience uint32 // 错过这么多个就该重新广播
	due      bool   // 已经排在 overdue 里
	resent   uint32 // 已经被取去重新广播了几次
}

type queue struct {
	sender  types.Address
	next    uint64 // 账户已确认的 Nonce，即下一笔可打包交易的 Nonce
	byNonce map[uint64]*entry
	// run 是从 next 起连续排着的笔数。其余的是悬空的，gapped 和 gappedBytes
	// 是它们的笔数和字节数。三者由 refresh 维护。
	run         int
	gapped      int
	gappedBytes int
}

// Pool 是交易池。
type Pool struct {
	mu      sync.Mutex
	cfg     Config
	exec    *state.Executor
	reader  func() StateReader
	byID    map[codec.Hash]*entry
	senders map[types.Address]*queue
	seq     uint64
	bytes   int
	// blocks 是 Committed 被调用的次数，overdue 是等着重新广播的交易，见 noteMissed。
	// overdue 里只记交易 ID：没有人来取的时候（单节点运行），它不会把已经移出
	// 交易池的交易留在内存里。
	blocks  uint64
	overdue []codec.Hash

	// 悬空交易的总笔数、总字节数，和有悬空交易的队列。
	gapped      int
	gappedBytes int
	gappedQs    map[*queue]struct{}

	// byAsset 是池里转移、核销各张仓单的交易。仓单变了的时候靠它找出要重新检查的。
	byAsset map[codec.Hash]map[*entry]struct{}

	// 重新检查时没能读出状态的仓单和发送者，下一个区块确认之后再查，见 recheck。
	againAssets  map[codec.Hash]struct{}
	againSenders map[types.Address]struct{}

	// 最近被移出的交易。dropRing 按先后循环覆盖。
	dropped  map[codec.Hash]Dropped
	dropRing []codec.Hash
	dropSeq  uint64
}

// New 创建交易池。reader 每次调用返回链头的状态。
func New(cfg Config, exec *state.Executor, reader func() StateReader) *Pool {
	return &Pool{
		cfg:      cfg,
		exec:     exec,
		reader:   reader,
		byID:     map[codec.Hash]*entry{},
		senders:  map[types.Address]*queue{},
		gappedQs: map[*queue]struct{}{},
		byAsset:  map[codec.Hash]map[*entry]struct{}{},
		dropped:  map[codec.Hash]Dropped{},

		againAssets:  map[codec.Hash]struct{}{},
		againSenders: map[types.Address]struct{}{},
	}
}

// refresh 在队列变动后重新统计它连续的一段和悬空的部分。
// 每个队列最多 MaxPerSender 笔，这里的开销是有界的。
func (p *Pool) refresh(q *queue) {
	run := 0
	for q.byNonce[q.next+uint64(run)] != nil {
		run++
	}
	gapped, gappedBytes := 0, 0
	if len(q.byNonce) > run {
		end := q.next + uint64(run)
		for n, e := range q.byNonce {
			if n >= end {
				gapped++
				gappedBytes += int(e.size)
			}
		}
	}
	p.gapped += gapped - q.gapped
	p.gappedBytes += gappedBytes - q.gappedBytes
	q.run, q.gapped, q.gappedBytes = run, gapped, gappedBytes
	if gapped > 0 {
		p.gappedQs[q] = struct{}{}
	} else {
		delete(p.gappedQs, q)
	}
	if len(q.byNonce) == 0 {
		delete(p.senders, q.sender)
	}
}

// full 报告再放进 size 字节的一笔交易是否超出容量。
func (p *Pool) full(size int) bool {
	return len(p.byID)+1 > p.cfg.MaxTxs || p.bytes+size > p.cfg.MaxBytes
}

// roomByEviction 报告把悬空的交易都挤掉之后是否放得下 size 字节的一笔交易。
func (p *Pool) roomByEviction(size int) bool {
	return len(p.byID)-p.gapped+1 <= p.cfg.MaxTxs && p.bytes-p.gappedBytes+size <= p.cfg.MaxBytes
}

// evictGapped 挤掉一笔悬空的交易，没有可挤的时返回 false。
// 优先挤别的发送者的；keep 自己的悬空交易在新交易进来后可能就接上了，留到最后。
// 在选中的队列里挤 Nonce 最大的那一笔，它离能打包最远。
func (p *Pool) evictGapped(keep *queue) bool {
	var victim *queue
	for q := range p.gappedQs {
		if q != keep {
			victim = q
			break
		}
	}
	if victim == nil {
		if keep == nil || keep.gapped == 0 {
			return false
		}
		victim = keep
	}
	end := victim.next + uint64(victim.run)
	var worst *entry
	for n, e := range victim.byNonce {
		if n >= end && (worst == nil || n > worst.tx.Body.Nonce) {
			worst = e
		}
	}
	p.remove(victim, worst)
	p.noteDropped(worst.tx, DropEvicted, "交易池已满，它前面的 Nonce 还空着，被能立即打包的交易挤出")
	p.refresh(victim)
	return true
}

// noteDropped 记下一笔被移出的交易。
func (p *Pool) noteDropped(tx *types.Tx, kind DropKind, reason string) {
	id := tx.ID()
	p.dropSeq++
	// 第 n 条记录放在第 (n-1) mod droppedKept 个位置，它顶替的是第 n-droppedKept 条。
	slot := int((p.dropSeq - 1) % droppedKept)
	if slot == len(p.dropRing) {
		p.dropRing = append(p.dropRing, id)
	} else {
		old := p.dropRing[slot]
		// 只删这个位置自己写下的那条；同一笔交易后来又被移出过的话，记录是新的。
		if d, ok := p.dropped[old]; ok && d.seq+droppedKept == p.dropSeq {
			delete(p.dropped, old)
		}
		p.dropRing[slot] = id
	}
	p.dropped[id] = Dropped{Kind: kind, Reason: reason, seq: p.dropSeq, sender: tx.Body.Sender, nonce: tx.Body.Nonce}
}

// Dropped 返回一笔交易被移出交易池的记录。只保留最近的一批，节点重启后清空。
//
// 记录是移出那一刻写的，之后的事它不知道：一笔因为余额不足被移出的交易，它的
// Nonce 后来被另一笔交易用掉了，它就不会再上链，可记录还写着“别的节点可能还
// 留着”。所以这里对照已确认的 Nonce 再看一眼，用掉了就改成 DropReplaced。
//
// 调用方要先确认这笔交易自己没有上链，并且在这之后再查一次：它自己上了链的话，
// 它的 Nonce 同样已经用掉，这里分不出来。
func (p *Pool) Dropped(id codec.Hash) (Dropped, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.dropped[id]
	if !ok || d.Final() {
		return d, ok
	}
	if acc, err := p.reader().Account(d.sender); err == nil && acc.Nonce > d.nonce {
		d.Kind, d.Reason = DropReplaced, reasonReplaced
		p.dropped[id] = d
	}
	return d, ok
}

// Add 检查一笔交易并放入交易池。
//
// 检查顺序由便宜到贵：结构和手续费、Nonce 范围、登记状态和余额、仓单的
// 签名等级和归属、容量，最后才验签。双签交易的 SLH-DSA 验签因此排在最后。
func (p *Pool) Add(tx *types.Tx) error {
	if err := p.exec.CheckBasic(tx); err != nil {
		return err
	}
	sender := tx.Body.Sender

	p.mu.Lock()
	keys, err := p.precheck(tx)
	checked := p.blocks
	p.mu.Unlock()
	if err != nil {
		return err
	}

	// 验签不持锁，避免拖慢其他提交。
	if err := p.exec.VerifySigs(tx, keys); err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocks != checked {
		// 验签的时候又确认了区块，它要操作的仓单可能已经变了。那个区块的 recheck 只看
		// 得到当时在池里的交易，这一笔不在，要自己再查一遍：放进去的话，它会一直占着
		// 发送者的 Nonce，直到那张仓单下一次变动。
		if _, err := p.precheck(tx); err != nil {
			return err
		}
	}
	if _, ok := p.byID[tx.ID()]; ok {
		return ErrKnown
	}
	q := p.senders[sender]
	if q == nil {
		// precheck 之后队列可能已被清空并移除，按当前链头重建。
		acc, err := p.reader().Account(sender)
		if err != nil {
			return err
		}
		q = &queue{sender: sender, next: acc.Nonce, byNonce: map[uint64]*entry{}}
	}
	if tx.Body.Nonce < q.next {
		return &state.NonceError{Expected: q.next, Got: tx.Body.Nonce}
	}
	if _, taken := q.byNonce[tx.Body.Nonce]; taken {
		return ErrNonceTaken
	}
	if p.full(tx.Size()) {
		// 满了。马上能打包的交易可以挤掉悬空的，别的一律不收。
		// 挤占发生在验签之后，伪造的交易挤不掉任何东西。
		if tx.Body.Nonce != q.next+uint64(q.run) || !p.roomByEviction(tx.Size()) {
			return ErrPoolFull
		}
		for p.full(tx.Size()) {
			if !p.evictGapped(q) {
				return ErrPoolFull
			}
		}
	}
	p.senders[sender] = q
	p.seq++
	e := &entry{
		tx:       tx,
		seq:      p.seq,
		over:     tx.Body.Fee - p.exec.FixedFee(tx),
		size:     uint64(tx.Size()),
		patience: missedFirst,
	}
	q.byNonce[tx.Body.Nonce] = e
	p.byID[tx.ID()] = e
	p.bytes += tx.Size()
	if id, ok := assetUsed(tx); ok {
		if p.byAsset[id] == nil {
			p.byAsset[id] = map[*entry]struct{}{}
		}
		p.byAsset[id][e] = struct{}{}
	}
	p.refresh(q)
	delete(p.dropped, tx.ID()) // 被移出过的交易重新提交进来了
	return nil
}

// precheck 在持锁状态下做验签之前的全部检查，返回验签要用的公钥。
func (p *Pool) precheck(tx *types.Tx) (*types.AccountKeys, error) {
	if _, ok := p.byID[tx.ID()]; ok {
		return nil, ErrKnown
	}
	sender := tx.Body.Sender
	view := p.reader()
	acc, err := view.Account(sender)
	if err != nil {
		return nil, err
	}
	nonce := tx.Body.Nonce
	if nonce < acc.Nonce {
		return nil, &state.NonceError{Expected: acc.Nonce, Got: nonce}
	}
	if nonce-acc.Nonce >= uint64(p.cfg.MaxPerSender) {
		return nil, ErrNonceTooHigh
	}
	q := p.senders[sender]
	if q != nil && acc.Nonce > q.next {
		// 链头已经走到前面，先把队列里过期的清掉。
		p.advance(q, acc.Nonce, nil)
		q = p.senders[sender]
	}
	if q != nil {
		if _, taken := q.byNonce[nonce]; taken {
			return nil, ErrNonceTaken
		}
	}

	var keys *types.AccountKeys
	switch {
	case tx.Body.Type == types.TxRegister:
		if acc.Registered {
			return nil, state.ErrAlreadyRegistered
		}
		if nonce != acc.Nonce {
			return nil, ErrRegisterNonce
		}
		keys = tx.Register()
	case acc.Registered:
		keys, err = view.Keys(sender)
		if err != nil {
			return nil, err
		}
	default:
		// 账户还没登记，但它的 REGISTER 可能正在池里排队。
		if q != nil {
			if reg := q.byNonce[acc.Nonce]; reg != nil {
				keys = reg.tx.Register()
			}
		}
	}
	if keys == nil {
		return nil, state.ErrNotRegistered
	}

	if !affordable(tx, acc.Balance) {
		return nil, state.ErrInsufficientBalance
	}
	if err := p.exec.Precheck(view, tx); err != nil {
		return nil, err
	}

	if p.full(tx.Size()) {
		// 满了。只有马上能打包的交易值得去验签：它通过之后可以挤掉悬空的交易。
		// 别的在这里就拒绝，不花验签的开销。
		ready := acc.Nonce
		if q != nil {
			ready = q.next + uint64(q.run)
		}
		if nonce != ready || !p.roomByEviction(tx.Size()) {
			return nil, ErrPoolFull
		}
	}
	// 队列在验签通过后才创建，验签失败的交易不会在池里留下任何东西。
	return keys, nil
}

// affordable 报告余额够不够付这笔交易的手续费和它转出的金额。
func affordable(tx *types.Tx, balance uint64) bool {
	cost := tx.Body.Fee
	if pay := tx.Pay(); pay != nil {
		var carry uint64
		if cost, carry = bits.Add64(cost, pay.Amount, 0); carry != 0 {
			return false
		}
	}
	return balance >= cost
}

// assetUsed 返回一笔转移或核销交易作用的仓单。签发不算：它是新建一张仓单。
func assetUsed(tx *types.Tx) (codec.Hash, bool) {
	if tx.Body.Type != types.TxTransfer && tx.Body.Type != types.TxRedeem {
		return codec.Hash{}, false
	}
	return tx.AssetID()
}

// higherPriority 报告 a 是否应排在 b 前面。
//
// 排序键是“(手续费 − 固定部分) ÷ 字节数”，高者优先。付最低手续费的交易
// 不论大小，这个比值都是 1，所以大交易不会因为体积被排到后面。
// 比值相同时先到的优先。
func higherPriority(a, b *entry) bool {
	// 比较 a.over/a.size 与 b.over/b.size，用 128 位乘积避免溢出和除法。
	ah, al := bits.Mul64(a.over, b.size)
	bh, bl := bits.Mul64(b.over, a.size)
	if ah != bh {
		return ah > bh
	}
	if al != bl {
		return al > bl
	}
	return a.seq < b.seq
}

type entryHeap []*entry

func (h entryHeap) Len() int           { return len(h) }
func (h entryHeap) Less(i, j int) bool { return higherPriority(h[i], h[j]) }
func (h entryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *entryHeap) Push(x any)        { *h = append(*h, x.(*entry)) }
func (h *entryHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	*h = old[:n-1]
	return e
}

// Select 为新区块挑选交易，总字节数不超过 maxBytes。
//
// 每个发送者只有 Nonce 连续的交易可选。在各发送者当前可选的那一笔之间
// 按 higherPriority 取最优，交给 accept 试执行。accept 返回错误的交易
// 连同该发送者后面排队的交易一起移出交易池。
func (p *Pool) Select(maxBytes uint64, accept func(*types.Tx) error) []*types.Tx {
	p.mu.Lock()
	defer p.mu.Unlock()

	h := make(entryHeap, 0, len(p.senders))
	for _, q := range p.senders {
		if e := q.byNonce[q.next]; e != nil {
			h = append(h, e)
		}
	}
	heap.Init(&h)

	var out []*types.Tx
	var used uint64
	for h.Len() > 0 {
		e := heap.Pop(&h).(*entry)
		if used+e.size > maxBytes {
			continue // 放不下；这个发送者留到下一块
		}
		sender := e.tx.Body.Sender
		q := p.senders[sender]
		if err := accept(e.tx); err != nil {
			p.dropFrom(q, e.tx, "打包时执行失败："+err.Error())
			continue
		}
		used += e.size
		out = append(out, e.tx)
		if next := q.byNonce[e.tx.Body.Nonce+1]; next != nil {
			heap.Push(&h, next)
		}
	}
	return out
}

// Committed 在区块提交后调用，移除已上链的交易和因此过期的交易，再按新的状态
// 重新检查受这个区块影响的交易（见 recheck）。调用时链头必须已经是这个区块。
// room 是这个区块的交易字节数离上限还差多少，见 noteMissed。
func (p *Pool) Committed(txs []*types.Tx, room uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.noteMissed(room)
	next := map[types.Address]uint64{}
	onChain := make(map[codec.Hash]struct{}, len(txs))
	var assets []codec.Hash
	for _, tx := range txs {
		if n := tx.Body.Nonce + 1; n > next[tx.Body.Sender] {
			next[tx.Body.Sender] = n
		}
		onChain[tx.ID()] = struct{}{}
		if id, ok := tx.AssetID(); ok && len(p.byAsset[id]) > 0 {
			assets = append(assets, id)
		}
	}
	for sender, n := range next {
		if q := p.senders[sender]; q != nil {
			p.advance(q, n, onChain)
		}
	}
	p.recheck(next, assets)
}

// recheck 在一个区块确认之后，按新的已确认状态重新检查受它影响的交易，把不再
// 成立的移出。senders 是这个区块里有交易的发送者，assets 是这个区块动过的仓单。
//
// 查两样，都是进池时查过、而这个区块可能改变了结论的：
//
//   - 仓单。转移、核销交易签署的是仓单的某一个版本。仓单变了之后，它可能永远不会
//     再生效：版本已经走过了它签署的那一个，仓单已经核销，或者到了它签署的版本
//     而持有人不是它的发送者。这样的交易只移出它自己，记为 DropObsolete。同一账户
//     排在它后面的交易留着：补上这个 Nonce，它们照样能上链。
//   - 余额。发送者刚有交易上链，余额少了，现在排在最前面的那一笔可能付不起了。
//     出块的节点在打包时试执行，付不起就把它和后面的一起移出；这里照样处理。
//     这不是定论（账户以后可能收到钱），所以记为 DropFailed。
//
// 别的账户的交易不受影响：余额只会因为自己的交易减少，登记不能撤销。
//
// 没能读出状态的时候不下结论：交易留着，记下来等下一个区块确认之后再查。不记的话，
// 要到这张仓单或者这个账户下一次变动才会再查，一笔已经失效的交易就一直占着 Nonce。
func (p *Pool) recheck(senders map[types.Address]uint64, assets []codec.Hash) {
	for id := range p.againAssets {
		assets = append(assets, id)
	}
	for sender := range p.againSenders {
		if _, ok := senders[sender]; !ok {
			senders[sender] = 0
		}
	}
	clear(p.againAssets)
	clear(p.againSenders)
	if len(p.byID) == 0 {
		return
	}
	view := p.reader()
	for _, id := range assets {
		for e := range p.byAsset[id] {
			err := p.exec.Precheck(view, e.tx)
			if err == nil {
				continue
			}
			var unread *state.ReadError
			if errors.As(err, &unread) {
				p.againAssets[id] = struct{}{}
				continue
			}
			q := p.senders[e.tx.Body.Sender]
			p.remove(q, e)
			p.noteDropped(e.tx, DropObsolete, "区块确认后，它要操作的仓单已经变了，这笔交易不会再生效："+err.Error())
			p.refresh(q)
		}
	}
	for sender := range senders {
		q := p.senders[sender]
		if q == nil {
			continue
		}
		e := q.byNonce[q.next]
		if e == nil {
			continue
		}
		acc, err := view.Account(sender)
		if err != nil {
			p.againSenders[sender] = struct{}{}
			continue
		}
		if affordable(e.tx, acc.Balance) {
			continue
		}
		p.dropFrom(q, e.tx, "区块确认后发送者的余额不够付这笔交易："+state.ErrInsufficientBalance.Error())
	}
}

const (
	// missedFirst 是一笔交易头一次要连着错过几个区块才重新广播。
	missedFirst = 2
	// missedMax 是这个数的上限：每重新广播一次它翻一倍。
	missedMax = 64
	// overdueKept 是最多有多少笔交易排着等重新广播。
	overdueKept = 4096
)

// noteMissed 在一个区块确认之后，找出本可以进这个区块却没有进的交易。
//
// 交易只在进池的那一刻广播一次，而广播不保证送达。对方那一刻可能还不认它：
// 同一账户排在前面的交易它还没收到，或者发送者的登记交易还没上链。也可能那一刻
// 一个节点都没连上。这样的交易只留在本节点的池里；本节点如果只跟随、不出块，
// 它就永远上不了链。
//
// 能看出来的迹象是：交易在本节点排得上（Nonce 连续），确认的区块里还有它的位置，
// 却连着几个区块都没有带上它。提议者手里有它的话，早就带上了。这时把它交给
// Overdue 去重新广播。
//
// 这个办法在网络正常时不产生流量。负载不满时，交易最迟在收下它之后的第二个区块
// 里上链，错过不了；负载满时区块没有空位，谁也不算错过。算“位置”时按打包的次序
// 累计，一个区块里记下的交易加起来不超过它空着的字节数，重新广播的量因此不会
// 超过链本来能装下的量。
//
// 头一次看到一笔交易排得上，只记下来，不算错过：那个区块可能在它到来之前就
// 提议了。
//
// 累计的次序见 missedHeap：重新广播过的排在没有广播过的后面。
func (p *Pool) noteMissed(room uint64) {
	p.blocks++
	if room == 0 || len(p.byID) == 0 {
		return
	}
	h := make(missedHeap, 0, len(p.senders))
	for _, q := range p.senders {
		if e := q.byNonce[q.next]; e != nil {
			h = append(h, e)
		}
	}
	heap.Init(&h)
	var used uint64
	for h.Len() > 0 {
		e := heap.Pop(&h).(*entry)
		if used+e.size > room {
			continue
		}
		used += e.size
		switch {
		case e.readyAt == 0:
			e.readyAt = p.blocks
		case e.due:
		default:
			if e.missed++; e.missed >= e.patience && len(p.overdue) < overdueKept {
				e.due = true
				p.overdue = append(p.overdue, e.tx.ID())
			}
		}
		if next := p.senders[e.tx.Body.Sender].byNonce[e.tx.Body.Nonce+1]; next != nil {
			heap.Push(&h, next)
		}
	}
}

// missedHeap 是 noteMissed 累计“位置”时的次序：重新广播次数少的在前，次数相同的
// 按打包的次序。
//
// 广播过仍然没有上链的交易，多半是出块的节点不认它：比如它试执行通不过，而本节点
// 看不出来。它如果一直排在前面，每个区块的空位都先算给它，排在后面的交易就永远
// 不算错过，得不到重新广播。让它每广播一次就往后排，后面的交易才轮得到。
type missedHeap []*entry

func (h missedHeap) Len() int { return len(h) }
func (h missedHeap) Less(i, j int) bool {
	if h[i].resent != h[j].resent {
		return h[i].resent < h[j].resent
	}
	return higherPriority(h[i], h[j])
}
func (h missedHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *missedHeap) Push(x any)   { *h = append(*h, x.(*entry)) }
func (h *missedHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	*h = old[:n-1]
	return e
}

// Overdue 取出该重新广播的交易的原始字节，最多 limit 笔，见 noteMissed。
// 取出的交易要再错过加倍的区块数才会再被取出。
//
// 同一发送者的按 Nonce 从小到大，分几次取也是这样：对方的池子满了的时候只收马上
// 能打包的，Nonce 靠后的先到会被拒绝。发送者之间保持到期的先后。
//
// 记下之后变成悬空的（它前面的交易被移出了）不取：现在广播它也没有用，还白占一个
// 名额。前面的 Nonce 补上之后，它重新从头算错过了几个区块。
func (p *Pool) Overdue(limit int) [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	var due []*entry
	first := map[types.Address]int{} // 各发送者头一次出现的位置
	seen := map[*entry]struct{}{}
	for _, id := range p.overdue {
		e := p.byID[id]
		if e == nil || !e.due {
			continue // 已经上链，或者被移出了（之后又进来的是另一条记录）
		}
		if q := p.senders[e.tx.Body.Sender]; e.tx.Body.Nonce >= q.next+uint64(q.run) {
			e.due, e.readyAt, e.missed = false, 0, 0
			continue
		}
		if _, dup := seen[e]; dup {
			continue
		}
		seen[e] = struct{}{}
		if _, ok := first[e.tx.Body.Sender]; !ok {
			first[e.tx.Body.Sender] = len(due)
		}
		due = append(due, e)
	}
	sort.SliceStable(due, func(i, j int) bool {
		a, b := due[i].tx.Body, due[j].tx.Body
		if a.Sender == b.Sender {
			return a.Nonce < b.Nonce
		}
		return first[a.Sender] < first[b.Sender]
	})
	n := len(due)
	if n > limit {
		n = max(limit, 0)
	}
	out := make([][]byte, 0, n)
	for _, e := range due[:n] {
		e.due, e.missed = false, 0
		e.resent++
		if e.patience < missedMax {
			e.patience *= 2
		}
		out = append(out, e.tx.Raw())
	}
	p.overdue = p.overdue[:0]
	for _, e := range due[n:] {
		p.overdue = append(p.overdue, e.tx.ID())
	}
	return out
}

// advance 把发送者的已确认 Nonce 推进到 n，并移除更早的排队交易。
// onChain 是刚上链的交易；移除的交易不在其中的，说明它的 Nonce 被别的交易用掉了。
// onChain 为 nil 表示不清楚哪些上了链（查询时索引优先，多记一条没有影响）。
func (p *Pool) advance(q *queue, n uint64, onChain map[codec.Hash]struct{}) {
	if n <= q.next {
		return
	}
	for nonce, e := range q.byNonce {
		if nonce >= n {
			continue
		}
		p.remove(q, e)
		if _, ok := onChain[e.tx.ID()]; !ok {
			p.noteDropped(e.tx, DropReplaced, reasonReplaced)
		}
	}
	q.next = n
	p.refresh(q)
}

// dropFrom 移除通不过的交易 failed，以及同一发送者排在它后面的全部交易。
// reason 是 failed 被移出的原因。
func (p *Pool) dropFrom(q *queue, failed *types.Tx, reason string) {
	nonce := failed.Body.Nonce
	for n, e := range q.byNonce {
		switch {
		case n == nonce:
			p.noteDropped(e.tx, DropFailed, reason)
		case n > nonce:
			p.noteDropped(e.tx, DropFailed,
				"同一账户排在它前面的交易 "+failed.ID().Short()+" 被移出（"+reason+"），后面的交易一并移出")
		default:
			continue
		}
		p.remove(q, e)
	}
	p.refresh(q)
}

func (p *Pool) remove(q *queue, e *entry) {
	delete(q.byNonce, e.tx.Body.Nonce)
	delete(p.byID, e.tx.ID())
	p.bytes -= e.tx.Size()
	if id, ok := assetUsed(e.tx); ok {
		if set := p.byAsset[id]; set != nil {
			if delete(set, e); len(set) == 0 {
				delete(p.byAsset, id)
			}
		}
	}
}

// Get 返回池中的交易，不存在时返回 nil。
func (p *Pool) Get(id codec.Hash) *types.Tx {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.byID[id]; e != nil {
		return e.tx
	}
	return nil
}

// PendingNonce 返回发送者下一笔新交易应使用的 Nonce：
// 已确认的 Nonce 加上池中连续排队的笔数。
//
// committed 是调用方读到的已确认 Nonce。它可能比交易池知道的旧一个区块：
// 调用方读完状态之后又提交了一块。所以这里取三者中最大的作为起点：
// 调用方读到的、此刻链头上的、队列记着的。
func (p *Pool) PendingNonce(sender types.Address, committed uint64) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := committed
	if acc, err := p.reader().Account(sender); err == nil && acc.Nonce > n {
		n = acc.Nonce
	}
	q := p.senders[sender]
	if q == nil {
		return n
	}
	if q.next > n {
		n = q.next
	}
	for q.byNonce[n] != nil {
		n++
	}
	return n
}

// Pending 返回马上能打包的交易的原始字节，按进入交易池的先后，最多 limit 笔。
// 节点与别的节点重新连上之后用它补发：断开期间收下的交易当时没能传出去。
func (p *Pool) Pending(limit int) [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ready []*entry
	for _, q := range p.senders {
		for i := 0; i < q.run; i++ {
			ready = append(ready, q.byNonce[q.next+uint64(i)])
		}
	}
	// 同一发送者的交易进池的先后与 Nonce 的先后未必一致，补发时按 Nonce 排，
	// 对方才能逐笔收下。
	sort.Slice(ready, func(i, j int) bool {
		a, b := ready[i], ready[j]
		if a.tx.Body.Sender == b.tx.Body.Sender {
			return a.tx.Body.Nonce < b.tx.Body.Nonce
		}
		return q0(p, a) < q0(p, b)
	})
	if len(ready) > limit {
		ready = ready[:limit]
	}
	out := make([][]byte, len(ready))
	for i, e := range ready {
		out[i] = e.tx.Raw()
	}
	return out
}

// q0 返回 e 的发送者排在最前面那笔交易进入交易池的次序，用来给发送者排先后。
func q0(p *Pool, e *entry) uint64 {
	q := p.senders[e.tx.Body.Sender]
	return q.byNonce[q.next].seq
}

// GappedStats 返回悬空交易的笔数和字节数。
func (p *Pool) GappedStats() (count, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gapped, p.gappedBytes
}

// Stats 返回池中的交易笔数和总字节数。
func (p *Pool) Stats() (count, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byID), p.bytes
}
