package scan

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// testChain 是一条跑在内存里的单验证者链，外面套着真的 JSON-RPC 服务。
// 索引面对的是和真节点一样的接口。
type testChain struct {
	t        *testing.T
	c        *chain.Chain
	chainID  string
	fees     wallet.FeeInputs
	operator types.Address
	cons     *crypto.Signer
	now      int64
	srv      *httptest.Server
	client   *rpc.Client
}

func account(t *testing.T, name string) *wallet.Account {
	t.Helper()
	a, err := wallet.DeriveAccount(name, []byte("scan-test/"+name))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func newTestChain(t *testing.T, chainID string, registered ...*wallet.Account) *testChain {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op := account(t, "operator-"+chainID)
	gen := &types.Genesis{
		ChainID:    chainID,
		TimeMs:     1_000,
		Params:     types.DefaultParams(),
		Validators: []types.Validator{{Operator: op.Address, ConsensusPub: cons.Public(), Power: 1}},
	}
	for _, a := range registered {
		keys := a.Keys
		gen.Alloc = append(gen.Alloc, types.GenesisAccount{Address: a.Address, Balance: 1000 * types.UnitsPerRWC, Keys: &keys})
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
	srv := httptest.NewServer(rpc.NewServer(c, 0, nil))
	t.Cleanup(srv.Close)
	return &testChain{
		t: t, c: c, chainID: chainID,
		fees:     wallet.FeeInputs{BaseFee: gen.Params.BaseFee, RegisterFee: gen.Params.RegisterFee},
		operator: op.Address, cons: cons, now: 2_000,
		srv: srv, client: rpc.NewClient(srv.URL),
	}
}

func (e *testChain) nonce(a *wallet.Account) uint64 {
	e.t.Helper()
	var acc rpc.Account
	if err := e.client.Call(rpc.MethodAccount, rpc.AddressParam{Address: a.Address}, &acc); err != nil {
		e.t.Fatal(err)
	}
	return acc.PendingNonce
}

func (e *testChain) submit(tx *types.Tx, err error) codec.Hash {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
	id, err := e.c.SubmitTx(tx.Raw())
	if err != nil {
		e.t.Fatalf("交易应被接受: %v", err)
	}
	return id
}

func (e *testChain) pay(from *wallet.Account, to types.Address, amount uint64) codec.Hash {
	return e.submit(from.Pay(e.chainID, e.nonce(from), to, amount, e.fees))
}

func (e *testChain) issue(from *wallet.Account, holder types.Address, days uint32) codec.Hash {
	e.t.Helper()
	nonce := e.nonce(from)
	tier := types.TierFor(days, types.DefaultParams().DualSigMinDays)
	e.submit(from.Issue(e.chainID, nonce, types.IssuePayload{
		Holder: holder, Commitment: codec.Sum("test/doc", []byte(fmt.Sprint(days))), RetentionDays: days,
	}, tier.Algs(), e.fees))
	return types.NewAssetID(e.chainID, from.Address, nonce)
}

func (e *testChain) asset(id codec.Hash) rpc.Asset {
	e.t.Helper()
	var a rpc.Asset
	if err := e.client.Call(rpc.MethodAsset, rpc.AssetParam{ID: id}, &a); err != nil {
		e.t.Fatal(err)
	}
	return a
}

func (e *testChain) transfer(from *wallet.Account, id codec.Hash, to types.Address) codec.Hash {
	e.t.Helper()
	a := e.asset(id)
	tier := types.TierFor(a.RetentionDays, types.DefaultParams().DualSigMinDays)
	return e.submit(from.Transfer(e.chainID, e.nonce(from), types.TransferPayload{
		AssetID: id, To: to, ExpectedVersion: a.Version,
	}, tier.Algs(), e.fees))
}

func (e *testChain) redeem(from *wallet.Account, id codec.Hash) codec.Hash {
	e.t.Helper()
	a := e.asset(id)
	tier := types.TierFor(a.RetentionDays, types.DefaultParams().DualSigMinDays)
	return e.submit(from.Redeem(e.chainID, e.nonce(from), types.RedeemPayload{
		AssetID: id, ExpectedVersion: a.Version,
	}, tier.Algs(), e.fees))
}

// mine 出一个块。
func (e *testChain) mine() *types.Block {
	e.t.Helper()
	e.now += 2_000
	b, err := e.c.BuildBlock(e.operator, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	cm, err := types.SignCommit(e.chainID, b.Header.Height, 0, b.Header.ID(),
		map[types.Address]*crypto.Signer{e.operator: e.cons})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.c.CommitBlock(b, cm); err != nil {
		e.t.Fatal(err)
	}
	return b
}

// switchSrc 是一个可以中途换到另一个节点上的 Source。
type switchSrc struct {
	mu  sync.Mutex
	cur Source
}

func (s *switchSrc) set(src Source) {
	s.mu.Lock()
	s.cur = src
	s.mu.Unlock()
}

func (s *switchSrc) Call(method string, params, result any) error {
	s.mu.Lock()
	cur := s.cur
	s.mu.Unlock()
	return cur.Call(method, params, result)
}

// replay 用同一份创世另起一条链：链的数据被清掉、从头再来之后的样子。
func (e *testChain) replay() *testChain {
	e.t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	c, err := chain.Open(st, e.c.Genesis(), chain.DefaultConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	srv := httptest.NewServer(rpc.NewServer(c, 0, nil))
	e.t.Cleanup(srv.Close)
	n := *e
	n.c, n.now, n.srv, n.client = c, 2_000, srv, rpc.NewClient(srv.URL)
	return &n
}

// hookSrc 在节点答复之后插一脚：换到另一条链上，或者改掉答复里的某一项。
type hookSrc struct {
	Source
	after func(method string, result any)
}

func (h *hookSrc) Call(method string, params, result any) error {
	err := h.Source.Call(method, params, result)
	if err == nil {
		h.after(method, result)
	}
	return err
}

// sync 一直同步到追上链头。
func syncAll(t *testing.T, f *Follower) {
	t.Helper()
	for i := 0; i < 100; i++ {
		done, err := f.Step()
		if err != nil {
			t.Fatal(err)
		}
		if done {
			return
		}
	}
	t.Fatal("同步没有追上链头")
}

// scenario 走一遍答辩演示的业务：同一发行人签发一张 1 年和一张 10 年的仓单，
// 持有人转让，受让人核销其中一张。
type scenario struct {
	chain              *testChain
	issuer, alice, bob *wallet.Account
	short, long        codec.Hash
	payID              codec.Hash
}

func runScenario(t *testing.T, chainID string) *scenario {
	t.Helper()
	s := &scenario{issuer: account(t, "issuer"), alice: account(t, "alice"), bob: account(t, "bob")}
	s.chain = newTestChain(t, chainID, s.issuer, s.alice, s.bob)
	e := s.chain

	s.payID = e.pay(s.issuer, s.alice.Address, 25*types.UnitsPerRWC) // 第 1 块
	e.mine()
	s.short = e.issue(s.issuer, s.alice.Address, 365) // 第 2 块
	s.long = e.issue(s.issuer, s.alice.Address, 3650)
	e.mine()
	e.transfer(s.alice, s.short, s.bob.Address) // 第 3 块
	e.transfer(s.alice, s.long, s.bob.Address)
	e.mine()
	e.redeem(s.bob, s.short) // 第 4 块
	e.mine()
	e.mine() // 第 5 块是空块
	return s
}

func TestIndexFollowsChain(t *testing.T) {
	s := runScenario(t, "rwa-scan-1")
	x := NewIndex()
	f := &Follower{Src: s.chain.client, Index: x}
	syncAll(t, f)

	if got := x.Height(); got != 5 {
		t.Fatalf("索引高度 = %d，应为 5", got)
	}
	tot := x.Totals()
	if tot.Txs != 6 || tot.SingleTxs != 4 || tot.DualTxs != 2 {
		t.Errorf("交易 %d 笔（单签 %d，双签 %d），应为 6（4，2）", tot.Txs, tot.SingleTxs, tot.DualTxs)
	}
	want := map[string]int{"PAY": 1, "ISSUE": 2, "TRANSFER": 2, "REDEEM": 1}
	for typ, n := range want {
		if tot.ByType[typ] != n {
			t.Errorf("%s %d 笔，应为 %d", typ, tot.ByType[typ], n)
		}
	}
	if tot.Assets != 2 || tot.AssetsActive != 1 || tot.AssetsRedeemed != 1 || tot.AssetsSingle != 1 || tot.AssetsDual != 1 {
		t.Errorf("仓单统计不对: %+v", tot)
	}
	// 双签交易带两种签名，签名字节数按算法分开计。
	mldsa, slh := uint64(crypto.AlgMLDSA44.SigSize()), uint64(crypto.AlgSLHDSA128s.SigSize())
	if tot.SigBytes["ML-DSA-44"] != 6*mldsa || tot.SigBytes["SLH-DSA-SHA2-128s"] != 2*slh {
		t.Errorf("签名字节数不对: %v", tot.SigBytes)
	}
	if tot.SingleBytes+tot.DualBytes != tot.TxBytes {
		t.Errorf("单签与双签的字节数之和 %d 不等于总字节数 %d", tot.SingleBytes+tot.DualBytes, tot.TxBytes)
	}

	// 索引里的仓单必须与节点上的记录一致。
	for _, id := range []codec.Hash{s.short, s.long} {
		row, ok := x.Asset(id)
		if !ok {
			t.Fatalf("索引里没有仓单 %s", id.Short())
		}
		node := s.chain.asset(id)
		if row.Holder != node.Holder || row.Issuer != node.Issuer || row.Status != node.Status ||
			row.Version != node.Version || row.Tier != node.Tier || row.RetentionDays != node.RetentionDays ||
			row.Commitment != node.Commitment || fmt.Sprint(row.RequiredSigs) != fmt.Sprint(node.RequiredSigs) {
			t.Errorf("仓单 %s 与节点不一致:\n索引 %+v\n节点 %+v", id.Short(), row, node)
		}
	}
	short, _ := x.Asset(s.short)
	if len(short.Steps) != 3 || short.Steps[0].Type != "ISSUE" || short.Steps[1].Type != "TRANSFER" || short.Steps[2].Type != "REDEEM" {
		t.Fatalf("短期仓单的流转路线不对: %+v", short.Steps)
	}
	for i, st := range short.Steps {
		if st.Version != uint64(i) {
			t.Errorf("第 %d 步的版本号是 %d", i, st.Version)
		}
	}
	if short.Steps[2].To != nil || *short.Steps[1].To != s.bob.Address {
		t.Errorf("流转路线上的持有人不对: %+v", short.Steps)
	}
	long, _ := x.Asset(s.long)
	if len(long.Steps) != 2 || len(long.Steps[1].SigAlgs) != 2 {
		t.Errorf("长期仓单的转让应带两个签名: %+v", long.Steps)
	}

	// alice 相关的交易：收到一笔付款、成为两张仓单的持有人、转出两张。
	rows, next := x.Txs(TxFilter{Addr: &s.alice.Address}, Page{Before: -1})
	if len(rows) != 5 || next != -1 {
		t.Errorf("alice 相关交易 %d 笔，应为 5", len(rows))
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Seq >= rows[i-1].Seq {
			t.Errorf("交易没有按从新到旧排列")
		}
	}

	stats, blocks := x.ValidatorStats()
	if v := stats[s.chain.operator]; blocks != 5 || v.Proposed != 5 || v.Signed != 5 {
		t.Errorf("验证者统计不对: %+v，区块 %d", v, blocks)
	}
}

func TestPaging(t *testing.T) {
	s := runScenario(t, "rwa-scan-2")
	x := NewIndex()
	syncAll(t, &Follower{Src: s.chain.client, Index: x})

	// 交易每页两笔，翻完正好六笔，不重不漏。
	var seen []int
	p := Page{Before: -1, Limit: 2}
	for {
		rows, next := x.Txs(TxFilter{}, p)
		for _, r := range rows {
			seen = append(seen, r.Seq)
		}
		if next < 0 {
			break
		}
		p.Before = next
	}
	if fmt.Sprint(seen) != "[5 4 3 2 1 0]" {
		t.Errorf("翻页得到的交易序号是 %v", seen)
	}

	var heights []uint64
	bp := Page{Before: -1, Limit: 2}
	for {
		rows, next := x.Blocks(bp)
		for _, r := range rows {
			heights = append(heights, r.Height)
		}
		if next == 0 {
			break
		}
		bp.Before = int64(next)
	}
	if fmt.Sprint(heights) != "[5 4 3 2 1]" {
		t.Errorf("翻页得到的区块高度是 %v", heights)
	}

	rows, next, total := x.Assets(AssetFilter{}, Page{Before: -1, Limit: 1})
	if len(rows) != 1 || total != 2 || next < 0 || rows[0].ID != s.long {
		t.Fatalf("仓单第一页不对: %d 项，共 %d，next=%d", len(rows), total, next)
	}
	rows, next, _ = x.Assets(AssetFilter{}, Page{Before: next, Limit: 1})
	if len(rows) != 1 || next != -1 || rows[0].ID != s.short {
		t.Errorf("仓单第二页不对: %d 项，next=%d", len(rows), next)
	}
	if rows, _, total := x.Assets(AssetFilter{Status: StatusRedeemed, Tier: "single"}, Page{Before: -1}); total != 1 || rows[0].ID != s.short {
		t.Errorf("按状态和等级筛选的结果不对")
	}
	// 游标为 0：没有比它更早的，三种列表都是空的一页，不能从头再来。
	zero := Page{Before: 0, Limit: 1}
	blocks, older := x.Blocks(zero)
	txs, olderTx := x.Txs(TxFilter{}, zero)
	assets, olderAsset, _ := x.Assets(AssetFilter{}, zero)
	if len(blocks)+len(txs)+len(assets) != 0 || older != 0 || olderTx >= 0 || olderAsset >= 0 {
		t.Errorf("游标为 0 时应当是空的一页: 区块 %d、交易 %d、仓单 %d", len(blocks), len(txs), len(assets))
	}
	if got := len(x.BlockTxs(3)); got != 2 {
		t.Errorf("第 3 块有 %d 笔交易，应为 2", got)
	}
	if got := len(x.BlockTxs(5)); got != 0 {
		t.Errorf("第 5 块应为空块")
	}
}

func TestResetWhenChainChanges(t *testing.T) {
	a := runScenario(t, "rwa-scan-a")
	src := &switchSrc{cur: a.chain.client}
	x, hub := NewIndex(), NewHub()
	f := &Follower{Src: src, Index: x, Hub: hub}
	events, cancel := hub.Subscribe()
	defer cancel()
	syncAll(t, f)
	_, _, epoch, _ := x.Chain()

	// 新出的块会推送给订阅者。
	for len(events) > 0 {
		<-events
	}
	a.chain.mine()
	syncAll(t, f)
	if e := <-events; e.Name != "block" || e.Data.(BlockRow).Height != 6 {
		t.Fatalf("没有收到第 6 块的推送: %+v", e)
	}

	// 换到另一条链上：索引必须清空重来，不能把两条链的数据混在一起。
	b := newTestChain(t, "rwa-scan-b", a.issuer, a.alice)
	b.pay(a.issuer, a.alice.Address, types.UnitsPerRWC)
	b.mine()
	src.set(b.client)
	syncAll(t, f)
	chainID, _, epoch2, _ := x.Chain()
	if chainID != "rwa-scan-b" || epoch2 != epoch+1 {
		t.Errorf("索引没有换到新链上: %s，epoch %d -> %d", chainID, epoch, epoch2)
	}
	if tot := x.Totals(); x.Height() != 1 || tot.Txs != 1 || tot.Assets != 0 {
		t.Errorf("换链后索引里还留着旧数据: 高度 %d，%+v", x.Height(), tot)
	}
	if _, ok := x.Asset(a.short); ok {
		t.Errorf("旧链的仓单还在索引里")
	}
}

// 同一份创世上的链被从头重放，又正好长到索引所在的高度：创世和高度都没变，
// 只有链头不是同一块。索引必须看得出来，不能当作已经追平。
func TestResetWhenReplayedToSameHeight(t *testing.T) {
	issuer, holder := account(t, "issuer"), account(t, "holder")
	a := newTestChain(t, "rwa-scan-replay", issuer, holder)
	b := a.replay()
	a.pay(issuer, holder.Address, 101)
	a.mine()
	b.pay(issuer, holder.Address, 202)
	head := b.mine()

	src := &switchSrc{cur: a.client}
	x := NewIndex()
	f := &Follower{Src: src, Index: x}
	syncAll(t, f)
	_, _, epoch, _ := x.Chain()

	src.set(b.client)
	syncAll(t, f)
	row, _ := x.Block(1)
	txs := x.BlockTxs(1)
	_, _, epoch2, _ := x.Chain()
	if row.ID != head.Header.ID() || len(txs) != 1 || *txs[0].Amount != 202 || epoch2 != epoch+1 {
		t.Errorf("索引里还是重放之前的区块: %s，应为 %s，epoch %d -> %d", row.ID.Short(), head.Header.ID().Short(), epoch, epoch2)
	}
	// 链头没有变的时候不能再清空一次。
	syncAll(t, f)
	if _, _, epoch3, _ := x.Chain(); epoch3 != epoch2 {
		t.Errorf("链没有变，索引却又被清空了: epoch %d -> %d", epoch2, epoch3)
	}
}

// 同步的时候节点正好换了链：前一次查询是旧链答的，之后的都落在新链上。
// 索引里的链名、创世、验证者和区块必须属于同一条链，这一轮也不该报错。
func TestResetDuringChainSwitch(t *testing.T) {
	issuer := account(t, "issuer")
	a := newTestChain(t, "rwa-scan-before", issuer)
	b := newTestChain(t, "rwa-scan-after", issuer)
	for range 3 {
		a.mine()
	}
	head := b.mine()

	for name, last := range map[string]string{
		"链参数是旧链答的": rpc.MethodParams,
		"链头是旧链答的":  rpc.MethodStatus,
	} {
		t.Run(name, func(t *testing.T) {
			src := &switchSrc{cur: a.client}
			x := NewIndex()
			f := &Follower{Index: x, Src: &hookSrc{Source: src, after: func(method string, _ any) {
				if method == last {
					src.set(b.client)
				}
			}}}
			syncAll(t, f)
			chainID, genesis, _, _ := x.Chain()
			_, vals := x.Params()
			row, _ := x.Block(1)
			if chainID != b.chainID || genesis != b.c.GenesisHash() || len(vals) != 1 || vals[0].Operator != b.operator ||
				x.Height() != 1 || row.ID != head.Header.ID() {
				t.Errorf("索引把两条链拼在了一起: 链名 %s，创世 %s，验证者 %v，高度 %d，第 1 块 %s",
					chainID, genesis.Short(), vals, x.Height(), row.ID.Short())
			}
		})
	}
}

// 旧版本节点的 chain_params 里没有创世哈希。索引照样要跟得上，创世哈希另外问。
func TestFollowsNodeWithoutGenesisInParams(t *testing.T) {
	s := runScenario(t, "rwa-scan-old-node")
	x := NewIndex()
	f := &Follower{Index: x, Src: &hookSrc{Source: s.chain.client, after: func(_ string, result any) {
		if p, ok := result.(*rpc.ChainParams); ok {
			p.GenesisHash = codec.Hash{}
		}
	}}}
	syncAll(t, f)
	if _, genesis, _, _ := x.Chain(); x.Height() != 5 || genesis != s.chain.c.GenesisHash() {
		t.Errorf("索引高度 %d，创世 %s", x.Height(), genesis.Short())
	}
}

// 接口回答之前只补一轮，一轮补不完时不等，而且要在回答里说明。
func TestCatchUpOneBatch(t *testing.T) {
	holder := account(t, "holder")
	n := newTestChain(t, "rwa-scan-catchup", holder)
	n.pay(holder, account(t, "alice").Address, 1)
	for range stepBatch + 1 {
		n.mine()
	}
	x := NewIndex()
	f := &Follower{Src: n.client, Index: x}
	web := httptest.NewServer((&API{Index: x, Follower: f, Src: n.client}).Handler())
	defer web.Close()
	path := "/accounts/" + holder.Address.String()
	var acc AccountDetail
	get(t, web.URL+"/api/v1", path, &acc)
	if acc.Indexed || acc.Height != stepBatch+1 || x.Height() != 0 {
		t.Fatalf("差 %d 块时不应在回答前去追，还要说明索引没有跟上: indexed=%t，索引到了 %d", stepBatch+1, acc.Indexed, x.Height())
	}
	if _, err := f.Step(); err != nil || x.Height() != stepBatch {
		t.Fatalf("一轮应当补 %d 块，索引高度 %d，%v", stepBatch, x.Height(), err)
	}
	// 差得比“链头附近”多，但一轮补得上：要补上再回答。
	for range nearHead {
		n.mine()
	}
	const head = stepBatch + 1 + nearHead
	get(t, web.URL+"/api/v1", path, &acc)
	if !acc.Indexed || acc.TxCount != 1 || x.Height() != head {
		t.Errorf("差 %d 块时应当补上: indexed=%t，交易 %d 笔，索引高度 %d", nearHead+1, acc.Indexed, acc.TxCount, x.Height())
	}
	// 节点还没有的高度补不上。
	if f.CatchUp(head + 1) {
		t.Errorf("节点还没出的块不可能补上")
	}
}

// 同步一轮一轮地做：后台的轮询和接口同时来补，也不会把同一块加两次、误以为链变了。
func TestConcurrentSyncDoesNotReset(t *testing.T) {
	n := newTestChain(t, "rwa-scan-concurrent")
	x := NewIndex()
	f := &Follower{Src: n.client, Index: x}
	syncAll(t, f)
	_, _, epoch, _ := x.Chain()
	const blocks = 20
	for h := uint64(1); h <= blocks; h++ {
		n.mine()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { f.CatchUp(h) })
			wg.Go(func() { _, _ = f.Step() })
		}
		wg.Wait()
	}
	if _, _, got, _ := x.Chain(); got != epoch || x.Height() != blocks {
		t.Errorf("索引高度 %d，epoch %d -> %d", x.Height(), epoch, got)
	}
}

// AccountAt 按高度算一个地址的三个数。
func TestAccountAt(t *testing.T) {
	s := runScenario(t, "rwa-scan-account-at")
	x := NewIndex()
	syncAll(t, &Follower{Src: s.chain.client, Index: x})
	for _, c := range []struct {
		name              string
		addr              types.Address
		height            uint64
		txs, held, issued int
	}{
		{"发行人，第 1 块", s.issuer.Address, 1, 1, 0, 0},
		{"发行人，第 2 块", s.issuer.Address, 2, 3, 0, 2},
		{"alice，第 1 块", s.alice.Address, 1, 1, 0, 0},
		{"alice，第 2 块", s.alice.Address, 2, 3, 2, 0},
		{"alice，第 3 块", s.alice.Address, 3, 5, 0, 0},
		{"bob，第 2 块", s.bob.Address, 2, 0, 0, 0},
		{"bob，第 3 块", s.bob.Address, 3, 2, 2, 0},
		{"bob，第 4 块", s.bob.Address, 4, 3, 1, 0},
		{"bob，超过索引的高度", s.bob.Address, 99, 3, 1, 0},
	} {
		txs, held, issued, block := x.AccountAt(c.addr, c.height)
		if txs != c.txs || held != c.held || issued != c.issued {
			t.Errorf("%s：交易 %d 笔、持有 %d 张、签发 %d 张，应为 %d、%d、%d", c.name, txs, held, issued, c.txs, c.held, c.issued)
		}
		if row, ok := x.Block(c.height); block != row.ID || block.IsZero() == ok {
			t.Errorf("%s：区块 %s 不是第 %d 块", c.name, block.Short(), c.height)
		}
	}
}

// get 取一个接口并解到 out。返回 HTTP 状态码。
func get(t *testing.T, base, path string, out any) int {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s 的响应无法解析: %v", path, err)
		}
	}
	return resp.StatusCode
}

