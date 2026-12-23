package state

import (
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"sync"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// 交易被拒绝的原因。调用方用 errors.Is 判断。
var (
	ErrChainID             = errors.New("链 ID 与本链不符")
	ErrTxTooLarge          = errors.New("交易超过字节上限")
	ErrFeeTooLow           = errors.New("手续费低于最低值")
	ErrSigPolicy           = errors.New("签名算法集合不符合该交易的要求")
	ErrAddressMismatch     = errors.New("发送者地址与公钥不符")
	ErrZeroAmount          = errors.New("转账金额必须为正")
	ErrNotRegistered       = errors.New("发送者尚未登记公钥")
	ErrAlreadyRegistered   = errors.New("账户已登记，公钥不可更换")
	ErrInsufficientBalance = errors.New("余额不足")
	ErrOverflow            = errors.New("金额溢出")
)

// NonceError 表示交易的 Nonce 与账户当前值不同。
type NonceError struct {
	Expected, Got uint64
}

func (e *NonceError) Error() string {
	return fmt.Sprintf("Nonce 不符：账户当前为 %d，交易为 %d", e.Expected, e.Got)
}

// Executor 按协议参数检查并执行交易。它本身没有可变状态，可以并发使用。
type Executor struct {
	ChainID string
	Params  types.Params
	cache   *SigCache
}

// NewExecutor 创建执行器。cache 可以为 nil。
func NewExecutor(chainID string, params types.Params, cache *SigCache) *Executor {
	return &Executor{ChainID: chainID, Params: params, cache: cache}
}

// RequiredAlgs 返回这笔交易必须携带的签名算法集合，升序。
// 交易携带的集合必须与它完全相同：少了是缺签，多了也拒绝。
func (e *Executor) RequiredAlgs(tx *types.Tx) []crypto.AlgID {
	switch tx.Body.Type {
	case types.TxRegister:
		// 登记时两把签名密钥都要证明持有。
		return []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgSLHDSA128s}
	default:
		return []crypto.AlgID{crypto.AlgMLDSA44}
	}
}

// FixedFee 返回手续费里与交易长度无关的部分。
func (e *Executor) FixedFee(tx *types.Tx) uint64 {
	if tx.Body.Type == types.TxRegister {
		return e.Params.BaseFee + e.Params.RegisterFee
	}
	return e.Params.BaseFee
}

// MinFee 返回这笔交易的最低手续费：固定部分加完整编码的字节数。
func (e *Executor) MinFee(tx *types.Tx) uint64 {
	return e.FixedFee(tx) + uint64(tx.Size())
}

// CheckBasic 做不依赖账户状态的检查：链 ID、长度、最低手续费、签名算法
// 集合，以及各类型载荷自身的约束。
func (e *Executor) CheckBasic(tx *types.Tx) error {
	if tx.Body.ChainID != e.ChainID {
		return ErrChainID
	}
	if uint64(tx.Size()) > e.Params.MaxTxBytes {
		return ErrTxTooLarge
	}
	if min := e.MinFee(tx); tx.Body.Fee < min {
		return fmt.Errorf("%w：至少 %d，实际 %d", ErrFeeTooLow, min, tx.Body.Fee)
	}
	required := e.RequiredAlgs(tx)
	if len(tx.Sigs) != len(required) {
		return ErrSigPolicy
	}
	for i, s := range tx.Sigs {
		if s.Alg != required[i] {
			return ErrSigPolicy
		}
	}
	switch tx.Body.Type {
	case types.TxRegister:
		keys := tx.Register()
		if err := keys.Validate(); err != nil {
			return err
		}
		if keys.Address() != tx.Body.Sender {
			return ErrAddressMismatch
		}
	case types.TxPay:
		if tx.Pay().Amount == 0 {
			return ErrZeroAmount
		}
	}
	return nil
}

// VerifySigs 用发送者的公钥验证交易上的全部签名。
// 它先核对公钥与发送者地址的绑定，再逐项验签。
func (e *Executor) VerifySigs(tx *types.Tx, keys *types.AccountKeys) error {
	if e.cache.Has(tx.WID()) {
		return nil
	}
	if err := e.verifySigs(tx, keys); err != nil {
		return err
	}
	e.cache.Add(tx.WID())
	return nil
}

func (e *Executor) verifySigs(tx *types.Tx, keys *types.AccountKeys) error {
	if keys == nil {
		return ErrNotRegistered
	}
	if keys.Address() != tx.Body.Sender {
		return ErrAddressMismatch
	}
	for _, s := range tx.Sigs {
		pub, err := keys.SigningKey(s.Alg)
		if err != nil {
			return err
		}
		if err := crypto.Verify(s.Alg, pub, tx.SignBytes(), s.Sig, codec.CtxTx); err != nil {
			return fmt.Errorf("%s: %w", s.Alg, err)
		}
	}
	return nil
}

