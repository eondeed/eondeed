package chain

import (
	"errors"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/mempool"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

const testChainID = "rwa-test-1"

// actor 是测试里的一个账户，持有全部私钥。
type actor struct {
	mldsa, slh *crypto.Signer
	keys       *types.AccountKeys
	addr       types.Address
}

func newActor(t testing.TB) *actor {
	t.Helper()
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
	return &actor{mldsa: m, slh: s, keys: keys, addr: keys.Address()}
}

// env 是一条跑在内存里的测试链。
type env struct {
	t        *testing.T
	st       *store.Store
	c        *Chain
	gen      *types.Genesis
	proposer types.Address
	cons     *crypto.Signer // 唯一验证者的共识密钥
	now      int64
}

// newEnv 建一条链：funded 里的账户各有 1000 RWC 但尚未登记，
// registered 里的账户各有 1000 RWC 且在创世时已登记。
func newEnv(t *testing.T, funded, registered []*actor) *env {
	t.Helper()
	return newEnvParams(t, types.DefaultParams(), funded, registered)
}

// newEnvParams 与 newEnv 相同，但使用给定的协议参数。
func newEnvParams(t *testing.T, params types.Params, funded, registered []*actor) *env {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op := newActor(t)
	gen := &types.Genesis{
		ChainID:    testChainID,
		TimeMs:     1_000,
		Params:     params,
		Validators: []types.Validator{{Operator: op.addr, ConsensusPub: cons.Public(), Power: 1}},
	}
	for _, a := range funded {
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.addr, Balance: 1000 * types.UnitsPerRWC})
	}
	for _, a := range registered {
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.addr, Balance: 1000 * types.UnitsPerRWC, Keys: a.keys})
	}
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c, err := Open(st, gen, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, c: c, gen: gen, proposer: op.addr, cons: cons, now: 2_000}
	c.clock = func() int64 { return e.now }
	return e
}