func TestAPI(t *testing.T) {
	s := runScenario(t, "rwa-scan-api")
	x, hub := NewIndex(), NewHub()
	f := &Follower{Src: s.chain.client, Index: x, Hub: hub}
	syncAll(t, f)
	api := &API{
		Index: x, Follower: f, Hub: hub, Src: s.chain.client,
		Nodes:       []Node{{Name: "node0", URL: s.chain.srv.URL, Src: s.chain.client}},
		CORSOrigins: []string{"https://a.example", "http://localhost:5173"},
	}
	web := httptest.NewServer(api.Handler())
	defer web.Close()
	base := web.URL + "/api/v1"

	var sum struct {
		ChainID string `json:"chain_id"`
		Height  uint64 `json:"height"`
		Indexed uint64 `json:"indexed"`
		Totals  struct {
			Txs  int    `json:"txs"`
			Fees string `json:"fees"`
		} `json:"totals"`
		AvgIntervalMs float64 `json:"avg_interval_ms"`
	}
	get(t, base, "/summary", &sum)
	if sum.ChainID != "rwa-scan-api" || sum.Height != 5 || sum.Indexed != 5 || sum.Totals.Txs != 6 || sum.AvgIntervalMs != 2000 {
		t.Errorf("summary 不对: %+v", sum)
	}
	if sum.Totals.Fees == "" || sum.Totals.Fees == "0" {
		t.Errorf("手续费合计应是非零的十进制字符串，得到 %q", sum.Totals.Fees)
	}

	var blocks struct {
		Items      []BlockRow `json:"items"`
		NextBefore uint64     `json:"next_before"`
	}
	get(t, base, "/blocks?limit=3", &blocks)
	if len(blocks.Items) != 3 || blocks.Items[0].Height != 5 || blocks.NextBefore != 3 {
		t.Errorf("blocks 第一页不对: %d 项，next_before=%d", len(blocks.Items), blocks.NextBefore)
	}

	// 区块详情按高度和按 ID 都能取，内容相同。
	var byHeight, byID struct {
		ID      codec.Hash `json:"id"`
		Indexed bool       `json:"indexed"`
		DualTxs int        `json:"dual_txs"`
		Txs     []struct {
			Type string `json:"type"`
		} `json:"txs"`
		Commit *rpc.BlockCommit `json:"commit"`
	}
	get(t, base, "/blocks/3", &byHeight)
	get(t, base, "/blocks/"+byHeight.ID.String(), &byID)
	if !byHeight.Indexed || len(byHeight.Txs) != 2 || byHeight.DualTxs != 1 || byHeight.Commit == nil || byID.ID != byHeight.ID {
		t.Errorf("区块详情不对: %+v", byHeight)
	}
	if code := get(t, base, "/blocks/99", nil); code != http.StatusNotFound {
		t.Errorf("不存在的区块返回了 %d", code)
	}
	if code := get(t, base, "/blocks/xyz", nil); code != http.StatusBadRequest {
		t.Errorf("无效的区块引用返回了 %d", code)
	}

	// 金额以字符串输出。
	var tx struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Fee     string `json:"fee"`
		TimeMs  int64  `json:"time_ms"`
		Payload struct {
			To     types.Address `json:"to"`
			Amount string        `json:"amount"`
		} `json:"payload"`
		Proof []codec.Hash `json:"inclusion_proof"`
	}
	get(t, base, "/txs/"+s.payID.String(), &tx)
	if tx.Type != "PAY" || tx.Status != rpc.TxConfirmed || tx.Payload.Amount != "25000000" || tx.Payload.To != s.alice.Address || tx.Fee == "" || tx.TimeMs == 0 {
		t.Errorf("交易详情不对: %+v", tx)
	}
	if code := get(t, base, "/txs/"+codec.Sum("none").String(), nil); code != http.StatusNotFound {
		t.Errorf("不存在的交易返回了 %d", code)
	}

	var txs struct {
		Items      []TxRow `json:"items"`
		NextBefore *int64  `json:"next_before"`
	}
	get(t, base, "/txs?type=issue", &txs)
	if len(txs.Items) != 2 || txs.NextBefore != nil {
		t.Errorf("按类型筛选得到 %d 笔", len(txs.Items))
	}
	get(t, base, "/txs?addr="+s.bob.Address.String()+"&limit=2", &txs)
	if len(txs.Items) != 2 || txs.NextBefore == nil {
		t.Errorf("bob 的交易第一页不对: %d 笔", len(txs.Items))
	}

	var acc struct {
		Balance    string    `json:"balance"`
		Registered bool      `json:"registered"`
		Keys       *KeySizes `json:"keys"`
		TxCount    int       `json:"tx_count"`
		Held       int       `json:"held"`
		Issued     int       `json:"issued"`
	}
	get(t, base, "/accounts/"+s.bob.Address.String(), &acc)
	if !acc.Registered || acc.Keys == nil || acc.Keys.MLDSA == 0 || acc.TxCount != 3 || acc.Held != 1 || acc.Issued != 0 || acc.Balance == "" {
		t.Errorf("bob 的账户不对: %+v", acc)
	}
	get(t, base, "/accounts/"+s.issuer.Address.String(), &acc)
	if acc.Issued != 2 || acc.Held != 0 {
		t.Errorf("发行人的账户不对: %+v", acc)
	}

	var assets struct {
		Items []AssetRow `json:"items"`
		Total int        `json:"total"`
	}
	get(t, base, "/assets?status=redeemed", &assets)
	if assets.Total != 1 || assets.Items[0].ID != s.short || assets.Items[0].Steps != nil {
		t.Errorf("已核销的仓单列表不对: %+v", assets)
	}
	get(t, base, "/assets?holder="+s.bob.Address.String()+"&tier=dual", &assets)
	if assets.Total != 1 || assets.Items[0].ID != s.long {
		t.Errorf("bob 名下的双签仓单不对: %+v", assets)
	}

	var asset struct {
		Status  string      `json:"status"`
		Version uint64      `json:"version"`
		Indexed bool        `json:"indexed"`
		Steps   []AssetStep `json:"steps"`
	}
	get(t, base, "/assets/"+s.short.String(), &asset)
	if asset.Status != StatusRedeemed || asset.Version != 2 || !asset.Indexed || len(asset.Steps) != 3 {
		t.Errorf("仓单详情不对: %+v", asset)
	}
	// 回看历史高度：第 2 块时刚签发，还在 alice 手里。
	var old rpc.Asset
	get(t, base, "/assets/"+s.short.String()+"?height=2", &old)
	if old.Status != StatusActive || old.Version != 0 || old.Holder != s.alice.Address {
		t.Errorf("第 2 块时的仓单不对: %+v", old)
	}

	var proof struct {
		Exists   bool           `json:"exists"`
		Verified bool           `json:"verified"`
		Proof    rpc.StateProof `json:"proof"`
	}
	get(t, base, "/assets/"+s.long.String()+"/proof", &proof)
	if !proof.Exists || !proof.Verified || proof.Proof.Verify() != nil || proof.Proof.Height != 5 {
		t.Errorf("仓单状态证明不对")
	}
	get(t, base, "/accounts/"+s.alice.Address.String()+"/proof?height=1", &proof)
	if !proof.Exists || !proof.Verified || proof.Proof.Height != 1 {
		t.Errorf("账户状态证明不对")
	}

	var vals struct {
		Items  []ValidatorRow `json:"items"`
		Blocks uint64         `json:"blocks"`
	}
	get(t, base, "/validators", &vals)
	if len(vals.Items) != 1 || vals.Items[0].Proposed != 5 || vals.Items[0].Signed != 5 || vals.Blocks != 5 {
		t.Errorf("验证者不对: %+v", vals)
	}

	var nodes struct {
		Items []NodeInfo `json:"items"`
	}
	get(t, base, "/nodes", &nodes)
	if len(nodes.Items) != 1 || !nodes.Items[0].OK || nodes.Items[0].Status == nil || nodes.Items[0].Status.Height != 5 {
		t.Errorf("节点状态不对: %+v", nodes.Items)
	}

	search := func(q string) SearchResult {
		var r SearchResult
		get(t, base, "/search?q="+url.QueryEscape(q), &r)
		return r
	}
	for q, kind := range map[string]string{
		"3":                         "block",
		s.payID.String():            "tx",
		s.long.String():             "asset",
		byHeight.ID.String():        "block",
		s.alice.Address.String():    "address",
		s.long.String()[:12]:        "asset",
		"  " + s.payID.String()[:8]: "tx",
	} {
		if r := search(q); r.Kind != kind {
			t.Errorf("搜索 %q 得到 %q，应为 %q", q, r.Kind, kind)
		}
	}
	if r := search("99"); r.Kind != "" {
		t.Errorf("超出链头的高度不应命中: %+v", r)
	}
	if r := search("不是十六进制"); r.Kind != "" || len(r.Matches) != 0 {
		t.Errorf("无效的搜索词不应命中: %+v", r)
	}

	var series struct {
		Items []BlockRow `json:"items"`
	}
	get(t, base, "/stats/series?limit=3", &series)
	if len(series.Items) != 3 || series.Items[0].Height != 3 || series.Items[2].IntervalMs != 2000 {
		t.Errorf("序列不对: %+v", series.Items)
	}

	// 跨域头只给名单里的来源。
	req, _ := http.NewRequest("GET", base+"/params", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Errorf("跨域头是 %q", got)
	}
	if code := get(t, base, "/nothing", nil); code != http.StatusNotFound {
		t.Errorf("不存在的接口返回了 %d", code)
	}
}

