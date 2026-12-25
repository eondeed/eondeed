// Package faucet 给测试网的新账户发少量测试币，让它们付得起第一笔手续费。
package faucet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/bits"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

const (
	// 转账一笔一笔地做。排队的人太多或等得太久时直接请他过会儿再来。
	maxWaiting = 20
	maxWait    = 10 * time.Second
	// 发放账户的余额每次都要问节点，缓存几秒，免得网页被反复刷新时压到节点上。
	infoTTL = 3 * time.Second
	// 判断余额够不够时给手续费留的余地，实际一笔约 0.004 RWC。
	feeReserve = types.UnitsPerRWC / 10
	// 最多记着这么多笔没等到答复的转账，见 Faucet.unsettled。到了这么多就先弄清旧的，
	// 弄不清就不发新的。
	maxUnsettled = 256
)

// Error 是领取失败的原因，直接回答给网页。Code 供客户端识别错误类型。
type Error struct {
	Status  int
	Code    string
	Message string
	// RetryAt 是何时可以再领，只有限次的错误才有。
	RetryAt time.Time
}

func (e *Error) Error() string { return e.Message }

func limited(code, msg string, at time.Time) *Error {
	return &Error{Status: http.StatusTooManyRequests, Code: code, Message: msg, RetryAt: at}
}

var (
	errBadAddress = &Error{Status: http.StatusBadRequest, Code: "bad_address", Message: "地址无效"}
	errHasBalance = &Error{Status: http.StatusConflict, Code: "has_balance", Message: "这个地址的余额还够用"}
	errOutOfFunds = &Error{Status: http.StatusServiceUnavailable, Code: "out_of_funds", Message: "发放账户的余额不足"}
	errBusy       = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "正在排队的领取太多"}
	// 网页只认得上面这几种，对领取人来说这也是“过会儿再来”。
	errNotRecorded = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "暂时不能发放"}
	errNode        = &Error{Status: http.StatusBadGateway, Code: "node_unreachable", Message: "节点没有响应"}
)

// Node 是节点的 JSON-RPC 接口，由 *rpc.Client 实现。
type Node interface {
	Call(method string, params, result any) error
}

// Config 是发放测试币需要的全部设置。
type Config struct {
	Node    Node
	Account *wallet.Account
	// Amount 是每次发放的数量。余额已有这么多的地址不再发。
	Amount uint64
	Limits Limits
	// LedgerPath 是领取记录的文件。
	LedgerPath string
	Log        *slog.Logger
	// Now 为 nil 时用系统时间。
	Now func() time.Time
}

// Faucet 发放测试币。
type Faucet struct {
	cfg     Config
	waiting atomic.Int32
	// turn 里有一个位置，拿到的人才能查限额和转账，所以 ledger 和 unsettled 不用另外加锁。
	turn   chan struct{}
	ledger *ledger
	// unsettled 是提交后没等到答复的转账，按收款地址记着：节点收到没有说不准。
	// 同一个地址再来领时重交这一笔，不另造一笔，见 resume。每一笔在交给节点之前就写进
	// 了领取记录，重启后从那里读回来：节点不一定跟着重启，那一笔可能还在它的交易池里。
	unsettled map[types.Address]unsettled
	// costs 是经手过的转账各占用多少余额，见 covers。
	costs costs

	infoMu  sync.Mutex
	infoAt  time.Time
	info    Info
	infoErr error
}

// unsettled 是一笔提交了却不知道节点收到没有的转账。
type unsettled struct {
	tx *types.Tx
	// source 是当时的来源，at 是当时的时间。
	source string
	at     time.Time
}