// commitFor 让唯一的验证者给区块签出提交证书。
func (e *env) commitFor(b *types.Block) *types.Commit {
	e.t.Helper()
	c, err := types.SignCommit(testChainID, b.Header.Height, 0, b.Header.ID(),
		map[types.Address]*crypto.Signer{e.proposer: e.cons})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// mine 出一个块并返回它。
func (e *env) mine() *types.Block {
	e.t.Helper()
	e.now += 2_000
	b, err := e.c.BuildBlock(e.proposer, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.c.CommitBlock(b, e.commitFor(b)); err != nil {
		e.t.Fatal(err)
	}
	return b
}

func (e *env) account(a types.Address) state.Account {
	e.t.Helper()
	acc, err := e.c.View().Account(a)
	if err != nil {
		e.t.Fatal(err)
	}
	return acc
}

// build 构造一笔付最低手续费的交易。
func build(t testing.TB, exec *state.Executor, body types.TxBody, signers ...*crypto.Signer) *types.Tx {
	t.Helper()
	algs := make([]crypto.AlgID, len(signers))
	for i, s := range signers {
		algs[i] = s.Alg()
	}
	fixed := exec.Params.BaseFee
	if body.Type == types.TxRegister {
		fixed += exec.Params.RegisterFee
	}
	for i := 0; i < 8; i++ {
		size, err := types.SignedSize(body, algs...)
		if err != nil {
			t.Fatal(err)
		}
		need := fixed + uint64(size)
		if need == body.Fee {
			break
		}
		body.Fee = need
	}
	tx, err := types.SignTx(body, signers...)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func (e *env) registerTx(a *actor) *types.Tx {
	return build(e.t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxRegister,
		Sender: a.addr, Nonce: 0, Payload: codec.MustMarshal(a.keys),
	}, a.mldsa, a.slh)
}

func (e *env) payTx(from *actor, nonce uint64, to types.Address, amount uint64) *types.Tx {
	return build(e.t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxPay,
		Sender: from.addr, Nonce: nonce,
		Payload: codec.MustMarshal(types.PayPayload{To: to, Amount: amount}),
	}, from.mldsa)
}

func (e *env) submit(tx *types.Tx) error {
	_, err := e.c.SubmitTx(tx.Raw())
	return err
}

func (e *env) mustSubmit(tx *types.Tx) {
	e.t.Helper()
	if err := e.submit(tx); err != nil {
		e.t.Fatalf("交易应被接受: %v", err)
	}
}

func TestRegisterAndPay(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, []*actor{alice}, nil)
	params := e.gen.Params

	reg := e.registerTx(alice)
	e.mustSubmit(reg)
	b1 := e.mine()
	if len(b1.Txs) != 1 {
		t.Fatalf("第 1 块应含 1 笔交易，实际 %d", len(b1.Txs))
	}
	a := e.account(alice.addr)
	if !a.Registered || a.Nonce != 1 {
		t.Fatalf("登记后的账户状态不对: %+v", a)
	}
	if want := 1000*types.UnitsPerRWC - reg.Body.Fee; a.Balance != want {
		t.Fatalf("登记后余额 %d，期望 %d", a.Balance, want)
	}
	if reg.Body.Fee != params.BaseFee+params.RegisterFee+uint64(reg.Size()) {
		t.Fatal("登记手续费不是最低值")
	}

	const amount = 25 * types.UnitsPerRWC
	pay := e.payTx(alice, 1, bob.addr, amount)
	e.mustSubmit(pay)
	e.mine()
	if got := e.account(bob.addr); got.Balance != amount || got.Registered || got.Nonce != 0 {
		t.Fatalf("收款账户状态不对: %+v", got)
	}
	a2 := e.account(alice.addr)
	if want := a.Balance - amount - pay.Body.Fee; a2.Balance != want || a2.Nonce != 2 {
		t.Fatalf("付款后账户状态不对: %+v，期望余额 %d", a2, want)
	}

	// 提议者拿到两块的奖励和两笔手续费。
	if got, want := e.account(e.proposer).Balance, 2*params.BlockReward+reg.Body.Fee+pay.Body.Fee; got != want {
		t.Fatalf("提议者余额 %d，期望 %d", got, want)
	}

	// 交易可按 ID 查到，包含证明能通过。
	info, err := e.c.Tx(pay.ID())
	if err != nil || !info.Confirmed || info.Height != 2 {
		t.Fatalf("交易查询结果不对: %+v %v", info, err)
	}
	blk, _ := e.c.BlockAt(2)
	if !types.VerifyTxProof(blk.Header.TxRoot, info.Tx.WID(), int(info.Index), info.Total, info.Proof) {
		t.Fatal("交易包含证明未通过")
	}
}

// 同一区块里先登记后转账。
func TestRegisterThenPayInSameBlock(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, []*actor{alice}, nil)
	e.mustSubmit(e.registerTx(alice))
	e.mustSubmit(e.payTx(alice, 1, bob.addr, 7))
	b := e.mine()
	if len(b.Txs) != 2 {
		t.Fatalf("两笔交易应在同一块，实际 %d 笔", len(b.Txs))
	}
	if e.account(bob.addr).Balance != 7 {
		t.Fatal("收款金额不对")
	}
}

