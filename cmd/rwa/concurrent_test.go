package main

// 几个钱包进程同时用一个钱包目录、交易发出之后才出的岔子、链 ID 相同的另一条链：
// 这些情况下同一个请求仍然至多生效一次，资料包不丢、不被盖掉。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/filelock"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// gate 是放在节点前面的一层转发。hook 看到每个请求的方法名，可以在里面等待、
// 改写答复（返回 true 表示已经答复，不再交给节点）。
func (e *walletEnv) gate(n *testNode, hook func(method string, w http.ResponseWriter, data []byte) bool) string {
	real := rpc.NewServer(n.chain, 0, nil)
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var msg struct{ Method string }
		_ = json.Unmarshal(data, &msg)
		if hook(msg.Method, w, data) {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		real.ServeHTTP(w, r)
	}))
	e.t.Cleanup(svr.Close)
	return svr.URL
}

// other 是同一个钱包目录上的另一个钱包进程，连着 url。它的 JSON 输出单独收集。
type otherWallet struct {
	ap  *app
	out bytes.Buffer
	end chan error
	// locked 在这个进程每次开始等一把锁时收到一项。
	locked chan struct{}
}

func (e *walletEnv) other(url string) *otherWallet {
	o := &otherWallet{end: make(chan error, 1), locked: make(chan struct{}, 16)}
	o.ap = &app{home: e.home, rpcURL: url, jsonOut: true, stdout: &o.out}
	o.ap.onLockWait = func() {
		select {
		case o.locked <- struct{}{}:
		default:
		}
	}
	return o
}

// waitsForLock 等到这个进程确实等在一把锁上为止。它要是没等就结束了，测试失败。
// 只看“过了一会儿它还没结束”是不够的：打开账户要算口令，慢的机器上它可能还没
// 走到锁那里。
func (o *otherWallet) waitsForLock(t *testing.T, why string) {
	t.Helper()
	select {
	case <-o.locked:
	case err := <-o.end:
		t.Fatalf("%s，它却已经结束了: %v", why, err)
	case <-time.After(30 * time.Second):
		t.Fatalf("%s，它却一直没有走到锁那里", why)
	}
}

func (o *otherWallet) start(cmd string, args ...string) { go func() { o.end <- o.ap.run(cmd, args) }() }

// wait 等这个进程结束，返回它的输出和结果。
func (o *otherWallet) wait(t *testing.T) (map[string]any, error) {
	t.Helper()
	select {
	case err := <-o.end:
		var m map[string]any
		if o.out.Len() > 0 {
			if jerr := json.Unmarshal(o.out.Bytes(), &m); jerr != nil {
				t.Fatalf("输出不是 JSON 对象: %v\n%s", jerr, o.out.String())
			}
		}
		return m, err
	case <-time.After(30 * time.Second):
		t.Fatal("另一个钱包进程一直没有结束")
		return nil, nil
	}
}

// stillRunning 确认这个进程过了一小会儿还没有结束。
func (o *otherWallet) stillRunning(t *testing.T, why string) {
	t.Helper()
	select {
	case err := <-o.end:
		t.Fatalf("%s，它却已经结束了: %v", why, err)
	case <-time.After(300 * time.Millisecond):
	}
}

func recv(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("一直没有等到：%s", what)
	}
}

// runWithoutClaim 模拟一个不给请求占位的钱包进程：旧版的命令行钱包，或者用着旧版
// 这份代码的图形钱包。它在钱包目录的一份副本里执行命令，留下的记录再放回原来的
// outbox，效果和它直接用这个钱包目录一样，只是不参与占位。
func (e *walletEnv) runWithoutClaim(cmd string, args ...string) error {
	e.t.Helper()
	dir := e.t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(e.home)); err != nil {
		e.t.Fatal(err)
	}
	old := &app{home: dir, rpcURL: e.ap.rpcURL, jsonOut: true, stdout: io.Discard}
	runErr := old.run(cmd, args)
	records, _ := filepath.Glob(filepath.Join(dir, "outbox", "*.json"))
	for _, path := range records {
		data, err := os.ReadFile(path)
		if err != nil {
			e.t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(e.home, "outbox"), 0o700); err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.home, "outbox", filepath.Base(path)), data, 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
	return runErr
}

