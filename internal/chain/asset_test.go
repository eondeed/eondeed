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

// 测试里用的资料承诺。链不解释它的内容。
func commitmentOf(s string) codec.Hash { return codec.Sum("test/doc", []byte(s)) }

// signersFor 返回账户在给定等级下应使用的签名器。
func (a *actor) signersFor(tier types.SigTier) []*crypto.Signer {
	if tier == types.TierDual {
		return []*crypto.Signer{a.mldsa, a.slh}
	}
	return []*crypto.Signer{a.mldsa}
}

func (e *env) nonce(a *actor) uint64 { return e.account(a.addr).Nonce }

// issueTx 构造 ISSUE。不给 signers 时按本链策略选择。
func (e *env) issueTx(from *actor, nonce uint64, holder types.Address, days uint32, signers ...*crypto.Signer) *types.Tx {
	if len(signers) == 0 {
		signers = from.signersFor(e.c.Executor().Tier(days))
	}
	return build(e.t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxIssue,
		Sender: from.addr, Nonce: nonce,
		Payload: codec.MustMarshal(types.IssuePayload{Holder: holder, Commitment: commitmentOf("doc"), RetentionDays: days}),
	}, signers...)
}

func (e *env) transferTx(from *actor, nonce uint64, id codec.Hash, to types.Address, version uint64, signers ...*crypto.Signer) *types.Tx {
	return build(e.t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxTransfer,
		Sender: from.addr, Nonce: nonce,
		Payload: codec.MustMarshal(types.TransferPayload{AssetID: id, To: to, ExpectedVersion: version}),
	}, signers...)
}

func (e *env) redeemTx(from *actor, nonce uint64, id codec.Hash, version uint64, signers ...*crypto.Signer) *types.Tx {
	return build(e.t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxRedeem,
		Sender: from.addr, Nonce: nonce,
		Payload: codec.MustMarshal(types.RedeemPayload{AssetID: id, ExpectedVersion: version}),
	}, signers...)
}