// serve 同步到链头，再起一个接口服务。返回跟随器和接口的根地址。
func serve(t *testing.T, src Source) (*Follower, string) {
	t.Helper()
	f := &Follower{Src: src, Index: NewIndex(), Hub: NewHub()}
	syncAll(t, f)
	api := &API{Index: f.Index, Follower: f, Hub: f.Hub, Src: src}
	web := httptest.NewServer(api.Handler())
	t.Cleanup(web.Close)
	return f, web.URL + "/api/v1"
}

// 回看历史高度时，流转路线和最近变更也只到那个高度，不带出之后的转让和核销。
func TestAssetAtHeight(t *testing.T) {
	s := runScenario(t, "rwa-scan-history")
	_, base := serve(t, s.chain.client)
	path := "/assets/" + s.short.String()
	for _, c := range []struct {
		query   string
		status  string
		holder  types.Address
		last    string
		steps   int
		updated uint64
	}{
		{"?height=2", StatusActive, s.alice.Address, "ISSUE", 1, 2},
		{"?height=3", StatusActive, s.bob.Address, "TRANSFER", 2, 3},
		{"?height=4", StatusRedeemed, s.bob.Address, "REDEEM", 3, 4},
		{"", StatusRedeemed, s.bob.Address, "REDEEM", 3, 4},
	} {
		var a AssetDetail
		if code := get(t, base, path+c.query, &a); code != http.StatusOK {
			t.Fatalf("%s 返回了 %d", path+c.query, code)
		}
		if a.Status != c.status || a.Holder != c.holder || a.Version != uint64(c.steps-1) {
			t.Fatalf("%s：节点给的记录不对: %+v", c.query, a.Asset)
		}
		if !a.Indexed || len(a.Steps) != c.steps || a.Steps[len(a.Steps)-1].Type != c.last {
			t.Errorf("%s：路线应有 %d 步、最后一步是 %s，得到 %+v", c.query, c.steps, c.last, a.Steps)
			continue
		}
		if a.UpdatedHeight != c.updated || a.UpdatedTimeMs != a.Steps[len(a.Steps)-1].TimeMs || a.IssuedHeight != 2 {
			t.Errorf("%s：签发于第 %d 块，最近变更在第 %d 块（%d），应为第 2 块和第 %d 块", c.query, a.IssuedHeight, a.UpdatedHeight, a.UpdatedTimeMs, c.updated)
		}
	}
	if code := get(t, base, path+"?height=1", nil); code != http.StatusNotFound {
		t.Errorf("第 1 块时还没有这张仓单，却返回了 %d", code)
	}
}

