package bench

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/node"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// startNode 在进程里起一个只有一个验证者的节点，返回它的 RPC 地址。
func startNode(t *testing.T, w *Workload, interval time.Duration) string {
	t.Helper()
	gen, cons := testGenesis(t, w, interval)
	return startNodeWith(t, gen, cons, interval)
}

// testGenesis 为负载生成一份只有一个验证者的创世配置。
func testGenesis(t *testing.T, w *Workload, interval time.Duration) (*types.Genesis, *crypto.Signer) {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op := types.Address(sha3.Sum384([]byte("rwa-bench/test-operator")))
	gen, err := w.Genesis([]types.Validator{{Operator: op, ConsensusPub: cons.Public(), Power: 1}}, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	gen.Params.BlockIntervalMs = uint64(interval.Milliseconds())
	return gen, cons
}

// startNodeWith 用给定的创世配置和验证者密钥起一个节点。
func startNodeWith(t *testing.T, gen *types.Genesis, cons *crypto.Signer, interval time.Duration) string {
	t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	n, err := node.New(node.Config{
		Genesis:      gen,
		Store:        st,
		Chain:        chain.DefaultConfig(),
		ValidatorKey: cons,
		Consensus:    consensus.DefaultConfig(gen.ChainID, interval),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = n.Run(ctx)
	}()
	srv := rpc.NewServer(n.Chain, 0, nil)
	srv.SetBackend(n)
	hs := httptest.NewServer(srv)
	t.Cleanup(func() {
		hs.Close()
		cancel()
		<-done
		n.Close()
		st.Close()
	})
	return hs.URL
}

func readCSV(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// 对着一个真实的节点跑一遍：按到达率发送，每笔都确认，结果里的数字互相对得上。
func TestRunAgainstNode(t *testing.T) {
	spec := smallSpec(3650, 0.25)
	spec.Lanes, spec.Txs = 40, 240
	w := mustGenerate(t, spec)
	url := startNode(t, w, 200*time.Millisecond)

	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{url}, Rate: 40, Warmup: time.Second, Duration: 3 * time.Second, Drain: 5 * time.Second,
		Poll: 10 * time.Millisecond, Labels: map[string]string{"group": "C"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &res.Summary
	t.Logf("发出 %d 笔，窗口内确认 %d 笔（%.1f 笔每秒），P50 %.0f 毫秒，P95 %.0f 毫秒，%d 个区块",
		s.Sent, s.ConfirmedInWindow, s.ConfirmedTPS, s.Latency.P50, s.Latency.P95, s.Blocks)

	// 每秒 40 笔发 3 秒，应当发出 120 笔左右，全部被接受并确认。
	if s.Sent < 110 || s.Sent > 125 {
		t.Fatalf("窗口内发出 %d 笔，应在 120 笔左右", s.Sent)
	}
	if s.Rejected != 0 || s.TimedOut != 0 || s.DeadLanes != 0 || s.Confirmed != s.Sent {
		t.Fatalf("应当全部确认：发出 %d，被拒 %d，超时 %d，确认 %d", s.Sent, s.Rejected, s.TimedOut, s.Confirmed)
	}
	if s.StarvedSends != 0 || s.WorkloadExhausted {
		t.Fatalf("到达率远低于处理能力，不应被确认速度拖住（推迟 %d 次，发完=%v）", s.StarvedSends, s.WorkloadExhausted)
	}
	if s.ConfirmedTPS < 30 || s.ConfirmedTPS > 50 {
		t.Fatalf("确认的吞吐是 %.1f 笔每秒，应当接近到达率 40", s.ConfirmedTPS)
	}
	// 0.2 秒一块：确认时间应当在一个出块间隔上下，不会到 1 秒。
	if s.Latency.N != s.Confirmed || s.Latency.P50 <= 0 || s.Latency.P95 > 1000 || s.Latency.P50 > s.Latency.P95 {
		t.Fatalf("确认时间不合理: %+v", s.Latency)
	}
	if s.LatencySingle.N+s.LatencyDual.N != s.Latency.N || s.LatencyDual.N == 0 || s.LatencySingle.N == 0 {
		t.Fatalf("单签和双签的笔数应加起来等于总数，且都不为 0: %d + %d ≠ %d", s.LatencySingle.N, s.LatencyDual.N, s.Latency.N)
	}
	// 平均签名字节数由双签的占比决定。
	share := float64(s.ConfirmedDual) / float64(s.ConfirmedInWindow)
	want := float64(crypto.MLDSA44SigSize) + float64(crypto.SLHDSASigSize)*share
	if diff := s.AvgSigBytes - want; diff > 0.01 || diff < -0.01 {
		t.Fatalf("平均签名 %.2f 字节，按双签占比 %.3f 应为 %.2f", s.AvgSigBytes, share, want)
	}
	if s.ConfirmedSingle+s.ConfirmedDual != s.ConfirmedInWindow {
		t.Fatal("单签和双签的确认笔数加起来不等于总数")
	}
	// 区块：约 15 个；账本字节数不小于交易字节数；一个验证者的证书每块约 3.4 KB。
	if s.Blocks < 12 || s.Blocks > 17 {
		t.Fatalf("3 秒窗口、0.2 秒一块，应有 15 个左右的区块，实际 %d", s.Blocks)
	}
	if s.LedgerBytes <= s.TxBytes || s.CommitBytes == 0 || s.CommitShare <= 0 || s.CommitShare >= 1 {
		t.Fatalf("区块字节数不合理: 账本 %d，交易 %d，证书 %d", s.LedgerBytes, s.TxBytes, s.CommitBytes)
	}
	// 节点资源：每笔交易至少验一次 ML-DSA-44 签名。指标是在窗口两端另外取的，
	// 和发送不在同一瞬间，边界上的几笔可能算到窗口外，所以留几笔的余量。
	var mldsa, slh uint64
	for _, v := range s.Verify {
		switch v.Alg {
		case crypto.AlgMLDSA44.String():
			mldsa = v.Count
		case crypto.AlgSLHDSA128s.String():
			slh = v.Count
		}
	}
	if mldsa+5 < uint64(s.Sent) || slh == 0 {
		t.Fatalf("验签次数不合理: ML-DSA-44 %d 次，SLH-DSA %d 次，窗口内发出 %d 笔", mldsa, slh, s.Sent)
	}
	if s.CPUCoresMean <= 0 || s.TxVerifyMsPerTx <= 0 {
		t.Fatalf("没有取到节点的 CPU 或验签用量: %+v", s)
	}

	// 原始数据落盘，行数对得上。
	dir := filepath.Join(t.TempDir(), "out")
	if err := res.Save(dir); err != nil {
		t.Fatal(err)
	}
	txRows := readCSV(t, filepath.Join(dir, TxCSV))
	measured := 0
	for _, row := range txRows[1:] {
		if row[8] == "measure" {
			measured++
		}
	}
	if measured != s.Sent {
		t.Fatalf("tx.csv 里窗口内的交易有 %d 行，汇总里是 %d", measured, s.Sent)
	}
	blockRows := readCSV(t, filepath.Join(dir, BlocksCSV))
	inWindow := 0
	for _, row := range blockRows[1:] {
		if row[11] == "1" {
			inWindow++
		}
	}
	if inWindow != s.Blocks {
		t.Fatalf("blocks.csv 里窗口内的区块有 %d 行，汇总里是 %d", inWindow, s.Blocks)
	}
	if rows := readCSV(t, filepath.Join(dir, NodesCSV)); len(rows) != 2 {
		t.Fatalf("nodes.csv 应有 1 个节点，实际 %d 行", len(rows)-1)
	}
	if _, err := os.Stat(filepath.Join(dir, SummaryFile)); err != nil {
		t.Fatal(err)
	}

	// 同一条链不能再跑第二遍。
	if _, err := Run(context.Background(), w, RunConfig{RPC: []string{url}, Rate: 10, Duration: time.Second}); err == nil {
		t.Fatal("链已经执行过这份负载，第二次运行应当被拒绝")
	}
}

// 不限速时发送被确认速度拖住：同时在途的不超过序列条数，没有交易被拒绝。
func TestRunUnlimitedRate(t *testing.T) {
	spec := smallSpec(0, 0)
	spec.Lanes, spec.Txs = 20, 3000
	w := mustGenerate(t, spec)
	url := startNode(t, w, 200*time.Millisecond)
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{url}, Rate: 0, Warmup: 500 * time.Millisecond, Duration: 2 * time.Second, Drain: 5 * time.Second,
		Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &res.Summary
	t.Logf("不限速：窗口内发出 %d 笔，确认 %.1f 笔每秒，交易池最多 %d 笔", s.Sent, s.ConfirmedTPS, s.MaxMempoolTxs)
	if s.Rejected != 0 || s.TimedOut != 0 {
		t.Fatalf("被拒 %d 笔，超时 %d 笔，应当都是 0", s.Rejected, s.TimedOut)
	}
	// 20 条序列、0.2 秒一块：每块最多 20 笔，吞吐在每秒 100 笔以内，且不应远低于它。
	if s.ConfirmedTPS > 105 || s.ConfirmedTPS < 50 {
		t.Fatalf("吞吐 %.1f 笔每秒，20 条序列、0.2 秒一块时应在 50 到 100 之间", s.ConfirmedTPS)
	}
	if s.MaxMempoolTxs > spec.Lanes {
		t.Fatalf("交易池里同时有 %d 笔，超过了序列条数 %d", s.MaxMempoolTxs, spec.Lanes)
	}
}

// 负载和链对不上时，在发出任何交易之前就报错。
func TestRunPreflight(t *testing.T) {
	spec := smallSpec(3650, 0.25)
	w := mustGenerate(t, spec)
	url := startNode(t, w, 200*time.Millisecond)

	otherPolicy := smallSpec(0, 0.25)
	if _, err := Run(context.Background(), mustGenerate(t, otherPolicy), RunConfig{RPC: []string{url}, Duration: time.Second}); err == nil {
		t.Fatal("负载的签名策略与链不一致，应当报错")
	}
	otherSeed := smallSpec(3650, 0.25)
	otherSeed.Seed = 99
	other := mustGenerate(t, otherSeed)
	_, err := Run(context.Background(), other, RunConfig{RPC: []string{url}, Duration: time.Second})
	if err == nil {
		t.Fatal("负载的账户不在创世分配里，应当报错")
	}
	// 八条序列的账户都不在：点出最靠前的那一条，其余的说条数。
	for _, want := range []string{"不在这条链的创世分配里", "序列 0 的账户 " + laneSender(t, other, 0).String(), "另有 7 条序列"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("报错里应当有“%s”，实际 %v", want, err)
		}
	}
}

// laneSender 返回一条序列第一笔交易的发送账户。
func laneSender(t *testing.T, w *Workload, lane int) types.Address {
	t.Helper()
	tx, err := types.DecodeTx(w.Entries[lane].Raw)
	if err != nil {
		t.Fatal(err)
	}
	return tx.Body.Sender
}

// waitFor 等到 cond 成立，最多等 limit 这么久。
func waitFor(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("场景没有搭起来：等了 %s，%s", limit, what)
		}
	}
}

// txStatus 返回一笔交易在节点上的状态，节点还不知道它时返回空。
func txStatus(c *rpc.Client, id codec.Hash) string {
	var info rpc.Tx
	if err := c.Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info); err != nil {
		return ""
	}
	return info.Status
}