func (e *env) asset(id codec.Hash) *types.Asset {
	e.t.Helper()
	a, err := e.c.View().Asset(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// issue 签发一张仓单并出块，返回资产 ID。
func (e *env) issue(from *actor, holder types.Address, days uint32) codec.Hash {
	e.t.Helper()
	n := e.nonce(from)
	e.mustSubmit(e.issueTx(from, n, holder, days))
	e.mine()
	id := types.NewAssetID(testChainID, from.addr, n)
	if e.asset(id) == nil {
		e.t.Fatal("签发后查不到仓单")
	}
	return id
}

// applyErr 在链头状态的一份临时副本上执行交易，返回执行结果。
// 它绕过交易池，用来确认状态机本身给出的拒绝原因。
func (e *env) applyErr(tx *types.Tx) error {
	return e.c.Executor().Apply(state.NewOverlay(e.c.View()), tx)
}

// blockWith 手工拼一个只含给定交易的区块，绕过交易池和提议者自己的筛选。
// 用来确认其他节点收到含无效交易的区块时会拒绝它。
func (e *env) blockWith(txs ...*types.Tx) *types.Block {
	e.t.Helper()
	if n, _ := e.c.Pool().Stats(); n != 0 {
		e.t.Fatal("blockWith 要求交易池为空")
	}
	e.now += 2_000
	b, err := e.c.BuildBlock(e.proposer, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, tx := range txs {
		b.Txs = append(b.Txs, tx.Raw())
	}
	b.Header.TxRoot = types.TxRoot(b.Txs)
	return b
}

// mustRejectBlock 确认含这笔交易的区块无效，且链头不变。
func (e *env) mustRejectBlock(name string, tx *types.Tx, want error) {
	e.t.Helper()
	head := e.c.Head()
	bad := e.blockWith(tx)
	err := e.c.CommitBlock(bad, e.commitFor(bad))
	if err == nil {
		e.t.Fatalf("%s：含无效交易的区块被提交了", name)
	}
	if want != nil && !errors.Is(err, want) {
		e.t.Fatalf("%s：拒绝原因应为 %v，实际 %v", name, want, err)
	}
	if e.c.Head() != head {
		e.t.Fatalf("%s：无效区块改变了链头", name)
	}
}

// holdings 返回账户在链头持有的仓单。
func (e *env) holdings(a *actor) []codec.Hash {
	e.t.Helper()
	ids, head, err := e.c.Holdings(a.addr, nil, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	if head != e.c.Head() {
		e.t.Fatal("持有索引对应的链头不是当前链头")
	}
	return ids
}

func hashes(steps []store.AssetStep) []codec.Hash {
	out := make([]codec.Hash, len(steps))
	for i, s := range steps {
		out[i] = s.TxID
	}
	return out
}

// 一张仓单的完整生命周期：签发、转移、核销。
func TestAssetLifecycle(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice, bob, carol})
	const start = 1000 * types.UnitsPerRWC

	issue := e.issueTx(alice, 0, bob.addr, 365)
	id, ok := issue.AssetID()
	if !ok || id != types.NewAssetID(testChainID, alice.addr, 0) {
		t.Fatal("ISSUE 的资产 ID 应由链 ID、发行人和 Nonce 得出")
	}
	e.mustSubmit(issue)
	e.mine()

	a := e.asset(id)
	want := types.Asset{
		Issuer: alice.addr, Holder: bob.addr, Commitment: commitmentOf("doc"),
		RetentionDays: 365, PolicyVersion: types.PolicyVersion,
		Tier: types.TierSingle, Status: types.AssetActive, Version: 0,
	}
	if a == nil || *a != want {
		t.Fatalf("签发后的仓单不对: %+v", a)
	}
	if got := e.account(alice.addr); got.Balance != start-issue.Body.Fee || got.Nonce != 1 {
		t.Fatalf("发行人应只付手续费: %+v", got)
	}

	transfer := e.transferTx(bob, 0, id, carol.addr, 0, bob.mldsa)
	e.mustSubmit(transfer)
	e.mine()
	a = e.asset(id)
	if a.Holder != carol.addr || a.Version != 1 || a.Status != types.AssetActive {
		t.Fatalf("转移后的仓单不对: %+v", a)
	}
	if a.Issuer != alice.addr || a.Tier != types.TierSingle || a.RetentionDays != 365 || a.Commitment != commitmentOf("doc") {
		t.Fatal("转移不应改动发行人、等级、存证天数和承诺")
	}

	redeem := e.redeemTx(carol, 0, id, 1, carol.mldsa)
	e.mustSubmit(redeem)
	e.mine()
	a = e.asset(id)
	if a.Holder != carol.addr || a.Version != 2 || a.Status != types.AssetRedeemed {
		t.Fatalf("核销后的仓单不对: %+v", a)
	}

	// 历史索引：版本 0、1、2 各对应一笔交易。
	steps, err := e.c.AssetHistory(id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 || steps[0].TxID != issue.ID() || steps[1].TxID != transfer.ID() || steps[2].TxID != redeem.ID() {
		t.Fatalf("历史索引不对: %+v", steps)
	}
	for i, s := range steps {
		if s.Version != uint64(i) {
			t.Fatalf("第 %d 步的版本号是 %d", i, s.Version)
		}
	}
	if tail, _ := e.c.AssetHistory(id, 2, 100); len(tail) != 1 || tail[0].TxID != redeem.ID() {
		t.Fatal("从指定版本起读历史不对")
	}
	if first, _ := e.c.AssetHistory(id, 0, 2); len(first) != 2 {
		t.Fatal("历史的条数限制不起作用")
	}

	// 持有索引：转移后从 bob 名下移到 carol 名下，核销后仍留在 carol 名下。
	if h := e.holdings(bob); len(h) != 0 {
		t.Fatal("bob 名下不应再有仓单")
	}
	if h := e.holdings(carol); len(h) != 1 || h[0] != id {
		t.Fatal("carol 名下应有这张仓单")
	}

	// 历史高度的状态仍然可读。
	if old, err := e.c.AssetAt(id, 1); err != nil || old.Holder != bob.addr || old.Version != 0 {
		t.Fatalf("高度 1 的仓单应仍由 bob 持有: %+v %v", old, err)
	}
	if _, err := e.c.AssetAt(id, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal("创世时仓单不应存在")
	}

	// 每个高度都能出证明；创世高度得到的是不存在证明。
	for h, wantVersion := range map[uint64]int{0: -1, 1: 0, 2: 1, 3: 2} {
		p, err := e.c.ProveAsset(id, h)
		if err != nil {
			t.Fatal(err)
		}
		if err := smt.VerifyProof(p.StateRoot, state.AssetPath(id), p.Value, p.Proof); err != nil {
			t.Fatalf("高度 %d 的仓单证明未通过: %v", h, err)
		}
		if wantVersion < 0 {
			if len(p.Value) != 0 {
				t.Fatal("创世高度应是不存在证明")
			}
			continue
		}
		rec, err := types.DecodeAsset(p.Value)
		if err != nil || rec.Version != uint64(wantVersion) {
			t.Fatalf("高度 %d 证明里的版本不对: %+v %v", h, rec, err)
		}
	}
}

// M2 通过条件：3,649 天和 3,650 天触发不同的签名规则，
// 并且这条规则在签发、转移、核销三步都生效。
func TestTierBoundary(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice, bob, carol})
	exec := e.c.Executor()

	if exec.Tier(3649) != types.TierSingle || exec.Tier(3650) != types.TierDual {
		t.Fatal("阈值两侧的等级不对")
	}

	// 签发。
	if err := e.submit(e.issueTx(alice, 0, bob.addr, 3649, alice.mldsa, alice.slh)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("3,649 天的仓单多带一个签名应被拒绝，实际 %v", err)
	}
	if err := e.submit(e.issueTx(alice, 0, bob.addr, 3650, alice.mldsa)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("3,650 天的仓单只带 ML-DSA-44 应被拒绝，实际 %v", err)
	}
	if err := e.submit(e.issueTx(alice, 0, bob.addr, 3650, alice.slh)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("3,650 天的仓单只带 SLH-DSA 应被拒绝，实际 %v", err)
	}
	short := e.issueTx(alice, 0, bob.addr, 3649)
	long := e.issueTx(alice, 1, bob.addr, 3650)
	e.mustSubmit(short)
	e.mustSubmit(long)
	e.mine()
	shortID, _ := short.AssetID()
	longID, _ := long.AssetID()
	if e.asset(shortID).Tier != types.TierSingle || e.asset(longID).Tier != types.TierDual {
		t.Fatal("写入仓单的等级不对")
	}
	if len(short.Sigs) != 1 || len(long.Sigs) != 2 {
		t.Fatal("两张仓单的签发交易应分别带 1 个和 2 个签名")
	}

	// 转移：等级从仓单记录读取，交易自己说了不算。
	if err := e.submit(e.transferTx(bob, 0, shortID, carol.addr, 0, bob.mldsa, bob.slh)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("单签仓单的转移多带签名应被拒绝，实际 %v", err)
	}
	if err := e.submit(e.transferTx(bob, 0, longID, carol.addr, 0, bob.mldsa)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("双签仓单的转移缺 SLH-DSA 应被拒绝，实际 %v", err)
	}
	if err := e.submit(e.transferTx(bob, 0, longID, carol.addr, 0, bob.slh)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("双签仓单的转移缺 ML-DSA-44 应被拒绝，实际 %v", err)
	}
	shortMove := e.transferTx(bob, 0, shortID, carol.addr, 0, bob.mldsa)
	longMove := e.transferTx(bob, 1, longID, carol.addr, 0, bob.mldsa, bob.slh)
	e.mustSubmit(shortMove)
	e.mustSubmit(longMove)
	e.mine()
	if e.asset(shortID).Holder != carol.addr || e.asset(longID).Holder != carol.addr {
		t.Fatal("两张仓单都应已转给 carol")
	}

	// 核销：同样按仓单记录里的等级。
	if err := e.submit(e.redeemTx(carol, 0, longID, 1, carol.mldsa)); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("双签仓单的核销缺签应被拒绝，实际 %v", err)
	}
	shortRedeem := e.redeemTx(carol, 0, shortID, 1, carol.mldsa)
	longRedeem := e.redeemTx(carol, 1, longID, 1, carol.mldsa, carol.slh)
	e.mustSubmit(shortRedeem)
	e.mustSubmit(longRedeem)
	e.mine()
	if e.asset(shortID).Status != types.AssetRedeemed || e.asset(longID).Status != types.AssetRedeemed {
		t.Fatal("两张仓单都应已核销")
	}

	t.Logf("交易长度（字节）  单签 / 双签")
	t.Logf("  ISSUE     %6d / %6d", short.Size(), long.Size())
	t.Logf("  TRANSFER  %6d / %6d", shortMove.Size(), longMove.Size())
	t.Logf("  REDEEM    %6d / %6d", shortRedeem.Size(), longRedeem.Size())
	if d := longMove.Size() - shortMove.Size(); d < crypto.AlgSLHDSA128s.SigSize() || d > crypto.AlgSLHDSA128s.SigSize()+16 {
		t.Fatalf("双签转移应比单签多出一个 SLH-DSA 签名的长度，实际多 %d 字节", d)
	}
}

