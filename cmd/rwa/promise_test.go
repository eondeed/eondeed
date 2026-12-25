package main

// 几个命令同时处理同一个请求，其中一个没有拿到结果就结束了，并且告诉使用者
// “重新执行同样的命令不会另发一笔”。这句话要一直算数，不管别的命令后来做了什么。

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// stuckWait 启动一个要求等待确认的付款，让它卡在头一次查询上。fail 之后，它的查询
// 都得不到答复，于是没有拿到结果就结束。
func stuckWait(t *testing.T, e *walletEnv, n *testNode, cmd []string) (o *otherWallet, fail func()) {
	t.Helper()
	asked, held := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	fail = func() { open.Do(func() { close(held) }) }
	t.Cleanup(fail)
	o = e.other(e.gate(n, func(method string, w http.ResponseWriter, data []byte) bool {
		if method != rpc.MethodTx {
			return false
		}
		once.Do(func() { close(asked) })
		<-held
		(&lossy{}).refuse(w, nil, rpc.CodeRateLimited, "请求过于频繁")
		return true
	}))
	o.start("pay", cmd...)
	recv(t, asked, "它开始等待确认")
	return o, fail
}

// broken 确认 o 没有等到确认就结束了，而且说了重新执行不会另发一笔。
func broken(t *testing.T, o *otherWallet) {
	t.Helper()
	if _, err := o.wait(t); !isSubmitted(err) || !strings.Contains(err.Error(), "不会另发一笔") {
		t.Fatalf("应当报告没有等到确认，并说明重新执行不会另发，实际 %v", err)
	}
}

