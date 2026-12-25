package faucet

import (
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

// 服务器上有人同时用这个账户手工转账，抢走了 Nonce，应当重做一次。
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
	hook.before = func(method string) error {
		if method == rpc.MethodSubmit {
			return down
		}
		return nil
	}
	want(t, claim(f, addr(2), "A"), "node_unreachable", time.Time{})
	hook.before = nil
	want(t, claim(f, addr(2), "A"), "", time.Time{})
	e.mine()
	if e.balance(addr(1)) != amount || e.balance(addr(2)) != amount {
		t.Error("两个地址都应正好收到一次")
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
