package faucet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/crypto"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

const amount = 10 * types.UnitsPerRWC

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// env 是一条内存里的单验证者链，外面套着真的 JSON-RPC 服务，加上一个发放账户。
type env struct {
	t        *testing.T
	c        *chain.Chain
	operator types.Address
	cons     *crypto.Signer
	client   *rpc.Client
	account  *wallet.Account
	blockMs  int64
	ledger   string

	mu  sync.Mutex
	now time.Time
}

func newEnv(t *testing.T, balance uint64, registered bool) *env {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	acc := derive(t, "faucet")
	alloc := types.GenesisAccount{Address: acc.Address, Balance: balance}
	if registered {
		alloc.Keys = &acc.Keys
	}
	op := addr(1 << 20)
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c, err := chain.Open(st, &types.Genesis{
		ChainID: "rwa-faucet-test", TimeMs: 1_000, Params: types.DefaultParams(),
		Validators: []types.Validator{{Operator: op, ConsensusPub: cons.Public(), Power: 1}},
		Alloc:      []types.GenesisAccount{alloc},
	}, chain.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rpc.NewServer(c, 0, nil))
	t.Cleanup(srv.Close)
	return &env{
		t: t, c: c, operator: op, cons: cons, client: rpc.NewClient(srv.URL), account: acc, blockMs: 2_000,
		ledger: filepath.Join(t.TempDir(), "claims.jsonl"),
		now:    time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC),
	}
}

func derive(t *testing.T, name string) *wallet.Account {
	t.Helper()
	a, err := wallet.DeriveAccount(name, []byte("faucet-test/"+name))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// addr 造一个没有私钥的地址。收款方不需要登记。
func addr(i int) types.Address {
	a, err := types.ParseAddress(fmt.Sprintf("%096x", i+1))
	if err != nil {
		panic(err)
	}
	return a
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func (e *env) open(change func(*Config)) *Faucet {
	e.t.Helper()
	cfg := Config{
		Node: e.client, Account: e.account, Amount: amount, LedgerPath: e.ledger,
		Limits: Limits{PerIP: 10, Total: 200 * amount}, Log: quiet, Now: e.clock,
	}
	if change != nil {
		change(&cfg)
	}
	f, err := New(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { f.Close() })
	return f
}

func (e *env) mine() {
	e.t.Helper()
	e.blockMs += 2_000
	b, err := e.c.BuildBlock(e.operator, e.blockMs)
	if err != nil {
		e.t.Fatal(err)
	}
	cm, err := types.SignCommit("rwa-faucet-test", b.Header.Height, 0, b.Header.ID(), map[types.Address]*crypto.Signer{e.operator: e.cons})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.c.CommitBlock(b, cm); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) balance(a types.Address) uint64 {
	e.t.Helper()
	var acc rpc.Account
	if err := e.client.Call(rpc.MethodAccount, rpc.AddressParam{Address: a}, &acc); err != nil {
		e.t.Fatal(err)
	}
	return acc.Balance
}

// want 检查领取的结果。code 为空表示应该成功。
func want(t *testing.T, err error, code string, retryAt time.Time) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatalf("应该领到，得到 %v", err)
		}
		return
	}
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("应该是 %s，得到 %v", code, err)
	}
	if !e.RetryAt.Equal(retryAt) {
		t.Fatalf("%s 的重试时间应为 %v，得到 %v", code, retryAt, e.RetryAt)
	}
}

func claim(f *Faucet, to types.Address, source string) error {
	_, err := f.Claim(context.Background(), to, source)
	return err
}

// 同时来的领取都要到账，Nonce 不能重复。
func TestClaimsArrive(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	var wg sync.WaitGroup
	errs := make([]error, 12)
	for i := range errs {
		wg.Go(func() { errs[i] = claim(f, addr(i), fmt.Sprintf("10.0.0.%d", i)) })
	}
	wg.Wait()
	e.mine()
	for i, err := range errs {
		want(t, err, "", time.Time{})
		if got := e.balance(addr(i)); got != amount {
			t.Errorf("第 %d 个地址余额是 %s", i, types.FormatAmount(got))
		}
	}
	info, err := f.Info()
	if err != nil || !info.Available || info.Amount != amount || info.Balance != e.balance(e.account.Address) {
		t.Errorf("info 不对: %+v %v", info, err)
	}
}

