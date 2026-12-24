package bench

import (
	"crypto/sha3"
	"fmt"

	"eondeed/internal/chain"
	"eondeed/internal/crypto"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// Genesis 返回一份能执行这份负载的创世配置：负载里的账户在创世即已登记，
// 签名策略取自负载的参数，验证者由调用方给出。
func (w *Workload) Genesis(vals []types.Validator, timeMs int64) (*types.Genesis, error) {
	params := types.DefaultParams()
	params.DualSigMinDays = w.Manifest.Spec.DualSigMinDays
	params.BaseFee = w.Manifest.Spec.BaseFee
	gen := &types.Genesis{
		ChainID:    w.Manifest.Spec.ChainID,
		TimeMs:     timeMs,
		Params:     params,
		Alloc:      w.Accounts,
		Validators: vals,
	}
	if err := gen.Validate(); err != nil {
		return nil, fmt.Errorf("创世配置无效: %w", err)
	}
	return gen, nil
}

// Check 在内存里起一条只有一个验证者的链，按负载的顺序把全部交易提交、
// 打包、执行一遍。任何一笔进不了交易池或进不了区块都返回错误。
//
// 它确认的是：每笔交易的签名集合符合这条链的策略，Nonce、仓单版本号和
// 手续费都对得上，整份负载从头到尾能被一条刚从创世启动的链接受。
func (w *Workload) Check() error {
	spec := &w.Manifest.Spec
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		return err
	}
	// 出块账户用一个负载之外的地址，免得出块奖励改动负载账户的余额。
	op := types.Address(sha3.Sum384([]byte("rwa-bench/check-operator")))
	gen, err := w.Genesis([]types.Validator{{Operator: op, ConsensusPub: cons.Public(), Power: 1}}, 1_000)
	if err != nil {
		return err
	}
	st, err := store.OpenMem()
	if err != nil {
		return err
	}
	defer st.Close()
	c, err := chain.Open(st, gen, chain.DefaultConfig())
	if err != nil {
		return err
	}

	now := gen.TimeMs
	included := 0
	for start := 0; start < len(w.Entries); start += spec.Lanes {
		end := min(start+spec.Lanes, len(w.Entries))
		// 一批里每条序列各一笔，互不依赖。
		for g := start; g < end; g++ {
			e := &w.Entries[g]
			if _, err := c.SubmitTx(e.Raw); err != nil {
				return fmt.Errorf("第 %d 笔（序列 %d，%s）进不了交易池: %w", g, e.Lane, StepName(e.Step), err)
			}
		}
		for {
			pending, _ := c.Pool().Stats()
			if pending == 0 {
				break
			}
			now += int64(gen.Params.BlockIntervalMs)
			b, err := c.BuildBlock(op, now)
			if err != nil {
				return err
			}
			if len(b.Txs) == 0 {
				return fmt.Errorf("交易池里还有 %d 笔，却一笔也打包不进区块", pending)
			}
			commit, err := types.SignCommit(spec.ChainID, b.Header.Height, 0, b.Header.ID(),
				map[types.Address]*crypto.Signer{op: cons})
			if err != nil {
				return err
			}
			if err := c.CommitBlock(b, commit); err != nil {
				return err
			}
			included += len(b.Txs)
		}
	}
	if included != len(w.Entries) {
		return fmt.Errorf("负载有 %d 笔交易，只有 %d 笔进了区块", len(w.Entries), included)
	}
	w.Manifest.Checked = true
	return nil
}
