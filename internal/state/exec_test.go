package state

import (
	"errors"
	"math"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// 一个区块的手续费连同出块奖励要一起记给提议者。手续费大到加上奖励就超出 64 位的
// 交易，试执行时就要拒绝：留到结算才发现的话，带着它的区块永远组不出来。
//
// 创世规则已经保证正常的链上没有这么多钱（internal/types 的
// TestGenesisSupplyLeavesRoomForRewards），所以这里直接在状态上构造，不经过创世。
func TestApplyRejectsFeeLeavingNoRoomForReward(t *testing.T) {
	const chainID = "state-test"
	m, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		t.Fatal(err)
	}
	s, err := crypto.GenerateSigner(crypto.AlgSLHDSA128s)
	if err != nil {
		t.Fatal(err)
	}
	k, err := crypto.GenerateKEM()
	if err != nil {
		t.Fatal(err)
	}
	keys := &types.AccountKeys{MLDSAPub: m.Public(), SLHDSAPub: s.Public(), KEMPub: k.Public()}
	rich := keys.Address()
	proposer := types.Address{1}
	params := types.DefaultParams()
	e := NewExecutor(chainID, params, nil)

	fresh := func() *Overlay {
		o := NewOverlay(NewView(emptyBackend{}, codec.Hash{}))
		o.SetAccount(rich, Account{Balance: math.MaxUint64, Registered: true})
		o.SetKeys(rich, keys)
		return o
	}
	pay := func(fee uint64) *types.Tx {
		tx, err := types.SignTx(types.TxBody{
			Version: types.TxVersion, ChainID: chainID, Type: types.TxPay,
			Sender: rich, Fee: fee,
			Payload: codec.MustMarshal(types.PayPayload{To: proposer, Amount: 1}),
		}, m)
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}

	// 手续费本身放得下，加上出块奖励就放不下。
	o := fresh()
	if err := e.Apply(o, pay(math.MaxUint64-1)); !errors.Is(err, ErrOverflow) {
		t.Fatalf("手续费加出块奖励会溢出的交易应当因溢出被拒绝，实际: %v", err)
	}
	if acc, _ := o.Account(rich); acc.Nonce != 0 || acc.Balance != math.MaxUint64 || o.Fees() != 0 {
		t.Fatalf("被拒绝的交易不应留下任何改动: %+v，手续费累计 %d", acc, o.Fees())
	}
	// 没有这笔交易，区块照常结算。
	if err := e.Finalize(o, proposer); err != nil {
		t.Fatalf("拒绝之后区块应当能结算: %v", err)
	}

	// 刚好放得下的最大手续费：照常执行，结算时奖励和手续费都记给提议者。
	o = fresh()
	fee := math.MaxUint64 - params.BlockReward - 1
	if err := e.Apply(o, pay(fee)); err != nil {
		t.Fatalf("手续费加出块奖励刚好不溢出的交易应当被接受: %v", err)
	}
	if err := e.Finalize(o, proposer); err != nil {
		t.Fatalf("结算失败: %v", err)
	}
	// 提议者：收款 1，加手续费，加出块奖励，合计正好是 64 位的最大值。
	if acc, _ := o.Account(proposer); acc.Balance != math.MaxUint64 {
		t.Fatalf("提议者余额 %d，应为 %d", acc.Balance, uint64(math.MaxUint64))
	}
}