func TestLimits(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(func(c *Config) { c.Limits = Limits{PerIP: 2, Total: 4 * amount} })
	start := e.clock()
	none := time.Time{}

	want(t, claim(f, addr(1), "A"), "", none)
	want(t, claim(f, addr(1), "B"), "address_limited", start.Add(Window))
	e.advance(time.Hour)
	want(t, claim(f, addr(2), "A"), "", none)
	want(t, claim(f, addr(3), "A"), "ip_limited", start.Add(Window))
	e.advance(time.Hour)
	want(t, claim(f, addr(3), "B"), "", none)
	want(t, claim(f, addr(4), "C"), "", none)
	want(t, claim(f, addr(5), "D"), "daily_limited", start.Add(Window))

	// 重启之后限额还在。写到一半的行不妨碍启动。
	f.Close()
	half, err := os.OpenFile(e.ledger, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(half, `{"time_ms":17`)
	half.Close()
	f = e.open(func(c *Config) { c.Limits = Limits{PerIP: 2, Total: 4 * amount} })
	want(t, claim(f, addr(1), "D"), "address_limited", start.Add(Window))
	want(t, claim(f, addr(5), "A"), "ip_limited", start.Add(Window))
	want(t, claim(f, addr(5), "D"), "daily_limited", start.Add(Window))

	// 第一笔过期后空出一个名额，只够一个人领。
	e.advance(start.Add(Window).Sub(e.clock()))
	want(t, claim(f, addr(5), "A"), "", none)
	want(t, claim(f, addr(6), "A"), "ip_limited", start.Add(time.Hour+Window))
	want(t, claim(f, addr(6), "D"), "daily_limited", start.Add(time.Hour+Window))

	// 过期的记录在下次启动时从文件里去掉。
	f.Close()
	e.open(nil)
	data, err := os.ReadFile(e.ledger)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(data), "\n"); lines != 4 || strings.Contains(string(data), addr(1).String()) {
		t.Errorf("文件里应剩 4 条记录，得到 %d 条:\n%s", lines, data)
	}
}

// 同一份领取记录同时只能有一个服务在用。第二个打不开，也不能动到文件：
// 打开时会把文件换成新的，先打开的那个之后记下的领取就都丢了。
func TestLedgerIsExclusive(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})

	if other, err := New(f.cfg); err == nil {
		other.Close()
		t.Fatal("领取记录正在用，第二个服务不应打得开")
	} else if !strings.Contains(err.Error(), "另一个发放服务") {
		t.Errorf("报错应说明记录被另一个服务占着，得到: %v", err)
	}
	// 第一个服务照常记账，重启后都在。
	want(t, claim(f, addr(2), "A"), "", time.Time{})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// 关闭之后锁就放开了。
	f = e.open(nil)
	if len(f.ledger.recs) != 2 {
		t.Errorf("重启后应有 2 条记录，得到 %d 条", len(f.ledger.recs))
	}
	want(t, claim(f, addr(2), "B"), "address_limited", e.clock().Add(Window))
	if _, err := os.Stat(e.ledger + lockSuffix); err != nil {
		t.Errorf("锁文件应留在领取记录旁边: %v", err)
	}
}

// 领取记录读不出来时打开失败，锁也要放开：把文件修好就能再打开，不用等谁退出。
func TestLedgerLockReleasedWhenOpenFails(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	if err := os.Mkdir(e.ledger, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := e.open(func(c *Config) { c.LedgerPath = filepath.Join(t.TempDir(), "other.jsonl") }).cfg
	cfg.LedgerPath = e.ledger
	if f, err := New(cfg); err == nil {
		f.Close()
		t.Fatal("领取记录是个目录，不应打得开")
	}
	if err := os.Remove(e.ledger); err != nil {
		t.Fatal(err)
	}
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})
}

func TestHasBalance(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	e.mine()
	e.advance(Window)
	want(t, claim(f, addr(1), "A"), "has_balance", time.Time{})
	want(t, claim(f, e.account.Address, "A"), "has_balance", time.Time{})
}

func TestOutOfFunds(t *testing.T) {
	// 余额够发一次，但不够手续费。
	e := newEnv(t, amount+1, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "out_of_funds", time.Time{})
	if info, err := f.Info(); err != nil || info.Available {
		t.Errorf("余额不够时不应显示可以领取: %+v %v", info, err)
	}
	// 没发出去的不占名额。
	want(t, claim(f, addr(1), "A"), "out_of_funds", time.Time{})
}