// 论文的三组实验只改一个创世参数：
// A 组为 0（从不双签），B 组为 1（一律双签），C 组为 3650。
func TestPolicyGroups(t *testing.T) {
	cases := []struct {
		name     string
		minDays  uint64
		days     uint32
		wantTier types.SigTier
	}{
		{"A 组，100 年也只要单签", 0, types.MaxRetentionDays, types.TierSingle},
		{"B 组，1 天也要双签", 1, 1, types.TierDual},
		{"C 组，3649 天单签", 3650, 3649, types.TierSingle},
		{"C 组，3650 天双签", 3650, 3650, types.TierDual},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			alice, bob := newActor(t), newActor(t)
			params := types.DefaultParams()
			params.DualSigMinDays = tc.minDays
			e := newEnvParams(t, params, nil, []*actor{alice, bob})
			id := e.issue(alice, alice.addr, tc.days)
			if got := e.asset(id).Tier; got != tc.wantTier {
				t.Fatalf("等级为 %s，期望 %s", got, tc.wantTier)
			}
			// 换成另一个等级的签名集合必须被拒绝。
			other := types.TierSingle
			if tc.wantTier == types.TierSingle {
				other = types.TierDual
			}
			bad := e.transferTx(alice, 1, id, bob.addr, 0, alice.signersFor(other)...)
			if err := e.submit(bad); !errors.Is(err, state.ErrSigPolicy) {
				t.Fatalf("签名集合与等级不符应被拒绝，实际 %v", err)
			}
			e.mustSubmit(e.transferTx(alice, 1, id, bob.addr, 0, alice.signersFor(tc.wantTier)...))
			e.mine()
			if e.asset(id).Holder != bob.addr {
				t.Fatal("按等级签名的转移应成功")
			}
		})
	}
}

