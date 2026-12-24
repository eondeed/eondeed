package audit_test

import (
	"encoding/json"
	"strings"
	"testing"

	"eondeed/internal/audit"
	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/smt"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

const chainID = "rwa-audit-1"

type actor struct {
	mldsa, slh *crypto.Signer
	keys       *types.AccountKeys
	addr       types.Address
	nonce      uint64
}

func newActor(t *testing.T) *actor {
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

func (a *actor) signers(tier types.SigTier) []*crypto.Signer {
	if tier == types.TierDual {
		return []*crypto.Signer{a.mldsa, a.slh}
	}
	return []*crypto.Signer{a.mldsa}
}

type env struct {
	t        *testing.T
	c        *chain.Chain
	params   types.Params
	proposer types.Address
	cons     *crypto.Signer
	now      int64
}

func newEnv(t *testing.T, actors ...*actor) *env {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op := newActor(t)
	gen := &types.Genesis{
		ChainID: chainID, TimeMs: 1_000, Params: types.DefaultParams(),
		Validators: []types.Validator{{Operator: op.addr, ConsensusPub: cons.Public(), Power: 1}},
	}
	for _, a := range actors {
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.addr, Balance: 1000 * types.UnitsPerRWC, Keys: a.keys})
	}
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c, err := chain.Open(st, gen, chain.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, c: c, params: gen.Params, proposer: op.addr, cons: cons, now: 2_000}
}

// send 用发送者的下一个 Nonce 签一笔付最低手续费的交易并提交。
func (e *env) send(from *actor, typ types.TxType, payload any, signers ...*crypto.Signer) *types.Tx {
	e.t.Helper()
	body := types.TxBody{
		Version: types.TxVersion, ChainID: chainID, Type: typ,
		Sender: from.addr, Nonce: from.nonce, Payload: codec.MustMarshal(payload),
	}
	algs := make([]crypto.AlgID, len(signers))
	for i, s := range signers {
		algs[i] = s.Alg()
	}
	for i := 0; i < 8; i++ {
		size, err := types.SignedSize(body, algs...)
		if err != nil {
			e.t.Fatal(err)
		}
		if need := e.params.BaseFee + uint64(size); need != body.Fee {
			body.Fee = need
			continue
		}
		break
	}
	tx, err := types.SignTx(body, signers...)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.c.SubmitTx(tx.Raw()); err != nil {
		e.t.Fatalf("交易应被接受: %v", err)
	}
	from.nonce++
	return tx
}