// 索引比节点慢一块时，仓单详情不能把节点的新记录和索引里的旧路线拼在一起。
func TestAssetWhenIndexBehind(t *testing.T) {
	issuer, holder := account(t, "issuer"), account(t, "holder")
	n := newTestChain(t, "rwa-scan-lag", issuer, holder)
	id := n.issue(issuer, issuer.Address, 365)
	n.mine()
	f, base := serve(t, n.client)
	n.transfer(issuer, id, holder.Address)
	n.mine() // 索引还停在第 1 块。

	var now AssetDetail
	get(t, base, "/assets/"+id.String(), &now)
	if now.Version != 1 || now.Holder != holder.Address {
		t.Fatalf("节点应已给出转让之后的记录: %+v", now.Asset)
	}
	if now.Indexed || len(now.Steps) != 0 || now.IssuedHeight != 0 || now.UpdatedHeight != 0 {
		t.Errorf("索引还没有这个版本，却给出了路线: indexed=%t，%d 步，签发于 %d，变更于 %d", now.Indexed, len(now.Steps), now.IssuedHeight, now.UpdatedHeight)
	}
	// 第 1 块时的样子索引里是全的，照常给出。
	var old AssetDetail
	get(t, base, "/assets/"+id.String()+"?height=1", &old)
	if !old.Indexed || len(old.Steps) != 1 || old.Version != 0 {
		t.Errorf("第 1 块时的仓单不对: indexed=%t，%d 步", old.Indexed, len(old.Steps))
	}

	syncAll(t, f)
	var synced AssetDetail
	get(t, base, "/assets/"+id.String(), &synced)
	if !synced.Indexed || len(synced.Steps) != 2 || synced.UpdatedHeight != 2 {
		t.Errorf("索引跟上之后的仓单不对: indexed=%t，%d 步，变更于 %d", synced.Indexed, len(synced.Steps), synced.UpdatedHeight)
	}
}