// 一个进程取链上信息时卡住了，还没有签名。这期间另一个不给请求占位的钱包进程
// （见 runWithoutClaim）发出了同样的请求，结果未知。前一个进程恢复之后不能再造
// 一笔：它接着处理那一笔。
func TestSlowProcessSeesRequestMadeMeanwhile(t *testing.T) {
	for _, arrived := range []bool{true, false} {
		name := "那一笔其实到了节点"
		if !arrived {
			name = "那一笔没有到节点"
		}
		t.Run(name, func(t *testing.T) {
			e := newWalletEnv(t)
			n, l := e.lossyNode()
			dest := types.Address{9}
			cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}

			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			slow := e.other(e.gate(n, func(method string, _ http.ResponseWriter, _ []byte) bool {
				if method == rpc.MethodParams {
					once.Do(func() {
						close(reached)
						<-release
					})
				}
				return false
			}))
			slow.start("pay", cmd...)
			recv(t, reached, "前一个进程开始取链上信息")

			l.submitArrives.Store(arrived)
			l.cutAtSubmit.Store(true)
			err := e.runWithoutClaim("pay", cmd...)
			var unknown *unknownResult
			if !errors.As(err, &unknown) || e.pendingCount() != 1 {
				t.Fatalf("后一个进程应当报告结果未知并留下记录，实际 %v，记录 %d 条", err, e.pendingCount())
			}

			close(release)
			receipt, err := slow.wait(t)
			if err != nil {
				t.Fatalf("前一个进程应当接着处理那一笔，实际出错: %v", err)
			}
			if receipt["txid"] != unknown.id.String() {
				t.Fatalf("前一个进程报告的应当是那一笔 %s，实际 %v", unknown.id.Short(), receipt["txid"])
			}
			n.mine()
			n.mine()
			// 记录留到确认的结果报告过为止。
			l.restore()
			done := e.mustRun("pay", cmd...)
			if done["txid"] != unknown.id.String() || done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
				t.Fatalf("确认之后再执行应当报告那一笔并删掉记录: %v，记录 %d 条", done, e.pendingCount())
			}
			n.mine()
			if got := n.balance(dest); got != 1000 {
				t.Fatalf("同一个请求执行了三次，收款方应收到 1000，实际 %d", got)
			}
		})
	}
}