// 交易池里排着的转账还没从余额里扣掉，判断余额时要算上：余额只够两笔时第三笔不受理，
// 而不是受理了、到打包时才因为余额不足被移出。
func TestQueuedTransfersCountAgainstBalance(t *testing.T) {
	e := newEnv(t, 25*types.UnitsPerRWC, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	if info, err := f.Info(); err != nil || !info.Available {
		t.Errorf("还够再发一次: %+v %v", info, err)
	}
	want(t, claim(f, addr(2), "A"), "", time.Time{})
	want(t, claim(f, addr(3), "A"), "out_of_funds", time.Time{})
	e.advance(infoTTL)
	if info, err := f.Info(); err != nil || info.Available {
		t.Errorf("排着的两笔已经把余额用完，不应显示可以领取: %+v %v", info, err)
	}
	if n, _ := e.c.Pool().Stats(); n != 2 || len(f.ledger.recs) != 2 {
		t.Errorf("交易池里有 %d 笔，记了 %d 次领取，都应为 2", n, len(f.ledger.recs))
	}
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(2)) != amount || e.balance(addr(3)) != 0 {
		t.Error("受理的两笔都应到账，没受理的不应到账")
	}
	// 没受理的不占名额：余额补上之后可以再领。这里余额没有补，仍是不足。
	want(t, claim(f, addr(3), "A"), "out_of_funds", time.Time{})
}

// 同一个区块里最多排 64 笔，排满后要等下一个区块。
func TestPoolFull(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(func(c *Config) { c.Limits.PerIP = 100 })
	for i := range 64 {
		want(t, claim(f, addr(i), "A"), "", time.Time{})
	}
	want(t, claim(f, addr(64), "A"), "busy", time.Time{})
	e.mine()
	want(t, claim(f, addr(64), "A"), "", time.Time{})
}

// hookNode 在每次调用前后插一脚，模拟撞 Nonce 和断线。
type hookNode struct {
	Node
	before func(method string) error
	after  func(method string) error
}

func (h *hookNode) Call(method string, params, result any) error {
	if h.before != nil {
		if err := h.before(method); err != nil {
			return err
		}
	}
	if err := h.Node.Call(method, params, result); err != nil || h.after == nil {
		return err
	}
	return h.after(method)
}

// 服务器上有人同时用这个账户手工转账，抢走了 Nonce。不知道他转了多少，说不准余额还
// 够不够，等他那一笔进了区块再发。
func TestNonceRace(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	params := types.DefaultParams()
	raced := false
	hook := &hookNode{Node: e.client, before: func(method string) error {
		if method == rpc.MethodSubmit && !raced {
			raced = true
			tx, err := e.account.Pay("rwa-faucet-test", 0, addr(99), amount, wallet.FeeInputs{BaseFee: params.BaseFee})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.c.SubmitTx(tx.Raw()); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}}
	f := e.open(func(c *Config) { c.Node = hook })
	want(t, claim(f, addr(1), "A"), "busy", time.Time{})
	if info, err := f.Info(); err != nil || info.Available {
		t.Errorf("说不准余额够不够时不应显示可以领取: %+v %v", info, err)
	}
	e.mine()
	e.advance(infoTTL)
	if info, err := f.Info(); err != nil || !info.Available {
		t.Errorf("手工的那一笔进了区块，应当又可以领取: %+v %v", info, err)
	}
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(99)) != amount {
		t.Error("两笔转账都应到账")
	}
}

func TestNodeUnreachable(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	down := errors.New("connection refused")
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })

	hook.before = func(string) error { return down }
	want(t, claim(f, addr(1), "A"), "node_unreachable", time.Time{})
	if _, err := f.Info(); err == nil {
		t.Error("节点断开时 info 应报错")
	}

	// 交易已经进了节点，但答复丢了：查到交易就算成功，不会再发一次。
	hook.before = nil
	hook.after = func(method string) error {
		if method == rpc.MethodSubmit {
			return down
		}
		return nil
	}
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	want(t, claim(f, addr(1), "A"), "address_limited", e.clock().Add(Window))

	// 交易没有进节点：报错，也不占名额。
	hook.after = nil
	hook.before = refuse
	want(t, claim(f, addr(2), "A"), "node_unreachable", time.Time{})
	hook.before = nil
	want(t, claim(f, addr(2), "A"), "", time.Time{})
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(2)) != amount {
		t.Error("两个地址都应正好收到一次")
	}
}

// refuse 让交易到不了节点。
func refuse(method string) error {
	if method == rpc.MethodSubmit {
		return errors.New("connection refused")
	}
	return nil
}

// lost 让提交和查询交易都在节点处理完之后丢掉答复。
func lost(method string) error {
	if method == rpc.MethodSubmit || method == rpc.MethodTx {
		return errors.New("connection reset")
	}
	return nil
}