// Apply 在覆盖层上执行一笔交易。所有检查都在改动状态之前完成，
// 所以返回错误时覆盖层保持原样。
func (e *Executor) Apply(o *Overlay, tx *types.Tx) error {
	return e.apply(o, tx, false)
}

func (e *Executor) apply(o *Overlay, tx *types.Tx, sigsVerified bool) error {
	if err := e.CheckBasic(tx); err != nil {
		return err
	}
	sender := tx.Body.Sender
	fee := tx.Body.Fee
	acc, err := o.Account(sender)
	if err != nil {
		return err
	}
	if tx.Body.Nonce != acc.Nonce {
		return &NonceError{Expected: acc.Nonce, Got: tx.Body.Nonce}
	}
	if _, carry := bits.Add64(o.fees, fee, 0); carry != 0 {
		return ErrOverflow
	}

	switch tx.Body.Type {
	case types.TxRegister:
		if acc.Registered {
			return ErrAlreadyRegistered
		}
		if acc.Balance < fee {
			return ErrInsufficientBalance
		}
		keys := tx.Register()
		if !sigsVerified {
			if err := e.VerifySigs(tx, keys); err != nil {
				return err
			}
		}
		acc.Balance -= fee
		acc.Nonce++
		acc.Registered = true
		o.SetAccount(sender, acc)
		o.SetKeys(sender, keys)

	case types.TxPay:
		if !acc.Registered {
			return ErrNotRegistered
		}
		p := tx.Pay()
		total, carry := bits.Add64(fee, p.Amount, 0)
		if carry != 0 || acc.Balance < total {
			return ErrInsufficientBalance
		}
		var recv Account
		if p.To != sender {
			recv, err = o.Account(p.To)
			if err != nil {
				return err
			}
			if _, carry := bits.Add64(recv.Balance, p.Amount, 0); carry != 0 {
				return ErrOverflow
			}
		}
		if !sigsVerified {
			keys, err := o.Keys(sender)
			if err != nil {
				return err
			}
			if err := e.VerifySigs(tx, keys); err != nil {
				return err
			}
		}
		acc.Nonce++
		if p.To == sender {
			acc.Balance -= fee // 转给自己，只扣手续费
			o.SetAccount(sender, acc)
		} else {
			acc.Balance -= total
			recv.Balance += p.Amount
			o.SetAccount(sender, acc)
			o.SetAccount(p.To, recv)
		}

	default:
		return fmt.Errorf("未知的交易类型 %d", uint8(tx.Body.Type))
	}

	o.fees += fee
	return nil
}

// Finalize 在区块末尾把出块奖励和本块手续费记给提议者。
func (e *Executor) Finalize(o *Overlay, proposer types.Address) error {
	total, carry := bits.Add64(o.fees, e.Params.BlockReward, 0)
	if carry != 0 {
		return ErrOverflow
	}
	return o.Credit(proposer, total)
}

// ExecuteBlock 在 base 上按顺序执行一个区块的全部交易并记入奖励。
// 任何一笔交易无效，整个区块无效，不产生任何状态改动。
func (e *Executor) ExecuteBlock(base *View, proposer types.Address, txs []*types.Tx) (*Result, error) {
	verified := e.preVerify(base, txs)
	o := NewOverlay(base)
	for i, tx := range txs {
		if err := e.apply(o, tx, verified[i]); err != nil {
			return nil, fmt.Errorf("第 %d 笔交易 %s 无效: %w", i, tx.ID().Short(), err)
		}
	}
	if err := e.Finalize(o, proposer); err != nil {
		return nil, err
	}
	return o.Commit()
}

// preVerify 并行验证一个区块里所有交易的签名，返回每笔是否通过。
// 没通过或找不到公钥的交易会在顺序执行时再验一次，由那里给出确切的错误。
func (e *Executor) preVerify(base *View, txs []*types.Tx) []bool {
	ok := make([]bool, len(txs))
	type job struct {
		i    int
		keys *types.AccountKeys
	}
	var jobs []job
	// 同一区块里先登记后使用的账户，公钥取自前面的 REGISTER。
	inBlock := map[types.Address]*types.AccountKeys{}
	for i, tx := range txs {
		if e.cache.Has(tx.WID()) {
			ok[i] = true
			continue
		}
		sender := tx.Body.Sender
		var keys *types.AccountKeys
		if reg := tx.Register(); reg != nil {
			keys = reg
			if _, seen := inBlock[sender]; !seen {
				inBlock[sender] = reg
			}
		} else if k, seen := inBlock[sender]; seen {
			keys = k
		} else {
			keys, _ = base.Keys(sender)
		}
		if keys != nil {
			jobs = append(jobs, job{i: i, keys: keys})
		}
	}
	if len(jobs) == 0 {
		return ok
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > len(jobs) {
		workers = len(jobs)
	}
	ch := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				if e.verifySigs(txs[j.i], j.keys) == nil {
					ok[j.i] = true
					e.cache.Add(txs[j.i].WID())
				}
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	return ok
}