// 节点换到了另一条同名的链上，索引还没来得及重置。资产 ID 由链名、发行人和序号算出，
// 两条链上可以有同一个 ID 的两张仓单，不能给新链的记录配上旧链的路线。
func TestAssetWhenNodeSwitchedChain(t *testing.T) {
	issuer, alice, bob := account(t, "issuer"), account(t, "alice"), account(t, "bob")
	a := newTestChain(t, "rwa-scan-same-name", issuer, alice, bob)
	b := newTestChain(t, "rwa-scan-same-name", issuer, alice, bob)
	id := a.issue(issuer, alice.Address, 365)
	a.mine()
	if other := b.issue(issuer, bob.Address, 30); other != id {
		t.Fatal("两条同名的链上，同一发行人的第一张仓单应当是同一个 ID")
	}
	b.mine()

	src := &switchSrc{cur: a.client}
	f, base := serve(t, src)
	src.set(b.client)
	var before AssetDetail
	get(t, base, "/assets/"+id.String(), &before)
	if before.Holder != bob.Address {
		t.Fatalf("节点应已给出新链上的记录: %+v", before.Asset)
	}
	if before.Indexed || len(before.Steps) != 0 {
		t.Errorf("给新链的仓单配上了旧链的路线: %+v", before.Steps)
	}

	syncAll(t, f)
	var after AssetDetail
	get(t, base, "/assets/"+id.String(), &after)
	if !after.Indexed || len(after.Steps) != 1 || *after.Steps[0].To != bob.Address {
		t.Errorf("索引换到新链之后的仓单不对: indexed=%t，%+v", after.Indexed, after.Steps)
	}
}