func pending(e *env) int {
	n, _ := e.c.Pool().Stats()
	return n
}

// 提交和随后的查询都没等到答复，节点收到没有说不准。同一个地址再来时重交同一笔，
// 不用新的 Nonce 另发一笔。
func TestUnansweredSubmitIsResumed(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	none := time.Time{}

	// 交易其实进了节点。还没出块，领取人就重试了。
	hook.after = lost
	want(t, claim(f, addr(1), "A"), "node_unreachable", none)
	if pending(e) != 1 || len(f.ledger.recs) != 0 {
		t.Fatalf("交易池里应有 1 笔、还没有记账，实际 %d 笔、%d 条", pending(e), len(f.ledger.recs))
	}
	hook.after = nil
	id, err := f.Claim(context.Background(), addr(1), "B")
	want(t, err, "", none)
	if pending(e) != 1 {
		t.Fatalf("重试后交易池里有 %d 笔，应当还是原来那 1 笔", pending(e))
	}
	if info, err := e.c.Tx(id); err != nil || info.Tx.Pay().To != addr(1) {
		t.Errorf("返回的应是原来那笔转账: %v", err)
	}
	// 记的是头一次来的那个来源。
	if len(f.ledger.recs) != 1 || f.ledger.recs[0].Source != "A" || f.ledger.recs[0].TxID != id {
		t.Errorf("领取记录不对: %+v", f.ledger.recs)
	}
	want(t, claim(f, addr(1), "A"), "address_limited", e.clock().Add(Window))
	e.mine()
	if got := e.balance(addr(1)); got != amount {
		t.Errorf("应正好收到一次，余额是 %s", types.FormatAmount(got))
	}

	// 重试之前已经出块：币到了，这次领取也要补记上，不能回答“余额还够用”了事。
	hook.after = lost
	want(t, claim(f, addr(2), "A"), "node_unreachable", none)
	hook.after = nil
	e.mine()
	want(t, claim(f, addr(2), "A"), "", none)
	want(t, claim(f, addr(2), "A"), "address_limited", e.clock().Add(Window))
	if pending(e) != 0 || e.balance(addr(2)) != amount || len(f.ledger.recs) != 2 {
		t.Errorf("已上链的那笔应补记一条、不再发: 交易池 %d 笔，余额 %s，记录 %d 条",
			pending(e), types.FormatAmount(e.balance(addr(2))), len(f.ledger.recs))
	}
	if len(f.unsettled) != 0 {
		t.Errorf("弄清楚了的转账不应再记着: %d 笔", len(f.unsettled))
	}
}

// 旧版本的节点对重复提交一律报错，不管那笔交易是在交易池里还是已经上链。
// 这时要去查那笔交易，查得到就是发出去了，不能当成节点不收。
func TestUnansweredSubmitResumedOnNodeRejectingDuplicates(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	none := time.Time{}
	// 第一次提交照常进节点、答复丢失；之后的提交都当作重复的拒绝掉。
	first := true
	old := func(method string) error {
		if method == rpc.MethodSubmit && !first {
			return &rpc.Error{Code: rpc.CodeTxRejected, Message: "交易已在交易池中"}
		}
		return nil
	}
	lostOnce := func(method string) error {
		if first && (method == rpc.MethodSubmit || method == rpc.MethodTx) {
			first = method != rpc.MethodTx
			return errors.New("connection reset")
		}
		return nil
	}

	// 还在交易池里。
	hook.before, hook.after = old, lostOnce
	want(t, claim(f, addr(1), "A"), "node_unreachable", none)
	want(t, claim(f, addr(1), "A"), "", none)
	if pending(e) != 1 || len(f.ledger.recs) != 1 {
		t.Fatalf("交易池里应当还是原来那 1 笔、记 1 条，实际 %d 笔、%d 条", pending(e), len(f.ledger.recs))
	}
	e.mine()

	// 已经上链。
	first = true
	want(t, claim(f, addr(2), "A"), "node_unreachable", none)
	e.mine()
	want(t, claim(f, addr(2), "A"), "", none)
	want(t, claim(f, addr(2), "A"), "address_limited", e.clock().Add(Window))
	if pending(e) != 0 || e.balance(addr(1)) != amount || e.balance(addr(2)) != amount || len(f.ledger.recs) != 2 {
		t.Errorf("两个地址都应正好收到一次、各记一条: 交易池 %d 笔，%s、%s，记录 %d 条", pending(e),
			types.FormatAmount(e.balance(addr(1))), types.FormatAmount(e.balance(addr(2))), len(f.ledger.recs))
	}
}

