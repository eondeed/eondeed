package main

// 钱包对三样东西的防备：别的钱包进程刚处理完的记录、命令行上写错的输入、
// 节点（或者它前面的网关）不合约定的答复。每一样弄错了，后果都是同一个请求
// 生效两次，或者资料包被盖掉、删掉。

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// answer 以节点的名义答复一个请求，请求不交给节点。
func answer(w http.ResponseWriter, status int, data []byte, result any) {
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(data, &req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

// unknownPayment 发出一笔付款，让它的结果未知，返回它的交易 ID。arrived 表示
// 这笔交易其实到没到节点。
func unknownPayment(t *testing.T, e *walletEnv, l *lossy, cmd []string, arrived bool) string {
	t.Helper()
	l.submitArrives.Store(arrived)
	l.cutAtSubmit.Store(true)
	var unknown *unknownResult
	if _, err := e.run("pay", cmd...); !errors.As(err, &unknown) {
		t.Fatalf("应当报告结果未知，实际 %v", err)
	}
	l.restore()
	return mustPendingID(t, e)
}

// 一个进程等锁的时候，持有锁的那个进程把同一个请求留下的记录处理完、删掉了。
// 等锁的进程拿到锁之后看到 outbox 是空的，但不能就此当成“没有发出过”去另造一笔：
// 它等锁之前见过那条记录，要向节点查那一笔。
func TestRecordHandledWhileWaitingForLock(t *testing.T) {
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	// handledByOther 模拟持有锁的那个进程：拿着锁，等另一个进程读过记录、开始
	// 等锁，再把记录删掉、放开锁。
	handledByOther := func(t *testing.T, e *walletEnv, late *otherWallet) {
		t.Helper()
		recs, err := e.ap.listPending()
		if err != nil || len(recs) != 1 {
			t.Fatalf("开始时应当正好留着一条记录: %v %v", recs, err)
		}
		unlock, err := e.ap.lockAccount(e.acc.Address)
		if err != nil {
			t.Fatal(err)
		}
		late.start("pay", cmd...)
		late.waitsForLock(t, "锁被占着，后一个进程应当在等")
		e.ap.dropPending(recs[0])
		unlock()
	}

	t.Run("那一笔已经确认", func(t *testing.T) {
		e := newWalletEnv(t)
		n, l := e.lossyNode()
		id := unknownPayment(t, e, l, cmd, true)
		n.mine()
		late := e.other(e.ap.rpcURL)
		handledByOther(t, e, late)
		receipt, err := late.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		if receipt["txid"] != id || receipt["status"] != rpc.TxConfirmed {
			t.Fatalf("应当报告原来那一笔已确认，实际 %v", receipt)
		}
		n.mine()
		if got := n.balance(dest); got != 1000 {
			t.Fatalf("同一个请求只应当付一次，收款方实际收到 %d", got)
		}
		if e.pendingCount() != 0 {
			t.Fatalf("结果已经报告过了，不该还留着 %d 条记录", e.pendingCount())
		}
	})

	t.Run("那一笔还在交易池里", func(t *testing.T) {
		e := newWalletEnv(t)
		n, l := e.lossyNode()
		id := unknownPayment(t, e, l, cmd, true)
		late := e.other(e.ap.rpcURL)
		handledByOther(t, e, late)
		receipt, err := late.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		if receipt["txid"] != id || receipt["status"] != rpc.TxPending {
			t.Fatalf("应当报告原来那一笔在交易池里，实际 %v", receipt)
		}
		// 它还没有确认：记录存回去了，确认之前同样的命令报告的都是它。
		if e.pendingCount() != 1 {
			t.Fatalf("还没确认的那一笔应当有记录，实际 %d 条", e.pendingCount())
		}
		n.mine()
		if done := e.mustRun("pay", cmd...); done["txid"] != id || done["status"] != rpc.TxConfirmed {
			t.Fatalf("确认之后再执行应当报告那一笔已确认: %v", done)
		}
		n.mine()
		if got := n.balance(dest); got != 1000 {
			t.Fatalf("同一个请求只应当付一次，收款方实际收到 %d", got)
		}
		if e.pendingCount() != 0 {
			t.Fatalf("结果已经报告过了，不该还留着 %d 条记录", e.pendingCount())
		}
	})

	t.Run("那一笔没有到节点", func(t *testing.T) {
		e := newWalletEnv(t)
		n, l := e.lossyNode()
		unknownPayment(t, e, l, cmd, false)
		late := e.other(e.ap.rpcURL)
		handledByOther(t, e, late)
		if _, err := late.wait(t); err != nil {
			t.Fatalf("节点上没有那一笔，这次应当照常付款: %v", err)
		}
		n.mine()
		if got := n.balance(dest); got != 1000 {
			t.Fatalf("收款方应收到 1000，实际 %d", got)
		}
	})
}

// 两个同样的命令同时启动，谁也没看见对方的记录。后一个要等前一个处理完，然后
// 报告前一个发出的那一笔，不能换一个序号再发一笔。
func TestSameRequestStartedTogether(t *testing.T) {
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	// stuck 启动一个进程，让它卡在取链上信息那一步：这时它还没有造出交易。
	stuck := func(t *testing.T, e *walletEnv, n *testNode, hook func(method string, w http.ResponseWriter, data []byte) bool) (first *otherWallet, release func()) {
		t.Helper()
		reached, held := make(chan struct{}), make(chan struct{})
		var once, open sync.Once
		release = func() { open.Do(func() { close(held) }) }
		first = e.other(e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method == rpc.MethodParams {
				once.Do(func() {
					close(reached)
					<-held
				})
			}
			return hook != nil && hook(method, w, data)
		}))
		// 测试中途失败时也要放开，否则被拦住的请求会让测试收不了尾。
		t.Cleanup(release)
		first.start("pay", cmd...)
		recv(t, reached, "前一个进程开始取链上信息")
		return first, release
	}

	t.Run("前一个发出去了", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, release := stuck(t, e, n, nil)
		second := e.other(n.url)
		second.start("pay", cmd...)
		second.waitsForLock(t, "前一个进程还在处理同样的请求，后一个应当在等")
		if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 0 {
			t.Fatalf("这时两个进程都还没有发出交易：交易池 %d 笔，记录 %d 条", count, e.pendingCount())
		}
		release()
		a, err := first.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		b, err := second.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		if a["txid"] == nil || a["txid"] != b["txid"] {
			t.Fatalf("后一个进程应当报告前一个发出的那一笔，实际 %v 和 %v", a["txid"], b["txid"])
		}
		if count, _ := n.chain.Pool().Stats(); count != 1 {
			t.Fatalf("交易池里应当只有一笔，实际 %d 笔", count)
		}
		n.mine()
		n.mine()
		if got := n.balance(dest); got != 1000 {
			t.Fatalf("同一个请求只应当付一次，收款方实际收到 %d", got)
		}
		// 后一个进程报告时那一笔还没确认，记录留着；确认的结果报告过之后才去掉。
		if done := e.mustRun("pay", cmd...); done["txid"] != a["txid"] || done["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
			t.Fatalf("确认之后再执行应当报告那一笔并去掉记录: %v，记录 %d 条", done, e.pendingCount())
		}
		// 两个同样的命令先后执行，仍然是两笔：前一个留下的占位记录不算数。
		if again := e.mustRun("pay", cmd...); again["txid"] == a["txid"] {
			t.Fatal("上一笔已经确认并报告过，再执行一次应当是新的一笔")
		}
		n.mine()
		if got := n.balance(dest); got != 2000 {
			t.Fatalf("先后两次执行应当付两次，收款方实际收到 %d", got)
		}
	})

	t.Run("前一个被节点拒绝", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		// 更早还有一次同样的请求，已经付过并且确认了。它留下的占位记录早就过时，
		// 不能被下面等着的进程当成“前一个进程刚发出的那一笔”。
		earlier := e.mustRun("pay", cmd...)
		n.mine()
		first, release := stuck(t, e, n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodSubmit {
				return false
			}
			(&lossy{}).refuse(w, data, rpc.CodeTxRejected, "交易池已满")
			return true
		})
		second := e.other(n.url)
		second.start("pay", cmd...)
		second.waitsForLock(t, "前一个进程还在处理同样的请求，后一个应当在等")
		release()
		if _, err := first.wait(t); !isRejected(err) {
			t.Fatalf("前一个进程应当被拒绝，实际 %v", err)
		}
		// 前一个什么也没发出去：后一个照常发自己的。
		own, err := second.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		if own["txid"] == earlier["txid"] {
			t.Fatal("后一个进程报告的是更早那一次的交易，它自己的没有发出去")
		}
		n.mine()
		if got := n.balance(dest); got != 2000 {
			t.Fatalf("更早的一次加上这一次，收款方应收到 2000，实际 %d", got)
		}
	})

	t.Run("别的请求不用等", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, release := stuck(t, e, n, nil)
		e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "7")
		release()
		if _, err := first.wait(t); err != nil {
			t.Fatal(err)
		}
		n.mine()
		if got := n.balance(dest); got != 1007 {
			t.Fatalf("两个不同的请求各付一次，收款方应收到 1007，实际 %d", got)
		}
	})

	t.Run("等不到就不发", func(t *testing.T) {
		old := lockWait
		lockWait = 200 * time.Millisecond
		defer func() { lockWait = old }()
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, release := stuck(t, e, n, nil)
		if _, err := e.run("pay", cmd...); err == nil || !strings.Contains(err.Error(), "没有发出交易") {
			t.Fatalf("等不到前一个进程时应当报告没有发出交易，实际 %v", err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 {
			t.Fatalf("没有等到的进程不应当发出交易，交易池里有 %d 笔", count)
		}
		release()
		if _, err := first.wait(t); err != nil {
			t.Fatal(err)
		}
	})
}

// --out 导出的明文资料、证明和证据包只写新文件：指到一个已有的文件上时，
// 那可能是另一张仓单唯一的资料包。
func TestExportsNeverOverwrite(t *testing.T) {
	g := newGrantEnv(t)
	pathA, idA := g.issue("1")
	pathB, _ := g.issue("2")
	before, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	old := g.writeDoc("old.txt", "别的文件")
	if err := os.Chmod(old, 0o644); err != nil {
		t.Fatal(err)
	}
	exports := map[string][]string{
		"doc verify":  {"doc", "verify", "--package", pathA, "--as", "alice"},
		"proof get":   {"proof", "get", "--asset", idA.String()},
		"asset audit": {"asset", "audit", idA.String()},
	}
	for name, cmd := range exports {
		for _, target := range []string{pathB, pathA, old} {
			_, err := g.run(cmd[0], append(cmd[1:], "--out", target)...)
			if err == nil || !strings.Contains(err.Error(), "已存在") {
				t.Fatalf("rwa %s --out %s：已有的文件不应当被覆盖，实际 %v", name, filepath.Base(target), err)
			}
		}
		fresh := filepath.Join(g.home, strings.ReplaceAll(name, " ", "-")+".json")
		if _, err := g.run(cmd[0], append(cmd[1:], "--out", fresh)...); err != nil {
			t.Fatalf("rwa %s 写到新文件: %v", name, err)
		}
		if info, err := os.Stat(fresh); err != nil || (name == "doc verify" && info.Mode().Perm() != 0o600) {
			t.Fatalf("rwa %s 写出的文件不对: %v %v", name, info, err)
		}
	}
	if after, err := os.ReadFile(pathB); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("另一张仓单的资料包被改动了: %v", err)
	}
	if _, err := material.LoadPackage(pathA); err != nil {
		t.Fatalf("原资料包被改动了: %v", err)
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "别的文件" {
		t.Fatalf("已有的普通文件被改动了: %v", err)
	}
}

// 授权的命令执行到一半，资料包的路径上换成了另一张仓单的资料包：不能接着授权。
// 对方会拿到用户没有打算给的资料，而授权撤不回来。
func TestGrantStopsWhenPackageSwapped(t *testing.T) {
	g := newGrantEnv(t)
	pathA, idA := g.issue("1")
	pathB, idB := g.issue("2")
	dataB, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(g.home, "current.json")
	dataA, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, dataA, 0o600); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	slow := g.other(g.gate(g.n, func(method string, _ http.ResponseWriter, _ []byte) bool {
		if method == rpc.MethodAccountKeys {
			// 钱包已经读过一遍资料包，正在取对方的公钥。
			once.Do(func() {
				if err := os.WriteFile(current, dataB, 0o600); err != nil {
					t.Error(err)
				}
			})
		}
		return false
	}))
	slow.start("doc", "grant", "--package", current, "--as", "alice", "--to", g.bob.Address.String())
	if _, err := slow.wait(t); err == nil || !strings.Contains(err.Error(), "换成了另一份资料包") {
		t.Fatalf("资料包中途换了，授权应当停下，实际 %v", err)
	}
	if now, err := os.ReadFile(current); err != nil || !bytes.Equal(now, dataB) {
		t.Fatalf("换上来的那份资料包不应当被改动: %v", err)
	}
	pkg, err := material.LoadPackage(current)
	if err != nil || pkg.AssetID != idB || pkg.AssetID == idA || pkg.IsRecipient(g.bob.Address) {
		t.Fatalf("另一张仓单的资料不应当授权给对方: %v", err)
	}
}

