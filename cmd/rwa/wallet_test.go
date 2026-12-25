package main

// 钱包命令的测试：一条内存里的链，前面接一个真实的 RPC 服务，命令照常执行。

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// testNode 是一条单验证者的内存链和它的 RPC 服务。
type testNode struct {
	t     *testing.T
	gen   *types.Genesis
	op    types.Address
	key   *crypto.Signer
	chain *chain.Chain
	url   string
	clock int64
}

func (n *testNode) mine() {
	n.t.Helper()
	n.clock += 2000
	b, err := n.chain.BuildBlock(n.op, n.clock)
	if err != nil {
		n.t.Fatal(err)
	}
	cm, err := types.SignCommit(n.gen.ChainID, b.Header.Height, 0, b.Header.ID(), map[types.Address]*crypto.Signer{n.op: n.key})
	if err != nil {
		n.t.Fatal(err)
	}
	if err := n.chain.CommitBlock(b, cm); err != nil {
		n.t.Fatal(err)
	}
}

func (n *testNode) balance(addr types.Address) uint64 {
	n.t.Helper()
	acc, err := n.chain.View().Account(addr)
	if err != nil {
		n.t.Fatal(err)
	}
	return acc.Balance
}

// walletEnv 是一个钱包目录、里面的账户 alice，和同一份创世配置下的节点。
type walletEnv struct {
	t    *testing.T
	ap   *app
	acc  *wallet.Account
	gen  *types.Genesis
	op   types.Address
	key  *crypto.Signer
	home string
}

func newWalletEnv(t *testing.T) *walletEnv {
	t.Helper()
	old := probeGap
	probeGap = time.Millisecond
	t.Cleanup(func() { probeGap = old })

	home := t.TempDir()
	ap := &app{home: home, jsonOut: true}
	ks, err := ap.keystore()
	if err != nil {
		t.Fatal(err)
	}
	acc, err := wallet.NewAccount("alice")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RWA_PASSWORD", "only-for-this-test")
	if err := ks.Save(acc, []byte("only-for-this-test")); err != nil {
		t.Fatal(err)
	}
	key, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op := types.Address{1}
	gen := &types.Genesis{
		ChainID: "wallet-test", TimeMs: 1000, Params: types.DefaultParams(),
		Validators: []types.Validator{{Operator: op, ConsensusPub: key.Public(), Power: 1}},
		Alloc:      []types.GenesisAccount{{Address: acc.Address, Balance: 10_000_000_000_000_000, Keys: &acc.Keys}},
	}
	return &walletEnv{t: t, ap: ap, acc: acc, gen: gen, op: op, key: key, home: home}
}