// 没等到答复的那笔其实没进节点，它的 Nonce 随后被别人的领取用掉了。
// 那一笔还排着的时候说不准，不另发；上链之后原来那笔作废，才另发一笔。
func TestUnansweredSubmitWhoseNonceWasTaken(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	none := time.Time{}

	hook.before = refuse
	want(t, claim(f, addr(1), "A"), "node_unreachable", none)
	hook.before = nil
	want(t, claim(f, addr(2), "A"), "", none)
	want(t, claim(f, addr(1), "A"), "busy", none)
	if pending(e) != 1 {
		t.Fatalf("交易池里有 %d 笔，应当只有第二个地址的那 1 笔", pending(e))
	}
	e.mine()
	want(t, claim(f, addr(1), "A"), "", none)
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(2)) != amount || len(f.ledger.recs) != 2 {
		t.Errorf("两个地址都应正好收到一次: %s、%s，记录 %d 条",
			types.FormatAmount(e.balance(addr(1))), types.FormatAmount(e.balance(addr(2))), len(f.ledger.recs))
	}
}

// 一笔转账一个周期过去还是弄不清，就不再让它挡着这个地址。
func TestUnansweredSubmitGivenUpAfterWindow(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	none := time.Time{}

	hook.before = refuse
	want(t, claim(f, addr(1), "A"), "node_unreachable", none)
	hook.before = nil
	// 第二个地址的转账占着同一个 Nonce，链一直不出块。
	want(t, claim(f, addr(2), "A"), "", none)
	e.advance(Window - time.Second)
	want(t, claim(f, addr(1), "A"), "busy", none)
	e.advance(time.Second)
	want(t, claim(f, addr(1), "A"), "", none)
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(2)) != amount {
		t.Error("两个地址都应正好收到一次")
	}
}

// 记着的转账有上限。满了就先弄清最早的一笔，弄不清就不发新的：发了又没等到答复、却
// 记不下来的话，那个地址重试时会另发一笔。过了一个周期的不再占着位置。
func TestUnansweredSubmitsAreBounded(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	none := time.Time{}
	hook.before = refuse
	want(t, claim(f, addr(0), "A"), "node_unreachable", none)
	first := f.unsettled[addr(0)]
	for i := 1; i < maxUnsettled; i++ {
		f.unsettled[addr(i)] = unsettled{tx: first.tx, source: "A", at: first.at.Add(time.Second)}
	}
	next := addr(maxUnsettled)
	want(t, claim(f, next, "A"), "busy", none)
	if _, kept := f.unsettled[next]; kept || len(f.unsettled) != maxUnsettled {
		t.Errorf("满了之后不应再发: 记着 %d 笔", len(f.unsettled))
	}

	// 节点恢复了：最早的一笔发得出去，让出一个位置。
	hook.before = nil
	want(t, claim(f, next, "A"), "", none)
	if _, kept := f.unsettled[addr(0)]; kept || len(f.unsettled) != maxUnsettled-1 || pending(e) != 2 {
		t.Errorf("最早的一笔应已弄清: 记着 %d 笔，交易池里 %d 笔", len(f.unsettled), pending(e))
	}

	f.unsettled[addr(0)] = first
	e.advance(Window + time.Second)
	want(t, claim(f, addr(maxUnsettled+1), "A"), "", none)
	if len(f.unsettled) != 0 {
		t.Errorf("过了一个周期的应被清掉，实际还有 %d 笔", len(f.unsettled))
	}
}