func (e *env) mine() {
	e.t.Helper()
	e.now += 2_000
	b, err := e.c.BuildBlock(e.proposer, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	commit, err := types.SignCommit(chainID, b.Header.Height, 0, b.Header.ID(),
		map[types.Address]*crypto.Signer{e.proposer: e.cons})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.c.CommitBlock(b, commit); err != nil {
		e.t.Fatal(err)
	}
}

// chainSource 让本地链充当证据包的数据来源。
type chainSource struct{ c *chain.Chain }

func (s chainSource) History(id codec.Hash, from uint64) ([]codec.Hash, error) {
	steps, err := s.c.AssetHistory(id, from, 2) // 故意分小批，顺带测分页
	if err != nil {
		return nil, err
	}
	out := make([]codec.Hash, len(steps))
	for i, st := range steps {
		out[i] = st.TxID
	}
	return out, nil
}

func (s chainSource) Tx(id codec.Hash) (*audit.TxEvidence, error) {
	info, err := s.c.Tx(id)
	if err != nil {
		return nil, err
	}
	return &audit.TxEvidence{Raw: info.Tx.Raw(), Height: info.Height, Index: info.Index, TxCount: info.Total, Inclusion: info.Proof}, nil
}

func (s chainSource) Keys(addr types.Address) (*types.AccountKeys, error) {
	return s.c.View().Keys(addr)
}

func (s chainSource) Header(height uint64) (*types.Header, error) {
	b, err := s.c.BlockAt(height)
	if err != nil {
		return nil, err
	}
	return &b.Header, nil
}

func (s chainSource) AssetProof(id codec.Hash, height uint64) ([]byte, *smt.Proof, error) {
	p, err := s.c.ProveAsset(id, height)
	if err != nil {
		return nil, nil, err
	}
	return p.Value, p.Proof, nil
}

// history 在链上走完一张仓单的历史：alice 签发给 bob，bob 转给 carol，
// carol 转回 bob，bob 核销。返回资产 ID。
func history(t *testing.T, e *env, alice, bob, carol *actor, days uint32) codec.Hash {
	t.Helper()
	tier := types.TierFor(days, e.params.DualSigMinDays)
	issue := e.send(alice, types.TxIssue, types.IssuePayload{
		Holder: bob.addr, Commitment: codec.Sum(codec.TagDoc, []byte("doc")), RetentionDays: days,
	}, alice.signers(tier)...)
	id, _ := issue.AssetID()
	e.mine()
	e.send(bob, types.TxTransfer, types.TransferPayload{AssetID: id, To: carol.addr, ExpectedVersion: 0}, bob.signers(tier)...)
	e.mine()
	e.mine() // 空块
	e.send(carol, types.TxTransfer, types.TransferPayload{AssetID: id, To: bob.addr, ExpectedVersion: 1}, carol.signers(tier)...)
	e.send(bob, types.TxRedeem, types.RedeemPayload{AssetID: id, ExpectedVersion: 2}, bob.signers(tier)...)
	e.mine() // 最后两步在同一个块里
	return id
}

func collect(t *testing.T, e *env, id codec.Hash) *audit.Bundle {
	t.Helper()
	b, err := audit.Collect(chainSource{e.c}, chainID, e.params.DualSigMinDays, id, e.c.Head().Height)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVerifyBundle(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, alice, bob, carol)
	longID := history(t, e, alice, bob, carol, 3650)
	shortID := history(t, e, alice, bob, carol, 365)

	sizes := map[types.SigTier]int{}
	for _, c := range []struct {
		id   codec.Hash
		tier types.SigTier
		sigs int
	}{{longID, types.TierDual, 2}, {shortID, types.TierSingle, 1}} {
		b := collect(t, e, c.id)
		rep, err := audit.Verify(b)
		if err != nil {
			t.Fatalf("%s 仓单的证据包应通过: %v", c.tier, err)
		}
		if len(rep.Steps) != 4 || rep.Asset.Version != 3 || rep.Asset.Status != types.AssetRedeemed {
			t.Fatalf("核验结果不对: %+v", rep.Asset)
		}
		if rep.Asset.Issuer != alice.addr || rep.Asset.Holder != bob.addr || rep.Asset.Tier != c.tier {
			t.Fatalf("重建的仓单记录不对: %+v", rep.Asset)
		}
		wantTypes := []types.TxType{types.TxIssue, types.TxTransfer, types.TxTransfer, types.TxRedeem}
		for i, s := range rep.Steps {
			if s.Type != wantTypes[i] || s.Version != uint64(i) || len(s.SigAlgs) != c.sigs {
				t.Fatalf("第 %d 步的核验结果不对: %+v", i, s)
			}
		}
		if rep.FinalHeight != e.c.Head().Height || rep.StateRoot != e.c.Head().StateRoot {
			t.Fatal("状态证明应取自链头")
		}
		// 依赖的区块头都确实是这条链上的区块。
		for _, a := range rep.Anchors {
			blk, err := e.c.BlockAt(a.Height)
			if err != nil || blk.Header.ID() != a.BlockID {
				t.Fatalf("高度 %d 的区块头不是链上的区块", a.Height)
			}
		}
		sizes[c.tier] = rep.TxBytes

		// 证据包存成 JSON 再读回，仍然通过。
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		var back audit.Bundle
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		if _, err := audit.Verify(&back); err != nil {
			t.Fatalf("读回的证据包应通过: %v", err)
		}
	}
	t.Logf("四步历史的交易总长度：单签 %d 字节，双签 %d 字节", sizes[types.TierSingle], sizes[types.TierDual])

	// 取历史高度的证据包：只含那个高度之前的步骤，对应当时的仓单记录。
	early, err := audit.Collect(chainSource{e.c}, chainID, e.params.DualSigMinDays, longID, 2)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := audit.Verify(early)
	if err != nil {
		t.Fatalf("历史高度的证据包应通过: %v", err)
	}
	if len(rep.Steps) != 2 || rep.Asset.Holder != carol.addr || rep.Asset.Status != types.AssetActive {
		t.Fatalf("高度 2 时仓单应在 carol 名下且有效: %+v", rep.Asset)
	}
}

// 证据包被改动、缺步或被降级，核验都失败。
func TestVerifyRejects(t *testing.T) {
	alice, bob, carol := newActor(t), newActor(t), newActor(t)
	e := newEnv(t, alice, bob, carol)
	longID := history(t, e, alice, bob, carol, 3650)
	otherID := history(t, e, alice, bob, carol, 3650)
	good := collect(t, e, longID)
	other := collect(t, e, otherID)
	raw, _ := json.Marshal(good)

	// stripSLH 去掉交易里的 SLH-DSA 签名，留下的 ML-DSA-44 签名仍然有效。
	stripSLH := func(txRaw []byte) []byte {
		tx, err := types.DecodeTx(txRaw)
		if err != nil {
			t.Fatal(err)
		}
		st := tx.SignedTx
		st.Sigs = st.Sigs[:1]
		return codec.MustMarshal(st)
	}

	cases := []struct {
		name   string
		mutate func(b *audit.Bundle)
		want   string
	}{
		{"转移一步被降级成单签", func(b *audit.Bundle) { b.Steps[1].Tx = stripSLH(b.Steps[1].Tx) }, "仓单要求"},
		{"签发一步被降级成单签", func(b *audit.Bundle) { b.Steps[0].Tx = stripSLH(b.Steps[0].Tx) }, "仓单要求"},
		{"核销一步被降级成单签", func(b *audit.Bundle) { b.Steps[3].Tx = stripSLH(b.Steps[3].Tx) }, "仓单要求"},
		{"谎报链的策略为不要求双签", func(b *audit.Bundle) { b.DualSigMinDays = 0 }, "仓单要求"},
		{"SLH-DSA 签名改一位", func(b *audit.Bundle) { b.Steps[2].Tx[len(b.Steps[2].Tx)-50] ^= 1 }, "签名未通过"},
		{"换成别人的公钥", func(b *audit.Bundle) { b.Steps[1].SenderKeys = *alice.keys }, "地址不符"},
		{"缺中间一步", func(b *audit.Bundle) { b.Steps = append(b.Steps[:1:1], b.Steps[2:]...) }, "持有人"},
		{"缺最后一步", func(b *audit.Bundle) { b.Steps = b.Steps[:3] }, "历史不完整"},
		{"缺签发", func(b *audit.Bundle) { b.Steps = b.Steps[1:] }, "必须是签发"},
		{"两步对调", func(b *audit.Bundle) { b.Steps[1], b.Steps[2] = b.Steps[2], b.Steps[1] }, ""},
		{"同一步出现两次", func(b *audit.Bundle) { b.Steps = append(b.Steps[:2:2], b.Steps[1:]...) }, ""},
		{"混入另一张仓单的转移", func(b *audit.Bundle) { b.Steps[1] = other.Steps[1] }, "不是这张仓单"},
		{"换成另一张仓单的签发", func(b *audit.Bundle) { b.Steps[0] = other.Steps[0] }, "不是这张仓单"},
		{"资产 ID 被换掉", func(b *audit.Bundle) { b.AssetID = otherID }, "不是这张仓单"},
		{"链 ID 被换掉", func(b *audit.Bundle) { b.ChainID = "another-chain" }, "不属于这条链"},
		{"包含证明改一位", func(b *audit.Bundle) { b.Steps[3].Inclusion[0][0] ^= 1 }, "不在高度"},
		{"区块头的交易根改一位", func(b *audit.Bundle) { b.Steps[1].Header.TxRoot[0] ^= 1 }, "不在高度"},
		{"交易下标不对", func(b *audit.Bundle) { b.Steps[3].Index = 0 }, ""},
		{"状态证明里的记录改一位", func(b *audit.Bundle) { b.Final.Value[10] ^= 1 }, "状态证明未通过"},
		{"状态根改一位", func(b *audit.Bundle) { b.Final.Header.StateRoot[0] ^= 1 }, ""},
		{"状态证明换成另一张仓单的", func(b *audit.Bundle) { b.Final = other.Final }, "状态证明未通过"},
		{"版本号不支持", func(b *audit.Bundle) { b.Version = 9 }, "版本"},
		{"没有任何交易", func(b *audit.Bundle) { b.Steps = nil }, "没有交易"},
	}
	for _, c := range cases {
		var b audit.Bundle
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		c.mutate(&b)
		_, err := audit.Verify(&b)
		if err == nil {
			t.Fatalf("%s：核验应失败", c.name)
		}
		if c.want != "" && !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s：失败原因应含“%s”，实际：%v", c.name, c.want, err)
		}
	}

	// 没改动的证据包通过。
	var b audit.Bundle
	_ = json.Unmarshal(raw, &b)
	if _, err := audit.Verify(&b); err != nil {
		t.Fatalf("未改动的证据包应通过: %v", err)
	}
}