// 一个进程的交易正在提交、节点还没有答复时，另一个进程发来同样的请求。
// 后一个要等前一个有了结果再动，不能把正在提交的那一笔当成结果未知去重发。
func TestSecondProcessWaitsForSubmitInFlight(t *testing.T) {
	cases := []struct {
		name string
		// rejected 为 true 时前一个进程最终被节点拒绝，否则是连接断了、结果未知。
		rejected bool
	}{{"前一个被节点拒绝", true}, {"前一个结果未知", false}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newWalletEnv(t)
			a, b := e.node(), e.node()
			issue := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`)}

			reached, release := make(chan struct{}), make(chan struct{})
			first := e.other(e.gate(a, func(method string, w http.ResponseWriter, data []byte) bool {
				if method != rpc.MethodSubmit {
					return false
				}
				close(reached)
				<-release
				if tc.rejected {
					(&lossy{}).refuse(w, data, rpc.CodeTxRejected, "交易池已满")
				}
				return true // 不拒绝时给一个空答复：客户端读不出结果
			}))
			first.start("asset", issue...)
			recv(t, reached, "前一个进程的提交到了节点跟前")
			firstPkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
			if len(firstPkgs) != 1 || e.pendingCount() != 1 {
				t.Fatalf("前一个进程提交之前应当已经存好资料包和记录: %v，记录 %d 条", firstPkgs, e.pendingCount())
			}

			second := e.other(b.url)
			second.start("asset", issue...)
			second.waitsForLock(t, "前一个进程的提交还没有结果，后一个应当在等")
			second.stillRunning(t, "前一个进程的提交还没有结果，后一个应当在等")
			if count, _ := b.chain.Pool().Stats(); count != 0 {
				t.Fatalf("后一个进程在等的时候不应当发出任何交易，节点 B 的交易池里有 %d 笔", count)
			}

			close(release)
			_, firstErr := first.wait(t)
			receipt, err := second.wait(t)
			if err != nil {
				t.Fatalf("后一个进程: %v", err)
			}
			var unknown *unknownResult
			if tc.rejected != isRejected(firstErr) || tc.rejected == errors.As(firstErr, &unknown) {
				t.Fatalf("前一个进程的结果不对: %v", firstErr)
			}

			b.mine()
			id := types.NewAssetID(e.gen.ChainID, e.acc.Address, 0)
			asset, err := b.chain.AssetAt(id, 1)
			if err != nil {
				t.Fatalf("后一个进程的签发应当在节点 B 上确认: %v", err)
			}
			path, _ := receipt["package"].(string)
			pkg, err := material.LoadPackage(path)
			if err != nil {
				t.Fatalf("已确认仓单的资料包不在了: %v", err)
			}
			if pkg.Commitment != asset.Commitment {
				t.Fatal("资料包与链上的承诺对不上")
			}
			// 前一个被拒绝时，后一个发的是它自己新造的交易，节点收下就结束了。
			// 前一个结果未知时，后一个接着处理的是前一个留下的那一笔：记录留到
			// 确认的结果报告过为止。
			if !tc.rejected {
				e.ap.rpcURL = b.url
				if done := e.mustRun("asset", issue...); done["txid"] != receipt["txid"] || done["status"] != rpc.TxConfirmed {
					t.Fatalf("确认之后再执行应当报告那一笔已确认: %v", done)
				}
			}
			if e.pendingCount() != 0 {
				t.Fatalf("两边都有了结果，钱包里还留着 %d 条记录", e.pendingCount())
			}
			if !tc.rejected && path != firstPkgs[0] {
				t.Fatalf("前一个结果未知时，后一个应当原样重发那一笔、沿用它的资料包 %s，实际是 %s", firstPkgs[0], path)
			}
		})
	}
}

// 加了 --wait，节点收下了交易，等待确认的途中连接出了问题。交易其实已经发出：
// 回执照样给出，记录留着，重新执行不会变成两笔。
func TestWaitFailureKeepsRecord(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000", "--wait"}

	broken := true
	e.ap.rpcURL = e.gate(n, func(method string, _ http.ResponseWriter, _ []byte) bool {
		return broken && method == rpc.MethodTx // 空答复
	})
	out, err := e.run("pay", cmd...)
	if !isSubmitted(err) {
		t.Fatalf("应当报告交易已被收下但没等到确认，实际 %v", err)
	}
	var receipt map[string]any
	if jerr := json.Unmarshal([]byte(out), &receipt); jerr != nil || receipt["status"] != rpc.TxPending {
		t.Fatalf("等待出错时也应当给出回执: %v\n%s", jerr, out)
	}
	id, _ := receipt["txid"].(string)
	if id == "" || !strings.Contains(err.Error(), id) {
		t.Fatalf("错误里没有交易 ID: %v", err)
	}
	if e.pendingCount() != 1 {
		t.Fatal("没等到确认的交易应当留在钱包里")
	}

	// 还是查不了：重新执行不能另发一笔。
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("问不清上一笔的结果，却又发了一笔")
	}
	if count, _ := n.chain.Pool().Stats(); count != 1 {
		t.Fatalf("交易池里应当只有一笔，实际 %d", count)
	}

	// 查得了，但还没出块：等到期限，记录仍然留着。
	broken = false
	old := waitTimeout
	waitTimeout = 300 * time.Millisecond
	t.Cleanup(func() { waitTimeout = old })
	if _, err := e.run("pay", cmd...); !isSubmitted(err) || e.pendingCount() != 1 {
		t.Fatalf("等到期限仍未确认时记录应当留着，实际 %v，记录 %d 条", err, e.pendingCount())
	}
	if count, _ := n.chain.Pool().Stats(); count != 1 {
		t.Fatalf("交易池里应当只有一笔，实际 %d", count)
	}

	n.mine()
	again := e.mustRun("pay", cmd...)
	if again["txid"] != id || again["status"] != rpc.TxConfirmed || again["height"] != float64(1) {
		t.Fatalf("重新执行应当报告原来那一笔已确认，实际 %v", again)
	}
	if e.pendingCount() != 0 {
		t.Fatal("确认之后记录应当删掉")
	}
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("同一个请求执行了四次命令，收款方应收到 1000，实际 %d", got)
	}
}

// 结果未知的交易，换到链 ID 相同、创世不同的另一条链上：不查、不发。
func TestPendingBoundToGenesis(t *testing.T) {
	e := newWalletEnv(t)
	a, l := e.lossyNode()
	urlA := e.ap.rpcURL
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	id := mustPendingID(t, e)

	gen := *e.gen
	gen.TimeMs++
	e.gen = &gen
	b := e.node()
	if a.chain.GenesisHash() == b.chain.GenesisHash() || a.chain.Genesis().ChainID != b.chain.Genesis().ChainID {
		t.Fatal("场景没有搭起来：要链 ID 相同、创世不同")
	}
	e.ap.rpcURL = b.url
	if _, err := e.run("tx", "resend", id); err == nil || !strings.Contains(err.Error(), "创世哈希") {
		t.Fatalf("发给另一条链的交易不应当重发到这条链上，实际 %v", err)
	}
	if _, err := e.run("tx", "resend", "--same-chain", id); err == nil {
		t.Fatal("记录里记着创世哈希，加 --same-chain 也不应当重发")
	}
	if count, _ := b.chain.Pool().Stats(); count != 0 {
		t.Fatalf("另一条链的交易池里出现了 %d 笔", count)
	}
	// 在这条链上发同样的请求是另一回事：照常执行，原来那条记录不动。
	// 两条链的链 ID、账户、序号、手续费都一样，造出来的交易连 ID 都相同，
	// 所以记录是按“交易 ID 加创世哈希”分开存的。
	other := e.mustRun("pay", cmd...)
	if other["txid"] != id {
		t.Fatalf("场景变了：两条链上的交易本应字节相同，实际 %v 和 %s", other["txid"], id)
	}
	all, err := e.ap.listPending()
	if err != nil || len(all) != 1 || all[0].Genesis != a.chain.GenesisHash() {
		t.Fatalf("发给原来那条链的记录应当原样留着: %v，共 %d 条", err, len(all))
	}

	// 回到原来那条链：接着处理它。
	e.ap.rpcURL = urlA
	back := e.mustRun("pay", cmd...)
	if back["txid"] != id {
		t.Fatalf("回到原来那条链应当原样重发那一笔，实际 %v", back["txid"])
	}
	a.mine()
	b.mine()
	if done := e.mustRun("pay", cmd...); done["txid"] != id || done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
		t.Fatalf("确认之后再执行应当报告那一笔并删掉记录: %v，记录 %d 条", done, e.pendingCount())
	}
	if a.balance(dest) != 1000 || b.balance(dest) != 1000 {
		t.Fatalf("两条链上各付一次，实际 A=%d B=%d", a.balance(dest), b.balance(dest))
	}
}

// 旧版钱包存的记录没有创世哈希：不自动重发，要用户确认是同一条链。
func TestPendingWithoutGenesisNeedsConfirmation(t *testing.T) {
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	// setup 留下一条结果未知的记录，并把它改成旧版的样子。
	setup := func(t *testing.T) (*walletEnv, *testNode, string) {
		e := newWalletEnv(t)
		n, l := e.lossyNode()
		l.submitArrives.Store(false)
		l.cutAtSubmit.Store(true)
		if _, err := e.run("pay", cmd...); err == nil {
			t.Fatal("应当报告结果未知")
		}
		l.restore()
		id := mustPendingID(t, e)
		files, _ := filepath.Glob(filepath.Join(e.home, "outbox", id+"*.json"))
		if len(files) != 1 {
			t.Fatalf("outbox 里应当正好有这笔交易的一个文件: %v", files)
		}
		var rec map[string]any
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &rec); err != nil || rec["genesis_hash"] != n.chain.GenesisHash().String() {
			t.Fatalf("新存的记录里应当有创世哈希: %v %v", err, rec["genesis_hash"])
		}
		delete(rec, "genesis_hash")
		if data, err = json.Marshal(rec); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.home, "outbox", id+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(files[0]); err != nil {
			t.Fatal(err)
		}
		if all, err := e.ap.listPending(); err != nil || len(all) != 1 || !all[0].unbound() {
			t.Fatalf("旧版的记录应当读得出来: %v", err)
		}
		return e, n, id
	}

	t.Run("确认之后重发", func(t *testing.T) {
		e, n, id := setup(t)
		if _, err := e.run("pay", cmd...); err == nil || !strings.Contains(err.Error(), "--same-chain") {
			t.Fatalf("同样的请求不应当自动重发旧记录，实际 %v", err)
		}
		if _, err := e.run("tx", "resend", id); err == nil || !strings.Contains(err.Error(), "--same-chain") {
			t.Fatalf("没有确认是同一条链时不应当重发，实际 %v", err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 1 {
			t.Fatalf("到这里不应当发出过交易：交易池 %d 笔，记录 %d 条", count, e.pendingCount())
		}
		receipt := e.mustRun("tx", "resend", "--same-chain", id)
		if receipt["txid"] != id {
			t.Fatalf("确认之后应当重发那一笔，实际 %v", receipt["txid"])
		}
		n.mine()
		// 上了链之后再问一次：报告已确认，记录到这时才删。
		if done := e.mustRun("tx", "resend", id); done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
			t.Fatalf("上链之后应当报告已确认并删掉记录: %v，记录 %d 条", done, e.pendingCount())
		}
		if got := n.balance(dest); got != 1000 {
			t.Fatalf("收款方应收到 1000，实际 %d", got)
		}
	})

	t.Run("别的请求不动它", func(t *testing.T) {
		e, n, id := setup(t)
		e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "7")
		n.mine()
		// 这个节点上它的序号已经被用掉了。可是不知道这个节点是不是它当初要去的
		// 那条链，所以不能凭这一点把它忘掉。
		e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "8")
		if all, err := e.ap.listPending(); err != nil || len(all) != 1 || !all[0].unbound() {
			t.Fatalf("旧记录不应当被别的请求顺手清掉: %v，共 %d 条", err, len(all))
		}
		// 用户确认是同一条链：记录认定下来。节点不收（序号用过了），记录留着；
		// 之后的命令照常把它清掉。
		if _, err := e.run("tx", "resend", "--same-chain", id); err == nil {
			t.Fatal("序号已经用掉的交易不应当重发成功")
		}
		if all, err := e.ap.listPending(); err != nil || len(all) != 1 || all[0].Genesis != n.chain.GenesisHash() {
			t.Fatalf("确认之后记录应当记下创世哈希: %v，共 %d 条", err, len(all))
		}
		n.mine()
		e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "9")
		if e.pendingCount() != 0 {
			t.Fatal("认定了链之后，序号已被用掉的记录应当清掉")
		}
	})
}

// 节点答复“这笔交易早已确认”时，回执里就是已确认，不是“已进入交易池”。
func TestResendReportsConfirmed(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", "--from", "alice", "--to", dest.String(), "--amount", "1000"); err == nil {
		t.Fatal("应当报告结果未知")
	}
	id := mustPendingID(t, e)
	n.mine()
	l.restore()
	// 重发之前的那一次查询正好没查到，提交时节点才说它早已确认。
	l.hideTx.Store(1)
	receipt := e.mustRun("tx", "resend", id)
	if receipt["status"] != rpc.TxConfirmed || receipt["height"] != float64(1) {
		t.Fatalf("回执应当是已在高度 1 确认，实际 %v", receipt)
	}
	// 连高度也查不到时，状态仍然照实报告。
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", "--from", "alice", "--to", dest.String(), "--amount", "2000"); err == nil {
		t.Fatal("应当报告结果未知")
	}
	id = mustPendingID(t, e)
	n.mine()
	l.restore()
	l.hideTx.Store(2)
	receipt = e.mustRun("tx", "resend", id)
	if _, has := receipt["height"]; receipt["status"] != rpc.TxConfirmed || has {
		t.Fatalf("查不到高度时回执应当只说已确认，实际 %v", receipt)
	}
	if e.pendingCount() != 0 {
		t.Fatal("已确认的交易不该还留在钱包里")
	}
}

type grantEnv struct {
	*walletEnv
	n          *testNode
	bob, carol *wallet.Account
	// more 是另外几个登记过公钥的账户。
	more []*wallet.Account
}

func newGrantEnv(t *testing.T) *grantEnv {
	e := newWalletEnv(t)
	add := func(name string) *wallet.Account {
		acc, err := wallet.NewAccount(name)
		if err != nil {
			t.Fatal(err)
		}
		e.gen.Alloc = append(e.gen.Alloc, types.GenesisAccount{Address: acc.Address, Keys: &acc.Keys})
		return acc
	}
	g := &grantEnv{walletEnv: e, bob: add("bob"), carol: add("carol")}
	for i := 0; i < 7; i++ {
		g.more = append(g.more, add(fmt.Sprintf("user%d", i)))
	}
	g.n = e.node()
	e.ap.rpcURL = g.n.url
	return g
}

func (g *grantEnv) issue(qty string) (path string, id codec.Hash) {
	g.t.Helper()
	r := g.mustRun("asset", "issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", g.writeDoc("doc"+qty+".json", `{"qty":`+qty+`}`))
	g.n.mine()
	id, err := codec.ParseHash(r["asset_id"].(string))
	if err != nil {
		g.t.Fatal(err)
	}
	return r["package"].(string), id
}

// doc grant --out 写到一个已有的文件：那可能是另一张仓单的资料包，不能盖掉。
func TestGrantOutNeverOverwrites(t *testing.T) {
	g := newGrantEnv(t)
	pathA, idA := g.issue("1")
	pathB, idB := g.issue("2")
	before, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.run("doc", "grant", "--package", pathA, "--as", "alice", "--to", g.bob.Address.String(), "--out", pathB)
	if err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("写到已有的文件应当被拒绝，实际 %v", err)
	}
	after, _ := os.ReadFile(pathB)
	if !bytes.Equal(before, after) {
		t.Fatal("另一张仓单的资料包被改动了")
	}
	if pkg, err := material.LoadPackage(pathA); err != nil || pkg.IsRecipient(g.bob.Address) {
		t.Fatalf("被拒绝的授权不应当改动原资料包: %v", err)
	}

	// 写到新文件：原文件不动，新文件里多一个人。
	fresh := filepath.Join(g.home, "for-bob.json")
	g.mustRun("doc", "grant", "--package", pathA, "--as", "alice", "--to", g.bob.Address.String(), "--out", fresh)
	pkg, err := material.LoadPackage(fresh)
	if err != nil || pkg.AssetID != idA || !pkg.IsRecipient(g.bob.Address) {
		t.Fatalf("新文件应当是仓单 A 的资料包并且授权给了 bob: %v", err)
	}
	if orig, _ := material.LoadPackage(pathA); orig.IsRecipient(g.bob.Address) {
		t.Fatal("写到新文件时原文件不应当改动")
	}
	// --out 指回原文件等于就地更新。
	g.mustRun("doc", "grant", "--package", pathA, "--as", "alice", "--to", g.carol.Address.String(), "--out", pathA)
	if orig, _ := material.LoadPackage(pathA); !orig.IsRecipient(g.carol.Address) || orig.AssetID != idA {
		t.Fatal("--out 指回原文件时应当就地更新")
	}
	if b, _ := material.LoadPackage(pathB); b.AssetID != idB {
		t.Fatal("仓单 B 的资料包变了")
	}
}

// 两个进程同时给同一个资料包各授权一个人：两个人都在。
func TestConcurrentGrantsKeepBoth(t *testing.T) {
	g := newGrantEnv(t)
	path, _ := g.issue("1")

	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	slow := g.other(g.gate(g.n, func(method string, _ http.ResponseWriter, _ []byte) bool {
		if method == rpc.MethodAccountKeys {
			once.Do(func() {
				close(reached)
				<-release
			})
		}
		return false
	}))
	slow.start("doc", "grant", "--package", path, "--as", "alice", "--to", g.bob.Address.String())
	recv(t, reached, "前一个进程开始取对方的公钥")
	g.mustRun("doc", "grant", "--package", path, "--as", "alice", "--to", g.carol.Address.String())
	close(release)
	if _, err := slow.wait(t); err != nil {
		t.Fatal(err)
	}
	pkg, err := material.LoadPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	if !pkg.IsRecipient(g.bob.Address) || !pkg.IsRecipient(g.carol.Address) || len(pkg.Recipients) != 3 {
		t.Fatalf("两次授权都应当留下：bob=%t carol=%t，共 %d 人", pkg.IsRecipient(g.bob.Address), pkg.IsRecipient(g.carol.Address), len(pkg.Recipients))
	}
	// 三个人都解得开。
	for _, acc := range []*wallet.Account{g.acc, g.bob, g.carol} {
		if _, err := pkg.Open(acc.Address, acc.KEM()); err != nil {
			t.Fatalf("%s 解不开资料包: %v", acc.Name, err)
		}
	}

	// 别的进程拿着这个目录的锁时，授权要等：读、改、写三步确实是在锁里做的。
	held, err := filelock.Lock(filepath.Join(filepath.Dir(path), ".rwa.lock"), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting := g.other(g.n.url)
	waiting.start("doc", "grant", "--package", path, "--as", "alice", "--to", g.more[6].Address.String())
	waiting.stillRunning(t, "别的进程拿着资料包目录的锁，授权应当在等")
	if pkg, err = material.LoadPackage(path); err != nil || len(pkg.Recipients) != 3 {
		t.Fatalf("等锁的时候资料包不应当有改动: %v", err)
	}
	held()
	if _, err := waiting.wait(t); err != nil {
		t.Fatal(err)
	}

	// 许多个同时来：一个都不能丢。
	var runs []*otherWallet
	for _, acc := range g.more[:6] {
		o := g.other(g.n.url)
		o.start("doc", "grant", "--package", path, "--as", "alice", "--to", acc.Address.String())
		runs = append(runs, o)
	}
	for _, o := range runs {
		if _, err := o.wait(t); err != nil {
			t.Fatal(err)
		}
	}
	if pkg, err = material.LoadPackage(path); err != nil || len(pkg.Recipients) != 10 {
		t.Fatalf("十个人都应当在授权名单里: %v，实际 %d 人", err, len(pkg.Recipients))
	}
	for _, acc := range g.more {
		if _, err := pkg.Open(acc.Address, acc.KEM()); err != nil {
			t.Fatalf("%s 解不开资料包: %v", acc.Name, err)
		}
	}
}

// 签发的结果未知，之后资料包被挪走了。重发会让一张没有资料包的仓单上链，所以不发。
func TestResendIssueNeedsPackage(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	issue := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`)}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("asset", issue...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	id := mustPendingID(t, e)
	pkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
	if len(pkgs) != 1 {
		t.Fatalf("结果未知时资料包应当留着: %v", pkgs)
	}
	moved := pkgs[0] + ".moved"
	if err := os.Rename(pkgs[0], moved); err != nil {
		t.Fatal(err)
	}

	for _, cmd := range [][]string{append([]string{"asset"}, issue...), {"tx", "resend", id}} {
		if _, err := e.run(cmd[0], cmd[1:]...); err == nil || !strings.Contains(err.Error(), "资料包") {
			t.Fatalf("rwa %s：资料包不在时不应当重发，实际 %v", cmd[0], err)
		}
	}
	// 换成别的仓单的资料包也不行。
	wrong, err := material.LoadPackage(moved)
	if err != nil {
		t.Fatal(err)
	}
	wrong.Commitment[0] ^= 1
	if data, err := json.Marshal(wrong); err != nil || os.WriteFile(pkgs[0], data, 0o600) != nil {
		t.Fatal("写不了测试用的资料包")
	}
	if _, err := e.run("asset", issue...); err == nil || !strings.Contains(err.Error(), "资料包") {
		t.Fatalf("资料包对不上时不应当重发，实际 %v", err)
	}
	if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 1 {
		t.Fatalf("到这里不应当发出过交易：交易池 %d 笔，记录 %d 条", count, e.pendingCount())
	}

	// 放回原处：原样重发。
	if err := os.Rename(moved, pkgs[0]); err != nil {
		t.Fatal(err)
	}
	receipt := e.mustRun("asset", issue...)
	if receipt["txid"] != id || receipt["package"] != pkgs[0] {
		t.Fatalf("资料包放回之后应当原样重发那一笔，实际 %v", receipt)
	}
	n.mine()
	asset, err := n.chain.AssetAt(types.NewAssetID(e.gen.ChainID, e.acc.Address, 0), 1)
	if err != nil {
		t.Fatal(err)
	}
	if pkg, err := material.LoadPackage(pkgs[0]); err != nil || pkg.Commitment != asset.Commitment {
		t.Fatalf("资料包与链上的承诺对不上: %v", err)
	}
}