// 同一份创世上的链被从头重放：创世、资产 ID、资料和版本都与旧链相同，经手的人和
// 地址的往来却不同。索引还没换过去的时候，不能给新链的记录配上旧链的内容。
func TestReplayedChainNotMixed(t *testing.T) {
	issuer, bob, cara, dave := account(t, "issuer"), account(t, "bob"), account(t, "cara"), account(t, "dave")
	a := newTestChain(t, "rwa-scan-replay-mix", issuer, bob, cara, dave)
	b := a.replay()
	id := a.issue(issuer, issuer.Address, 365)
	a.mine()
	a.transfer(issuer, id, bob.Address)
	a.mine()
	a.transfer(bob, id, dave.Address)
	a.mine()
	b.issue(issuer, issuer.Address, 365)
	b.mine()
	b.transfer(issuer, id, cara.Address)
	b.mine()
	b.transfer(cara, id, dave.Address) // 终点、版本和旧链一样，中间经手的人不同。
	b.mine()

	src := &switchSrc{cur: a.client}
	f, base := serve(t, src)
	src.set(b.client)
	check := func(when string, indexed bool) {
		t.Helper()
		for _, c := range []struct {
			query string
			steps int
			last  types.Address
		}{{"", 3, dave.Address}, {"?height=2", 2, cara.Address}} {
			var got AssetDetail
			get(t, base, "/assets/"+id.String()+c.query, &got)
			want := 0
			if indexed {
				want = c.steps
			}
			if got.Holder != c.last || got.Indexed != indexed || len(got.Steps) != want {
				t.Errorf("%s，%s：indexed=%t，%d 步，应为 %t、%d 步", when, c.query, got.Indexed, len(got.Steps), indexed, want)
			}
			if indexed && len(got.Steps) > 1 && *got.Steps[1].To != cara.Address {
				t.Errorf("%s，%s：第一次转让应当是给 cara 的", when, c.query)
			}
		}
		// 第 1 块在两条链上是同一个区块，那时的样子不论索引换没换都是对的。
		var first AssetDetail
		get(t, base, "/assets/"+id.String()+"?height=1", &first)
		if !first.Indexed || len(first.Steps) != 1 || first.Holder != issuer.Address {
			t.Errorf("%s，第 1 块时：indexed=%t，%d 步，应为 true、1 步", when, first.Indexed, len(first.Steps))
		}
	}
	check("索引还是旧链的", false)
	var bobs AccountDetail
	if get(t, base, "/accounts/"+bob.Address.String(), &bobs); bobs.Indexed {
		t.Errorf("bob 在新链上没有往来，却配上了旧链的 %d 笔交易", bobs.TxCount)
	}
	syncAll(t, f)
	check("索引换过去之后", true)
	if get(t, base, "/accounts/"+bob.Address.String(), &bobs); !bobs.Indexed || bobs.TxCount != 0 {
		t.Errorf("索引换过去之后: indexed=%t，%d 笔交易，应为 0 笔", bobs.Indexed, bobs.TxCount)
	}
}