// node 启动一个新节点。同一个环境里的节点创世相同，但互不相连。
func (e *walletEnv) node() *testNode {
	e.t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	c, err := chain.Open(st, e.gen, chain.DefaultConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	svr := httptest.NewServer(rpc.NewServer(c, 0, nil))
	e.t.Cleanup(svr.Close)
	return &testNode{t: e.t, gen: e.gen, op: e.op, key: e.key, chain: c, url: svr.URL, clock: 1000}
}

// run 执行一条钱包命令，返回它的标准输出和错误。
func (e *walletEnv) run(cmd string, args ...string) (string, error) {
	e.t.Helper()
	f, err := os.CreateTemp(e.t.TempDir(), "stdout")
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	prev := os.Stdout
	os.Stdout = f
	runErr := e.ap.run(cmd, args)
	os.Stdout = prev
	if _, err := f.Seek(0, 0); err != nil {
		e.t.Fatal(err)
	}
	out, err := io.ReadAll(f)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(out), runErr
}

func (e *walletEnv) mustRun(cmd string, args ...string) map[string]any {
	e.t.Helper()
	out, err := e.run(cmd, args...)
	if err != nil {
		e.t.Fatalf("rwa %s %v: %v", cmd, args, err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		e.t.Fatalf("rwa %s 的输出不是 JSON 对象: %v\n%s", cmd, err, out)
	}
	return m
}

func (e *walletEnv) pendingCount() int {
	e.t.Helper()
	all, err := e.ap.listPending()
	if err != nil {
		e.t.Fatal(err)
	}
	return len(all)
}

func (e *walletEnv) writeDoc(name, content string) string {
	e.t.Helper()
	path := filepath.Join(e.home, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

// 已确认仓单的资料包不会被之后的签发覆盖或删除。
//
// 第一张仓单在节点 A 上确认。然后向同一条链上还没同步的节点 B 再签发：
// B 报告的序号还是原来那个，算出来的资产 ID 相同，资料包的默认文件名也相同。
func TestIssueNeverOverwritesPackage(t *testing.T) {
	e := newWalletEnv(t)
	a, lagging := e.node(), e.node()
	doc := e.writeDoc("doc.json", `{"qty":20}`)
	args := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc}

	e.ap.rpcURL = a.url
	first := e.mustRun("asset", args...)
	a.mine()
	id := types.NewAssetID(e.gen.ChainID, e.acc.Address, 0)
	onchain, err := a.chain.AssetAt(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	path, _ := first["package"].(string)
	check := func(when string) {
		t.Helper()
		pkg, err := material.LoadPackage(path)
		if err != nil {
			t.Fatalf("%s：第一张仓单的资料包读不出来了: %v", when, err)
		}
		if pkg.Commitment != onchain.Commitment {
			t.Fatalf("%s：第一张仓单的资料包被换成了别的内容", when)
		}
	}
	check("签发之后")

	e.ap.rpcURL = lagging.url
	// 节点明确拒绝（手续费高过余额）。
	if _, err := e.run("asset", append(args, "--tip", "20000000000000000")...); err == nil {
		t.Fatal("余额不够付手续费，节点却接受了")
	}
	check("向落后的节点重试被拒绝之后")
	left, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
	if len(left) != 1 {
		t.Fatalf("被拒绝的那次签发应当只清掉它自己新建的文件，现在目录里有 %v", left)
	}

	// 落后的节点接受了重试：新的资料包另存，原来的不动。
	second := e.mustRun("asset", append(args, "--new")...)
	check("向落后的节点重试被接受之后")
	other, _ := second["package"].(string)
	if other == "" || other == path {
		t.Fatalf("第二次签发的资料包应当另存，实际 %q", other)
	}
	if pkg, err := material.LoadPackage(other); err != nil || pkg.Commitment == onchain.Commitment {
		t.Fatalf("另存的资料包不对: %v", err)
	}

	// 用 --out 指定已有的文件时拒绝。
	if _, err := e.run("asset", append(args, "--new", "--out", path)...); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("--out 指向已有的资料包时应当拒绝，实际 %v", err)
	}
	check("--out 指向它之后")
}

// 审计命令里用户给出的条件都要核对，对不上就不能输出通过。
func TestAuditHonorsFlags(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	doc := e.writeDoc("doc.json", `{"qty":20}`)
	issued := e.mustRun("asset", "issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc)
	n.mine()
	id, _ := issued["asset_id"].(string)
	bundle := filepath.Join(e.home, "bundle.json")
	good := e.mustRun("asset", "audit", id, "--out", bundle)
	root, _ := good["state_root"].(string)
	zero := strings.Repeat("0", 96)

	for _, tc := range []struct {
		name string
		args []string
		ok   bool
	}{
		{"在线，状态根不对", []string{"audit", id, "--root", zero}, false},
		{"在线，状态根正确", []string{"audit", id, "--root", root}, true},
		{"在线，高度正确", []string{"audit", id, "--height", "1"}, true},
		{"证据包，高度不对", []string{"audit", "--file", bundle, "--height", "17"}, false},
		{"证据包，高度正确", []string{"audit", "--file", bundle, "--height", "1"}, true},
		{"证据包，状态根不对", []string{"audit", "--file", bundle, "--root", zero}, false},
		{"证据包，状态根正确", []string{"audit", "--file", bundle, "--root", root}, true},
		{"证据包，向节点比对区块头", []string{"audit", "--file", bundle}, true},
	} {
		out, err := e.run("asset", tc.args...)
		switch {
		case tc.ok && err != nil:
			t.Errorf("%s：应当通过，实际 %v", tc.name, err)
		case !tc.ok && err == nil:
			t.Errorf("%s：应当失败，却输出了 %s", tc.name, out)
		case !tc.ok && strings.Contains(out, `"valid": true`):
			t.Errorf("%s：失败了却仍然输出了通过", tc.name)
		}
	}
	checks, _ := good["checks"].(map[string]any)
	if checks["step_headers"] != "same_node_as_evidence" || checks["state_root_source"] != "node" {
		t.Errorf("在线审计应当说明区块头取自同一个节点，实际 %v", checks)
	}
}

// 超过 2^53 的金额在查询结果里不能变。
func TestTxQueryKeepsLargeAmount(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	const amount = 9007199254740993
	sent := e.mustRun("pay", "--from", "alice", "--to", e.op.String(), "--amount", "9007199254740993")
	n.mine()
	txid, _ := sent["txid"].(string)
	out, err := e.run("tx", txid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"amount": 9007199254740993`) {
		t.Fatalf("查询结果里的金额不是原值:\n%s", out)
	}
	var view struct{ Payload rpc.PayView }
	if err := json.Unmarshal([]byte(out), &view); err != nil || view.Payload.Amount != amount {
		t.Fatalf("查询结果里的金额是 %d: %v", view.Payload.Amount, err)
	}
}

// lossy 是放在节点前面的一层转发，用来模拟答复丢失和请求丢失。
type lossy struct {
	real http.Handler
	// submitArrives 为 false 时，提交请求到不了节点。
	submitArrives atomic.Bool
	// submitAnswers 为 false 时，提交请求得不到答复，别的请求正常。
	submitAnswers atomic.Bool
	// cutAtSubmit 为 true 时，连接在提交那一刻断开：提交得不到答复，
	// 之后的任何请求也得不到答复，直到 restore。
	cutAtSubmit atomic.Bool
	cut         atomic.Bool
	// hideTx 是接下来多少次查询交易要答“未找到”：模拟查的那一刻交易还没到这个节点。
	hideTx atomic.Int32
	// rejectSubmit 为 true 时，提交请求被节点拒绝（比如交易池满了），交易没有进池。
	rejectSubmit atomic.Bool
}

// refuse 直接答一个错误，请求不交给节点。
func (l *lossy) refuse(w http.ResponseWriter, data []byte, code int, msg string) {
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(data, &req)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": code, "message": msg},
	})
}

func (l *lossy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(data))
	var msg struct{ Method string }
	_ = json.Unmarshal(data, &msg)
	isSubmit := msg.Method == rpc.MethodSubmit
	if msg.Method == rpc.MethodTx && l.hideTx.Load() > 0 {
		l.hideTx.Add(-1)
		l.refuse(w, data, rpc.CodeNotFound, "未找到")
		return
	}
	if isSubmit && l.rejectSubmit.Load() {
		l.refuse(w, data, rpc.CodeTxRejected, "交易池已满")
		return
	}
	if isSubmit && l.cutAtSubmit.Load() {
		l.cut.Store(true)
	}
	if isSubmit && !l.submitArrives.Load() {
		return // 空答复：客户端读不出结果
	}
	if l.cut.Load() || (isSubmit && !l.submitAnswers.Load()) {
		l.real.ServeHTTP(httptest.NewRecorder(), r)
		return
	}
	l.real.ServeHTTP(w, r)
}

// restore 让网络恢复正常。
func (l *lossy) restore() {
	l.submitArrives.Store(true)
	l.submitAnswers.Store(true)
	l.cutAtSubmit.Store(false)
	l.cut.Store(false)
	l.hideTx.Store(0)
	l.rejectSubmit.Store(false)
}

func (e *walletEnv) lossyNode() (*testNode, *lossy) {
	n := e.node()
	l := &lossy{real: rpc.NewServer(n.chain, 0, nil)}
	l.restore()
	svr := httptest.NewServer(l)
	e.t.Cleanup(svr.Close)
	e.ap.rpcURL = svr.URL
	return n, l
}

// 提交的答复丢了，但节点还连得上：钱包查一下就知道交易到了，照常给出回执。
func TestLostAnswerResolvedByQuery(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	l.submitAnswers.Store(false)
	receipt := e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "1000")
	if receipt["txid"] == nil {
		t.Fatal("回执里没有交易 ID")
	}
	if e.pendingCount() != 0 {
		t.Fatal("结果已经清楚了，钱包里不该还留着这笔交易")
	}
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("收款方应收到 1000，实际 %d", got)
	}
}

// 提交之后节点完全没有答复：结果未知。重新执行同样的命令不会变成两笔。
func TestUnknownResultThenRerun(t *testing.T) {
	for _, arrived := range []bool{true, false} {
		name := "交易其实到了节点"
		if !arrived {
			name = "交易没有到节点"
		}
		t.Run(name, func(t *testing.T) {
			e := newWalletEnv(t)
			n, l := e.lossyNode()
			dest := types.Address{9}
			cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}

			l.submitArrives.Store(arrived)
			l.cutAtSubmit.Store(true)
			_, err := e.run("pay", cmd...)
			var unknown *unknownResult
			if !errors.As(err, &unknown) {
				t.Fatalf("应当报告结果未知，实际 %v", err)
			}
			if !strings.Contains(err.Error(), unknown.id.String()) {
				t.Fatal("结果未知的错误里没有给出交易 ID")
			}
			if e.pendingCount() != 1 {
				t.Fatal("结果未知的交易应当留在钱包里")
			}
			if count, _ := n.chain.Pool().Stats(); (count == 1) != arrived {
				t.Fatalf("场景没有搭起来：交易池里有 %d 笔", count)
			}

			// 节点还是没有答复时，重跑不能绕过去发新的。
			if _, err := e.run("pay", cmd...); err == nil {
				t.Fatal("问不清上一笔的结果，却又发了一笔")
			}
			if count, _ := n.chain.Pool().Stats(); count > 1 {
				t.Fatalf("交易池里出现了 %d 笔", count)
			}

			// 网络恢复。重跑同样的命令：到了的不再发，没到的原样重发。
			l.restore()
			again := e.mustRun("pay", cmd...)
			if again["txid"] != unknown.id.String() {
				t.Fatalf("重跑应当接着处理原来那笔 %s，实际 %v", unknown.id.Short(), again["txid"])
			}
			// 它还没有确认：记录留着，再执行多少次报告的都是这一笔。
			if again["status"] != rpc.TxPending || e.pendingCount() != 1 {
				t.Fatalf("交易还没有确认，记录应当留着: 状态 %v，记录 %d 条", again["status"], e.pendingCount())
			}
			if third := e.mustRun("pay", cmd...); third["txid"] != unknown.id.String() {
				t.Fatalf("确认之前再执行，报告的应当还是那一笔，实际 %v", third["txid"])
			}
			if count, _ := n.chain.Pool().Stats(); count != 1 {
				t.Fatalf("交易池里应当只有那一笔，实际 %d 笔", count)
			}
			n.mine()

			// 确认之后再执行：报告确认的结果，记录到这时才删。
			done := e.mustRun("pay", cmd...)
			if done["txid"] != unknown.id.String() || done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
				t.Fatalf("确认之后应当报告那一笔已确认并删掉记录: %v，记录 %d 条", done, e.pendingCount())
			}
			n.mine()
			if got := n.balance(dest); got != 1000 {
				t.Fatalf("同一个请求执行了四次命令，收款方应收到 1000，实际 %d", got)
			}

			// 这时再执行一次，才是另一笔付款。
			e.mustRun("pay", cmd...)
			n.mine()
			if got := n.balance(dest); got != 2000 {
				t.Fatalf("明确再付一次之后收款方应有 2000，实际 %d", got)
			}
		})
	}
}

// 结果未知之后做别的操作：先说明那一笔的状态，再照常执行。加 --new 时
// 即使是同样的请求也另发一笔。
func TestUnknownResultThenOtherRequest(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()

	// 另一个金额是另一个请求：两笔都生效。上一笔的记录不动：删了的话，
	// 再执行上一个命令就会另发一笔。
	e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "5")
	if e.pendingCount() != 1 {
		t.Fatalf("别的请求不该动上一笔的记录，实际还有 %d 条", e.pendingCount())
	}
	n.mine()
	if got := n.balance(dest); got != 1005 {
		t.Fatalf("两个不同的请求都应生效，收款方应有 1005，实际 %d", got)
	}
	// 上一笔确认之后，又执行了一个别的请求，记录仍然不动。
	e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "6")
	if e.pendingCount() != 1 {
		t.Fatalf("别的请求不该动上一笔的记录，实际还有 %d 条", e.pendingCount())
	}
	// 这时再执行当初那个命令：报告的是当初那一笔，不另发。
	back := e.mustRun("pay", cmd...)
	if back["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
		t.Fatalf("应当报告当初那一笔已确认并删掉记录: %v，记录 %d 条", back, e.pendingCount())
	}
	n.mine()
	if got := n.balance(dest); got != 1011 {
		t.Fatalf("当初的请求只应生效一次，收款方应有 1011，实际 %d", got)
	}

	// 再来一次结果未知，然后用 --new 明确另发一笔。
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	e.mustRun("pay", append(cmd, "--new")...)
	n.mine()
	if got := n.balance(dest); got != 3011 {
		t.Fatalf("--new 应当另发一笔，收款方应有 3011，实际 %d", got)
	}
}

// 结果未知的签发：重跑接着用原来的交易和原来的资料包，不另造一张仓单。
func TestUnknownResultIssueKeepsPackage(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	doc := e.writeDoc("doc.json", `{"qty":20}`)
	args := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	_, err := e.run("asset", args...)
	var unknown *unknownResult
	if !errors.As(err, &unknown) {
		t.Fatalf("应当报告结果未知，实际 %v", err)
	}
	pkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
	if len(pkgs) != 1 {
		t.Fatalf("结果未知时资料包应当留着，实际 %v", pkgs)
	}
	l.restore()
	again := e.mustRun("asset", args...)
	if again["txid"] != unknown.id.String() || again["package"] != pkgs[0] {
		t.Fatalf("重跑应当沿用原来的交易和资料包，实际 %v", again)
	}
	n.mine()
	now, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
	if len(now) != 1 {
		t.Fatalf("重跑不该再生成资料包，实际 %v", now)
	}
	id := types.NewAssetID(e.gen.ChainID, e.acc.Address, 0)
	onchain, err := n.chain.AssetAt(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pkg, err := material.LoadPackage(pkgs[0]); err != nil || pkg.Commitment != onchain.Commitment {
		t.Fatalf("资料包与链上的承诺对不上: %v", err)
	}
}

// 同一笔交易重复提交给节点不算错；已经确认的也一样。
func TestResubmitIsIdempotent(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	tx, err := e.acc.Pay(e.gen.ChainID, 0, types.Address{9}, 1000, wallet.FeeInputs{BaseFee: e.gen.Params.BaseFee})
	if err != nil {
		t.Fatal(err)
	}
	c := rpc.NewClient(n.url)
	for i, want := range []string{"", rpc.TxPending, rpc.TxPending} {
		var res rpc.SubmitResult
		if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res); err != nil {
			t.Fatalf("第 %d 次提交: %v", i+1, err)
		}
		if res.TxID != tx.ID() || res.Status != want {
			t.Fatalf("第 %d 次提交应返回状态 %q，实际 %q", i+1, want, res.Status)
		}
	}
	if count, _ := n.chain.Pool().Stats(); count != 1 {
		t.Fatalf("重复提交后交易池里应当只有 1 笔，实际 %d", count)
	}
	n.mine()
	var res rpc.SubmitResult
	if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res); err != nil || res.Status != rpc.TxConfirmed {
		t.Fatalf("已确认的交易再提交应返回 confirmed，实际 %q %v", res.Status, err)
	}
	n.mine()
	if got := n.balance(types.Address{9}); got != 1000 {
		t.Fatalf("重复提交不该让交易执行两次，收款方有 %d", got)
	}
	// 序号用过了、但不是这笔交易用掉的：照常拒绝。
	other, err := e.acc.Pay(e.gen.ChainID, 0, types.Address{9}, 7, wallet.FeeInputs{BaseFee: e.gen.Params.BaseFee})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: other.Raw()}, &res); err == nil {
		t.Fatal("序号已被别的交易用掉，节点却接受了")
	}
}

// 进了交易池又没上链的交易：查询时说明原因，等待确认时不用空等到超时。
func TestDroppedTxReportedToWallet(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	dest := types.Address{9}
	// 两笔单独看都付得起，合起来超过余额：第二笔在打包时失败。
	e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "6000000000000000")
	second := e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "6000000000000001")
	n.mine()
	txid, _ := second["txid"].(string)
	_, err := e.run("tx", txid)
	if err == nil || !strings.Contains(err.Error(), "移出") || !strings.Contains(err.Error(), "余额") {
		t.Fatalf("查询应当说明交易被移出的原因，实际 %v", err)
	}
	id, _ := codec.ParseHash(txid)
	start := time.Now()
	_, err = e.ap.waitConfirmed(id, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "余额") {
		t.Fatalf("等待确认应当报告交易没有上链的原因，实际 %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("交易已经确定不会上链，等待却没有立即结束")
	}
}

// 结果未知的交易是发给另一条链的：换到别的链上操作时不去动它。
func TestUnknownResultOnAnotherChain(t *testing.T) {
	e := newWalletEnv(t)
	_, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}

	// 另一条链：同样的账户，不同的链 ID。
	gen := *e.gen
	gen.ChainID = "another-chain"
	e.gen = &gen
	other := e.node()
	e.ap.rpcURL = other.url
	e.mustRun("pay", cmd...)
	other.mine()
	if got := other.balance(dest); got != 1000 {
		t.Fatalf("另一条链上的付款应当照常执行，收款方有 %d", got)
	}
	if e.pendingCount() != 1 {
		t.Fatal("发给原来那条链的交易不该被当成已经解决")
	}
}

// 结果未知的交易正好在两次查询之间确认：先问交易，节点还没有；再问账户，序号已经
// 用掉。用掉序号的就是这一笔，不能当成“被别的交易占了序号”而另发一笔。
func TestUnknownResultConfirmedBetweenQueries(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	n.mine()

	l.hideTx.Store(1)
	out := e.mustRun("pay", cmd...)
	if out["status"] != rpc.TxConfirmed {
		t.Fatalf("应当认出那一笔已经确认，实际 %v", out)
	}
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("同一个请求只应生效一次，收款方应有 1000，实际 %d", got)
	}
	if e.pendingCount() != 0 {
		t.Fatal("已经问清楚的交易不该还留在钱包里")
	}
}

// 重发时这个节点不收（池满、限流）：那笔交易上一次可能已经到了别的节点，
// 记录要留着，之后还是重发它，不另造新的。
func TestResendRejectedKeepsRecord(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()

	l.rejectSubmit.Store(true)
	_, err := e.run("pay", cmd...)
	if err == nil || !strings.Contains(err.Error(), "仍留在钱包里") {
		t.Fatalf("重发被拒绝时应当说明交易还留着，实际 %v", err)
	}
	if e.pendingCount() != 1 {
		t.Fatal("重发被这个节点拒绝，不说明交易在别处也没了，记录不该删")
	}
	if _, err := e.run("tx", "resend", mustPendingID(t, e)); err == nil || e.pendingCount() != 1 {
		t.Fatalf("tx resend 被拒绝时记录也要留着，实际 %v", err)
	}

	l.rejectSubmit.Store(false)
	e.mustRun("pay", cmd...)
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("收款方应有 1000，实际 %d", got)
	}
	// 记录留到确认的结果报告过为止。
	if done := e.mustRun("pay", cmd...); done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
		t.Fatalf("确认之后再执行应当报告结果并删掉记录: %v，记录 %d 条", done, e.pendingCount())
	}
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("收款方应有 1000，实际 %d", got)
	}
}

func mustPendingID(t *testing.T, e *walletEnv) string {
	t.Helper()
	all, err := e.ap.listPending()
	if err != nil || len(all) != 1 {
		t.Fatalf("钱包里应当正好有一笔结果未知的交易: %v, %d 笔", err, len(all))
	}
	return all[0].TxID.String()
}

// 结果未知之后先做了别的请求：这个节点没有那一笔，不等于别的节点也没有，
// 记录要留到它的序号被用掉为止。
func TestOtherRequestKeepsUnknownRecord(t *testing.T) {
	dest := types.Address{9}
	a := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	b := []string{"--from", "alice", "--to", dest.String(), "--amount", "5"}
	setup := func(t *testing.T) (*walletEnv, *testNode, []byte) {
		e := newWalletEnv(t)
		x, l := e.lossyNode()
		l.submitArrives.Store(false)
		l.cutAtSubmit.Store(true)
		if _, err := e.run("pay", a...); err == nil {
			t.Fatal("应当报告结果未知")
		}
		l.restore()
		all, err := e.ap.listPending()
		if err != nil || len(all) != 1 {
			t.Fatalf("钱包里应当有那一笔: %v", err)
		}
		// 另一个请求照常执行，那一笔的记录留着。
		e.mustRun("pay", b...)
		if e.pendingCount() != 1 {
			t.Fatal("这个节点没有那一笔，不说明它在别处也没了，记录不该删")
		}
		return e, x, all[0].Raw
	}

	t.Run("那一笔其实到了别的节点并上了链", func(t *testing.T) {
		e, _, raw := setup(t)
		y := e.node()
		if _, err := y.chain.SubmitTx(raw); err != nil {
			t.Fatal(err)
		}
		y.mine()
		// 再执行原来的请求：钱包还记得那一笔，查到它已经确认，不再另发。
		e.ap.rpcURL = y.url
		out := e.mustRun("pay", a...)
		if out["status"] != rpc.TxConfirmed {
			t.Fatalf("应当认出那一笔已经确认，实际 %v", out)
		}
		y.mine()
		if got := y.balance(dest); got != 1000 {
			t.Fatalf("同一个请求只应生效一次，收款方应有 1000，实际 %d", got)
		}
	})

	t.Run("上链的是后来的请求", func(t *testing.T) {
		e, x, _ := setup(t)
		x.mine()
		// 那一笔的序号已经被用掉，这时才能忘掉它，原来的请求重新发一笔。
		e.mustRun("pay", a...)
		if e.pendingCount() != 0 {
			t.Fatal("序号已被用掉的交易不该还留在钱包里")
		}
		x.mine()
		if got := x.balance(dest); got != 1005 {
			t.Fatalf("两个请求各生效一次，收款方应有 1005，实际 %d", got)
		}
	})
}

// recorder 记下节点要广播的交易。
type recorder struct {
	rpc.Backend
	sent [][]byte
}

func (r *recorder) BroadcastTx(raw []byte) { r.sent = append(r.sent, raw) }

// 重复提交时再广播的是交易池里验过签名的那一份。交易 ID 只覆盖正文，
// 正文相同、签名被改坏的字节也会被认作“已经有了”，不能把它广播出去。
func TestResubmitBroadcastsVerifiedCopy(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	rec := &recorder{}
	srv := rpc.NewServer(n.chain, 0, nil)
	srv.SetBackend(rec)
	web := httptest.NewServer(srv)
	defer web.Close()
	e.ap.rpcURL = web.URL

	out := e.mustRun("pay", "--from", "alice", "--to", types.Address{9}.String(), "--amount", "1000")
	id, err := codec.ParseHash(out["txid"].(string))
	if err != nil {
		t.Fatal(err)
	}
	good := n.chain.Pool().Get(id).Raw()
	if len(rec.sent) != 1 || !bytes.Equal(rec.sent[0], good) {
		t.Fatalf("第一次提交应当广播一次，实际 %d 次", len(rec.sent))
	}

	tx, err := types.DecodeTx(good)
	if err != nil {
		t.Fatal(err)
	}
	st := tx.SignedTx
	st.Sigs = append([]types.Signature(nil), st.Sigs...)
	st.Sigs[0].Sig = append([]byte(nil), st.Sigs[0].Sig...)
	st.Sigs[0].Sig[0] ^= 0xff
	forged := codec.MustMarshal(st)
	if bytes.Equal(forged, good) {
		t.Fatal("没有造出签名不同的字节")
	}
	if got, _ := types.DecodeTx(forged); got == nil || got.ID() != id {
		t.Fatal("改了签名的交易应当还是同一个交易 ID")
	}
	var res rpc.SubmitResult
	if err := rpc.NewClient(web.URL).Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: forged}, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != rpc.TxPending {
		t.Fatalf("重复提交应当答“在交易池里”，实际 %q", res.Status)
	}
	if len(rec.sent) != 2 || !bytes.Equal(rec.sent[1], good) {
		t.Fatal("再广播的应当是池里验过签名的那一份，不是这次送来的字节")
	}
}