// 选项后面多出来的参数不能悄悄丢掉：--amount 1 RWC --wait 少了引号，金额成了
// 1 个最小单位，--wait 也没有生效。
func TestExtraArgumentsRejected(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	dest := types.Address{9}
	doc := e.writeDoc("doc.json", `{"qty":20}`)
	for _, cmd := range [][]string{
		{"pay", "--from", "alice", "--to", dest.String(), "--amount", "1", "RWC", "--wait"},
		{"register", "--from", "alice", "extra"},
		{"asset", "issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc, "extra", "--wait"},
		{"asset", "transfer", "--from", "alice", "--id", strings.Repeat("0", 96), "--to", dest.String(), "extra"},
	} {
		if _, err := e.run(cmd[0], cmd[1:]...); err == nil || !strings.Contains(err.Error(), "多出了参数") {
			t.Fatalf("rwa %v：多出来的参数应当被拒绝，实际 %v", cmd, err)
		}
	}
	if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 0 {
		t.Fatalf("参数有误的命令不应当发出交易：交易池 %d 笔，记录 %d 条", count, e.pendingCount())
	}
	if pkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json")); len(pkgs) != 0 {
		t.Fatalf("参数有误的签发不应当留下资料包: %v", pkgs)
	}
	// 加了引号的写法照常：付的是 1 RWC。
	e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "1 RWC")
	n.mine()
	want, err := types.ParseAmount("1 RWC")
	if err != nil {
		t.Fatal(err)
	}
	if got := n.balance(dest); got != want {
		t.Fatalf("收款方应收到 %d，实际 %d", want, got)
	}
}