// M2 通过条件：缺签、降级、重放、重复核销都被拒绝。
// 每种情形都检查三层：状态机给出的原因、交易池是否放行、含它的区块是否无效。
func TestAssetRejections(t *testing.T) {
	alice, bob, carol, dave := newActor(t), newActor(t), newActor(t), newActor(t)
	// dave 有余额但没有登记公钥。
	e := newEnv(t, []*actor{dave}, []*actor{alice, bob, carol})

	longID := e.issue(alice, bob.addr, 3650)  // 双签，bob 持有
	shortID := e.issue(alice, bob.addr, 30)   // 单签，bob 持有
	spentID := e.issue(alice, carol.addr, 30) // 单签，carol 持有，下面核销掉
	spent := e.redeemTx(carol, 0, spentID, 0, carol.mldsa)
	e.mustSubmit(spent)
	e.mine()

	var versionErr *state.AssetVersionError
	var nonceErr *state.NonceError

	// reject 确认一笔交易在三层都被拒绝。
	reject := func(name string, tx *types.Tx, want error) {
		t.Helper()
		err := e.applyErr(tx)
		if err == nil {
			t.Fatalf("%s：状态机接受了它", name)
		}
		if want != nil && !errors.Is(err, want) {
			t.Fatalf("%s：拒绝原因应为 %v，实际 %v", name, want, err)
		}
		if err := e.submit(tx); err == nil {
			t.Fatalf("%s：交易池放行了它", name)
		}
		e.mustRejectBlock(name, tx, want)
	}

	// 缺签与降级：双签仓单的操作少带一个签名。
	reject("缺 SLH-DSA 的转移", e.transferTx(bob, 0, longID, carol.addr, 0, bob.mldsa), state.ErrSigPolicy)
	reject("缺 ML-DSA-44 的转移", e.transferTx(bob, 0, longID, carol.addr, 0, bob.slh), state.ErrSigPolicy)
	reject("缺 SLH-DSA 的核销", e.redeemTx(bob, 0, longID, 0, bob.mldsa), state.ErrSigPolicy)
	reject("缺 SLH-DSA 的长期签发", e.issueTx(alice, e.nonce(alice), bob.addr, 3650, alice.mldsa), state.ErrSigPolicy)
	reject("单签仓单多带签名", e.transferTx(bob, 0, shortID, carol.addr, 0, bob.mldsa, bob.slh), state.ErrSigPolicy)

	// 签名本身不对。
	forged := e.transferTx(bob, 0, longID, carol.addr, 0, bob.mldsa, carol.slh)
	reject("SLH-DSA 签名出自别人的密钥", forged, crypto.ErrBadSignature)
	good := e.transferTx(bob, 0, longID, carol.addr, 0, bob.mldsa, bob.slh)
	st := good.SignedTx
	st.Sigs = append([]types.Signature(nil), st.Sigs...)
	st.Sigs[1].Sig = append([]byte(nil), st.Sigs[1].Sig...)
	st.Sigs[1].Sig[100] ^= 1
	tampered, err := types.DecodeTx(codec.MustMarshal(st))
	if err != nil {
		t.Fatal(err)
	}
	reject("SLH-DSA 签名被改动一位", tampered, crypto.ErrBadSignature)

	// 归属与版本。
	reject("非持有人转移", e.transferTx(alice, e.nonce(alice), longID, carol.addr, 0, alice.mldsa, alice.slh), state.ErrNotHolder)
	reject("非持有人核销", e.redeemTx(carol, 1, shortID, 0, carol.mldsa), state.ErrNotHolder)
	reject("转给自己", e.transferTx(bob, 0, shortID, bob.addr, 0, bob.mldsa), state.ErrSelfTransfer)

	// 重复核销，以及核销后再转移。
	reject("重复核销", e.redeemTx(carol, 1, spentID, 1, carol.mldsa), state.ErrAssetRedeemed)
	reject("核销后再转移", e.transferTx(carol, 1, spentID, bob.addr, 1, carol.mldsa), state.ErrAssetRedeemed)

	// 重放：把已上链的核销交易原样再交一次。
	err = e.applyErr(spent)
	if !errors.As(err, &nonceErr) {
		t.Fatalf("重放应因 Nonce 被拒绝，实际 %v", err)
	}
	if err := e.submit(spent); !errors.As(err, &nonceErr) {
		t.Fatalf("交易池应因 Nonce 拒绝重放，实际 %v", err)
	}
	e.mustRejectBlock("重放已上链的核销", spent, nil)

	// 存证天数越界。
	reject("存证 0 天", e.issueTx(alice, e.nonce(alice), bob.addr, 0, alice.mldsa), state.ErrRetentionDays)
	reject("存证超过上限", e.issueTx(alice, e.nonce(alice), bob.addr, types.MaxRetentionDays+1, alice.mldsa, alice.slh), state.ErrRetentionDays)

	// 未登记的账户不能签发。
	unregistered := build(t, e.c.Executor(), types.TxBody{
		Version: types.TxVersion, ChainID: testChainID, Type: types.TxIssue, Sender: dave.addr, Nonce: 0,
		Payload: codec.MustMarshal(types.IssuePayload{Holder: bob.addr, Commitment: commitmentOf("x"), RetentionDays: 30}),
	}, dave.mldsa)
	reject("未登记账户签发", unregistered, state.ErrNotRegistered)

	// 下面几种在进入交易池时还无法断定无效（发送者排在前面的交易可能让它们
	// 生效），所以交易池放行；但状态机拒绝它们，它们不会被打包，含它们的区块无效。
	deferred := func(name string, tx *types.Tx, want error) {
		t.Helper()
		if err := e.applyErr(tx); !errors.Is(err, want) && !errors.As(err, &versionErr) {
			t.Fatalf("%s：拒绝原因应为 %v，实际 %v", name, want, err)
		}
		e.mustRejectBlock(name, tx, nil)
		e.mustSubmit(tx)
		blk := e.mine()
		if len(blk.Txs) != 0 {
			t.Fatalf("%s：无效交易被打包了", name)
		}
		if n, _ := e.c.Pool().Stats(); n != 0 {
			t.Fatalf("%s：无效交易应已被移出交易池", name)
		}
		if _, err := e.c.Tx(tx.ID()); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s：交易不应留下任何记录", name)
		}
	}
	ghost := types.NewAssetID(testChainID, alice.addr, 999)
	deferred("仓单不存在", e.transferTx(bob, 0, ghost, carol.addr, 0, bob.mldsa), state.ErrAssetNotFound)
	deferred("版本号超前", e.transferTx(bob, 0, shortID, carol.addr, 5, bob.mldsa), nil)
	deferred("接收方未登记", e.transferTx(bob, 0, shortID, dave.addr, 0, bob.mldsa), state.ErrRecipientNotRegistered)
	deferred("签发给未登记的持有人", e.issueTx(alice, e.nonce(alice), dave.addr, 30), state.ErrRecipientNotRegistered)

	// 版本号落后：转移一次之后，用旧版本号再签一笔。
	e.mustSubmit(e.transferTx(bob, 0, shortID, carol.addr, 0, bob.mldsa))
	e.mine()
	stale := e.transferTx(carol, e.nonce(carol), shortID, bob.addr, 0, carol.mldsa)
	if err := e.applyErr(stale); !errors.As(err, &versionErr) || versionErr.Current != 1 || versionErr.Got != 0 {
		t.Fatalf("旧版本号应被拒绝，实际 %v", err)
	}
	if err := e.submit(stale); !errors.As(err, &versionErr) {
		t.Fatalf("交易池应拒绝旧版本号，实际 %v", err)
	}
	e.mustRejectBlock("旧版本号", stale, nil)
	// 前持有人即使用对了版本号也不能再动这张仓单。
	exHolder := e.transferTx(bob, e.nonce(bob), shortID, alice.addr, 1, bob.mldsa)
	if err := e.submit(exHolder); !errors.Is(err, state.ErrNotHolder) {
		t.Fatalf("前持有人的转移应被拒绝，实际 %v", err)
	}

	// 以上所有被拒绝的交易都没有改动状态：双签仓单原封未动。
	if a := e.asset(longID); a.Holder != bob.addr || a.Version != 0 || a.Status != types.AssetActive {
		t.Fatalf("被拒绝的交易改动了仓单: %+v", a)
	}

	// 最后确认正常签名的操作仍然可用，拒绝不是因为仓单坏了。
	e.mustSubmit(e.transferTx(bob, e.nonce(bob), longID, carol.addr, 0, bob.mldsa, bob.slh))
	e.mine()
	if a := e.asset(longID); a.Holder != carol.addr || a.Version != 1 {
		t.Fatalf("带齐两个签名的转移应成功: %+v", a)
	}
}