// 验收项 7：各类无效交易都被拒绝，并且不改变任何状态。
func TestRejections(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, []*actor{carol}, []*actor{alice})
	exec := e.c.Executor()
	rootBefore := e.c.Head().StateRoot

	payBody := func(nonce, amount uint64) types.TxBody {
		return types.TxBody{
			Version: types.TxVersion, ChainID: testChainID, Type: types.TxPay,
			Sender: alice.addr, Nonce: nonce,
			Payload: codec.MustMarshal(types.PayPayload{To: bob.addr, Amount: amount}),
		}
	}
	mustReject := func(name string, raw []byte, want error) {
		t.Helper()
		_, err := e.c.SubmitTx(raw)
		if err == nil {
			t.Fatalf("%s：应被拒绝", name)
		}
		if want != nil && !errors.Is(err, want) {
			t.Fatalf("%s：错误应为 %q，实际 %q", name, want, err)
		}
	}

	t.Run("错误链 ID", func(t *testing.T) {
		body := payBody(0, 1)
		body.ChainID = "other-chain"
		mustReject("错误链 ID", build(t, exec, body, alice.mldsa).Raw(), state.ErrChainID)
	})

	t.Run("手续费低于最低值", func(t *testing.T) {
		body := payBody(0, 1)
		good := build(t, exec, body, alice.mldsa)
		body.Fee = good.Body.Fee - 1
		tx, _ := types.SignTx(body, alice.mldsa)
		mustReject("手续费不足", tx.Raw(), state.ErrFeeTooLow)
	})

	t.Run("余额不足", func(t *testing.T) {
		mustReject("余额不足", build(t, exec, payBody(0, 2000*types.UnitsPerRWC), alice.mldsa).Raw(), state.ErrInsufficientBalance)
	})

	t.Run("金额为零", func(t *testing.T) {
		mustReject("金额为零", build(t, exec, payBody(0, 0), alice.mldsa).Raw(), state.ErrZeroAmount)
	})

	t.Run("签名被篡改", func(t *testing.T) {
		tx := build(t, exec, payBody(0, 1), alice.mldsa)
		st := tx.SignedTx
		st.Sigs = []types.Signature{{Alg: crypto.AlgMLDSA44, Sig: append([]byte(nil), st.Sigs[0].Sig...)}}
		st.Sigs[0].Sig[100] ^= 1
		mustReject("签名被篡改", codec.MustMarshal(st), crypto.ErrBadSignature)
	})

	t.Run("用别人的密钥签名", func(t *testing.T) {
		mustReject("别人的密钥", build(t, exec, payBody(0, 1), bob.mldsa).Raw(), crypto.ErrBadSignature)
	})

	t.Run("多带一个签名", func(t *testing.T) {
		// PAY 只要求 ML-DSA-44，多带 SLH-DSA 也不接受。
		mustReject("多余签名", build(t, exec, payBody(0, 1), alice.mldsa, alice.slh).Raw(), state.ErrSigPolicy)
	})

	t.Run("登记缺少第二重签名", func(t *testing.T) {
		body := types.TxBody{
			Version: types.TxVersion, ChainID: testChainID, Type: types.TxRegister,
			Sender: carol.addr, Payload: codec.MustMarshal(carol.keys),
		}
		mustReject("登记缺签", build(t, exec, body, carol.mldsa).Raw(), state.ErrSigPolicy)
	})

	t.Run("登记的地址与公钥不符", func(t *testing.T) {
		body := types.TxBody{
			Version: types.TxVersion, ChainID: testChainID, Type: types.TxRegister,
			Sender: carol.addr, Payload: codec.MustMarshal(bob.keys),
		}
		mustReject("地址不符", build(t, exec, body, bob.mldsa, bob.slh).Raw(), state.ErrAddressMismatch)
	})

	t.Run("未登记的账户转账", func(t *testing.T) {
		body := payBody(0, 1)
		body.Sender = carol.addr
		mustReject("未登记", build(t, exec, body, carol.mldsa).Raw(), state.ErrNotRegistered)
	})

	t.Run("重复登记", func(t *testing.T) {
		body := types.TxBody{
			Version: types.TxVersion, ChainID: testChainID, Type: types.TxRegister,
			Sender: alice.addr, Payload: codec.MustMarshal(alice.keys),
		}
		mustReject("重复登记", build(t, exec, body, alice.mldsa, alice.slh).Raw(), state.ErrAlreadyRegistered)
	})

	t.Run("未知签名算法", func(t *testing.T) {
		tx := build(t, exec, payBody(0, 1), alice.mldsa)
		st := tx.SignedTx
		st.Sigs = []types.Signature{{Alg: crypto.AlgID(9), Sig: st.Sigs[0].Sig}}
		mustReject("未知算法", codec.MustMarshal(st), nil)
		// 共识专用的 ML-DSA-65 也不能出现在交易里。
		st.Sigs = []types.Signature{{Alg: crypto.AlgMLDSA65, Sig: make([]byte, crypto.MLDSA65SigSize)}}
		mustReject("共识算法", codec.MustMarshal(st), nil)
	})

	t.Run("重复签名项", func(t *testing.T) {
		tx := build(t, exec, payBody(0, 1), alice.mldsa)
		st := tx.SignedTx
		st.Sigs = []types.Signature{st.Sigs[0], st.Sigs[0]}
		mustReject("重复签名项", codec.MustMarshal(st), nil)
	})

	t.Run("签名项顺序颠倒", func(t *testing.T) {
		tx := build(t, exec, types.TxBody{
			Version: types.TxVersion, ChainID: testChainID, Type: types.TxRegister,
			Sender: carol.addr, Payload: codec.MustMarshal(carol.keys),
		}, carol.mldsa, carol.slh)
		st := tx.SignedTx
		st.Sigs = []types.Signature{st.Sigs[1], st.Sigs[0]}
		mustReject("顺序颠倒", codec.MustMarshal(st), nil)
	})

	t.Run("非规范编码", func(t *testing.T) {
		raw := build(t, exec, payBody(0, 1), alice.mldsa).Raw()
		// 尾随一个字节。
		mustReject("尾随字节", append(append([]byte(nil), raw...), 0x00), nil)
		// 把最外层的 2 元素数组头 0x82 换成等价但非最短的 0x98 0x02。
		long := append([]byte{0x98, 0x02}, raw[1:]...)
		mustReject("非最短数组头", long, nil)
	})

	t.Run("超长交易", func(t *testing.T) {
		mustReject("超长", make([]byte, e.gen.Params.MaxTxBytes+1), state.ErrTxTooLarge)
	})

	t.Run("未知交易类型", func(t *testing.T) {
		body := payBody(0, 1)
		body.Type = types.TxType(99)
		sig, _ := alice.mldsa.Sign(codec.MustMarshal(body), codec.CtxTx)
		st := types.SignedTx{Body: body, Sigs: []types.Signature{{Alg: crypto.AlgMLDSA44, Sig: sig}}}
		mustReject("未知类型", codec.MustMarshal(st), nil)
	})

	// 以上全部被拒绝后出一个块：块里没有交易，除提议者的奖励外状态不变。
	b := e.mine()
	if len(b.Txs) != 0 {
		t.Fatalf("被拒绝的交易进了区块: %d 笔", len(b.Txs))
	}
	if a := e.account(alice.addr); a.Nonce != 0 || a.Balance != 1000*types.UnitsPerRWC {
		t.Fatalf("被拒绝的交易改变了账户: %+v", a)
	}
	if rootBefore == e.c.Head().StateRoot {
		t.Fatal("出块奖励应当改变状态根")
	}

	t.Run("重放已上链的交易", func(t *testing.T) {
		tx := e.payTx(alice, 0, bob.addr, 5)
		e.mustSubmit(tx)
		e.mine()
		var ne *state.NonceError
		_, err := e.c.SubmitTx(tx.Raw())
		if !errors.As(err, &ne) {
			t.Fatalf("重放应因 Nonce 被拒绝，实际 %v", err)
		}
		if e.account(bob.addr).Balance != 5 {
			t.Fatal("重放改变了余额")
		}
	})

	t.Run("同一笔交易提交两次", func(t *testing.T) {
		tx := e.payTx(alice, 1, bob.addr, 5)
		e.mustSubmit(tx)
		if err := e.submit(tx); !errors.Is(err, mempool.ErrKnown) {
			t.Fatalf("第二次提交应报已存在，实际 %v", err)
		}
		// 同一 Nonce 的另一笔交易也不接受。
		other := e.payTx(alice, 1, bob.addr, 6)
		if err := e.submit(other); !errors.Is(err, mempool.ErrNonceTaken) {
			t.Fatalf("同一 Nonce 的第二笔应被拒绝，实际 %v", err)
		}
		e.mine()
	})
}

