package wallet

import (
	"errors"
	"math/bits"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// FeeInputs 是估算手续费需要的链参数。
type FeeInputs struct {
	BaseFee     uint64
	RegisterFee uint64
	// Tip 是在最低手续费之上自愿多付的数额，用于提高打包优先级。
	Tip uint64
}

// EstimateFee 在签名前算出手续费。
//
// 最低手续费等于固定部分加完整签名交易的字节数，而手续费本身也是交易的
// 一个字段，它的数值会影响编码长度。签名长度是固定的，所以可以不签名就算出
// 总长度：先假设一个手续费，算出长度和应付手续费，再代回去，直到两者一致。
// 手续费只增不减，至多几轮就稳定。
func EstimateFee(body types.TxBody, in FeeInputs, algs ...crypto.AlgID) (uint64, error) {
	tooBig := errors.New("手续费超出 64 位，无法表示")
	fixed, carry := bits.Add64(in.BaseFee, in.Tip, 0)
	if carry != 0 {
		return 0, tooBig
	}
	if body.Type == types.TxRegister {
		if fixed, carry = bits.Add64(fixed, in.RegisterFee, 0); carry != 0 {
			return 0, tooBig
		}
	}
	fee := body.Fee
	for i := 0; i < 8; i++ {
		body.Fee = fee
		size, err := types.SignedSize(body, algs...)
		if err != nil {
			return 0, err
		}
		need, carry := bits.Add64(fixed, uint64(size), 0)
		if carry != 0 {
			return 0, tooBig
		}
		if need == fee {
			return fee, nil
		}
		fee = need
	}
	return 0, errors.New("手续费估算没有收敛")
}

func (a *Account) signers(algs []crypto.AlgID) ([]*crypto.Signer, error) {
	out := make([]*crypto.Signer, len(algs))
	for i, alg := range algs {
		s, err := a.Signer(alg)
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func (a *Account) build(body types.TxBody, in FeeInputs, algs ...crypto.AlgID) (*types.Tx, error) {
	fee, err := EstimateFee(body, in, algs...)
	if err != nil {
		return nil, err
	}
	body.Fee = fee
	signers, err := a.signers(algs)
	if err != nil {
		return nil, err
	}
	return types.SignTx(body, signers...)
}

// Register 构造并签署 REGISTER。两把签名密钥都要签，证明都由本人持有。
func (a *Account) Register(chainID string, nonce uint64, in FeeInputs) (*types.Tx, error) {
	body := types.TxBody{
		Version: types.TxVersion,
		ChainID: chainID,
		Type:    types.TxRegister,
		Sender:  a.Address,
		Nonce:   nonce,
		Payload: codec.MustMarshal(a.Keys),
	}
	return a.build(body, in, crypto.AlgMLDSA44, crypto.AlgSLHDSA128s)
}

// Pay 构造并签署 PAY。普通支付只用 ML-DSA-44。
func (a *Account) Pay(chainID string, nonce uint64, to types.Address, amount uint64, in FeeInputs) (*types.Tx, error) {
	if amount == 0 {
		return nil, errors.New("转账金额必须为正")
	}
	body := types.TxBody{
		Version: types.TxVersion,
		ChainID: chainID,
		Type:    types.TxPay,
		Sender:  a.Address,
		Nonce:   nonce,
		Payload: codec.MustMarshal(types.PayPayload{To: to, Amount: amount}),
	}
	return a.build(body, in, crypto.AlgMLDSA44)
}

func (a *Account) buildAssetTx(chainID string, nonce uint64, typ types.TxType, payload any, algs []crypto.AlgID, in FeeInputs) (*types.Tx, error) {
	body := types.TxBody{
		Version: types.TxVersion,
		ChainID: chainID,
		Type:    typ,
		Sender:  a.Address,
		Nonce:   nonce,
		Payload: codec.MustMarshal(payload),
	}
	return a.build(body, in, algs...)
}

// Issue 构造并签署 ISSUE。algs 是这张仓单的等级要求的签名算法：
// 存证天数达到链的阈值时两把签名密钥都要签。
func (a *Account) Issue(chainID string, nonce uint64, p types.IssuePayload, algs []crypto.AlgID, in FeeInputs) (*types.Tx, error) {
	if p.RetentionDays == 0 || p.RetentionDays > types.MaxRetentionDays {
		return nil, errors.New("存证天数必须在 1 到 36500 之间")
	}
	return a.buildAssetTx(chainID, nonce, types.TxIssue, p, algs, in)
}

// Transfer 构造并签署 TRANSFER。algs 取自仓单记录里的等级。
func (a *Account) Transfer(chainID string, nonce uint64, p types.TransferPayload, algs []crypto.AlgID, in FeeInputs) (*types.Tx, error) {
	if p.To == a.Address {
		return nil, errors.New("不能把仓单转给自己")
	}
	return a.buildAssetTx(chainID, nonce, types.TxTransfer, p, algs, in)
}

// Redeem 构造并签署 REDEEM。algs 取自仓单记录里的等级。
func (a *Account) Redeem(chainID string, nonce uint64, p types.RedeemPayload, algs []crypto.AlgID, in FeeInputs) (*types.Tx, error) {
	return a.buildAssetTx(chainID, nonce, types.TxRedeem, p, algs, in)
}