// 负载的每条序列都要没用过，不只是第一条。别的序列上已经有它的交易时，发出任何
// 交易之前就报错，并说出是哪条序列的哪个账户。
//
// 以前只看第一条序列的账户，别的序列用过了也照常开始。那笔交易已经确认的，本次
// 运行再提交时等不到它出现在新的区块里，记成超时；还在交易池里的，先于本次运行的
// 提交进了区块，确认时间算出来是负的。
func TestRunRejectsUsedLane(t *testing.T) {
	const lane = 3
	for _, tc := range []struct {
		name     string
		interval time.Duration
		status   string
		want     string
	}{
		// 出块间隔拉长：预检的时候那笔交易还在交易池里，链上的序号没有动。
		{"交易还在交易池里", 5 * time.Second, rpc.TxPending, "序号是 0、待处理序号是 1"},
		{"交易已经确认", 100 * time.Millisecond, rpc.TxConfirmed, "序号是 1、待处理序号是 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := mustGenerate(t, smallSpec(0, 0))
			url := startNode(t, w, tc.interval)
			c := rpc.NewClient(url)
			// 第 1 块出过之后再提交，交易要等下一块。
			waitFor(t, 10*time.Second, "节点没有出第 1 块", func() bool {
				var st rpc.Status
				return c.Call(rpc.MethodStatus, nil, &st) == nil && st.Height >= 1
			})
			var sub rpc.SubmitResult
			if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: w.Entries[lane].Raw}, &sub); err != nil {
				t.Fatal(err)
			}
			waitFor(t, 10*time.Second, "交易没有到“"+tc.status+"”", func() bool { return txStatus(c, sub.TxID) == tc.status })

			sender := laneSender(t, w, lane)
			_, err := Run(context.Background(), w, RunConfig{RPC: []string{url}, Rate: 10, Duration: time.Second, Drain: time.Second, Poll: 10 * time.Millisecond})
			if err == nil {
				t.Fatalf("序列 %d 已经用过，应当在开始前报错", lane)
			}
			for _, want := range []string{"已经用过这份负载", fmt.Sprintf("序列 %d 的账户 %s", lane, sender), tc.want} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("报错里应当有“%s”，实际 %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "另有") {
				t.Fatalf("只有一条序列用过，不应说还有别的，实际 %v", err)
			}
			// 报错之前什么都没有发：别的序列的账户原样没动。
			var acc rpc.Account
			if err := c.Call(rpc.MethodAccount, rpc.AddressParam{Address: laneSender(t, w, 0)}, &acc); err != nil {
				t.Fatal(err)
			}
			if acc.Nonce != 0 || acc.PendingNonce != 0 {
				t.Fatal("报错之前已经发出了交易")
			}
		})
	}
}