// 旧版节点的 chain_params 不带创世哈希：从 status 里取。
func TestGenesisHashFromOldNode(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
		if method != rpc.MethodParams {
			return false
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(data, &req)
		g := n.chain.Genesis()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
			"chain_id": g.ChainID, "params": g.Params, "validators": g.Validators,
		}})
		return true
	})
	chain, _, err := e.ap.chainIdentity()
	if err != nil || chain.genesis != n.chain.GenesisHash() {
		t.Fatalf("应当从 status 里取到创世哈希: %v", err)
	}
	e.mustRun("pay", "--from", "alice", "--to", types.Address{9}.String(), "--amount", "1000")
}

// 锁被占着超过期限时，命令明确报告没有发出交易。
func TestLockTimeoutReported(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	old := lockWait
	lockWait = 100 * time.Millisecond
	t.Cleanup(func() { lockWait = old })
	unlock, err := e.ap.lockAccount(e.acc.Address)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.run("pay", cmd...); err == nil || !strings.Contains(err.Error(), "没有发出交易") {
		t.Fatalf("锁被占着时应当报告没有发出交易，实际 %v", err)
	}
	if count, _ := n.chain.Pool().Stats(); count != 0 {
		t.Fatalf("交易池里出现了 %d 笔", count)
	}
	unlock()
	e.mustRun("pay", cmd...)
}