// 无效区块不能被提交，也不改变任何状态。
func TestInvalidBlocksRejected(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice})
	e.mustSubmit(e.payTx(alice, 0, bob.addr, 10))
	e.now += 2_000
	good, err := e.c.BuildBlock(e.proposer, e.now)
	if err != nil {
		t.Fatal(err)
	}
	head := e.c.Head()

	mutate := func(name string, f func(b *types.Block)) {
		t.Helper()
		raw := good.Encode()
		b, err := types.DecodeBlock(raw)
		if err != nil {
			t.Fatal(err)
		}
		f(b)
		if err := e.c.CommitBlock(b, e.commitFor(b)); err == nil {
			t.Fatalf("%s：无效区块被提交了", name)
		}
		if e.c.Head() != head {
			t.Fatalf("%s：无效区块改变了链头", name)
		}
	}

	mutate("状态根被改", func(b *types.Block) { b.Header.StateRoot[0] ^= 1 })
	mutate("交易根被改", func(b *types.Block) { b.Header.TxRoot[0] ^= 1 })
	mutate("高度不连续", func(b *types.Block) { b.Header.Height++ })
	mutate("前块哈希不对", func(b *types.Block) { b.Header.PrevHash[0] ^= 1 })
	mutate("时间戳没有递增", func(b *types.Block) { b.Header.TimeMs = head.TimeMs })
	mutate("链 ID 不对", func(b *types.Block) { b.Header.ChainID = "x" })
	mutate("提议者不是验证者", func(b *types.Block) { b.Header.Proposer = bob.addr })
	mutate("验证者集合哈希不对", func(b *types.Block) { b.Header.ValidatorsHash[0] ^= 1 })
	mutate("去掉一笔交易", func(b *types.Block) { b.Txs = nil })
	mutate("交易重复", func(b *types.Block) {
		b.Txs = append(b.Txs, b.Txs[0])
		b.Header.TxRoot = types.TxRoot(b.Txs)
	})
	mutate("塞入证书但哈希为零", func(b *types.Block) { b.LastCommit = []byte{1} })

	// 没改动的区块仍然可以提交。
	if err := e.c.CommitBlock(good, e.commitFor(good)); err != nil {
		t.Fatalf("有效区块应可提交: %v", err)
	}
	if e.account(bob.addr).Balance != 10 {
		t.Fatal("有效区块没有生效")
	}
}

