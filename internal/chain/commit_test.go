package chain

import (
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// multiEnv 是一条有多个验证者的测试链。keys 按验证者集合里的顺序排列。
type multiEnv struct {
	t    *testing.T
	gen  *types.Genesis
	vals []types.Validator
	keys map[types.Address]*crypto.Signer
}

func newMultiEnv(t *testing.T, n int) *multiEnv {
	t.Helper()
	e := &multiEnv{t: t, keys: map[types.Address]*crypto.Signer{}}
	e.gen = &types.Genesis{ChainID: testChainID, TimeMs: 1_000, Params: types.DefaultParams()}
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
		if err != nil {
			t.Fatal(err)
		}
		addr := types.Address(codec.Sum("test/multi", []byte{byte(i)}, k.Public()))
		v := types.Validator{Operator: addr, ConsensusPub: k.Public(), Power: 1}
		e.gen.Validators = append(e.gen.Validators, v)
		e.vals = append(e.vals, v)
		e.keys[addr] = k
	}
	return e
}

// node 打开这条链的一个新副本，相当于另一个节点。
func (e *multiEnv) node() *Chain {
	e.t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	c, err := Open(st, e.gen, DefaultConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// commit 让第 idx 个验证者们给区块签出证书。
func (e *multiEnv) commit(b *types.Block, idx ...int) *types.Commit {
	e.t.Helper()
	keys := map[types.Address]*crypto.Signer{}
	for _, i := range idx {
		keys[e.vals[i].Operator] = e.keys[e.vals[i].Operator]
	}
	c, err := types.SignCommit(testChainID, b.Header.Height, 0, b.Header.ID(), keys)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *multiEnv) build(c *Chain, proposer int, nowMs int64) *types.Block {
	e.t.Helper()
	b, err := c.BuildBlock(e.vals[proposer].Operator, nowMs)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func mustFail(t *testing.T, err error, want, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s：应被拒绝", what)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("%s：拒绝的原因应包含 %q，实际是 %q", what, want, err)
	}
}

// 提交一个区块必须带着它的有效证书。
func TestCommitRequiresCertificate(t *testing.T) {
	e := newMultiEnv(t, 4)
	c := e.node()
	b1 := e.build(c, 0, 2_000)

	mustFail(t, c.CommitBlock(b1, e.commit(b1, 0, 1)), "三分之二", "四个验证者里两个签名的证书")
	other := e.build(c, 1, 2_500)
	mustFail(t, c.CommitBlock(b1, e.commit(other, 0, 1, 2)), "不是这个区块", "另一个区块的证书")
	wrongHeight := e.commit(b1, 0, 1, 2)
	wrongHeight.Height = 2
	mustFail(t, c.CommitBlock(b1, wrongHeight), "高度", "高度不对的证书")
	if h := c.Head().Height; h != 0 {
		t.Fatalf("被拒绝的提交改动了链头，高度变成 %d", h)
	}

	if err := c.CommitBlock(b1, e.commit(b1, 0, 1, 2)); err != nil {
		t.Fatalf("三个签名的证书应通过: %v", err)
	}
	stored, err := c.CommitAt(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validators().VerifyCommit(testChainID, stored, 1, b1.Header.ID()); err != nil {
		t.Fatalf("存下来的证书无效: %v", err)
	}
}

// 第 H+1 块携带第 H 块的证书，区块头含其哈希。校验区块时证书重新验一遍。
func TestBlockCarriesLastCommit(t *testing.T) {
	e := newMultiEnv(t, 4)
	c := e.node()
	b1 := e.build(c, 0, 2_000)
	if len(b1.LastCommit) != 0 || b1.Header.LastCommitHash != types.CommitHash(nil) {
		t.Fatal("第 1 块之前没有区块，不应带证书")
	}
	if err := c.CommitBlock(b1, e.commit(b1, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	b2 := e.build(c, 1, 3_000)
	lc, err := types.DecodeCommit(b2.LastCommit)
	if err != nil {
		t.Fatalf("第 2 块带的证书无法解码: %v", err)
	}
	if err := c.Validators().VerifyCommit(testChainID, lc, 1, b1.Header.ID()); err != nil {
		t.Fatalf("第 2 块带的不是第 1 块的有效证书: %v", err)
	}
	if b2.Header.LastCommitHash != types.CommitHash(b2.LastCommit) {
		t.Fatal("区块头里的证书哈希与区块带的证书不符")
	}
	if _, _, err := c.ValidateBlock(b2); err != nil {
		t.Fatalf("原样的第 2 块应通过校验: %v", err)
	}

	// 换掉证书并相应改掉区块头里的哈希：区块 ID 变了，但各字段自洽。
	withCommit := func(raw []byte) *types.Block {
		bad := *b2
		bad.LastCommit = raw
		bad.Header.LastCommitHash = types.CommitHash(raw)
		return &bad
	}
	fake := *b1
	fake.Header.TimeMs++
	cases := []struct {
		what, want string
		block      *types.Block
	}{
		{"不带证书", "证书", withCommit(nil)},
		{"证书只有两个签名", "三分之二", withCommit(e.commit(b1, 0, 1).Encode())},
		{"证书是另一个区块的", "不是这个区块", withCommit(e.commit(&fake, 0, 1, 2).Encode())},
		{"证书不是规范编码", "证书", withCommit(append(e.commit(b1, 0, 1, 2).Encode(), 0))},
	}
	for _, tc := range cases {
		_, _, err := c.ValidateBlock(tc.block)
		mustFail(t, err, tc.want, "第 2 块"+tc.what)
	}
	// 只换证书、不改区块头：证书与区块头承诺的哈希对不上。
	swapped := *b2
	swapped.LastCommit = e.commit(b1, 1, 2, 3).Encode()
	_, _, err = c.ValidateBlock(&swapped)
	mustFail(t, err, "证书", "证书与区块头里的哈希不符的区块")

	// 第 1 块不能带证书。
	fresh := e.node()
	first := e.build(fresh, 0, 2_000)
	first.LastCommit = e.commit(b1, 0, 1, 2).Encode()
	first.Header.LastCommitHash = types.CommitHash(first.LastCommit)
	_, _, err = fresh.ValidateBlock(first)
	mustFail(t, err, "证书", "带证书的第 1 块")
}

// 各节点手里同一个区块的证书可以由不同的签名组成。谁提议下一块，
// 就带上谁手里的那一份，别的节点照样接受。
func TestNodesMayHoldDifferentCertificates(t *testing.T) {
	e := newMultiEnv(t, 4)
	a, b := e.node(), e.node()
	b1 := e.build(a, 0, 2_000)
	if err := a.CommitBlock(b1, e.commit(b1, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := b.CommitBlock(b1, e.commit(b1, 1, 2, 3)); err != nil {
		t.Fatalf("另一个节点用另外三个签名提交同一个区块应通过: %v", err)
	}
	ca, _ := a.CommitAt(1)
	cb, _ := b.CommitAt(1)
	if string(ca.Encode()) == string(cb.Encode()) {
		t.Fatal("两个节点的证书应由不同的签名组成")
	}
	if a.Head().StateRoot != b.Head().StateRoot || a.Head().BlockID != b.Head().BlockID {
		t.Fatal("证书不同不应影响区块 ID 和状态根")
	}

	// 节点 a 提议第 2 块，带的是它自己手里的证书；节点 b 接受。
	b2 := e.build(a, 1, 3_000)
	if err := b.CheckBlock(b2); err != nil {
		t.Fatalf("节点 b 应接受带着另一份有效证书的区块: %v", err)
	}
	cert := e.commit(b2, 0, 2, 3)
	if err := b.CommitBlock(b2, cert); err != nil {
		t.Fatal(err)
	}
	if err := a.CommitBlock(b2, cert); err != nil {
		t.Fatal(err)
	}
	if a.Head().BlockID != b.Head().BlockID || a.Head().StateRoot != b.Head().StateRoot {
		t.Fatal("两个节点提交同一个区块后链头应相同")
	}
	// 每个验证者作为提议者各得一次出块奖励，不是验证者的地址不能提议。
	outsider, err := a.BuildBlock(types.Address(codec.Sum("test/outsider")), 4_000)
	if err == nil {
		_, _, err = b.ValidateBlock(outsider)
	}
	if err == nil {
		t.Fatal("不是验证者的地址提议的区块通过了校验")
	}
}