// 转账交出去之后没等到答复，这时发放服务重启了，节点没有。那一笔可能还在交易池里，
// 或者已经上链：同一个地址再来时接着处理它，不另发一笔，即使改过每次发放的数量。
func TestUnansweredSubmitSurvivesRestart(t *testing.T) {
	none := time.Time{}
	for name, tc := range map[string]struct {
		lost  bool // 交易到了节点，答复丢了；否则没有到节点
		mined bool
	}{
		"还在交易池里": {lost: true},
		"已经上链":   {lost: true, mined: true},
		"没有到节点":  {},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 1000*types.UnitsPerRWC, true)
			hook := &hookNode{Node: e.client}
			if tc.lost {
				hook.after = lost
			} else {
				hook.before = refuse
			}
			f := e.open(func(c *Config) { c.Node = hook })
			want(t, claim(f, addr(1), "A"), "node_unreachable", none)
			id := f.unsettled[addr(1)].tx.ID()
			if tc.mined {
				e.mine()
			}
			// 重启两次：头一次什么也没发生，记着的那一笔也不能丢。
			f.Close()
			e.open(nil).Close()
			g := e.open(func(c *Config) { c.Amount = amount / 2 })
			got, err := g.Claim(context.Background(), addr(1), "B")
			want(t, err, "", none)
			if got != id {
				t.Errorf("应当接着处理原来那一笔 %s，实际是 %s", id.Short(), got.Short())
			}
			if len(g.ledger.recs) != 1 || g.ledger.recs[0].Amount != amount || g.ledger.recs[0].Source != "A" {
				t.Errorf("补记的应是那一笔当时的数量和来源: %+v", g.ledger.recs)
			}
			e.mine()
			if got := e.balance(addr(1)); got != amount {
				t.Errorf("应正好收到一次，余额是 %s", types.FormatAmount(got))
			}
			// 有了结果的不再记着。
			g.Close()
			h := e.open(nil)
			if len(h.unsettled) != 0 || len(h.ledger.recs) != 1 {
				t.Errorf("再重启之后应当只有 1 条领取: 记着 %d 笔，%d 条", len(h.unsettled), len(h.ledger.recs))
			}
			want(t, claim(h, addr(1), "A"), "address_limited", e.clock().Add(Window))
		})
	}
}

// 节点拒绝了的转账没有发出去，重启之后不再管它。
func TestRejectedSubmitNotResumedAfterRestart(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	reject := &hookNode{Node: e.client, before: func(method string) error {
		if method == rpc.MethodSubmit {
			return &rpc.Error{Code: rpc.CodeTxRejected, Message: "交易池已满"}
		}
		return nil
	}}
	f := e.open(func(c *Config) { c.Node = reject })
	want(t, claim(f, addr(1), "A"), "busy", time.Time{})
	f.Close()
	if g := e.open(nil); len(g.unsettled) != 0 || len(g.ledger.recs) != 0 {
		t.Errorf("被拒绝的转账重启后不应还记着: %d 笔，%d 条", len(g.unsettled), len(g.ledger.recs))
	}
}

// 领取记录写不进去就不发：发了的话，重启之后没有人知道发过。
func TestNoTransferWithoutRecord(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	hook := &hookNode{Node: e.client}
	f := e.open(func(c *Config) { c.Node = hook })
	good := f.ledger.file
	broken, err := os.Open(e.ledger) // 只读的，写不进去
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	f.ledger.file = broken
	want(t, claim(f, addr(1), "A"), "busy", time.Time{})
	if pending(e) != 0 || len(f.unsettled) != 0 {
		t.Fatalf("没有记下来的转账不应发出: 交易池 %d 笔", pending(e))
	}
	// 恢复之后照常，而且上一次可能留下的半行不影响后面的。
	f.ledger.file = good
	if _, err := good.WriteString(`{"time_ms":17`); err != nil {
		t.Fatal(err)
	}
	hook.after = lost
	want(t, claim(f, addr(1), "A"), "node_unreachable", time.Time{})
	f.Close()
	if g := e.open(nil); len(g.unsettled) != 1 {
		t.Errorf("半行后面的那一行应当读得出来，实际记着 %d 笔", len(g.unsettled))
	}
}

// 给同一个地址发新的一笔，说明前一笔已经有了结果，即使那个结果当时没写进文件。
func TestLaterTransferSupersedesOpen(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	sent := f.ledger.recs[0]
	other, err := e.account.Pay("rwa-faucet-test", 1, addr(1), amount, wallet.FeeInputs{BaseFee: types.DefaultParams().BaseFee})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	// 文件里先是一笔不知道结果的，然后才是发出的那一笔。
	var lines []byte
	for _, r := range []record{f.entry(stateSending, "A", other), sent} {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(append(lines, data...), '\n')
	}
	if err := os.WriteFile(e.ledger, lines, 0o600); err != nil {
		t.Fatal(err)
	}
	if g := e.open(nil); len(g.unsettled) != 0 || len(g.ledger.recs) != 1 {
		t.Errorf("前一笔不应再记着: %d 笔，%d 条", len(g.unsettled), len(g.ledger.recs))
	}
}