// 带 --wait 的付款，节点收下了，等确认时出了错：命令失败，记录留着。之后先执行了
// 别的命令，再重新执行当初的命令。当初那一笔不论那时确认了没有，都不能再付一次：
// 别的命令不动它的记录，重新执行时接着报告的还是它。
func TestOtherRequestDoesNotForgetEarlierTx(t *testing.T) {
	for _, confirmedFirst := range []bool{false, true} {
		name := "别的命令执行时那一笔还在交易池里"
		if confirmedFirst {
			name = "别的命令执行时那一笔已经确认"
		}
		t.Run(name, func(t *testing.T) {
			e := newWalletEnv(t)
			n := e.node()
			y, z := types.Address{9}, types.Address{8}
			cmd := []string{"--from", "alice", "--to", y.String(), "--amount", "5", "--wait"}

			broken := true
			e.ap.rpcURL = e.gate(n, func(method string, _ http.ResponseWriter, _ []byte) bool {
				return broken && method == rpc.MethodTx // 空答复：等确认时查不了
			})
			out, err := e.run("pay", cmd...)
			if !isSubmitted(err) || !strings.Contains(err.Error(), "不会另发一笔") {
				t.Fatalf("应当报告交易已被收下但没等到确认，并说明重新执行不会另发，实际 %v", err)
			}
			var receipt map[string]any
			if jerr := json.Unmarshal([]byte(out), &receipt); jerr != nil {
				t.Fatal(jerr)
			}
			id := receipt["txid"]
			broken = false
			if confirmedFirst {
				n.mine()
			}

			// 别的命令：照常执行，前一笔的记录不动。
			e.mustRun("pay", "--from", "alice", "--to", z.String(), "--amount", "1")
			if e.pendingCount() != 1 {
				t.Fatalf("别的命令不应当去掉前一笔的记录，实际还有 %d 条", e.pendingCount())
			}
			// tx resend 只是问一下：没确认的话记录也不动。
			if got := e.mustRun("tx", "resend", id.(string)); got["txid"] != id || (e.pendingCount() == 0) != confirmedFirst {
				t.Fatalf("tx resend 之后：%v，记录 %d 条", got, e.pendingCount())
			}
			if confirmedFirst {
				// 已经确认并且报告过了。到这里为止只付了一次。
				n.mine()
				if got := n.balance(y); got != 5 {
					t.Fatalf("收款方应有 5，实际 %d", got)
				}
				return
			}

			// 按当初的提示重新执行：报告的是当初那一笔。
			n.mine()
			again := e.mustRun("pay", cmd...)
			if again["txid"] != id || again["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
				t.Fatalf("重新执行应当报告当初那一笔已确认并去掉记录: %v，记录 %d 条", again, e.pendingCount())
			}
			n.mine()
			if got := n.balance(y); got != 5 {
				t.Fatalf("当初的付款只应生效一次，收款方应有 5，实际 %d", got)
			}
			if got := n.balance(z); got != 1 {
				t.Fatalf("另一笔付款应当生效，实际 %d", got)
			}
		})
	}
}