// 防降级：仓单还没确认时交易池不知道它的等级，缺签的交易能进池，
// 但执行时读到的是仓单记录里的等级，它永远不会上链。
func TestDowngradeOnUnconfirmedAsset(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice, bob})

	issue := e.issueTx(alice, 0, alice.addr, 3650)
	id, _ := issue.AssetID()
	downgrade := e.transferTx(alice, 1, id, bob.addr, 0, alice.mldsa)
	e.mustSubmit(issue)
	e.mustSubmit(downgrade) // 仓单尚未确认，等级未知，先放行
	blk := e.mine()
	if len(blk.Txs) != 1 {
		t.Fatalf("区块里应只有签发这一笔，实际 %d 笔", len(blk.Txs))
	}
	if a := e.asset(id); a.Holder != alice.addr || a.Version != 0 || a.Tier != types.TierDual {
		t.Fatalf("缺签的转移不应生效: %+v", a)
	}
	if _, err := e.c.Tx(downgrade.ID()); !errors.Is(err, ErrNotFound) {
		t.Fatal("缺签的转移应已被移出交易池")
	}
	// 仓单确认之后，同样的交易在进池时就被拒绝。
	if err := e.submit(downgrade); !errors.Is(err, state.ErrSigPolicy) {
		t.Fatalf("仓单确认后缺签应在进池时被拒绝，实际 %v", err)
	}
}