// 测试链重建过、领取记录还是旧的：旧链上的转账永远不会再上链，不挡着这个地址。
func TestOpenTransferFromAnotherChain(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	old, err := e.account.Pay("rwa-faucet-before", 7, addr(1), amount, wallet.FeeInputs{BaseFee: types.DefaultParams().BaseFee})
	if err != nil {
		t.Fatal(err)
	}
	f.unsettled[addr(1)] = unsettled{tx: old, source: "A", at: e.clock()}
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	e.mine()
	if got := e.balance(addr(1)); got != amount {
		t.Errorf("应当在这条链上收到一次，余额是 %s", types.FormatAmount(got))
	}
}

// 重启时改小了每次发放的数量：交易池里排着的还是按原来的数目算，余额不够就不受理。
func TestQueuedAmountsSurviveRestart(t *testing.T) {
	e := newEnv(t, 22*types.UnitsPerRWC, true)
	f := e.open(func(c *Config) { c.Amount = 15 * types.UnitsPerRWC })
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	f.Close()
	g := e.open(nil)
	if info, err := g.Info(); err != nil || info.Available {
		t.Errorf("排着的 15 RWC 上链之后只剩不到 7 RWC，不应显示可以领取: %+v %v", info, err)
	}
	want(t, claim(g, addr(2), "B"), "out_of_funds", time.Time{})

	// 以前写的记录里没有序号和手续费：不知道排着的是多少，等它进了区块再说。
	g.Close()
	old := g.ledger.recs[0]
	old.From, old.Nonce, old.Fee = nil, 0, 0
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ledger, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	h := e.open(func(c *Config) { c.Amount = types.UnitsPerRWC })
	want(t, claim(h, addr(2), "B"), "busy", time.Time{})
	want(t, claim(h, addr(1), "A"), "address_limited", e.clock().Add(Window))
	e.mine()
	want(t, claim(h, addr(2), "B"), "", time.Time{})
	e.mine()
	if a, b := e.balance(addr(1)), e.balance(addr(2)); a != 15*types.UnitsPerRWC || b != types.UnitsPerRWC {
		t.Errorf("受理的都应到账: %s、%s", types.FormatAmount(a), types.FormatAmount(b))
	}
}

// 没用的行多了，文件在运行中就重写一遍，不会一直长下去。
func TestLedgerCompacts(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "", time.Time{})
	tx, err := e.account.Pay("rwa-faucet-test", 1, addr(2), amount, wallet.FeeInputs{BaseFee: types.DefaultParams().BaseFee})
	if err != nil {
		t.Fatal(err)
	}
	f.ledger.lines = staleLines // 省得真写这么多行
	for _, state := range []string{stateSending, stateVoid, stateSending} {
		if err := f.ledger.note(f.entry(state, "A", tx)); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	data, err := os.ReadFile(e.ledger)
	if err != nil {
		t.Fatal(err)
	}
	// 重写后剩 2 行有用的，之后又写了 1 行。
	if n := bytes.Count(data, []byte("\n")); n > 3 {
		t.Errorf("文件里有 %d 行，应当重写过", n)
	}
	if g := e.open(nil); len(g.ledger.recs) != 1 || g.unsettled[addr(2)].tx.ID() != tx.ID() {
		t.Errorf("重写之后记录应当还在: %d 条，记着 %d 笔", len(g.ledger.recs), len(g.unsettled))
	}
}

func TestBusy(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(nil)
	f.turn <- struct{}{} // 有人占着位置不放。
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := range maxWaiting {
		wg.Go(func() { _, _ = f.Claim(ctx, addr(i), "A") })
	}
	for f.waiting.Load() < maxWaiting {
		time.Sleep(time.Millisecond)
	}
	want(t, claim(f, addr(50), "A"), "busy", time.Time{})
	cancel()
	wg.Wait()
	<-f.turn
	want(t, claim(f, addr(50), "A"), "", time.Time{})
}

func TestRegister(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, false)
	f := e.open(nil)
	want(t, claim(f, addr(1), "A"), "busy", time.Time{})
	done := make(chan error, 1)
	go func() { done <- f.EnsureRegistered(context.Background(), time.Millisecond) }()
	for {
		var st rpc.Status
		if err := e.client.Call(rpc.MethodStatus, nil, &st); err != nil {
			t.Fatal(err)
		}
		if st.MempoolTxs > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	e.mine()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want(t, claim(f, addr(1), "A"), "", time.Time{})
}