// New 打开领取记录。用完要 Close。同一份领取记录同时只能由一个 Faucet 使用。
func New(cfg Config) (*Faucet, error) {
	if cfg.Amount == 0 {
		return nil, errors.New("每次发放的数量必须为正")
	}
	if cfg.Limits.PerIP < 1 || cfg.Limits.Total < cfg.Amount {
		return nil, errors.New("限额至少要够发一次")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	l, skipped, err := openLedger(cfg.LedgerPath, cfg.Limits, cfg.Now())
	if err != nil {
		return nil, err
	}
	if skipped > 0 {
		cfg.Log.Warn("领取记录里有读不懂的行，已忽略", "lines", skipped)
	}
	f := &Faucet{cfg: cfg, ledger: l, turn: make(chan struct{}, 1), unsettled: map[types.Address]unsettled{}}
	for _, r := range l.recs {
		f.costs.restore(r, cfg.Account.Address)
	}
	for _, r := range l.open {
		tx, err := types.DecodeTx(r.Raw)
		if err != nil || tx.ID() != r.TxID || tx.Pay() == nil || tx.Pay().To != r.Address {
			// 不猜它原来是什么：当作没有，同一个地址再来就可能另发一笔。
			l.close()
			return nil, fmt.Errorf("领取记录 %s 里转账 %s 的内容与它保存的交易对不上，请先查清这一笔再启动", cfg.LedgerPath, r.TxID)
		}
		f.costs.restore(r, cfg.Account.Address)
		f.unsettled[r.Address] = unsettled{tx: tx, source: r.Source, at: time.UnixMilli(r.TimeMs)}
	}
	if n := len(l.open); n > 0 {
		cfg.Log.Warn("有转账在上次停止之前没有等到答复，等领取人再来时处理", "count", n)
	}
	return f, nil
}

// Close 关闭领取记录。
func (f *Faucet) Close() error { return f.ledger.close() }

// Info 是发放账户的情况。
type Info struct {
	Amount  uint64
	Balance uint64
	// Available 表示余额够再发一次。
	Available bool
}

// Info 查询发放账户的情况。
func (f *Faucet) Info() (Info, error) {
	f.infoMu.Lock()
	defer f.infoMu.Unlock()
	if now := f.cfg.Now(); f.infoAt.IsZero() || now.Sub(f.infoAt) >= infoTTL {
		acc, err := f.account(f.cfg.Account.Address)
		f.info, f.infoErr, f.infoAt = Info{
			Amount: f.cfg.Amount, Balance: acc.Balance,
			Available: err == nil && f.covers(acc, f.cfg.Amount, feeReserve) == nil,
		}, err, now
	}
	return f.info, f.infoErr
}

// Claim 给 to 发一次测试币，返回交易 ID。source 是领取人的来源，用来限次。
func (f *Faucet) Claim(ctx context.Context, to types.Address, source string) (codec.Hash, error) {
	if f.waiting.Add(1) > maxWaiting {
		f.waiting.Add(-1)
		return codec.Hash{}, errBusy
	}
	defer f.waiting.Add(-1)
	timeout := time.NewTimer(maxWait)
	defer timeout.Stop()
	select {
	case f.turn <- struct{}{}:
		defer func() { <-f.turn }()
	case <-timeout.C:
		return codec.Hash{}, errBusy
	case <-ctx.Done():
		return codec.Hash{}, ctx.Err()
	}

	// 上一次给这个地址的转账提交后没等到答复。先把那一笔弄清楚，不另发一笔：
	// 它要是已经在节点里，再造一笔新的就发了两次。它当时过了限额的检查，这里不再查。
	if u, ok := f.unsettled[to]; ok {
		settled, err := f.resume(u.tx)
		switch {
		case err == nil:
			f.settle(to, u, settled)
			if settled {
				return u.tx.ID(), nil
			}
			// 那一笔不会再上链了，当作没发过，照常往下走。
		case f.cfg.Now().Sub(u.at) < Window:
			return codec.Hash{}, err
		default:
			// 一个周期过去还是弄不清，不再让它挡着这个地址。
			f.cfg.Log.Warn("放弃一笔始终没有结果的转账", "to", to, "txid", u.tx.ID())
			f.settle(to, u, false)
		}
	}

	if e := f.ledger.check(to, source, f.cfg.Amount, f.cfg.Now()); e != nil {
		return codec.Hash{}, e
	}
	acc, err := f.account(to)
	if err != nil {
		return codec.Hash{}, err
	}
	if acc.Balance >= f.cfg.Amount {
		return codec.Hash{}, errHasBalance
	}
	if !f.makeRoom() {
		return codec.Hash{}, errBusy
	}
	tx, err := f.send(to, source)
	if err != nil {
		if tx != nil {
			f.unsettled[to] = unsettled{tx: tx, source: source, at: f.cfg.Now()}
			f.cfg.Log.Warn("转账提交后没有等到答复，先记着", "to", to, "txid", tx.ID())
		}
		return codec.Hash{}, err
	}
	f.record(source, tx)
	return tx.ID(), nil
}

// entry 造出一笔转账在领取记录里的一行。
func (f *Faucet) entry(state, source string, tx *types.Tx) record {
	from := tx.Body.Sender
	r := record{
		TimeMs: f.cfg.Now().UnixMilli(), Address: tx.Pay().To, Source: source, Amount: tx.Pay().Amount,
		TxID: tx.ID(), State: state, From: &from, Nonce: tx.Body.Nonce, Fee: tx.Body.Fee,
	}
	if state == stateSending {
		r.Raw = tx.Raw()
	}
	return r
}

// record 把一笔已经发出的转账记进领取记录。
func (f *Faucet) record(source string, tx *types.Tx) {
	if err := f.ledger.note(f.entry(stateSent, source, tx)); err != nil {
		// 币已经发出，照常告诉领取人。文件里这一笔还是“不知道结果”，重启后这个地址
		// 再来时会查到它已经发出，补记上。
		f.cfg.Log.Error("领取记录写不进文件", "err", err, "txid", tx.ID())
	}
	f.cfg.Log.Info("已发放", "to", tx.Pay().To, "txid", tx.ID())
}

// void 记下一笔转账没有发出。写不进文件没有大碍：重启后会再弄清它一次。
func (f *Faucet) void(source string, tx *types.Tx) {
	if err := f.ledger.note(f.entry(stateVoid, source, tx)); err != nil {
		f.cfg.Log.Error("领取记录写不进文件", "err", err, "txid", tx.ID())
	}
}

// settle 了结一笔记着的转账。sent 表示它发出去了，否则它不会再上链，或者不再等它。
func (f *Faucet) settle(to types.Address, u unsettled, sent bool) {
	delete(f.unsettled, to)
	if sent {
		f.record(u.source, u.tx)
	} else {
		f.void(u.source, u.tx)
	}
}

// makeRoom 在发新的一笔之前确认还记得下它，万一它也等不到答复。记着的太多时先清掉过了
// 一个周期的，再把最早的一笔弄清楚。不确认就发的话，记不下的那个地址重试时会另发一笔。
func (f *Faucet) makeRoom() bool {
	if len(f.unsettled) < maxUnsettled {
		return true
	}
	var oldest types.Address
	var at time.Time
	for to, u := range f.unsettled {
		if f.cfg.Now().Sub(u.at) >= Window {
			f.settle(to, u, false)
		} else if at.IsZero() || u.at.Before(at) {
			oldest, at = to, u.at
		}
	}
	if len(f.unsettled) >= maxUnsettled {
		u := f.unsettled[oldest]
		if sent, err := f.resume(u.tx); err == nil {
			f.settle(oldest, u, sent)
		}
	}
	if len(f.unsettled) >= maxUnsettled {
		f.cfg.Log.Error("没有结果的转账太多，暂时不发新的", "count", len(f.unsettled))
		return false
	}
	return true
}

// resume 把一笔没等到答复的转账原样再交一次，弄清它的下落。
//
// settled 为 true 表示它在交易池里或者已经上链，可以记账了。settled 为 false 而
// err 为 nil 表示它不会再上链：它的序号已经被别的交易用掉，或者它是另一条链上的
// （测试链重建过，领取记录还是旧的）。其余情况返回错误，
// 这一笔继续记着，下次再来时再问。
func (f *Faucet) resume(tx *types.Tx) (settled bool, err error) {
	err = f.submit(tx)
	if err == nil {
		// 同一笔交易节点可以重复收，已经在交易池里或者已经上链都不算错。
		return true, nil
	}
	var rejected *rpc.Error
	if !errors.As(err, &rejected) {
		return false, err // 还是没等到答复。
	}
	// 节点不收，原因很多：旧版本的节点对重复提交一律报错；它的序号暂时被另一笔占着；
	// 交易池满了。先问序号、再查这一笔，次序不能反：看到序号已经在链上用掉之后，
	// 用掉它的如果正是这一笔，就一定查得到。
	// 付款账户取自交易本身：重启时可能换了发放账户。
	self, err := f.account(tx.Body.Sender)
	if err != nil {
		return false, err
	}
	chainID, _, err := f.chain()
	if err != nil {
		return false, err
	}
	err = f.cfg.Node.Call(rpc.MethodTx, rpc.TxParam{TxID: tx.ID()}, nil)
	var re *rpc.Error
	switch {
	case err == nil:
		return true, nil
	case !errors.As(err, &re) || re.Code != rpc.CodeNotFound:
		f.cfg.Log.Error("查询转账时出错", "err", err, "txid", tx.ID())
		return false, errNode
	case self.Nonce > tx.Body.Nonce, chainID != tx.Body.ChainID:
		return false, nil
	default:
		// 节点里没有它，它的序号也还没用掉：以后还可能收，也可能被别的交易顶掉。
		f.cfg.Log.Warn("节点暂时不收之前那笔转账", "err", rejected, "txid", tx.ID())
		return false, errBusy
	}
}

// send 提交一笔转账。Nonce 每次都问节点，在服务器上手工用同一个账户转账也不会冲突；
// 正好撞上时节点会拒绝，等那一笔进了区块再发，见 covers。
//
// 交给节点之前先把这笔交易写进领取记录并落盘，写不进就不发：交出去之后进程可能随时
// 被停掉，没有这一行，重启之后同一个地址再来就会另发一笔。
//
// 提交后没等到答复、也查不到这笔交易时，错误之外还返回这笔交易：节点收到没有说不准，
// 调用方要把它留着。
func (f *Faucet) send(to types.Address, source string) (*types.Tx, error) {
	for attempt := 0; ; attempt++ {
		chainID, fees, err := f.chain()
		if err != nil {
			return nil, err
		}
		self, err := f.account(f.cfg.Account.Address)
		if err != nil {
			return nil, err
		}
		if !self.Registered {
			return nil, errBusy // 刚启动，登记还没进区块。
		}
		tx, err := f.cfg.Account.Pay(chainID, self.PendingNonce, to, f.cfg.Amount, fees)
		if err != nil {
			return nil, err
		}
		if err := f.covers(self, f.cfg.Amount, tx.Body.Fee); err != nil {
			f.cfg.Log.Warn("发放账户现在不能再发一笔", "reason", err, "balance", types.FormatAmount(self.Balance),
				"queued", self.PendingNonce-self.Nonce)
			return nil, err
		}
		if err := f.ledger.note(f.entry(stateSending, source, tx)); err != nil {
			f.cfg.Log.Error("领取记录写不进文件，没有发放", "err", err, "to", to)
			return nil, errNotRecorded
		}
		f.costs.add(tx.Body.Nonce, tx.Pay().Amount, tx.Body.Fee)
		err = f.submit(tx)
		if err == nil {
			return tx, nil
		}
		var rejected *rpc.Error
		if !errors.As(err, &rejected) {
			return tx, err
		}
		f.costs.forget(tx.Body.Nonce)
		f.void(source, tx)
		if attempt == 1 {
			// 一般是同一个区块里已经排满了 64 笔，下一个区块之后就有空位。
			f.cfg.Log.Warn("节点拒绝了转账", "err", rejected, "nonce", self.PendingNonce)
			return nil, errBusy
		}
	}
}

// covers 在发放账户的余额不够再发一笔时返回原因：amount 加上 fee，连同交易池里已经
// 排着的。
//
// 节点给的余额是已经上链的，排着的转账还没有从里面扣掉，节点收交易时也只拿单独
// 一笔和它比。不把排着的算进去，余额只够一笔时会连着受理几笔，多出来的要到打包时
// 才因余额不足被移出，领取人却已经被告知发出了。
//
// 排着的每一笔按它自己的数目算，不按现在的 Amount：重启时可能改过每次发放的数量。
// 有一笔不知道数目（有人同时用这个账户手工转账）时说不准够不够，返回 errBusy，等它进了
// 区块再发。
func (f *Faucet) covers(self rpc.Account, amount, fee uint64) error {
	need, known := f.costs.queued(self)
	if !known {
		return errBusy
	}
	need, c1 := bits.Add64(need, amount, 0)
	need, c2 := bits.Add64(need, fee, 0)
	if c1+c2 > 0 || self.Balance < need {
		return errOutOfFunds
	}
	return nil
}

// costs 记着发放账户经手过的转账各占用多少余额，按序号。可以并发使用。
type costs struct {
	mu sync.Mutex
	by map[uint64]uint64
}

// add 记下序号 nonce 上的一笔转账。同一个序号上有过几笔时记最多的：没等到答复的那一笔
// 和后来用同一个序号另发的那一笔，不知道节点里是哪一笔。
func (c *costs) add(nonce, amount, fee uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cost, carry := bits.Add64(amount, fee, 0)
	if carry > 0 {
		cost = math.MaxUint64
	}
	if c.by == nil {
		c.by = map[uint64]uint64{}
	}
	c.by[nonce] = max(c.by[nonce], cost)
}

// restore 从领取记录里的一行恢复。以前写的记录里没有序号，别的账户付的不相干。
func (c *costs) restore(r record, self types.Address) {
	if r.From != nil && *r.From == self {
		c.add(r.Nonce, r.Amount, r.Fee)
	}
}

// forget 在节点拒绝了一笔转账之后调用：这个序号上排着的是别的交易。
func (c *costs) forget(nonce uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.by, nonce)
}

