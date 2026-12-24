// Package mempool 是有界的交易池。
//
// 每个发送者的交易按 Nonce 排队，只有从账户当前 Nonce 起连续的那一段才
// 可以被打包。打包顺序的规则见 Select。
package mempool

import (
	"container/heap"
	"errors"
	"math/bits"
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
)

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
}

type queue struct {
	next    uint64 // 账户已确认的 Nonce，即下一笔可打包交易的 Nonce
	byNonce map[uint64]*entry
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
}

// New 创建交易池。reader 每次调用返回链头的状态。
func New(cfg Config, exec *state.Executor, reader func() StateReader) *Pool {
	return &Pool{
		cfg:     cfg,
		exec:    exec,
		reader:  reader,
		byID:    map[codec.Hash]*entry{},
		senders: map[types.Address]*queue{},
	}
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
		q = &queue{next: acc.Nonce, byNonce: map[uint64]*entry{}}
		p.senders[sender] = q
	}
	if tx.Body.Nonce < q.next {
		return &state.NonceError{Expected: q.next, Got: tx.Body.Nonce}
	}
	if _, taken := q.byNonce[tx.Body.Nonce]; taken {
		return ErrNonceTaken
	}
	if len(p.byID)+1 > p.cfg.MaxTxs || p.bytes+tx.Size() > p.cfg.MaxBytes {
		return ErrPoolFull
	}
	p.seq++
	e := &entry{
		tx:   tx,
		seq:  p.seq,
		over: tx.Body.Fee - p.exec.FixedFee(tx),
		size: uint64(tx.Size()),
	}
	q.byNonce[tx.Body.Nonce] = e
	p.byID[tx.ID()] = e
	p.bytes += tx.Size()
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

	cost := tx.Body.Fee
	if pay := tx.Pay(); pay != nil {
		var carry uint64
		cost, carry = bits.Add64(cost, pay.Amount, 0)
		if carry != 0 {
			return nil, state.ErrInsufficientBalance
		}
	}
	if acc.Balance < cost {
		return nil, state.ErrInsufficientBalance
	}
	if err := p.exec.Precheck(view, tx); err != nil {
		return nil, err
	}

	if len(p.byID)+1 > p.cfg.MaxTxs || p.bytes+tx.Size() > p.cfg.MaxBytes {
		return nil, ErrPoolFull
	}
	// 队列在验签通过后才创建，验签失败的交易不会在池里留下任何东西。
	if q != nil && acc.Nonce > q.next {
		p.advance(sender, q, acc.Nonce)
	}
	return keys, nil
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
			p.dropFrom(sender, q, e.tx.Body.Nonce)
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

// Committed 在区块提交后调用，移除已上链的交易和因此过期的交易。
func (p *Pool) Committed(txs []*types.Tx) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := map[types.Address]uint64{}
	for _, tx := range txs {
		if n := tx.Body.Nonce + 1; n > next[tx.Body.Sender] {
			next[tx.Body.Sender] = n
		}
	}
	for sender, n := range next {
		if q := p.senders[sender]; q != nil {
			p.advance(sender, q, n)
		}
	}
}

// advance 把发送者的已确认 Nonce 推进到 n，并移除更早的排队交易。
func (p *Pool) advance(sender types.Address, q *queue, n uint64) {
	if n <= q.next {
		return
	}
	for nonce, e := range q.byNonce {
		if nonce < n {
			p.remove(q, e)
		}
	}
	q.next = n
	if len(q.byNonce) == 0 {
		delete(p.senders, sender)
	}
}

// dropFrom 移除发送者从 nonce 起的全部排队交易。
func (p *Pool) dropFrom(sender types.Address, q *queue, nonce uint64) {
	for n, e := range q.byNonce {
		if n >= nonce {
			p.remove(q, e)
		}
	}
	if len(q.byNonce) == 0 {
		delete(p.senders, sender)
	}
}

func (p *Pool) remove(q *queue, e *entry) {
	delete(q.byNonce, e.tx.Body.Nonce)
	delete(p.byID, e.tx.ID())
	p.bytes -= e.tx.Size()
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
func (p *Pool) PendingNonce(sender types.Address, committed uint64) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.senders[sender]
	if q == nil {
		return committed
	}
	n := committed
	for q.byNonce[n] != nil {
		n++
	}
	return n
}

// Stats 返回池中的交易笔数和总字节数。
func (p *Pool) Stats() (count, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byID), p.bytes
}