// 地址页上余额和序号来自节点，三个数来自索引，两部分必须是同一个高度上的。
func TestAccountCountsAtNodeHeight(t *testing.T) {
	issuer, holder := account(t, "issuer"), account(t, "holder")
	n := newTestChain(t, "rwa-scan-account", issuer, holder)
	id := n.issue(issuer, issuer.Address, 365)
	n.mine()
	// stale 不为空时，节点答的是它：读完账户之后链又往前走了的情形。
	var stale atomic.Pointer[rpc.Account]
	f, base := serve(t, &hookSrc{Source: n.client, after: func(_ string, result any) {
		if acc, ok := result.(*rpc.Account); ok && stale.Load() != nil {
			*acc = *stale.Load()
		}
	}})
	path := "/accounts/" + holder.Address.String()

	// 索引慢一块：回答之前先补上。
	n.transfer(issuer, id, holder.Address)
	n.mine()
	var behind AccountDetail
	get(t, base, path, &behind)
	if !behind.Indexed || behind.Height != 2 || behind.Held != 1 || behind.TxCount != 1 {
		t.Errorf("索引慢一块时: 高度 %d，持有 %d 张，交易 %d 笔，应为 2、1、1", behind.Height, behind.Held, behind.TxCount)
	}

	// 索引快一块：节点答的是第 2 块时的账户，索引已经有了第 3 块里转回去的那一笔。
	var at2 rpc.Account
	if err := n.client.Call(rpc.MethodAccount, rpc.AddressParam{Address: holder.Address}, &at2); err != nil {
		t.Fatal(err)
	}
	n.transfer(holder, id, issuer.Address)
	n.mine()
	syncAll(t, f)
	stale.Store(&at2)
	var ahead AccountDetail
	get(t, base, path, &ahead)
	if !ahead.Indexed || ahead.Height != 2 || ahead.Held != 1 || ahead.TxCount != 1 {
		t.Errorf("索引快一块时: 高度 %d，持有 %d 张，交易 %d 笔，应为 2、1、1", ahead.Height, ahead.Held, ahead.TxCount)
	}
	stale.Store(nil)
	var head AccountDetail
	get(t, base, path, &head)
	if head.Height != 3 || head.Held != 0 || head.TxCount != 2 {
		t.Errorf("链头上: 高度 %d，持有 %d 张，交易 %d 笔，应为 3、0、2", head.Height, head.Held, head.TxCount)
	}
}

