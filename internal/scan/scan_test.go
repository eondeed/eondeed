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