// 序列的交易交给哪个节点，预检就问哪个节点：交易池是各节点自己的，一笔交易只在
// 一个节点的池里等着时，别的节点答的待处理序号还是 0。
//
// 场景：两个节点创世相同、互不相连。序列 1 的交易交给节点 1，它的第一笔交易事先
// 只交给了节点 1，还在池里。
func TestRunChecksLaneOnItsOwnNode(t *testing.T) {
	const lane, interval = 1, 5 * time.Second
	w := mustGenerate(t, smallSpec(0, 0))
	gen, cons := testGenesis(t, w, interval)
	urls := []string{startNodeWith(t, gen, cons, interval), startNodeWith(t, gen, cons, interval)}
	c := rpc.NewClient(urls[lane%len(urls)])
	waitFor(t, 10*time.Second, "节点没有出第 1 块", func() bool {
		var st rpc.Status
		return c.Call(rpc.MethodStatus, nil, &st) == nil && st.Height >= 1
	})
	var sub rpc.SubmitResult
	if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: w.Entries[lane].Raw}, &sub); err != nil {
		t.Fatal(err)
	}
	sender := laneSender(t, w, lane)
	var elsewhere rpc.Account
	if err := rpc.NewClient(urls[0]).Call(rpc.MethodAccount, rpc.AddressParam{Address: sender}, &elsewhere); err != nil {
		t.Fatal(err)
	}
	if elsewhere.PendingNonce != 0 {
		t.Fatal("场景没有搭起来：这笔交易应当只在节点 1 的交易池里")
	}

	_, err := Run(context.Background(), w, RunConfig{RPC: urls, DistinctNodes: true, Rate: 10, Duration: time.Second, Drain: time.Second, Poll: 10 * time.Millisecond})
	want := fmt.Sprintf("序列 %d 的账户 %s 序号是 0、待处理序号是 1", lane, sender)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("序列 %d 的交易在它自己的节点上已经有了，应当在开始前报错并说“%s”，实际 %v", lane, want, err)
	}
}