// 索引还没跟上时，刚上链的仓单、区块和交易要问节点，不能把它们的 ID 当成空地址。
func TestSearchWhenIndexBehind(t *testing.T) {
	issuer := account(t, "issuer")
	n := newTestChain(t, "rwa-scan-search", issuer)
	f, base := serve(t, n.client) // 索引停在高度 0。
	id := n.issue(issuer, issuer.Address, 365)
	payID := n.pay(issuer, account(t, "alice").Address, 1)
	blk := n.mine()

	check := func(when string) {
		t.Helper()
		for q, want := range map[string]SearchResult{
			id.String():              {Kind: "asset", Ref: id.String()},
			blk.Header.ID().String(): {Kind: "block", Ref: "1"},
			payID.String():           {Kind: "tx", Ref: payID.String()},
			issuer.Address.String():  {Kind: "address", Ref: issuer.Address.String()},
		} {
			var r SearchResult
			get(t, base, "/search?q="+q, &r)
			if r.Kind != want.Kind || r.Ref != want.Ref {
				t.Errorf("%s搜索 %s 得到 %s %s，应为 %s %s", when, q[:12], r.Kind, r.Ref, want.Kind, want.Ref)
			}
		}
	}
	check("索引落后时")
	syncAll(t, f)
	check("索引跟上后")
}

func TestU64JSON(t *testing.T) {
	// 超过 2^53 的金额也必须原样输出。
	raw, err := json.Marshal(struct {
		A U64 `json:"a"`
	}{U64(18446744073709551615)})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"a":"18446744073709551615"}` {
		t.Errorf("得到 %s", raw)
	}
}

func TestStream(t *testing.T) {
	s := runScenario(t, "rwa-scan-sse")
	x, hub := NewIndex(), NewHub()
	f := &Follower{Src: s.chain.client, Index: x, Hub: hub}
	syncAll(t, f)
	api := &API{Index: x, Follower: f, Hub: hub, Src: s.chain.client}
	web := httptest.NewServer(api.Handler())
	defer web.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, web.URL+"/api/v1/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type 是 %q", ct)
	}
	// next 读出下一条事件的名字和数据。
	sc := bufio.NewScanner(resp.Body)
	next := func() (name, data string) {
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && name != "":
				return name, data
			}
		}
		t.Fatalf("推送连接提前结束: %v", sc.Err())
		return "", ""
	}
	if name, data := next(); name != "hello" || !strings.Contains(data, `"indexed":5`) {
		t.Fatalf("第一条应是 hello，得到 %s %s", name, data)
	}
	// 连接建立之后出的块要推过来。
	s.chain.mine()
	syncAll(t, f)
	if name, data := next(); name != "block" || !strings.Contains(data, `"height":6`) {
		t.Fatalf("应收到第 6 块，得到 %s %s", name, data)
	}
}