// queued 返回交易池里排着的转账一共占用多少余额。known 为 false 表示其中有一笔不知道
// 数目。已经上链的顺便去掉。
func (c *costs) queued(self rpc.Account) (sum uint64, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for n := range c.by {
		if n < self.Nonce {
			delete(c.by, n)
		}
	}
	for n := self.Nonce; n < self.PendingNonce; n++ {
		cost, ok := c.by[n]
		if !ok {
			return 0, false
		}
		var carry uint64
		if sum, carry = bits.Add64(sum, cost, 0); carry > 0 {
			sum = math.MaxUint64
		}
	}
	return sum, true
}

// submit 提交交易。节点拒绝时返回 *rpc.Error。
func (f *Faucet) submit(tx *types.Tx) error {
	err := f.cfg.Node.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, nil)
	var re *rpc.Error
	if err == nil || (errors.As(err, &re) && re.Code == rpc.CodeTxRejected) {
		return err
	}
	// 没等到答复，不知道节点收到没有。交易 ID 是本地算的，直接去查。
	if f.cfg.Node.Call(rpc.MethodTx, rpc.TxParam{TxID: tx.ID()}, nil) == nil {
		return nil
	}
	f.cfg.Log.Error("提交转账时出错", "err", err, "txid", tx.ID())
	return errNode
}