// 创世分配里缺了一条序列的账户，也在开始前报错并点出它。以前只看第一条序列，
// 缺了别的要等那条序列的交易被拒绝才看得出来。
func TestRunRejectsUnregisteredLane(t *testing.T) {
	const lane, interval = 5, 100 * time.Millisecond
	w := mustGenerate(t, smallSpec(0, 0))
	gen, cons := testGenesis(t, w, interval)
	missing := laneSender(t, w, lane)
	kept := gen.Alloc[:0:0]
	for _, a := range gen.Alloc {
		if a.Address != missing {
			kept = append(kept, a)
		}
	}
	if len(kept) != len(gen.Alloc)-1 {
		t.Fatal("场景没有搭起来：创世分配里应当正好有一项是这个账户")
	}
	gen.Alloc = kept
	url := startNodeWith(t, gen, cons, interval)

	_, err := Run(context.Background(), w, RunConfig{RPC: []string{url}, Rate: 10, Duration: time.Second, Drain: time.Second, Poll: 10 * time.Millisecond})
	if err == nil {
		t.Fatalf("序列 %d 的账户不在创世分配里，应当在开始前报错", lane)
	}
	for _, want := range []string{"不在这条链的创世分配里", fmt.Sprintf("序列 %d 的账户 %s 没有登记", lane, missing)} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("报错里应当有“%s”，实际 %v", want, err)
		}
	}
	var acc rpc.Account
	if err := rpc.NewClient(url).Call(rpc.MethodAccount, rpc.AddressParam{Address: laneSender(t, w, 0)}, &acc); err != nil {
		t.Fatal(err)
	}
	if acc.PendingNonce != 0 {
		t.Fatal("报错之前已经发出了交易")
	}
}

// busyAccounts 是放在节点前面的一层转发：前 n 次账户查询答“请求过于频繁”，
// 像一个开着限速的节点。别的请求照常转发。返回它的地址和已经这样答过的次数。
func busyAccounts(t *testing.T, real string, n int64) (string, *atomic.Int64) {
	t.Helper()
	var refused atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var q struct {
			Method string
			ID     json.RawMessage
		}
		_ = json.Unmarshal(data, &q)
		if q.Method == rpc.MethodAccount && refused.Add(1) <= n {
			rw.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"jsonrpc": "2.0", "id": q.ID, "error": rpc.Error{Code: rpc.CodeRateLimited, Message: "请求过于频繁"},
			})
			return
		}
		resp, err := http.Post(real, "application/json", bytes.NewReader(data))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(rw, resp.Body)
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL, &refused
}

