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

	ErrRetentionDays          = errors.New("存证天数必须在 1 到 36500 之间")
	ErrAssetExists            = errors.New("资产 ID 已存在")
	ErrAssetNotFound          = errors.New("仓单不存在")
	ErrAssetRedeemed          = errors.New("仓单已核销，不能再转移或核销")
	ErrNotHolder              = errors.New("发送者不是仓单的当前持有人")
	ErrSelfTransfer           = errors.New("不能把仓单转给自己")
	ErrRecipientNotRegistered = errors.New("接收方尚未登记公钥")
)

// NonceError 表示交易的 Nonce 与账户当前值不同。
type NonceError struct {
	Expected, Got uint64
}

func (e *NonceError) Error() string {
	return fmt.Sprintf("Nonce 不符：账户当前为 %d，交易为 %d", e.Expected, e.Got)
}

// ReadError 表示检查一笔交易时没能读出已确认的状态。
type ReadError struct{ Err error }

func (e *ReadError) Error() string { return "读取已确认的状态失败：" + e.Err.Error() }

func (e *ReadError) Unwrap() error { return e.Err }

// AssetVersionError 表示交易签署的资产版本号与仓单当前版本不同。
type AssetVersionError struct {
	Current, Got uint64
}

func (e *AssetVersionError) Error() string {
	return fmt.Sprintf("资产版本不符：仓单当前为 %d，交易签署的是 %d", e.Current, e.Got)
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

// Tier 返回存证天数在本链策略下对应的签名等级。
func (e *Executor) Tier(retentionDays uint32) types.SigTier {
	return types.TierFor(retentionDays, e.Params.DualSigMinDays)
}

// staticAlgs 返回不读状态就能确定的签名要求。
//
// TRANSFER 和 REDEEM 的要求记在仓单里，这里无法确定，第二个返回值为 false。
// 它们的等级在执行时从已确认的仓单记录读取，交易自己说了不算。
func (e *Executor) staticAlgs(tx *types.Tx) ([]crypto.AlgID, bool) {
	switch tx.Body.Type {
	case types.TxRegister:
		// 登记时两把签名密钥都要证明持有。
		return types.TierDual.Algs(), true
	case types.TxIssue:
		return e.Tier(tx.Issue().RetentionDays).Algs(), true
	case types.TxTransfer, types.TxRedeem:
		return nil, false
	default:
		return types.TierSingle.Algs(), true
	}
}

// hasExactly 报告交易携带的签名算法集合是否恰好等于 required。
// 少了是缺签，多了也拒绝。
func hasExactly(tx *types.Tx, required []crypto.AlgID) bool {
	if len(tx.Sigs) != len(required) {
		return false
	}
	for i, s := range tx.Sigs {
		if s.Alg != required[i] {
			return false
		}
	}
	return true
}

// satAdd 返回 a+b，超出 64 位时返回最大值。
func satAdd(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return ^uint64(0)
	}
	return sum
}

// FixedFee 返回手续费里与交易长度无关的部分。
//
// 创世参数校验保证了这里和 MinFee 的加法不会溢出。仍然用饱和加法：
// 万一参数没有经过校验，结果是谁也付不起的最大值，而不是回绕成一个小数。
func (e *Executor) FixedFee(tx *types.Tx) uint64 {
	if tx.Body.Type == types.TxRegister {
		return satAdd(e.Params.BaseFee, e.Params.RegisterFee)
	}
	return e.Params.BaseFee
}

// MinFee 返回这笔交易的最低手续费：固定部分加完整编码的字节数。
func (e *Executor) MinFee(tx *types.Tx) uint64 {
	return satAdd(e.FixedFee(tx), uint64(tx.Size()))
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
	if issue := tx.Issue(); issue != nil {
		// 等级由天数决定，所以先确认天数有效。
		if issue.RetentionDays == 0 || issue.RetentionDays > types.MaxRetentionDays {
			return ErrRetentionDays
		}
	}
	if required, ok := e.staticAlgs(tx); ok {
		if !hasExactly(tx, required) {
			return ErrSigPolicy
		}
	} else if tx.Sigs[0].Alg != crypto.AlgMLDSA44 {
		// 仓单操作不论等级都要有 ML-DSA-44。是否还需要 SLH-DSA 要读仓单才知道。
		return ErrSigPolicy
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
	case types.TxTransfer:
		if tx.Transfer().To == tx.Body.Sender {
			return ErrSelfTransfer
		}
	}
	return nil
}

// AssetReader 读取已确认的仓单。
type AssetReader interface {
	Asset(id codec.Hash) (*types.Asset, error)
}