// 一个进程取到序号之后停了一会儿。这期间另一个进程用这个序号发了一笔别的交易，
// 并且正常结束，outbox 里没有留下任何痕迹。前一个进程不能拿着过期的序号去提交：
// 那样会被节点拒绝，命令无故失败。它要发现序号变了，重新造一笔。
func TestStaleNonceIsRebuilt(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	y, z := types.Address{9}, types.Address{8}

	reached, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	slow := e.other(e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
		if method != rpc.MethodAccount {
			return false
		}
		held := false
		once.Do(func() {
			// 先向节点取到答复，拿在手里不给；等别的进程做完再交出去：这时它已经过期。
			resp, err := http.Post(n.url, "application/json", bytes.NewReader(data))
			if err != nil {
				t.Error(err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			close(reached)
			<-release
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
			held = true
		})
		return held
	}))
	slow.start("pay", "--from", "alice", "--to", y.String(), "--amount", "5")
	recv(t, reached, "前一个进程取到了序号")
	e.mustRun("pay", "--from", "alice", "--to", z.String(), "--amount", "1")
	if e.pendingCount() != 0 {
		t.Fatal("场景没有搭起来：后一个进程应当已经正常结束、没有留下记录")
	}
	close(release)
	if _, err := slow.wait(t); err != nil {
		t.Fatalf("前一个进程应当换一个序号重新造一笔，实际失败了: %v", err)
	}
	if count, _ := n.chain.Pool().Stats(); count != 2 {
		t.Fatalf("交易池里应当有两笔，实际 %d 笔", count)
	}
	n.mine()
	if n.balance(y) != 5 || n.balance(z) != 1 {
		t.Fatalf("两笔付款都应当生效，实际 %d 和 %d", n.balance(y), n.balance(z))
	}
}