// failingWriter 是一个写不进去的标准输出。
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("标准输出已经关闭") }

// 回执写不出去时，调用者没有拿到结果：命令要报错并说清是哪一笔，记录要留着。
// 重新执行同样的命令得到的还是这一笔。
func TestReceiptFailureKeepsRecord(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wait, json bool
	}{{"文本，不等确认", false, false}, {"文本，等确认", true, false}, {"JSON，不等确认", false, true}} {
		wait := tc.wait
		t.Run(tc.name, func(t *testing.T) {
			e := newWalletEnv(t)
			n := e.node()
			e.ap.rpcURL = n.url
			dest := types.Address{9}
			cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
			if wait {
				cmd = append(cmd, "--wait")
			}
			e.ap.jsonOut, e.ap.stdout = tc.json, failingWriter{}
			_, err := e.run("pay", cmd...)
			if !isSubmitted(err) || !strings.Contains(err.Error(), "回执没能写到标准输出") {
				t.Fatalf("回执写不出去应当报错，并说明交易已经被收下，实际 %v", err)
			}
			if e.pendingCount() != 1 {
				t.Fatalf("回执没有交到调用者手里，记录应当留着，实际 %d 条", e.pendingCount())
			}
			id := mustPendingID(t, e)
			if !strings.Contains(err.Error(), id) {
				t.Fatalf("错误里应当有交易 ID %s，实际 %v", id, err)
			}
			n.mine()
			e.ap.jsonOut, e.ap.stdout = true, nil
			if done := e.mustRun("pay", cmd...); done["txid"] != id || done["status"] != rpc.TxConfirmed {
				t.Fatalf("输出恢复之后再执行应当报告原来那一笔: %v", done)
			}
			n.mine()
			if got := n.balance(dest); got != 1000 {
				t.Fatalf("同一个请求只应当付一次，收款方实际收到 %d", got)
			}
		})
	}
}