// Precheck 在交易进入交易池之前，对照已确认状态检查 TRANSFER 和 REDEEM。
//
// 它只拒绝今后也不可能生效的交易。同一个发送者排在前面的交易可能改变仓单，
// 例如先签发再转移，所以这里不要求仓单已经存在，也不要求版本号已经对上。
// 签名等级是例外：它在签发后不变，仓单一旦已确认就可以立刻判断。
//
// 仓单读不出来时返回 *ReadError。它只说明这一次没有查成，不说明交易不成立。
func (e *Executor) Precheck(r AssetReader, tx *types.Tx) error {
	var id codec.Hash
	var expected uint64
	switch tx.Body.Type {
	case types.TxTransfer:
		id, expected = tx.Transfer().AssetID, tx.Transfer().ExpectedVersion
	case types.TxRedeem:
		id, expected = tx.Redeem().AssetID, tx.Redeem().ExpectedVersion
	default:
		return nil
	}
	a, err := r.Asset(id)
	if err != nil {
		return &ReadError{err}
	}
	if a == nil {
		return nil
	}
	if !hasExactly(tx, a.Tier.Algs()) {
		return fmt.Errorf("%w：该仓单要求 %v", ErrSigPolicy, a.Tier.Algs())
	}
	if a.Status != types.AssetActive {
		return ErrAssetRedeemed
	}
	if expected < a.Version {
		return &AssetVersionError{Current: a.Version, Got: expected}
	}
	if expected == a.Version && a.Holder != tx.Body.Sender {
		return ErrNotHolder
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
	// 这一块的手续费之和连同出块奖励要一起记到提议者名下，加上这一笔之后不能溢出。
	// 在这里就拦住：等到结算时才发现的话，整个区块都组不出来，这笔交易还留在
	// 交易池里，下一块照样组不出来。
	if sum, carry := bits.Add64(o.fees, fee, 0); carry != 0 {
		return ErrOverflow
	} else if _, carry := bits.Add64(sum, e.Params.BlockReward, 0); carry != 0 {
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
		if err := e.verifySender(o, tx, sigsVerified); err != nil {
			return err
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

	case types.TxIssue:
		if !acc.Registered {
			return ErrNotRegistered
		}
		if acc.Balance < fee {
			return ErrInsufficientBalance
		}
		p := tx.Issue()
		id := types.NewAssetID(e.ChainID, sender, tx.Body.Nonce)
		existing, err := o.Asset(id)
		if err != nil {
			return err
		}
		if existing != nil {
			return ErrAssetExists
		}
		if err := e.requireRegistered(o, sender, p.Holder); err != nil {
			return err
		}
		if err := e.verifySender(o, tx, sigsVerified); err != nil {
			return err
		}
		acc.Balance -= fee
		acc.Nonce++
		o.SetAccount(sender, acc)
		o.SetAsset(id, types.Asset{
			Issuer:        sender,
			Holder:        p.Holder,
			Commitment:    p.Commitment,
			RetentionDays: p.RetentionDays,
			PolicyVersion: types.PolicyVersion,
			Tier:          e.Tier(p.RetentionDays),
			Status:        types.AssetActive,
			Version:       0,
		}, AssetEvent{Kind: AssetIssued, TxID: tx.ID(), To: p.Holder})

	case types.TxTransfer:
		p := tx.Transfer()
		a, err := e.checkAssetOp(o, tx, acc, p.AssetID, p.ExpectedVersion)
		if err != nil {
			return err
		}
		if err := e.requireRegistered(o, sender, p.To); err != nil {
			return err
		}
		if err := e.verifySender(o, tx, sigsVerified); err != nil {
			return err
		}
		acc.Balance -= fee
		acc.Nonce++
		o.SetAccount(sender, acc)
		a.Holder = p.To
		a.Version++
		o.SetAsset(p.AssetID, *a, AssetEvent{Kind: AssetTransferred, TxID: tx.ID(), From: sender, To: p.To})

	case types.TxRedeem:
		p := tx.Redeem()
		a, err := e.checkAssetOp(o, tx, acc, p.AssetID, p.ExpectedVersion)
		if err != nil {
			return err
		}
		if err := e.verifySender(o, tx, sigsVerified); err != nil {
			return err
		}
		acc.Balance -= fee
		acc.Nonce++
		o.SetAccount(sender, acc)
		a.Status = types.AssetRedeemed
		a.Version++
		o.SetAsset(p.AssetID, *a, AssetEvent{Kind: AssetRedeemedEvent, TxID: tx.ID(), From: sender, To: sender})

	default:
		return fmt.Errorf("未知的交易类型 %d", uint8(tx.Body.Type))
	}

	o.fees += fee
	return nil
}

// checkAssetOp 做 TRANSFER 和 REDEEM 共有的检查，返回仓单的副本。
//
// 顺序由便宜到贵，签名等级放在最后：发送者已登记、付得起手续费、仓单存在、
// 仍然有效、发送者是持有人、版本号对得上，最后才核对交易带的签名算法是否
// 恰好等于仓单记录里的等级。验签由调用方在这之后进行。
func (e *Executor) checkAssetOp(o *Overlay, tx *types.Tx, acc Account, id codec.Hash, expected uint64) (*types.Asset, error) {
	if !acc.Registered {
		return nil, ErrNotRegistered
	}
	if acc.Balance < tx.Body.Fee {
		return nil, ErrInsufficientBalance
	}
	a, err := o.Asset(id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrAssetNotFound
	}
	if a.Status != types.AssetActive {
		return nil, ErrAssetRedeemed
	}
	if a.Holder != tx.Body.Sender {
		return nil, ErrNotHolder
	}
	if a.Version != expected {
		return nil, &AssetVersionError{Current: a.Version, Got: expected}
	}
	if !hasExactly(tx, a.Tier.Algs()) {
		return nil, fmt.Errorf("%w：该仓单要求 %v", ErrSigPolicy, a.Tier.Algs())
	}
	return a, nil
}

// requireRegistered 确认仓单的接收方已经登记了公钥。发送者自己不必再查。
func (e *Executor) requireRegistered(o *Overlay, sender, who types.Address) error {
	if who == sender {
		return nil
	}
	acc, err := o.Account(who)
	if err != nil {
		return err
	}
	if !acc.Registered {
		return ErrRecipientNotRegistered
	}
	return nil
}

// verifySender 用发送者登记的公钥验证交易签名，已经验过的直接通过。
func (e *Executor) verifySender(o *Overlay, tx *types.Tx, sigsVerified bool) error {
	if sigsVerified {
		return nil
	}
	keys, err := o.Keys(tx.Body.Sender)
	if err != nil {
		return err
	}
	return e.VerifySigs(tx, keys)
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