// 排序规则：付最低手续费的大交易和小交易同等优先，按到达顺序打包；
// 多付手续费的排在前面。
func TestSelectionOrder(t *testing.T) {
	a, b, c := newActor(t), newActor(t), newActor(t)
	dst := newActor(t)
	e := newEnv(t, []*actor{a}, []*actor{b, c})

	big := e.registerTx(a) // 约 12.9 KB，双签
	small := e.payTx(b, 0, dst.addr, 1)
	tipBody := types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxPay,
		Sender: c.addr, Nonce: 0,
		Payload: codec.MustMarshal(types.PayPayload{To: dst.addr, Amount: 1}),
	}
	tipped := build(t, e.c.Executor(), tipBody, c.mldsa)
	tipBody.Fee = tipped.Body.Fee + 50_000
	tipped, _ = types.SignTx(tipBody, c.mldsa)

	e.mustSubmit(big)    // 先到
	e.mustSubmit(small)  // 后到
	e.mustSubmit(tipped) // 最后到，但多付了手续费
	blk := e.mine()
	if len(blk.Txs) != 3 {
		t.Fatalf("应打包 3 笔，实际 %d", len(blk.Txs))
	}
	order := make([]codec.Hash, 3)
	for i, raw := range blk.Txs {
		tx, _ := types.DecodeTx(raw)
		order[i] = tx.ID()
	}
	if order[0] != tipped.ID() {
		t.Fatal("多付手续费的交易应排第一")
	}
	if order[1] != big.ID() || order[2] != small.ID() {
		t.Fatal("付最低手续费的交易应按到达顺序排列，大交易不应被排到小交易后面")
	}
}