func TestPromiseOutlivesOtherCommands(t *testing.T) {
	dest := types.Address{9}
	cmd := []string{"--from", "alice", "--to", dest.String(), "--amount", "1000", "--wait"}
	paid := func(t *testing.T, n *testNode, want uint64) {
		t.Helper()
		n.mine()
		if got := n.balance(dest); got != want {
			t.Fatalf("收款方应收到 %d，实际 %d", want, got)
		}
	}
	// rerun 重新执行一次，应当报告已经确认的 id。
	rerun := func(t *testing.T, e *walletEnv, id string) {
		t.Helper()
		if got := e.mustRun("pay", cmd...); got["txid"] != id || got["status"] != rpc.TxConfirmed {
			t.Fatalf("重新执行应当报告原来那一笔 %s，实际 %v", id, got)
		}
	}

	t.Run("别的命令先拿到确认并去掉了记录", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, fail := stuckWait(t, e, n, cmd)
		id := mustPendingID(t, e)
		n.mine()
		rerun(t, e, id)
		if e.pendingCount() != 0 {
			t.Fatal("还没有人许过诺，确认的结果报告过之后记录应当去掉")
		}
		fail()
		broken(t, first)
		rerun(t, e, id)
		paid(t, n, 1000)
		// 承诺兑现了，再执行就是新的一笔。
		if e.pendingCount() != 0 {
			t.Fatalf("承诺已经兑现，记录应当去掉，实际 %d 条", e.pendingCount())
		}
		e.ap.rpcURL = e.gate(n, func(method string, _ http.ResponseWriter, _ []byte) bool {
			if method == rpc.MethodTx {
				n.mine()
			}
			return false
		})
		if again := e.mustRun("pay", cmd...); again["txid"] == id {
			t.Fatal("上一笔已经报告过了，再执行一次应当是新的一笔")
		}
		paid(t, n, 2000)
	})

	t.Run("别的命令在它结束之后才拿到确认", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, fail := stuckWait(t, e, n, cmd)
		id := mustPendingID(t, e)
		// 后一个在前一个许诺之前就开始等了，确认在许诺之后才来。
		asked := make(chan struct{})
		var once sync.Once
		second := e.other(e.gate(n, func(method string, _ http.ResponseWriter, _ []byte) bool {
			if method == rpc.MethodTx {
				once.Do(func() { close(asked) })
			}
			return false
		}))
		second.start("pay", cmd...)
		recv(t, asked, "后一个进程开始查这一笔")
		fail()
		broken(t, first)
		n.mine()
		if got, err := second.wait(t); err != nil || got["txid"] != id {
			t.Fatalf("后一个进程应当报告同一笔: %v %v", got, err)
		}
		if e.pendingCount() != 1 {
			t.Fatal("前一个进程的使用者还会重新执行，记录不能删")
		}
		rerun(t, e, id)
		paid(t, n, 1000)
		if e.pendingCount() != 0 {
			t.Fatal("承诺兑现之后记录应当去掉")
		}
	})

	t.Run("两个命令都没有拿到结果", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		first, fail1 := stuckWait(t, e, n, cmd)
		id := mustPendingID(t, e)
		second, fail2 := stuckWait(t, e, n, cmd)
		n.mine()
		// 后一个卡在提交之前的查询上，占着这个账户的锁：先让它结束，前一个才许得了诺。
		// 它连那一笔到了没有都没问清楚。
		fail2()
		if _, err := second.wait(t); err == nil || !strings.Contains(err.Error(), "不会另发一笔") {
			t.Fatalf("应当报告没有问清楚，并说明重新执行不会另发，实际 %v", err)
		}
		fail1()
		broken(t, first)
		// 两边的使用者各重新执行一次。
		rerun(t, e, id)
		if e.pendingCount() != 1 {
			t.Fatal("还有一项承诺没有兑现，记录不能删")
		}
		rerun(t, e, id)
		paid(t, n, 1000)
		if e.pendingCount() != 0 {
			t.Fatal("两项承诺都兑现了，记录应当去掉")
		}
	})

	t.Run("提交没有答复时另一个命令正等着", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		plain := cmd[:len(cmd)-1]
		reached, held := make(chan struct{}), make(chan struct{})
		var open sync.Once
		release := func() { open.Do(func() { close(held) }) }
		t.Cleanup(release)
		var cut atomic.Bool
		real := rpc.NewServer(n.chain, 0, nil)
		first := e.other(e.gate(n, func(method string, _ http.ResponseWriter, data []byte) bool {
			if method == rpc.MethodSubmit {
				close(reached)
				<-held
				req, _ := http.NewRequest(http.MethodPost, "/", strings.NewReader(string(data)))
				real.ServeHTTP(discard{}, req)
				cut.Store(true)
			}
			return cut.Load() // 交易到了节点，之后什么答复都没有
		}))
		first.start("pay", plain...)
		recv(t, reached, "前一个进程提交交易")
		second := e.other(n.url)
		second.start("pay", plain...)
		second.waitsForLock(t, "前一个进程还没有结束，后一个应当在等")
		release()
		if _, err := first.wait(t); err == nil || !strings.Contains(err.Error(), "不会另发一笔") {
			t.Fatalf("前一个进程应当报告结果未知，实际 %v", err)
		}
		got, err := second.wait(t)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := got["txid"].(string)
		n.mine()
		// 前一个的使用者重新执行一次，报告的还是那一笔；至此承诺兑现。
		if again := e.mustRun("pay", plain...); again["txid"] != id || again["status"] != rpc.TxConfirmed {
			t.Fatalf("重新执行应当报告原来那一笔，实际 %v", again)
		}
		paid(t, n, 1000)
		if e.pendingCount() != 0 {
			t.Fatal("承诺兑现之后记录应当去掉")
		}
	})

	t.Run("留不下记录就不许诺", func(t *testing.T) {
		e := newWalletEnv(t)
		n := e.node()
		e.ap.rpcURL = n.url
		old := lockWait
		t.Cleanup(func() { lockWait = old })
		first, fail := stuckWait(t, e, n, cmd)
		n.mine()
		rerun(t, e, mustPendingID(t, e))
		lockWait = 50 * time.Millisecond
		unlock, err := e.ap.lockAccount(e.acc.Address)
		if err != nil {
			t.Fatal(err)
		}
		fail()
		_, err = first.wait(t)
		unlock()
		if !isSubmitted(err) || strings.Contains(err.Error(), "不会另发一笔") || !strings.Contains(err.Error(), "不要直接重新执行") {
			t.Fatalf("记录没有留下来，不能说重新执行不会另发，实际 %v", err)
		}
	})
}

// 等待确认时偶尔问不成一次，不算失败。
func TestWaitToleratesOneBadAnswer(t *testing.T) {
	e := newWalletEnv(t)
	n := e.node()
	var asked atomic.Int32
	e.ap.rpcURL = e.gate(n, func(method string, w http.ResponseWriter, _ []byte) bool {
		if method != rpc.MethodTx {
			return false
		}
		switch asked.Add(1) {
		case 1, 2, 4:
			(&lossy{}).refuse(w, nil, rpc.CodeRateLimited, "请求过于频繁")
			return true
		case 5:
			n.mine()
		}
		return false
	})
	dest := types.Address{9}
	got := e.mustRun("pay", "--from", "alice", "--to", dest.String(), "--amount", "1000", "--wait")
	if got["status"] != rpc.TxConfirmed || e.pendingCount() != 0 {
		t.Fatalf("中间几次问不成，最后应当照常等到确认: %v，记录 %d 条", got, e.pendingCount())
	}
}
