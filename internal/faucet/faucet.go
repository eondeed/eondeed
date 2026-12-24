// Package faucet 给测试网的新账户发少量测试币，让它们付得起第一笔手续费。
package faucet

import (
	"context"
	"errors"
	"log/slog"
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
	// turn 里有一个位置，拿到的人才能查限额和转账，所以 ledger 不用另外加锁。
	turn   chan struct{}
	ledger *ledger

	infoMu  sync.Mutex
	infoAt  time.Time
	info    Info
	infoErr error
}

// New 打开领取记录。用完要 Close。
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
	return &Faucet{cfg: cfg, ledger: l, turn: make(chan struct{}, 1)}, nil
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
			Available: acc.Balance >= f.cfg.Amount+feeReserve,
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
	id, err := f.send(to)
	if err != nil {
		return codec.Hash{}, err
	}
	rec := record{TimeMs: f.cfg.Now().UnixMilli(), Address: to, Source: source, Amount: f.cfg.Amount, TxID: id}
	if err := f.ledger.add(rec); err != nil {
		// 币已经发出，照常告诉领取人。重启后会少算这一次。
		f.cfg.Log.Error("领取记录写不进文件", "err", err, "txid", id)
	}
	f.cfg.Log.Info("已发放", "to", to, "txid", id)
	return id, nil
}

// send 提交一笔转账。Nonce 每次都问节点，在服务器上手工用同一个账户转账也不会冲突；
// 正好撞上时节点会拒绝，再问一次重做。
func (f *Faucet) send(to types.Address) (codec.Hash, error) {
	for attempt := 0; ; attempt++ {
		chainID, fees, err := f.chain()
		if err != nil {
			return codec.Hash{}, err
		}
		self, err := f.account(f.cfg.Account.Address)
		if err != nil {
			return codec.Hash{}, err
		}
		if !self.Registered {
			return codec.Hash{}, errBusy // 刚启动，登记还没进区块。
		}
		tx, err := f.cfg.Account.Pay(chainID, self.PendingNonce, to, f.cfg.Amount, fees)
		if err != nil {
			return codec.Hash{}, err
		}
		if self.Balance < f.cfg.Amount+tx.Body.Fee {
			f.cfg.Log.Error("发放账户的余额不足", "balance", types.FormatAmount(self.Balance))
			return codec.Hash{}, errOutOfFunds
		}
		err = f.submit(tx)
		if err == nil {
			return tx.ID(), nil
		}
		var rejected *rpc.Error
		if !errors.As(err, &rejected) {
			return codec.Hash{}, err
		}
		if attempt == 1 {
			// 一般是同一个区块里已经排满了 64 笔，下一个区块之后就有空位。
			f.cfg.Log.Warn("节点拒绝了转账", "err", rejected, "nonce", self.PendingNonce)
			return codec.Hash{}, errBusy
		}
	}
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