// 区块按字节数限制，不按笔数限制。
func TestBlockByteLimit(t *testing.T) {
	var actors []*actor
	for i := 0; i < 6; i++ {
		actors = append(actors, newActor(t))
	}
	cons, _ := crypto.GenerateSigner(crypto.AlgMLDSA65)
	op := newActor(t)
	params := types.DefaultParams()
	params.MaxBlockBytes = 32 << 10 // 只放得下两笔约 12.9 KB 的登记交易
	gen := &types.Genesis{
		ChainID: testChainID, TimeMs: 1_000, Params: params,
		Validators: []types.Validator{{Operator: op.addr, ConsensusPub: cons.Public(), Power: 1}},
	}
	for _, a := range actors {
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.addr, Balance: types.UnitsPerRWC})
	}
	st, _ := store.OpenMem()
	defer st.Close()
	c, err := Open(st, gen, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, c: c, gen: gen, proposer: op.addr, cons: cons, now: 2_000}
	c.clock = func() int64 { return e.now }
	for _, a := range actors {
		e.mustSubmit(e.registerTx(a))
	}
	total := 0
	for i := 0; i < 3; i++ {
		b := e.mine()
		if b.TxBytes() > params.MaxBlockBytes {
			t.Fatalf("区块 %d 字节，超过上限", b.TxBytes())
		}
		if len(b.Txs) != 2 {
			t.Fatalf("每块应正好放下 2 笔，实际 %d", len(b.Txs))
		}
		total += len(b.Txs)
	}
	if total != 6 {
		t.Fatalf("6 笔交易应在 3 块内全部上链，实际 %d", total)
	}
}

// 验收项 5：从创世重放，每个高度的区块 ID 和状态根都与原链相同。
func TestReplayMatches(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, []*actor{alice, carol}, nil)
	e.mustSubmit(e.registerTx(alice))
	e.mine()
	e.mustSubmit(e.payTx(alice, 1, bob.addr, 100))
	e.mustSubmit(e.registerTx(carol))
	e.mine()
	e.mine() // 空块
	e.mustSubmit(e.payTx(alice, 2, carol.addr, 200))
	e.mustSubmit(e.payTx(carol, 1, bob.addr, 300))
	e.mine()

	dstStore, _ := store.OpenMem()
	defer dstStore.Close()
	dst, err := Open(dstStore, e.gen, Config{Mempool: mempool.DefaultConfig()}) // 关闭验签缓存，逐笔重新验签
	if err != nil {
		t.Fatal(err)
	}
	var heights []uint64
	rep, err := Replay(e.st, dst, func(h uint64) { heights = append(heights, h) })
	if err != nil {
		t.Fatalf("重放失败: %v", err)
	}
	if rep.Blocks != 4 || rep.Txs != 5 || len(heights) != 4 {
		t.Fatalf("重放统计不对: %+v", rep)
	}
	for h := uint64(1); h <= 4; h++ {
		a, _ := e.c.BlockAt(h)
		b, _ := dst.BlockAt(h)
		if a.Header.ID() != b.Header.ID() || a.Header.StateRoot != b.Header.StateRoot {
			t.Fatalf("高度 %d 的区块 ID 或状态根不同", h)
		}
	}
	if dst.Head() != e.c.Head() {
		t.Fatal("重放后的链头不同")
	}
}

// 重新打开存储后，链头、余额和交易索引都还在。
func TestReopenKeepsState(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice})
	tx := e.payTx(alice, 0, bob.addr, 42)
	e.mustSubmit(tx)
	e.mine()
	head := e.c.Head()

	again, err := Open(e.st, nil, DefaultConfig())
	if err != nil {
		t.Fatalf("重新打开失败: %v", err)
	}
	if again.Head() != head {
		t.Fatal("重新打开后的链头不同")
	}
	acc, _ := again.View().Account(bob.addr)
	if acc.Balance != 42 {
		t.Fatal("重新打开后余额丢失")
	}
	if info, err := again.Tx(tx.ID()); err != nil || !info.Confirmed {
		t.Fatal("重新打开后查不到已确认的交易")
	}

	// 用另一份创世配置打开同一个数据目录必须失败。
	other := *e.gen
	other.ChainID = "another-chain"
	if _, err := Open(e.st, &other, DefaultConfig()); err == nil {
		t.Fatal("创世配置不同应拒绝打开")
	}
}