// 结果未知的签发，重发之前资料包的密文坏了：文件还是合法的 JSON，声明的承诺也
// 没变，只有实际打开才查得出来。重发会让一张资料再也打不开的仓单上链，所以不发。
// 附件坏了也一样。
func TestResendIssueOpensPackage(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	issue := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`),
		"--file", e.writeDoc("bill.txt", "一个附件")}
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
	intact, err := os.ReadFile(pkgs[0])
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := material.LoadPackage(pkgs[0])
	if err != nil {
		t.Fatal(err)
	}
	pkg.Ciphertext[0] ^= 1
	if err := pkg.Save(pkgs[0]); err != nil {
		t.Fatal(err)
	}

	for _, cmd := range [][]string{append([]string{"asset"}, issue...), {"tx", "resend", id}} {
		if _, err := e.run(cmd[0], cmd[1:]...); err == nil || !strings.Contains(err.Error(), "打不开") {
			t.Fatalf("rwa %s：资料包打不开时不应当重发，实际 %v", cmd[0], err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 {
			t.Fatalf("rwa %s 把资料包打不开的签发交易发了出去", cmd[0])
		}
		if e.pendingCount() != 1 {
			t.Fatalf("rwa %s 之后记录应当还在，实际 %d 条", cmd[0], e.pendingCount())
		}
	}

	// 正文完好、只坏了一个附件，也不重发。
	if err := os.WriteFile(pkgs[0], intact, 0o600); err != nil {
		t.Fatal(err)
	}
	if pkg, err = material.LoadPackage(pkgs[0]); err != nil {
		t.Fatal(err)
	}
	pkg.Files[0][0] ^= 1
	if err := pkg.Save(pkgs[0]); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{append([]string{"asset"}, issue...), {"tx", "resend", id}} {
		if _, err := e.run(cmd[0], cmd[1:]...); err == nil || !strings.Contains(err.Error(), "bill.txt") {
			t.Fatalf("rwa %s：附件坏了时不应当重发，实际 %v", cmd[0], err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 1 {
			t.Fatalf("rwa %s：附件坏了的签发不应当发出去，记录应当还在：交易池 %d 笔，记录 %d 条", cmd[0], count, e.pendingCount())
		}
	}

	// 把完好的资料包放回去，重发成功。
	if err := os.WriteFile(pkgs[0], intact, 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustRun("tx", "resend", id)
	n.mine()
	if _, err := n.chain.AssetAt(types.NewAssetID(e.gen.ChainID, e.acc.Address, 0), 1); err != nil {
		t.Fatalf("资料包完好时重发应当上链: %v", err)
	}
}

// 节点的答复对不上所问的那一笔交易时，不能拿来下结论。
func TestAnswerAboutAnotherTx(t *testing.T) {
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	other := codec.Sum("rwa/test", []byte("另一笔交易"))

	t.Run("提交的答复是另一笔交易的", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodSubmit {
				return false
			}
			// 交易没有交给节点，答复却说“早已确认”，说的还是别的交易。
			answer(w, http.StatusOK, data, rpc.SubmitResult{TxID: other, Status: rpc.TxConfirmed})
			return true
		})
		var unknown *unknownResult
		if out, err := e.run("pay", cmd...); !errors.As(err, &unknown) {
			t.Fatalf("对不上的答复应当按结果未知处理，实际 %v\n%s", err, out)
		}
		if e.pendingCount() != 1 {
			t.Fatalf("结果未知的交易应当留在钱包里，实际 %d 条", e.pendingCount())
		}
	})

	t.Run("查询的答复是另一笔交易的", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodTx {
				return false
			}
			answer(w, http.StatusOK, data, rpc.Tx{TxID: other, Status: rpc.TxConfirmed, Height: 42})
			return true
		})
		old := waitTimeout
		waitTimeout = 0
		defer func() { waitTimeout = old }()
		out, err := e.run("pay", append(cmd, "--wait")...)
		if !isSubmitted(err) {
			t.Fatalf("没有等到这一笔的确认，命令应当报错，实际 %v", err)
		}
		var receipt map[string]any
		if json.Unmarshal([]byte(out), &receipt) != nil || receipt["status"] == rpc.TxConfirmed {
			t.Fatalf("回执不应当说已确认: %s", out)
		}
		if e.pendingCount() != 1 {
			t.Fatalf("没有等到确认的交易应当留在钱包里，实际 %d 条", e.pendingCount())
		}
	})

	t.Run("网关报错，没有按约定答复", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodSubmit {
				return false
			}
			answer(w, http.StatusBadGateway, data, nil)
			return true
		})
		var unknown *unknownResult
		if _, err := e.run("pay", cmd...); !errors.As(err, &unknown) {
			t.Fatalf("网关的错误答复应当按结果未知处理，实际 %v", err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 || e.pendingCount() != 1 {
			t.Fatalf("交易没有到节点，记录应当留着：交易池 %d 笔，记录 %d 条", count, e.pendingCount())
		}
	})
}

// “内部错误”不是拒绝：交易收没收下并不知道。签发交易其实已经进了交易池的话，
// 把它当成拒绝就会删掉这张仓单唯一的资料包。
func TestInternalErrorIsNotRejection(t *testing.T) {
	issueArgs := func(e *walletEnv) []string {
		return []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`)}
	}
	packages := func(e *walletEnv) []string {
		pkgs, _ := filepath.Glob(filepath.Join(e.home, "packages", "*.json"))
		return pkgs
	}

	t.Run("交易其实进了交易池", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		real := rpc.NewServer(n.chain, 0, nil)
		e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodSubmit {
				return false
			}
			req, _ := http.NewRequest(http.MethodPost, "/", bytes.NewReader(data))
			real.ServeHTTP(discard{}, req)
			(&lossy{}).refuse(w, data, rpc.CodeInternal, "内部错误")
			return true
		})
		receipt := e.mustRun("asset", issueArgs(e)...)
		if len(packages(e)) != 1 {
			t.Fatalf("交易已经在交易池里，资料包不能删: %v", packages(e))
		}
		n.mine()
		id, err := codec.ParseHash(receipt["asset_id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		asset, err := n.chain.AssetAt(id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if pkg, err := material.LoadPackage(receipt["package"].(string)); err != nil || pkg.Commitment != asset.Commitment {
			t.Fatalf("已上链仓单的资料包不在了或者对不上: %v", err)
		}
	})

	// 限流的答复不带请求 ID，看不出说的是不是这次提交，和内部错误一样处理。
	for name, code := range map[string]int{"内部错误": rpc.CodeInternal, "限流": rpc.CodeRateLimited} {
		t.Run("交易没有到节点，"+name, func(t *testing.T) {
			e := newWalletEnv(t)
			n := e.node()
			var refused atomic.Int32
			e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
				if method != rpc.MethodSubmit || refused.Add(1) > 1 {
					return false
				}
				if code == rpc.CodeRateLimited {
					data = nil // refuse 从请求里取 ID，没有请求就不带 ID。
				}
				(&lossy{}).refuse(w, data, code, name)
				return true
			})
			var unknown *unknownResult
			if _, err := e.run("asset", issueArgs(e)...); !errors.As(err, &unknown) {
				t.Fatalf("应当按结果未知处理，实际 %v", err)
			}
			if len(packages(e)) != 1 || e.pendingCount() != 1 {
				t.Fatalf("结果未知时资料包和记录都应当留着：资料包 %v，记录 %d 条", packages(e), e.pendingCount())
			}
			// 再执行一次：原样重发那一笔，沿用它的资料包。
			receipt := e.mustRun("asset", issueArgs(e)...)
			if receipt["package"] != packages(e)[0] || len(packages(e)) != 1 {
				t.Fatalf("重新执行应当沿用原来的资料包: %v", receipt)
			}
		})
	}

	// 网关把两个请求的答复弄混了：这次提交其实成功了，拿到的却是给别的请求的拒绝。
	t.Run("拒绝是给别的请求的", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		real := rpc.NewServer(n.chain, 0, nil)
		e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
			if method != rpc.MethodSubmit {
				return false
			}
			req, _ := http.NewRequest(http.MethodPost, "/", bytes.NewReader(data))
			real.ServeHTTP(discard{}, req)
			(&lossy{}).refuse(w, []byte(`{"id":987654}`), rpc.CodeTxRejected, "交易池已满")
			return true
		})
		receipt := e.mustRun("asset", issueArgs(e)...)
		if len(packages(e)) != 1 || receipt["package"] != packages(e)[0] {
			t.Fatalf("交易已经在交易池里，资料包不能删: %v", packages(e))
		}
	})

	// 真正的拒绝照旧清理：这笔交易没有进过任何节点，为它新建的资料包没有用处。
	t.Run("节点明确拒绝", func(t *testing.T) {
		for _, code := range []int{rpc.CodeTxRejected, rpc.CodeInvalidParams} {
			e := newWalletEnv(t)
			n := e.node()
			e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
				if method != rpc.MethodSubmit {
					return false
				}
				(&lossy{}).refuse(w, data, code, "不收")
				return true
			})
			if _, err := e.run("asset", issueArgs(e)...); !isRejected(err) {
				t.Fatalf("错误码 %d 应当算明确拒绝，实际 %v", code, err)
			}
			if len(packages(e)) != 0 || e.pendingCount() != 0 {
				t.Fatalf("错误码 %d：被拒绝的签发不应当留下资料包和记录：%v，%d 条", code, packages(e), e.pendingCount())
			}
		}
	})
}