// 同一个发送者可以连续提交互相依赖的仓单交易，不必等前一笔确认。
// 压测用的预签名负载依赖这一点。
func TestAssetOpsQueueInOneBlock(t *testing.T) {
	alice, bob := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice, bob})

	issue := e.issueTx(alice, 0, alice.addr, 3650)
	id, _ := issue.AssetID()
	e.mustSubmit(issue)
	e.mustSubmit(e.transferTx(alice, 1, id, bob.addr, 0, alice.mldsa, alice.slh))
	e.mustSubmit(e.transferTx(bob, 0, id, alice.addr, 1, bob.mldsa, bob.slh))
	e.mustSubmit(e.redeemTx(alice, 2, id, 2, alice.mldsa, alice.slh))
	blk := e.mine()
	if len(blk.Txs) != 4 {
		t.Fatalf("四笔交易应进同一个区块，实际 %d 笔", len(blk.Txs))
	}
	a := e.asset(id)
	if a.Holder != alice.addr || a.Version != 3 || a.Status != types.AssetRedeemed {
		t.Fatalf("仓单最终状态不对: %+v", a)
	}
	// 一个块里转手两次后，持有索引只留下最终持有人。
	if h := e.holdings(alice); len(h) != 1 || h[0] != id {
		t.Fatal("alice 名下应有这张仓单")
	}
	if h := e.holdings(bob); len(h) != 0 {
		t.Fatal("bob 名下不应有仓单")
	}
	if steps, _ := e.c.AssetHistory(id, 0, 10); len(steps) != 4 {
		t.Fatalf("历史应有 4 步，实际 %d", len(steps))
	}
}