// 预检要把每条序列的账户问一遍。开着限速的节点一时答不过来，等一会儿再问，
// 不因此拒绝运行，也不漏掉哪一条。
func TestRunPreflightWaitsOutRateLimit(t *testing.T) {
	spec := smallSpec(0, 0)
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	const busy = 5
	url, refused := busyAccounts(t, real, busy)
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{url}, Rate: 8, Duration: time.Second, Drain: 3 * time.Second, Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("节点只是一时答不过来，预检应当等一会儿再问: %v", err)
	}
	// 每条序列问到一次为止：八条序列，加上被挡回去的五次。
	if got := refused.Load(); got != int64(spec.Lanes)+busy {
		t.Fatalf("账户查询应当是 %d 次（%d 条序列各一次，加上重问的 %d 次），实际 %d 次", spec.Lanes+busy, spec.Lanes, busy, got)
	}
	if s := res.Summary; s.Sent == 0 || s.Confirmed != s.Sent || s.Rejected != 0 {
		t.Fatalf("预检过了之后照常运行：发出 %d，确认 %d，被拒 %d", s.Sent, s.Confirmed, s.Rejected)
	}
}

// 预检同时在问的账户不超过 Workers 个，序列再多也一样。
func TestRunPreflightBoundsConcurrentQueries(t *testing.T) {
	spec := smallSpec(0, 0)
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	const workers = 3
	// 账户查询在转发之前停一下，同时在问的才数得出来。
	var mu sync.Mutex
	inFlight, most := 0, 0
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var q struct{ Method string }
		_ = json.Unmarshal(data, &q)
		if q.Method == rpc.MethodAccount {
			mu.Lock()
			inFlight++
			most = max(most, inFlight)
			mu.Unlock()
			time.Sleep(30 * time.Millisecond)
			defer func() {
				mu.Lock()
				inFlight--
				mu.Unlock()
			}()
		}
		resp, err := http.Post(real, "application/json", bytes.NewReader(data))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(rw, resp.Body)
	}))
	t.Cleanup(proxy.Close)

	if _, err := Run(context.Background(), w, RunConfig{
		RPC: []string{proxy.URL}, Workers: workers, Rate: 8, Duration: 500 * time.Millisecond, Drain: 3 * time.Second, Poll: 10 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if most > workers {
		t.Fatalf("同时在问的账户最多 %d 个，超过了上限 %d", most, workers)
	}
	if most < 2 {
		t.Fatalf("场景没有搭起来：%d 条序列的账户应当是同时问的，实际同时最多 %d 个", spec.Lanes, most)
	}
}

// 预检过了以后，运行当中有别的程序抢先提交了负载里的交易：它在本次运行提交之前
// 就进了区块。这样的交易确认时间算出来是负的，这次运行作废，不留下结果。
//
// 场景：只有一条序列，每两秒发一笔。第 1 笔（签发）确认之后，测试自己把第 2 笔
// （转让）交给节点，它在下一块就确认了；本次运行要到两秒那一刻才提交它。
func TestRunFailsWhenConfirmedBeforeSubmit(t *testing.T) {
	runWithIntruder(t, 2500*time.Millisecond, "确认早于提交")
}

// 同样的场景，窗口在第 2 笔轮到之前就结束了：本次运行没有提交过它，它却在区块里。
func TestRunFailsWhenConfirmedWithoutSubmit(t *testing.T) {
	runWithIntruder(t, 1100*time.Millisecond, "本次运行却没有提交过它")
}

// runWithIntruder 运行 window 这么久，当中有人抢先提交了负载的第 2 笔。运行应当作废，
// 报错里有 want。
func runWithIntruder(t *testing.T, window time.Duration, want string) {
	t.Helper()
	spec := smallSpec(0, 0)
	spec.Lanes, spec.Txs = 1, 6
	w := mustGenerate(t, spec)
	url := startNode(t, w, 100*time.Millisecond)
	c := rpc.NewClient(url)
	first, err := types.DecodeTx(w.Entries[0].Raw)
	if err != nil {
		t.Fatal(err)
	}

	intruded := make(chan string, 1)
	go func() {
		// 等本次运行的第 1 笔确认，再抢在它前面提交第 2 笔，并等到第 2 笔确认。
		for deadline := time.Now().Add(1500 * time.Millisecond); txStatus(c, first.ID()) != rpc.TxConfirmed; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				intruded <- "第 1 笔没有按时确认"
				return
			}
		}
		var sub rpc.SubmitResult
		if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: w.Entries[1].Raw}, &sub); err != nil {
			intruded <- "抢先提交第 2 笔失败: " + err.Error()
			return
		}
		for deadline := time.Now().Add(1500 * time.Millisecond); txStatus(c, sub.TxID) != rpc.TxConfirmed; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				intruded <- "抢先提交的第 2 笔没有按时确认"
				return
			}
		}
		intruded <- ""
	}()

	began := time.Now()
	_, err = Run(context.Background(), w, RunConfig{
		RPC: []string{url}, Rate: 0.5, Duration: window, Drain: 2 * time.Second, Poll: 10 * time.Millisecond,
	})
	if problem := <-intruded; problem != "" {
		t.Fatalf("场景没有搭起来：%s", problem)
	}
	if took := time.Since(began); took < window {
		t.Fatalf("场景没有搭起来：运行只持续了 %s", took.Round(time.Millisecond))
	}
	if err == nil {
		t.Fatal("第 2 笔是别人提交的，这次运行应当作废")
	}
	for _, want := range []string{want, "负载的第 1 笔", "序列 0", "账户 " + first.Body.Sender.String(), "这次运行作废"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("报错里应当有“%s”，实际 %v", want, err)
		}
	}
}