// discard 是一个什么都不留的答复接收者：请求交给了节点，答复被丢掉。
type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) WriteHeader(int)             {}

// legacyRecord 把 outbox 里唯一的一条记录改成旧版钱包存的样子：没有创世哈希。
func legacyRecord(t *testing.T, e *walletEnv, id string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(e.home, "outbox", id+"*.json"))
	if len(files) != 1 {
		t.Fatalf("outbox 里应当正好有这笔交易的一个文件: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	delete(rec, "genesis_hash")
	if data, err = json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "outbox", id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 旧版钱包存的记录不知道属于哪条链。当前节点上查得到这笔交易，可以照实报告，
// 但不能把记录删掉：链 ID 相同的另一条链上，同一笔交易同样查得到。删了的话，
// 回到当初那条链上再执行同样的命令就会另付一笔。
func TestLegacyRecordKeptAfterReport(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
	id := unknownPayment(t, e, l, cmd, true)
	n.mine()
	legacyRecord(t, e, id)

	for i := 0; i < 2; i++ {
		if done := e.mustRun("pay", cmd...); done["txid"] != id || done["status"] != rpc.TxConfirmed {
			t.Fatalf("应当报告原来那一笔已确认: %v", done)
		}
		if e.pendingCount() != 1 {
			t.Fatalf("旧记录没有经用户确认不应当去掉，实际剩 %d 条", e.pendingCount())
		}
	}
	// 加了 --new 也不删它：另发的是新的一笔，旧记录仍然等用户确认。
	e.mustRun("pay", append(cmd, "--new")...)
	if e.pendingCount() != 1 {
		t.Fatalf("--new 不应当去掉旧记录，实际剩 %d 条", e.pendingCount())
	}
	n.mine()
	if got := n.balance(dest); got != 2000 {
		t.Fatalf("原来的一笔加上 --new 的一笔，收款方应收到 2000，实际 %d", got)
	}
	// 用户确认是同一条链之后，记录才去掉。
	if done := e.mustRun("tx", "resend", "--same-chain", id); done["txid"] != id || done["status"] != rpc.TxConfirmed {
		t.Fatalf("确认之后应当报告那一笔已确认: %v", done)
	}
	if e.pendingCount() != 0 {
		t.Fatalf("用户确认之后记录应当去掉，实际剩 %d 条", e.pendingCount())
	}
}

// 记录里另存的发送者、序号、类型、请求与它保存的交易对不上：记录坏了。不能当它
// 不存在（按发送者或者请求找记录时漏掉它，同一个请求就会另造一笔），要停下来。
func TestRecordFieldsMustMatchTx(t *testing.T) {
	for _, field := range []string{"sender", "nonce", "type", "intent"} {
		t.Run(field, func(t *testing.T) {
			e := newWalletEnv(t)
			n, l := e.lossyNode()
			dest := types.Address{9}
			cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000"}
			id := unknownPayment(t, e, l, cmd, true)
			n.mine()
			files, _ := filepath.Glob(filepath.Join(e.home, "outbox", id+"*.json"))
			if len(files) != 1 {
				t.Fatalf("outbox 里应当正好有这笔交易的一个文件: %v", files)
			}
			data, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			var rec map[string]any
			if err := json.Unmarshal(data, &rec); err != nil {
				t.Fatal(err)
			}
			switch field {
			case "sender":
				rec["sender"] = types.Address{}.String()
			case "nonce":
				rec["nonce"] = 7
			case "type":
				rec["type"] = "register"
			case "intent":
				rec["intent"] = intentOf("pay", dest, 1001)
			}
			if data, err = json.Marshal(rec); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(files[0], data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := e.run("pay", cmd...); err == nil || !strings.Contains(err.Error(), "已损坏") {
				t.Fatalf("记录与交易对不上时应当停下，实际 %v", err)
			}
			n.mine()
			if got := n.balance(dest); got != 1000 {
				t.Fatalf("同一个请求只应当付一次，收款方实际收到 %d", got)
			}
		})
	}
}

// 每种交易的请求标识都能对照交易本身查出不符，自己造出来的都相符。
func TestIntentMatchesTx(t *testing.T) {
	e := newWalletEnv(t)
	fees := wallet.FeeInputs{BaseFee: e.gen.Params.BaseFee, RegisterFee: e.gen.Params.RegisterFee}
	to, id, doc := types.Address{7}, codec.Hash{8}, docDigest([]byte("资料"))
	must := func(tx *types.Tx, err error) *types.Tx {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	algs := types.TierSingle.Algs()
	txs := []struct {
		tx     *types.Tx
		intent string
	}{
		{must(e.acc.Register("wallet-test", 0, fees)), intentOf("register")},
		{must(e.acc.Pay("wallet-test", 0, to, 5, fees)), intentOf("pay", to, 5)},
		{must(e.acc.Issue("wallet-test", 0, types.IssuePayload{Holder: to, RetentionDays: 9}, algs, fees)), intentOf("issue", to, uint(9), doc)},
		{must(e.acc.Transfer("wallet-test", 0, types.TransferPayload{AssetID: id, To: to}, algs, fees)), intentOf("transfer", id, to)},
		{must(e.acc.Redeem("wallet-test", 0, types.RedeemPayload{AssetID: id}, algs, fees)), intentOf("redeem", id)},
	}
	for i, a := range txs {
		for j, b := range txs {
			if got := intentMatches(b.intent, a.tx); got != (i == j) {
				t.Errorf("%s 交易与请求 %q：相符 = %t", a.tx.Body.Type, b.intent, got)
			}
		}
	}
	for _, bad := range []string{intentOf("issue", to, 8, doc), intentOf("issue", to, 9), intentOf("issue", to, 9, "abc"), ""} {
		if intentMatches(bad, txs[2].tx) {
			t.Errorf("签发交易不应当与请求 %q 相符", bad)
		}
	}
}

// 签发的记录缺了资料包的位置：不知道资料包还在不在，不能重发。
func TestResendIssueNeedsPackagePath(t *testing.T) {
	e := newWalletEnv(t)
	n, l := e.lossyNode()
	issue := []string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", e.writeDoc("doc.json", `{"qty":20}`)}
	l.submitArrives.Store(false)
	l.cutAtSubmit.Store(true)
	if _, err := e.run("asset", issue...); err == nil {
		t.Fatal("应当报告结果未知")
	}
	l.restore()
	recs, err := e.ap.listPending()
	if err != nil || len(recs) != 1 {
		t.Fatalf("记录应当有一条: %d 条，%v", len(recs), err)
	}
	recs[0].Fields = nil
	if err := e.ap.writePending(recs[0]); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{append([]string{"asset"}, issue...), {"tx", "resend", recs[0].TxID.String()}} {
		if _, err := e.run(cmd[0], cmd[1:]...); err == nil || !strings.Contains(err.Error(), "没有写资料包在哪里") {
			t.Fatalf("rwa %s：不知道资料包在哪里时不应当重发，实际 %v", cmd[0], err)
		}
		if count, _ := n.chain.Pool().Stats(); count != 0 {
			t.Fatalf("rwa %s 把资料包下落不明的签发交易发了出去", cmd[0])
		}
	}
}

// 签发被拒绝时只删这次生成的资料包。等节点答复的时候，那个位置上换成了另一张
// 已确认仓单唯一的资料包，不能跟着删掉。
func TestRejectedIssueKeepsSwappedInPackage(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	e.ap.rpcURL = n.url
	issue := func(doc string, more ...string) []string {
		return append([]string{"issue", "--from", "alice", "--holder", "alice", "--days", "365", "--doc", doc}, more...)
	}
	sent := e.mustRun("asset", issue(e.writeDoc("a.json", `{"qty":1}`))...)
	n.mine()
	only, _ := sent["package"].(string)
	out := filepath.Join(t.TempDir(), "b.pkg.json")
	swap := true
	e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
		if method != rpc.MethodSubmit {
			return false
		}
		if swap {
			if err := os.Rename(only, out); err != nil {
				t.Error(err)
			}
		}
		(&lossy{}).refuse(w, data, rpc.CodeTxRejected, "交易池已满")
		return true
	})
	b := e.writeDoc("b.json", `{"qty":2}`)
	if _, err := e.run("asset", issue(b, "--out", out)...); !isRejected(err) {
		t.Fatalf("应当报告被拒绝，实际 %v", err)
	}
	e.mustRun("doc", "verify", "--package", out, "--as", "alice")

	// 没有被换掉的，照旧清理。
	swap = false
	own := filepath.Join(t.TempDir(), "own.pkg.json")
	if _, err := e.run("asset", issue(b, "--out", own)...); !isRejected(err) {
		t.Fatalf("应当报告被拒绝，实际 %v", err)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatalf("被拒绝的签发不应当留下它自己的资料包: %v", err)
	}
}