func (f *Faucet) account(addr types.Address) (rpc.Account, error) {
	var acc rpc.Account
	if err := f.cfg.Node.Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		f.cfg.Log.Error("查询账户时出错", "err", err)
		return acc, errNode
	}
	return acc, nil
}

func (f *Faucet) chain() (string, wallet.FeeInputs, error) {
	var p rpc.ChainParams
	if err := f.cfg.Node.Call(rpc.MethodParams, nil, &p); err != nil {
		f.cfg.Log.Error("查询链参数时出错", "err", err)
		return "", wallet.FeeInputs{}, errNode
	}
	return p.ChainID, wallet.FeeInputs{BaseFee: p.Params.BaseFee, RegisterFee: p.Params.RegisterFee}, nil
}

// EnsureRegistered 在发放账户还没登记公钥时替它登记，直到登记进了区块才返回。
// 没登记的账户不能转账。节点暂时连不上时每隔 every 重试。
func (f *Faucet) EnsureRegistered(ctx context.Context, every time.Duration) error {
	for {
		done, err := f.register()
		if done {
			return nil
		}
		if err != nil {
			f.cfg.Log.Warn("登记发放账户时出错，稍后重试", "err", err)
		}
		select {
		case <-time.After(every):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (f *Faucet) register() (done bool, err error) {
	acc, err := f.account(f.cfg.Account.Address)
	if err != nil || acc.Registered {
		return acc.Registered, err
	}
	if acc.PendingNonce != acc.Nonce {
		return false, nil // 已经提交，等它进区块。
	}
	chainID, fees, err := f.chain()
	if err != nil {
		return false, err
	}
	tx, err := f.cfg.Account.Register(chainID, acc.PendingNonce, fees)
	if err != nil {
		return false, err
	}
	if err := f.submit(tx); err != nil {
		return false, err
	}
	f.cfg.Log.Info("已提交发放账户的登记", "txid", tx.ID())
	return false, nil
}