// --new 造出来的交易与留着的那一笔完全相同（序号和手续费都没变）：它就是那一笔。
// 这次节点不收，不说明上一次它没有到别的节点，记录不能删。
func TestNewIdenticalToKeptRecordIsResend(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("pay", cmd...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	id := mustPendingID(t, e)
	l.restore()

	l.rejectSubmit.Store(true)
	_, err := e.run("pay", append(cmd, "--new")...)
	if err == nil || !strings.Contains(err.Error(), "仍留在钱包里") {
		t.Fatalf("节点不收时应当说明交易还留着，实际 %v", err)
	}
	if e.pendingCount() != 1 || mustPendingID(t, e) != id {
		t.Fatal("上一次它可能已经到了别的节点，记录不该删")
	}
	l.rejectSubmit.Store(false)
	if got := e.mustRun("pay", cmd...); got["txid"] != id {
		t.Fatalf("之后重新执行应当还是那一笔，实际 %v", got["txid"])
	}
	n.mine()
	if got := n.balance(dest); got != 1000 {
		t.Fatalf("收款方应有 1000，实际 %d", got)
	}
}

// rwa tx forget 去掉一条记录：钱包自己清不掉的（属于另一条链的），或者用不着的。
func TestForget(t *testing.T) {
	e := newWalletEnv(t)
	a, l := e.lossyNode()
	urlA := e.ap.rpcURL
	issue := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`)}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("asset", issue...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	id := mustPendingID(t, e)
	pkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
	if len(pkgs) != 1 {
		t.Fatalf("资料包应当留着: %v", pkgs)
	}

	// 换到另一条链 ID 相同的链上：这条记录既不查也不发，只能由用户去掉。
	other := *e.gen
	other.TimeMs++
	e.gen = &other
	b := e.node()
	e.ap.rpcURL = b.url
	if _, err := e.run("tx", "resend", id); err == nil {
		t.Fatal("另一条链上不应当重发")
	}
	if _, err := e.run("tx", "forget", "0000"); err == nil {
		t.Fatal("交易 ID 写错了应当报错")
	}
	if _, err := e.run("tx", "forget", "--genesis", "ffff", id); err == nil || e.pendingCount() != 1 {
		t.Fatalf("创世哈希对不上时不应当去掉记录，实际 %v", err)
	}
	if _, err := e.run("tx", "forget", "--genesis", a.chain.GenesisHash().String()[:12], id); err != nil || e.pendingCount() != 0 {
		t.Fatalf("应当去掉这条记录，实际 %v，还有 %d 条", err, e.pendingCount())
	}
	if _, err := os.Stat(pkgs[0]); err != nil {
		t.Fatalf("去掉记录不应当动资料包: %v", err)
	}
	if _, err := e.run("tx", "forget", id); err == nil {
		t.Fatal("已经没有这条记录了，应当报错")
	}
	_ = urlA

	// 同一个交易 ID 在两条链上各有一条记录时，要指明去掉哪一条。
	l2Node, l2 := e.lossyNode()
	_ = l2Node
	dest := types.Address{9}
	l2.submitArrives.Store(false)
	l2.cutAtSubmit.Store(true)
	if _, err := e.run("pay", "--from", "alice", "--to", dest.String(), "--amount", "7"); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l2.restore()
	all, err := e.ap.listPending()
	if err != nil || len(all) != 1 {
		t.Fatalf("应当有一条记录: %v", err)
	}
	twin := *all[0]
	twin.Genesis = a.chain.GenesisHash()
	if err := e.ap.writePending(&twin); err != nil {
		t.Fatal(err)
	}
	pid := all[0].TxID.String()
	if _, err := e.run("tx", "forget", pid); err == nil || !strings.Contains(err.Error(), "--genesis") || e.pendingCount() != 2 {
		t.Fatalf("两条记录时应当要求指明，实际 %v，记录 %d 条", err, e.pendingCount())
	}
	if _, err := e.run("tx", "forget", "--genesis", twin.Genesis.String()[:16], pid); err != nil {
		t.Fatal(err)
	}
	left, err := e.ap.listPending()
	if err != nil || len(left) != 1 || left[0].Genesis != all[0].Genesis {
		t.Fatalf("应当只去掉指明的那一条: %v，还有 %d 条", err, len(left))
	}
}

// 带 --wait 的交易，等确认时节点说它的序号已经被别的交易用掉：它不会再上链。
// 回执要照实说，不能还写“已进入交易池”；记录不必再留。
func TestWaitReportsDeadTx(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	dest := types.Address{9}
	e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
		if method != rpc.MethodTx {
			return false
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(data, &req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": rpc.Error{
			Code: rpc.CodeNotFound, Message: "未找到这笔交易",
			Data: &rpc.ErrorData{Dropped: "它的序号已经被另一笔交易用掉", Final: true},
		}})
		return true
	})
	out, err := e.run("pay", "--from", "alice", "--to", dest.String(), "--amount", "5", "--wait")
	if !isSubmitted(err) || !strings.Contains(err.Error(), "不会再上链") {
		t.Fatalf("应当报告交易不会再上链，实际 %v", err)
	}
	var receipt map[string]any
	if jerr := json.Unmarshal([]byte(out), &receipt); jerr != nil || receipt["status"] != statusDead {
		t.Fatalf("回执里的状态应当是 %s: %v\n%s", statusDead, jerr, out)
	}
	if e.pendingCount() != 0 {
		t.Fatal("不会再上链的交易不必再留着")
	}
}