// 含仓单交易的链从创世重放后，状态根和两个索引都与原链一致。
func TestReplayWithAssets(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{alice, bob, carol})
	long := e.issue(alice, bob.addr, 3650)
	short := e.issue(alice, bob.addr, 30)
	e.mustSubmit(e.transferTx(bob, 0, long, carol.addr, 0, bob.mldsa, bob.slh))
	e.mustSubmit(e.transferTx(bob, 1, short, carol.addr, 0, bob.mldsa))
	e.mine()
	e.mustSubmit(e.redeemTx(carol, 0, long, 1, carol.mldsa, carol.slh))
	e.mine()

	dstStore, _ := store.OpenMem()
	defer dstStore.Close()
	dst, err := Open(dstStore, e.gen, Config{Mempool: mempool.DefaultConfig()}) // 关闭验签缓存
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Replay(e.st, dst, nil); err != nil {
		t.Fatalf("重放失败: %v", err)
	}
	if dst.Head() != e.c.Head() {
		t.Fatal("重放后的链头不同")
	}
	for _, id := range []codec.Hash{long, short} {
		a, _ := e.c.AssetHistory(id, 0, 100)
		b, _ := dst.AssetHistory(id, 0, 100)
		if len(a) == 0 || len(a) != len(b) {
			t.Fatalf("重放后历史步数不同: %d / %d", len(a), len(b))
		}
		for i := range a {
			if hashes(a)[i] != hashes(b)[i] {
				t.Fatal("重放后历史索引不同")
			}
		}
	}
	for _, who := range []*actor{alice, bob, carol} {
		a := e.holdings(who)
		b, _, _ := dst.Holdings(who.addr, nil, 100)
		if len(a) != len(b) {
			t.Fatal("重放后持有索引不同")
		}
		for i := range a {
			if a[i] != b[i] {
				t.Fatal("重放后持有索引不同")
			}
		}
	}
	if h, _, _ := dst.Holdings(carol.addr, nil, 100); len(h) != 2 {
		t.Fatalf("carol 名下应有 2 张仓单，实际 %d", len(h))
	}
}