// 验收项 6：存在和不存在的账户都能出证明并通过校验，历史高度的证明也可用。
func TestAccountProofs(t *testing.T) {
	alice, bob, nobody := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice})
	e.mustSubmit(e.payTx(alice, 0, bob.addr, 9))
	e.mine()
	e.mustSubmit(e.payTx(alice, 1, bob.addr, 1))
	e.mine()

	check := func(addr types.Address, height uint64, wantBalance uint64, exists bool) {
		t.Helper()
		p, err := e.c.ProveAccount(addr, height)
		if err != nil {
			t.Fatal(err)
		}
		blkRoot, _ := e.c.StateRootAt(height)
		if p.StateRoot != blkRoot {
			t.Fatal("证明的状态根与该高度的区块头不符")
		}
		if err := smt.VerifyProof(p.StateRoot, state.AccountPath(addr), p.Value, p.Proof); err != nil {
			t.Fatalf("高度 %d 的证明未通过: %v", height, err)
		}
		if (len(p.Value) > 0) != exists {
			t.Fatalf("高度 %d：账户存在性与预期不符", height)
		}
		acc, _ := state.DecodeAccount(p.Value)
		if acc.Balance != wantBalance {
			t.Fatalf("高度 %d：余额 %d，期望 %d", height, acc.Balance, wantBalance)
		}
	}
	check(bob.addr, 0, 0, false) // 创世时还不存在
	check(bob.addr, 1, 9, true)
	check(bob.addr, 2, 10, true)
	check(nobody.addr, 2, 0, false)

	if _, err := e.c.ProveAccount(bob.addr, 99); !errors.Is(err, ErrNotFound) {
		t.Fatal("超过链头的高度应报未找到")
	}
}

// Nonce 超前的交易先排队，缺口补上后一起上链。
func TestNonceQueueing(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice})
	e.mustSubmit(e.payTx(alice, 1, bob.addr, 2)) // Nonce 0 还没到
	if b := e.mine(); len(b.Txs) != 0 {
		t.Fatal("Nonce 有缺口的交易不应上链")
	}
	e.mustSubmit(e.payTx(alice, 0, bob.addr, 1))
	if b := e.mine(); len(b.Txs) != 2 {
		t.Fatalf("缺口补上后两笔应一起上链，实际 %d", len(b.Txs))
	}
	if e.account(bob.addr).Balance != 3 {
		t.Fatal("余额不对")
	}
	far := e.payTx(alice, 2+uint64(mempool.DefaultConfig().MaxPerSender), bob.addr, 1)
	if err := e.submit(far); !errors.Is(err, mempool.ErrNonceTooHigh) {
		t.Fatalf("超前太多的 Nonce 应被拒绝，实际 %v", err)
	}
	if n, _ := e.c.Pool().Stats(); n != 0 {
		t.Fatalf("交易池应为空，实际 %d 笔", n)
	}
}

// 池里的交易在打包时才发现余额不够：这笔和它后面排队的都被移出，
// 其余交易不受影响。
func TestCumulativeBalanceAtBuild(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice})
	const most = 600 * types.UnitsPerRWC
	e.mustSubmit(e.payTx(alice, 0, bob.addr, most))
	e.mustSubmit(e.payTx(alice, 1, bob.addr, most)) // 单看余额够，接在前一笔后面就不够
	e.mustSubmit(e.payTx(alice, 2, bob.addr, 1))
	b := e.mine()
	if len(b.Txs) != 1 {
		t.Fatalf("只有第一笔能上链，实际 %d 笔", len(b.Txs))
	}
	if n, _ := e.c.Pool().Stats(); n != 0 {
		t.Fatalf("无法执行的交易应被移出交易池，实际剩 %d 笔", n)
	}
	if e.account(bob.addr).Balance != most {
		t.Fatal("余额不对")
	}
}