func TestHTTP(t *testing.T) {
	e := newEnv(t, 1000*types.UnitsPerRWC, true)
	f := e.open(func(c *Config) { c.Limits.PerIP = 1 })
	h := f.Handler(HTTPOptions{CORSOrigins: []string{"https://www.eondeed.com"}, TrustProxy: true})
	do := func(method, path, contentType, body, ip string) (int, http.Header, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Origin", "https://www.eondeed.com")
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		r.Header.Set("X-Forwarded-For", ip)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("%s %s 的响应无法解析: %v", method, path, err)
			}
		}
		return w.Code, w.Header(), out
	}
	const claimPath, js = "/faucet/v1/claim", "application/json"
	body := func(i int) string { return `{"address":"` + addr(i).String() + `"}` }
	code := func(out map[string]any) any {
		e, _ := out["error"].(map[string]any)
		return e["code"]
	}

	status, head, out := do("GET", "/faucet/v1/info", "", "", "1.1.1.1")
	if status != 200 || out["amount"] != "10000000" || out["balance"] != "1000000000" || out["available"] != true ||
		head.Get("Access-Control-Allow-Origin") != "https://www.eondeed.com" {
		t.Errorf("info 得到 %d %v %v", status, head, out)
	}
	if status, head, _ = do("OPTIONS", claimPath, "", "", "1.1.1.1"); status != 204 || !strings.Contains(head.Get("Access-Control-Allow-Methods"), "POST") {
		t.Errorf("预检得到 %d %v", status, head)
	}

	status, _, out = do("POST", claimPath, js, body(1), "1.1.1.1")
	if id, _ := out["txid"].(string); status != 200 || len(id) != 96 || out["amount"] != "10000000" {
		t.Fatalf("领取得到 %d %v", status, out)
	}
	status, _, out = do("POST", claimPath, js+"; charset=utf-8", body(2), "9.9.9.9, 1.1.1.1")
	if at := out["error"].(map[string]any)["retry_at_ms"]; status != 429 || code(out) != "ip_limited" || at != float64(e.clock().Add(Window).UnixMilli()) {
		t.Errorf("同一来源再领得到 %d %v", status, out)
	}

	for _, c := range []struct {
		name, contentType, body string
		status                  int
		code                    string
	}{
		{"短地址", js, `{"address":"abcd"}`, 400, "bad_address"},
		{"没有地址", js, `{}`, 400, "bad_address"},
		{"不是 JSON", js, `address=1`, 400, "bad_request"},
		{"太长", js, `{"address":"` + strings.Repeat("a", maxBody) + `"}`, 400, "bad_request"},
		{"表单", "application/x-www-form-urlencoded", body(3), 415, "bad_request"},
		{"没有类型", "", body(3), 415, "bad_request"},
	} {
		if status, _, out := do("POST", claimPath, c.contentType, c.body, "2.2.2.2"); status != c.status || code(out) != c.code {
			t.Errorf("%s：得到 %d %v", c.name, status, out)
		}
	}
	if status, _, _ := do("GET", claimPath, "", "", "2.2.2.2"); status != 405 {
		t.Errorf("GET 领取得到 %d", status)
	}
	if status, _, _ := do("GET", "/healthz", "", "", "2.2.2.2"); status != 200 {
		t.Errorf("健康检查得到 %d", status)
	}
}

func TestSource(t *testing.T) {
	for _, c := range []struct {
		remote, forwarded string
		trust             bool
		want              string
	}{
		{"1.2.3.4:5678", "", false, "1.2.3.4"},
		{"1.2.3.4:5678", "9.9.9.9", false, "1.2.3.4"}, // 没有代理时不信它
		{"172.18.0.1:5678", "9.9.9.9", true, "9.9.9.9"},
		{"172.18.0.1:5678", "6.6.6.6, 9.9.9.9", true, "9.9.9.9"}, // 前面的是访客自己写的
		{"172.18.0.1:5678", "", true, "172.18.0.1"},
		{"[2001:db8:1:2:3:4:5:6]:5678", "", false, "2001:db8:1:2::/64"},
		{"[::ffff:1.2.3.4]:5678", "", false, "1.2.3.4"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := source(r, c.trust); got != c.want {
			t.Errorf("%+v 得到 %q", c, got)
		}
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	e := newEnv(t, amount, true)
	for name, change := range map[string]func(*Config){
		"数量为零":    func(c *Config) { c.Amount = 0 },
		"每 IP 零次": func(c *Config) { c.Limits.PerIP = 0 },
		"总量不够一次":  func(c *Config) { c.Limits.Total = c.Amount - 1 },
	} {
		cfg := Config{Node: e.client, Account: e.account, Amount: amount, LedgerPath: e.ledger, Limits: Limits{PerIP: 1, Total: amount}, Log: quiet}
		change(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s：应被拒绝", name)
		}
	}
}
