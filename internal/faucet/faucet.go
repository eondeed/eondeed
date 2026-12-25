// Package faucet 给测试网的新账户发少量测试币，让它们付得起第一笔手续费。
package faucet

import (
	"context"
	"errors"
	"log/slog"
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
	// 最多记着这么多笔没等到答复的转账，见 Faucet.unsettled。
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
	errNode       = &Error{Status: http.StatusBadGateway, Code: "node_unreachable", Message: "节点没有响应"}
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
	// 同一个地址再来领时重交这一笔，不另造一笔，见 resume。只在内存里，重启后清空。
	unsettled map[types.Address]unsettled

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
	return &Faucet{cfg: cfg, ledger: l, turn: make(chan struct{}, 1), unsettled: map[types.Address]unsettled{}}, nil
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
			Available: covers(acc, f.cfg.Amount, feeReserve),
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
			delete(f.unsettled, to)
			if settled {
				f.record(to, u.source, u.tx.ID())
				return u.tx.ID(), nil
			}
			// 那一笔不会再上链了，当作没发过，照常往下走。
		case f.cfg.Now().Sub(u.at) < Window:
			return codec.Hash{}, err
		default:
			// 一个周期过去还是弄不清，不再让它挡着这个地址。
			f.cfg.Log.Warn("放弃一笔始终没有结果的转账", "to", to, "txid", u.tx.ID())
			delete(f.unsettled, to)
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
	tx, err := f.send(to)
	if err != nil {
		if tx != nil {
			f.keep(to, source, tx)
		}
		return codec.Hash{}, err
	}
	f.record(to, source, tx.ID())
	return tx.ID(), nil
}

// record 把一次领取记进领取记录。
func (f *Faucet) record(to types.Address, source string, id codec.Hash) {
	rec := record{TimeMs: f.cfg.Now().UnixMilli(), Address: to, Source: source, Amount: f.cfg.Amount, TxID: id}
	if err := f.ledger.add(rec); err != nil {
		// 币已经发出，照常告诉领取人。重启后会少算这一次。
		f.cfg.Log.Error("领取记录写不进文件", "err", err, "txid", id)
	}
	f.cfg.Log.Info("已发放", "to", to, "txid", id)
}

// keep 记下一笔没等到答复的转账，等这个地址再来时处理。
func (f *Faucet) keep(to types.Address, source string, tx *types.Tx) {
	now := f.cfg.Now()
	if len(f.unsettled) >= maxUnsettled {
		for a, u := range f.unsettled {
			if now.Sub(u.at) >= Window {
				delete(f.unsettled, a)
			}
		}
	}
	if len(f.unsettled) >= maxUnsettled {
		// 节点长时间时好时坏才会攒到这么多。不记的话这个地址重试时会另发一笔。
		f.cfg.Log.Error("没有结果的转账太多，这一笔不再记着", "to", to, "txid", tx.ID())
		return
	}
	f.unsettled[to] = unsettled{tx: tx, source: source, at: now}
	f.cfg.Log.Warn("转账提交后没有等到答复，先记着", "to", to, "txid", tx.ID())
}

// resume 把一笔没等到答复的转账原样再交一次，弄清它的下落。
//
// settled 为 true 表示它在交易池里或者已经上链，可以记账了。settled 为 false 而
// err 为 nil 表示它不会再上链：它的序号已经被别的交易用掉。其余情况返回错误，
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
	self, err := f.account(f.cfg.Account.Address)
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
	case self.Nonce > tx.Body.Nonce:
		return false, nil
	default:
		// 节点里没有它，它的序号也还没用掉：以后还可能收，也可能被别的交易顶掉。
		f.cfg.Log.Warn("节点暂时不收之前那笔转账", "err", rejected, "txid", tx.ID())
		return false, errBusy
	}
}

// send 提交一笔转账。Nonce 每次都问节点，在服务器上手工用同一个账户转账也不会冲突；
// 正好撞上时节点会拒绝，再问一次重做。
//
// 提交后没等到答复、也查不到这笔交易时，错误之外还返回这笔交易：节点收到没有说不准，
// 调用方要把它留着。
func (f *Faucet) send(to types.Address) (*types.Tx, error) {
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
		if !covers(self, f.cfg.Amount, tx.Body.Fee) {
			f.cfg.Log.Error("发放账户的余额不足", "balance", types.FormatAmount(self.Balance),
				"queued", self.PendingNonce-self.Nonce)
			return nil, errOutOfFunds
		}
		err = f.submit(tx)
		if err == nil {
			return tx, nil
		}
		var rejected *rpc.Error
		if !errors.As(err, &rejected) {
			return tx, err
		}
		if attempt == 1 {
			// 一般是同一个区块里已经排满了 64 笔，下一个区块之后就有空位。
			f.cfg.Log.Warn("节点拒绝了转账", "err", rejected, "nonce", self.PendingNonce)
			return nil, errBusy
		}
	}
}

// covers 报告发放账户的余额够不够再发一笔：amount 加上 fee，连同交易池里已经排着的。
//
// 节点给的余额是已经上链的，排着的转账还没有从里面扣掉，节点收交易时也只拿单独
// 一笔和它比。不把排着的算进去，余额只够一笔时会连着受理几笔，多出来的要到打包时
// 才因余额不足被移出，领取人却已经被告知发出了。排着的每一笔都按这里的一笔算；
// 有人同时用这个账户手工转了别的数目时，这只是个估计。
func covers(self rpc.Account, amount, fee uint64) bool {
	queued := uint64(0)
	if self.PendingNonce > self.Nonce {
		queued = self.PendingNonce - self.Nonce
	}
	each, carry := bits.Add64(amount, fee, 0)
	hi, need := bits.Mul64(each, queued+1)
	return carry == 0 && hi == 0 && self.Balance >= need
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