// 链 ID 相同、创世不同的两个节点不是同一条链，发出任何交易之前就报错。
func TestRunRejectsDifferentChains(t *testing.T) {
	w := mustGenerate(t, smallSpec(0, 0))
	urls := []string{startNode(t, w, 80*time.Millisecond), startNode(t, w, 150*time.Millisecond)}
	_, err := Run(context.Background(), w, RunConfig{RPC: urls, DistinctNodes: true, Rate: 1, Duration: time.Second, Drain: time.Second, Poll: 10 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "创世哈希") {
		t.Fatalf("两个节点的创世不同，应当在开始前报错，实际 %v", err)
	}
	var acc rpc.Account
	if err := rpc.NewClient(urls[0]).Call(rpc.MethodAccount, rpc.AddressParam{Address: w.Accounts[0].Address}, &acc); err != nil {
		t.Fatal(err)
	}
	if acc.PendingNonce != 0 {
		t.Fatal("报错之前已经发出了交易")
	}
}

// 同一个节点列两次，也在开始前报错。
func TestRunRejectsDuplicateEndpoint(t *testing.T) {
	w := mustGenerate(t, smallSpec(0, 0))
	url := startNode(t, w, 100*time.Millisecond)
	_, err := Run(context.Background(), w, RunConfig{RPC: []string{url, url + "/"}, Rate: 1, Duration: time.Second})
	if err == nil || !strings.Contains(err.Error(), "地址相同") {
		t.Fatalf("同一个地址列了两次，应当报错，实际 %v", err)
	}
}

// 同一个节点换一个写法再列一次（地址后面多一段路径）：地址的字面比较看不出来。
// 节点没有接入网络时不报告节点 ID，无从确认，所以拒绝运行。
func TestRunRejectsUnidentifiedNodes(t *testing.T) {
	w := mustGenerate(t, smallSpec(0, 0))
	url := startNode(t, w, 100*time.Millisecond)
	_, err := Run(context.Background(), w, RunConfig{RPC: []string{url, url + "/rpc"}, Rate: 1, Duration: time.Second})
	if err == nil || !strings.Contains(err.Error(), "节点 ID") {
		t.Fatalf("同一个节点换了个写法列了两次，应当在开始前报错，实际 %v", err)
	}
	var acc rpc.Account
	if err := rpc.NewClient(url).Call(rpc.MethodAccount, rpc.AddressParam{Address: w.Accounts[0].Address}, &acc); err != nil {
		t.Fatal(err)
	}
	if acc.PendingNonce != 0 {
		t.Fatal("报错之前已经发出了交易")
	}
}

// lostReplies 是放在节点前面的一层转发：提交请求照常交给节点（arrive 为 false 时
// 不交），但答复不传回来。
func lostReplies(t *testing.T, real string, arrive bool) string {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var q struct{ Method string }
		_ = json.Unmarshal(data, &q)
		if q.Method == rpc.MethodSubmit && !arrive {
			return
		}
		resp, err := http.Post(real, "application/json", bytes.NewReader(data))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if q.Method == rpc.MethodSubmit {
			_, _ = io.Copy(io.Discard, resp.Body)
			return
		}
		_, _ = io.Copy(rw, resp.Body)
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL
}

// 提交的答复丢了，交易其实到了节点并且确认了：算确认，不算拒绝，序列照常继续。
func TestRunLostReplyButConfirmed(t *testing.T) {
	spec := smallSpec(0, 0)
	spec.Lanes = 1
	spec.Txs = 6
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{lostReplies(t, real, true)}, Rate: 4, Duration: time.Second, Drain: 3 * time.Second, Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := res.Summary
	if s.Sent < 2 || s.Confirmed != s.Sent || s.Accepted != s.Sent {
		t.Fatalf("发出的 %d 笔都到了节点，应当都算被接受并确认，实际接受 %d、确认 %d", s.Sent, s.Accepted, s.Confirmed)
	}
	if s.Rejected != 0 || s.Unknown != 0 || s.TimedOut != 0 || s.DeadLanes != 0 {
		t.Fatalf("不应当有被拒绝、结果未知、超时或停下的序列：%d、%d、%d、%d", s.Rejected, s.Unknown, s.TimedOut, s.DeadLanes)
	}
	if s.LostReplies != s.Sent {
		t.Fatalf("每一笔的答复都丢了，应当如实记下 %d 次，实际 %d", s.Sent, s.LostReplies)
	}
	if s.Latency.N != s.Sent {
		t.Fatalf("确认了的交易都应当有确认时间，实际 %d 个", s.Latency.N)
	}
	for _, tx := range res.Txs {
		if tx.Error != "" || tx.AckMs >= 0 || tx.Height == 0 {
			t.Fatalf("第 %d 笔：没有答复就没有答复时刻，也不该记成出错: %+v", tx.Seq, tx)
		}
	}
	// 结果里记的高度要和链上的对得上。
	for _, tx := range res.Txs {
		decoded, err := types.DecodeTx(w.Entries[tx.Seq].Raw)
		if err != nil {
			t.Fatal(err)
		}
		var info rpc.Tx
		if err := rpc.NewClient(real).Call(rpc.MethodTx, rpc.TxParam{TxID: decoded.ID()}, &info); err != nil || info.Height != tx.Height {
			t.Fatalf("第 %d 笔在链上的高度是 %d（%v），结果里记的是 %d", tx.Seq, info.Height, err, tx.Height)
		}
	}
}

// 提交的请求根本没到节点：到运行结束也没确认，记为结果未知，不是被拒绝，也不是
// “被接受后超时”。它所在的序列停下。
func TestRunLostRequestIsUnknown(t *testing.T) {
	spec := smallSpec(0, 0)
	spec.Lanes = 2
	spec.Txs = 6
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{lostReplies(t, real, false)}, Rate: 4, Duration: time.Second, Drain: 500 * time.Millisecond, Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := res.Summary
	if s.Sent != 2 || s.Unknown != 2 || s.LostReplies != 2 || s.DeadLanes != 2 {
		t.Fatalf("两条序列各发出一笔就停下，都是结果未知：发出 %d、未知 %d、答复丢失 %d、停下的序列 %d", s.Sent, s.Unknown, s.LostReplies, s.DeadLanes)
	}
	if s.Rejected != 0 || s.Accepted != 0 || s.TimedOut != 0 || s.Confirmed != 0 {
		t.Fatalf("不应当算成被拒绝或者被接受：%d、%d、%d、%d", s.Rejected, s.Accepted, s.TimedOut, s.Confirmed)
	}
}

// frozenStatus 是放在节点前面的一层转发：链状态永远答第一次问到的那一份，
// 看上去像一个停在原地、不再跟进的节点。别的请求照常转发。
func frozenStatus(t *testing.T, real string) string {
	t.Helper()
	var mu sync.Mutex
	var first []byte
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var q struct{ Method string }
		_ = json.Unmarshal(data, &q)
		mu.Lock()
		cached := first
		mu.Unlock()
		if q.Method == rpc.MethodStatus && cached != nil {
			_, _ = rw.Write(cached)
			return
		}
		resp, err := http.Post(real, "application/json", bytes.NewReader(data))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if q.Method == rpc.MethodStatus {
			mu.Lock()
			first = body
			mu.Unlock()
		}
		_, _ = rw.Write(body)
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL
}

// 提交的答复丢了，交易进了区块，可是提交它的那个节点到运行结束也没有跟到那个
// 高度。它和得到了答复的交易一样算：节点收下了，没有等到确认。不算结果未知。
func TestRunLostReplyOnLaggingNode(t *testing.T) {
	spec := smallSpec(0, 0)
	spec.Lanes = 2
	spec.Txs = 6
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	lagging := frozenStatus(t, lostReplies(t, real, true))
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{real, lagging}, DistinctNodes: true, Rate: 4, Duration: time.Second, Drain: 500 * time.Millisecond, Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := res.Summary
	// 两条序列各发出一笔：后一个节点不跟进，区块到不了“所有节点都确认”，序列都在等。
	if s.Sent != 2 || s.LostReplies != 1 {
		t.Fatalf("场景没有搭起来：发出 %d 笔，答复丢失 %d 次", s.Sent, s.LostReplies)
	}
	for _, tx := range res.Txs {
		if tx.Height == 0 {
			t.Fatalf("场景没有搭起来：第 %d 笔没有进区块", tx.Seq)
		}
	}
	if s.Unknown != 0 || s.DeadLanes != 0 {
		t.Fatalf("交易已经在区块里，不是结果未知：未知 %d，停下的序列 %d", s.Unknown, s.DeadLanes)
	}
	if s.Accepted != 2 || s.Confirmed != 1 || s.TimedOut != 1 || s.Rejected != 0 {
		t.Fatalf("应当是接受 2、确认 1、超时 1、拒绝 0，实际 %d、%d、%d、%d", s.Accepted, s.Confirmed, s.TimedOut, s.Rejected)
	}
}

// 一条序列发完了，另一条的提交没有得到答复、交易也一直没有出现：窗口结束时没有
// 哪条序列还能再发，负载其实已经发完，要如实标出来。
func TestRunExhaustedWithStuckLane(t *testing.T) {
	spec := smallSpec(0, 0)
	spec.Lanes = 2
	spec.Txs = 6
	w := mustGenerate(t, spec)
	real := startNode(t, w, 100*time.Millisecond)
	var passed atomic.Int32
	// 同一个节点的另一个入口：经过它的提交到不了节点，别的请求照常。
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		data, _ := io.ReadAll(req.Body)
		var q struct{ Method string }
		_ = json.Unmarshal(data, &q)
		if q.Method == rpc.MethodSubmit {
			passed.Add(1)
			return
		}
		resp, err := http.Post(real, "application/json", bytes.NewReader(data))
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(rw, resp.Body)
	}))
	t.Cleanup(other.Close)
	res, err := Run(context.Background(), w, RunConfig{
		RPC: []string{real, other.URL}, DistinctNodes: true, Duration: 2 * time.Second, Drain: 300 * time.Millisecond, Poll: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := res.Summary
	if passed.Load() != 1 || s.Sent != 4 || s.Confirmed != 3 || s.Unknown != 1 || s.LostReplies != 1 || s.DeadLanes != 1 {
		t.Fatalf("场景没有搭起来：一条序列应当发完 3 笔并确认，另一条发出 1 笔后停下。实际发出 %d、确认 %d、未知 %d、答复丢失 %d、停下 %d",
			s.Sent, s.Confirmed, s.Unknown, s.LostReplies, s.DeadLanes)
	}
	if !s.WorkloadExhausted {
		t.Fatal("没有哪条序列还能再发，应当标出负载已经发完")
	}
}

// 创世相同、但各出各的块的两个节点：运行中发现同一高度上区块不同，这次运行作废。
func TestRunDetectsDivergedNodes(t *testing.T) {
	spec := smallSpec(0, 0)
	w := mustGenerate(t, spec)
	const interval = 100 * time.Millisecond
	gen, cons := testGenesis(t, w, interval)
	// 两个节点用同一把验证者密钥、互不相连，各自出块：创世哈希相同，区块不同。
	urls := []string{startNodeWith(t, gen, cons, interval), startNodeWith(t, gen, cons, interval)}
	var st [2]rpc.Status
	for i, url := range urls {
		if err := rpc.NewClient(url).Call(rpc.MethodStatus, nil, &st[i]); err != nil {
			t.Fatal(err)
		}
	}
	if st[0].GenesisHash != st[1].GenesisHash {
		t.Fatal("场景没有搭起来：两个节点的创世应当相同")
	}
	_, err := Run(context.Background(), w, RunConfig{RPC: urls, DistinctNodes: true, Rate: 5, Duration: time.Second, Drain: time.Second, Poll: 10 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "不在同一条链上") {
		t.Fatalf("两个节点各出各的块，这次运行应当作废，实际 %v", err)
	}
}

// 汇总文件最后写。明细没写成时不留下汇总，也不留下上一次的汇总。
func TestSaveWritesSummaryLast(t *testing.T) {
	w := mustGenerate(t, smallSpec(0, 0))
	url := startNode(t, w, 100*time.Millisecond)
	res, err := Run(context.Background(), w, RunConfig{RPC: []string{url}, Rate: 5, Duration: time.Second, Drain: 2 * time.Second, Poll: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := res.Save(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{SummaryFile, TxCSV, BlocksCSV, NodesCSV} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("保存之后缺少 %s", name)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if len(left) != 0 {
		t.Fatalf("留下了临时文件 %v", left)
	}
	// 让节点明细写不进去：同名的位置上放一个目录。
	if err := os.Remove(filepath.Join(dir, NodesCSV)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, NodesCSV), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := res.Save(dir); err == nil {
		t.Fatal("明细写不进去，保存应当失败")
	}
	if _, err := os.Stat(filepath.Join(dir, SummaryFile)); !os.IsNotExist(err) {
		t.Fatal("明细没有写全，却留下了汇总文件：续跑时会把这次运行当成已完成")
	}
}
