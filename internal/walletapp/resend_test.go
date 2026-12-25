package walletapp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/store"
)

// peer 是同一条链上的另一个节点。它只有显式同步过来的区块，交易池是自己的，
// 所以可以扮演“还没同步到上一笔交易”的节点。
type peer struct {
	c    *chain.Chain
	srv  *httptest.Server
	hook atomic.Pointer[submitHook]
}

// submitHook 代替节点答复 tx_submit。pass 把请求照常交给节点并返回它的答复。
type submitHook = func(w http.ResponseWriter, pass func() []byte)

// onSubmit 设定怎么答复 tx_submit，nil 表示照常。
func (p *peer) onSubmit(h submitHook) {
	if h == nil {
		p.hook.Store(nil)
		return
	}
	p.hook.Store(&h)
}

func (p *peer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	next := rpc.NewServer(p.c, 0, nil)
	pass := func() []byte {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		req.Header = r.Header
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, req)
		return rec.Body.Bytes()
	}
	var call struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(body, &call)
	if h := p.hook.Load(); call.Method == rpc.MethodSubmit && h != nil {
		(*h)(w, pass)
		return
	}
	_, _ = w.Write(pass())
}

// dropReply 让节点照常处理请求，但答复在路上丢掉。
func dropReply(_ http.ResponseWriter, pass func() []byte) {
	pass()
	panic(http.ErrAbortHandler)
}

// loseRequest 让请求根本到不了节点。
func loseRequest(http.ResponseWriter, func() []byte) { panic(http.ErrAbortHandler) }

// refuse 让节点明确拒绝。
func refuse(w http.ResponseWriter, _ func() []byte) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": 1, "error": rpc.Error{Code: rpc.CodeTxRejected, Message: "交易池已满"},
	})
}

// twoNodes 返回一条链上的两个节点。env 自己的链在 a 后面；b 从同一份创世开始，
// 已经同步到当前高度。钱包先指向 a。
func (e *env) twoNodes() (a, b *peer) {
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
	a, b = &peer{c: e.c}, &peer{c: c}
	for _, p := range []*peer{a, b} {
		p.srv = httptest.NewServer(p)
		e.t.Cleanup(p.srv.Close)
	}
	e.sync(b)
	e.use(a)
	return a, b
}

// sync 把 env 的链上已有的区块补给 p。
func (e *env) sync(p *peer) {
	e.t.Helper()
	for h := p.c.Head().Height + 1; h <= e.c.Head().Height; h++ {
		blk, err := e.c.BlockAt(h)
		if err != nil {
			e.t.Fatal(err)
		}
		cm, err := e.c.CommitAt(h)
		if err != nil {
			e.t.Fatal(err)
		}
		if err := p.c.CommitBlock(blk, cm); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) use(p *peer) {
	e.t.Helper()
	set := e.svc.GetSettings()
	set.RPCURL = p.srv.URL
	if _, err := e.svc.SetSettings(set); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) packages() []string {
	list, _ := filepath.Glob(filepath.Join(e.home, "packages", "*"))
	return list
}

// 签发时答复丢了，换一个还没同步的节点重来，两次的资产 ID 相同。
// 第一次的那笔其实上了链，它的资料包不能因为第二次而丢掉：盐只在那里面。
func TestIssueRetryKeepsPackage(t *testing.T) {
	doc1 := json.RawMessage(`{"品名":"电解铜","数量":"25.000"}`)
	doc2 := json.RawMessage(`{"品名":"电解铜","数量":"26.000"}`)

	for name, second := range map[string]submitHook{
		"第二次被节点接受": nil,
		"第二次被节点拒绝": refuse,
		"第二次也断线":   dropReply,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.fund(e.create("issuer"))
			e.send(TxRequest{Kind: KindRegister, From: "issuer"})
			a, b := e.twoNodes()

			a.onSubmit(dropReply)
			issue := TxRequest{Kind: KindIssue, From: "issuer", To: "issuer", Days: 30, Doc: doc1}
			pre, err := e.svc.PreviewTx(issue)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.SendTx(issue, nil); code(err) != CodeUncertain {
				t.Fatalf("答复丢失应报 uncertain，得到 %v", err)
			}
			id := *pre.AssetID
			first, err := os.ReadFile(e.svc.PackagePath(id))
			if err != nil {
				t.Fatalf("第一次的资料包应留着: %v", err)
			}

			e.use(b)
			b.onSubmit(second)
			issue.Doc = doc2
			if again, err := e.svc.PreviewTx(issue); err != nil || *again.AssetID != id {
				t.Fatalf("没同步的节点上应算出同一个资产 ID: %v", err)
			}
			sent, err := e.svc.SendTx(issue, nil)
			want := map[string]string{"第二次被节点拒绝": CodeRejected, "第二次也断线": CodeUncertain}[name]
			if code(err) != want {
				t.Fatalf("第二次签发的结果应为 %q，得到 %v", want, err)
			}

			if now, err := os.ReadFile(e.svc.PackagePath(id)); err != nil || !bytes.Equal(now, first) {
				t.Fatalf("第一次的资料包被改动或删掉了: %v", err)
			}
			files := 2
			if name == "第二次被节点拒绝" {
				files = 1 // 只删这一次新建的
			}
			if got := e.packages(); len(got) != files {
				t.Fatalf("应有 %d 份资料包，得到 %v", files, got)
			}
			if want == "" {
				if _, err := os.Stat(sent.Package); err != nil || sent.Package == e.svc.PackagePath(id) {
					t.Fatalf("第二次的资料包应另存: %v %s", err, sent.Package)
				}
			}

			// 上链的是第一笔。按资产 ID 找到的必须是第一份资料。
			e.mine()
			e.use(a)
			res, err := e.svc.DocVerify(DocVerifyRequest{AssetID: id.String(), As: "issuer"})
			if err != nil {
				t.Fatalf("上链仓单的资料应能核对: %v", err)
			}
			if !bytes.Contains(res.Document, []byte("25.000")) {
				t.Fatalf("核对的不是上链的那一份: %s", res.Document)
			}
		})
	}
}

// 反过来：上链的是第二笔，它的资料包是另存的那一份，也要能按资产 ID 找到。
func TestIssueRetryFindsSecondPackage(t *testing.T) {
	e := newEnv(t)
	auditor := e.create("auditor")
	e.fund(e.create("issuer"), auditor)
	e.send(TxRequest{Kind: KindRegister, From: "issuer"})
	e.send(TxRequest{Kind: KindRegister, From: "auditor"})
	a, _ := e.twoNodes()

	issue := TxRequest{Kind: KindIssue, From: "issuer", To: "issuer", Days: 30, Doc: json.RawMessage(`{"数量":"25.000"}`)}
	a.onSubmit(loseRequest)
	if _, err := e.svc.SendTx(issue, nil); code(err) != CodeUncertain {
		t.Fatalf("请求丢失应报 uncertain，得到 %v", err)
	}
	a.onSubmit(nil)
	issue.Doc = json.RawMessage(`{"数量":"26.000"}`)
	sent, err := e.svc.SendTx(issue, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := sent.AssetID.String()

	// 还没上链时分不清哪一份是对的，不能猜。
	if _, err := e.svc.DocGrant(DocGrantRequest{AssetID: id, As: "issuer", To: "auditor"}); code(err) != CodeNotFound {
		t.Fatalf("上链之前应说明还分不清是哪一份，得到 %v", err)
	}
	e.mine()

	lists, err := e.svc.AssetList("issuer")
	if err != nil || len(lists.Held) != 1 || lists.Held[0].Package != sent.Package {
		t.Fatalf("仓单应对应第二份资料包 %s: %v %+v", sent.Package, err, lists)
	}
	before, _ := os.ReadFile(e.svc.PackagePath(*sent.AssetID))
	grant, err := e.svc.DocGrant(DocGrantRequest{AssetID: id, As: "issuer", To: "auditor"})
	if err != nil || grant.Package != sent.Package {
		t.Fatalf("应授权第二份资料包: %v %+v", err, grant)
	}
	if after, _ := os.ReadFile(e.svc.PackagePath(*sent.AssetID)); !bytes.Equal(before, after) {
		t.Fatal("授权第二份时不该动第一份")
	}
	res, err := e.svc.DocVerify(DocVerifyRequest{AssetID: id, As: "auditor"})
	if err != nil || !bytes.Contains(res.Document, []byte("26.000")) {
		t.Fatalf("应核对上链的那一份: %v %+v", err, res)
	}
	if got := e.packages(); len(got) != 2 {
		t.Fatalf("不应留下临时文件: %v", got)
	}
}

// 断线之后再发，摘要里要带上之前那笔的真实情况，直到用户看过。
func TestUnresolvedReminder(t *testing.T) {
	setup := func(t *testing.T) (*env, *peer, TxRequest) {
		e := newEnv(t)
		alice := e.create("alice")
		e.fund(alice, e.create("bob"))
		e.send(TxRequest{Kind: KindRegister, From: "alice"})
		e.send(TxRequest{Kind: KindRegister, From: "bob"})
		a, _ := e.twoNodes()
		return e, a, TxRequest{Kind: KindPay, From: "alice", To: "bob", Amount: "5rwc"}
	}
	preview := func(t *testing.T, e *env, req TxRequest) []Activity {
		t.Helper()
		pre, err := e.svc.PreviewTx(req)
		if err != nil {
			t.Fatal(err)
		}
		return pre.Unresolved
	}
	latest := func(t *testing.T, e *env, id codec.Hash) Activity {
		t.Helper()
		list, err := e.svc.ActivityList("", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.TxID == id {
				return a
			}
		}
		t.Fatalf("活动里没有 %s", id)
		return Activity{}
	}

	t.Run("节点其实收到了", func(t *testing.T) {
		e, a, pay := setup(t)
		if list := preview(t, e, pay); len(list) != 0 {
			t.Fatalf("没断过线不该提醒: %+v", list)
		}
		a.onSubmit(dropReply)
		lost, err := e.svc.SendTx(pay, nil)
		if code(err) != CodeUncertain || lost == nil {
			t.Fatalf("断线时应报 uncertain 并带回交易，得到 %v %+v", err, lost)
		}
		a.onSubmit(nil)

		list := preview(t, e, pay)
		if len(list) != 1 || list[0].TxID != lost.TxID || list[0].Status != ActivityPending || *list[0].Amount != 5_000_000 {
			t.Fatalf("应提醒上一笔已在交易池里: %+v", list)
		}
		if other := preview(t, e, TxRequest{Kind: KindPay, From: "bob", To: "alice", Amount: "1rwc"}); len(other) != 0 {
			t.Fatalf("别的账户不该看到: %+v", other)
		}
		e.mine()
		// 后台先等到了确认，提醒也不能就此消失：用户可能正准备重发。
		if _, err := e.svc.WaitConfirmed(lost.TxID, time.Second, nil); err != nil {
			t.Fatal(err)
		}
		if list = preview(t, e, pay); len(list) != 1 || list[0].Status != ActivityConfirmed || list[0].Error != "" {
			t.Fatalf("应提醒上一笔已确认: %+v", list)
		}
		if a := latest(t, e, lost.TxID); a.Status != ActivityConfirmed || a.Error != "" {
			t.Fatalf("活动里应已确认，且不再留着断线的错误: %+v", a)
		}
		// 用户看过之后仍要再发：照发，之后不再提醒。
		if _, err := e.svc.SendTx(pay, nil); err != nil {
			t.Fatal(err)
		}
		if list = preview(t, e, pay); len(list) != 0 {
			t.Fatalf("用户已经知道结果，不该再提醒: %+v", list)
		}
	})

	t.Run("节点没有收到", func(t *testing.T) {
		e, a, pay := setup(t)
		a.onSubmit(loseRequest)
		lost, err := e.svc.SendTx(pay, nil)
		if code(err) != CodeUncertain {
			t.Fatalf("断线时应报 uncertain，得到 %v", err)
		}
		a.onSubmit(nil)
		if list := preview(t, e, pay); len(list) != 1 || list[0].Status != ActivityUnknown {
			t.Fatalf("应提醒上一笔结果未知: %+v", list)
		}
		// 第二笔换了金额，用的是同一个序号。它确认之前，上一笔仍可能从别的节点上链，所以还要提醒。
		pay.Amount = "6rwc"
		again, err := e.svc.SendTx(pay, nil)
		if err != nil {
			t.Fatal(err)
		}
		if list := preview(t, e, pay); len(list) != 1 || list[0].TxID != lost.TxID {
			t.Fatalf("序号用掉之前应继续提醒: %+v", list)
		}
		e.mine()
		if list := preview(t, e, pay); len(list) != 0 {
			t.Fatalf("序号用掉之后上一笔不可能再上链，不该再提醒: %+v", list)
		}
		if a := latest(t, e, lost.TxID); a.Status != ActivityRejected || a.Error == "" || a.ErrorEN == a.Error {
			t.Fatalf("活动里应写明没有上链: %+v", a)
		}
		if _, err := e.svc.WaitConfirmed(again.TxID, time.Second, nil); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("原样重发是同一笔", func(t *testing.T) {
		e, a, pay := setup(t)
		a.onSubmit(loseRequest)
		lost, err := e.svc.SendTx(pay, nil)
		if code(err) != CodeUncertain {
			t.Fatal(err)
		}
		// 节点这次明确不收。上一次可能到了别的节点，所以不能说它没有上链。
		a.onSubmit(refuse)
		if _, err := e.svc.SendTx(pay, nil); code(err) != CodeUncertain {
			t.Fatalf("原样重发被拒绝时仍应报 uncertain，得到 %v", err)
		}
		if a := latest(t, e, lost.TxID); a.Status != ActivityUnknown || !a.NoReply {
			t.Fatalf("上一笔的记录应照旧留着: %+v", a)
		}
		a.onSubmit(nil)
		again, err := e.svc.SendTx(pay, nil)
		if err != nil || again.TxID != lost.TxID {
			t.Fatalf("同样的内容和序号应得到同一笔交易: %v", err)
		}
		if list := preview(t, e, pay); len(list) != 0 {
			t.Fatalf("节点已经收下，不该再提醒: %+v", list)
		}
		n := 0
		acts, _ := e.svc.ActivityList("alice", 0)
		for _, a := range acts {
			if a.TxID == lost.TxID {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("同一笔交易在活动里只应有一条，得到 %d", n)
		}
	})

	t.Run("换到别的链", func(t *testing.T) {
		e, a, pay := setup(t)
		a.onSubmit(loseRequest)
		lost, err := e.svc.SendTx(pay, nil)
		if code(err) != CodeUncertain {
			t.Fatal(err)
		}
		a.onSubmit(nil)
		if err := e.svc.updateActivity(lost.TxID, func(a *Activity) { a.ChainID = "other" }); err != nil {
			t.Fatal(err)
		}
		if list := preview(t, e, pay); len(list) != 0 {
			t.Fatalf("别的链上的交易不该提醒: %+v", list)
		}
		if a := latest(t, e, lost.TxID); a.Status != ActivityUnknown {
			t.Fatalf("别的链上的交易不该改动: %+v", a)
		}
	})
}

// 交易发出之后、得到答复之前钱包被关掉或崩溃：重新打开时要知道有这么一笔。
func TestCrashWhileSubmitting(t *testing.T) {
	e := newEnv(t)
	e.fund(e.create("alice"), e.create("bob"))
	e.send(TxRequest{Kind: KindRegister, From: "alice"})
	a, _ := e.twoNodes()
	pay := TxRequest{Kind: KindPay, From: "alice", To: "bob", Amount: "5rwc"}

	// 节点收到请求的那一刻，本机的记录是什么样，崩溃之后留下的就是什么样。
	file := filepath.Join(e.home, "activity.json")
	var atSubmit []byte
	a.onSubmit(func(w http.ResponseWriter, pass func() []byte) {
		atSubmit, _ = os.ReadFile(file)
		_, _ = w.Write(pass())
	})
	sent, err := e.svc.SendTx(pay, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pre, err := e.svc.PreviewTx(pay); err != nil || len(pre.Unresolved) != 0 {
		t.Fatalf("正常得到答复的不该提醒: %v %+v", err, pre)
	}

	if err := os.WriteFile(file, atSubmit, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Open(e.home, a.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	pre, err := again.PreviewTx(pay)
	if err != nil {
		t.Fatal(err)
	}
	if len(pre.Unresolved) != 1 || pre.Unresolved[0].TxID != sent.TxID || pre.Unresolved[0].Status != ActivityPending {
		t.Fatalf("重新打开后应提醒崩溃前那一笔: %+v", pre.Unresolved)
	}
	if list := again.Pending(); len(list) != 1 || list[0] != sent.TxID {
		t.Fatalf("重新打开后应接着等它确认: %v", list)
	}
}

// 记录写不进去就不发：发出去而没有记录，正是要避免的情况。
func TestNoRecordNoSubmit(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("目录权限拦不住写入")
	}
	e := newEnv(t)
	e.fund(e.create("alice"))
	e.send(TxRequest{Kind: KindRegister, From: "alice"})
	a, _ := e.twoNodes()
	if err := os.MkdirAll(filepath.Join(e.home, "packages"), 0o700); err != nil {
		t.Fatal(err)
	}
	reached := false
	a.onSubmit(func(w http.ResponseWriter, pass func() []byte) {
		reached = true
		_, _ = w.Write(pass())
	})
	if err := os.Chmod(e.home, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(e.home, 0o700)
	_, err := e.svc.SendTx(TxRequest{Kind: KindIssue, From: "alice", To: "alice", Days: 30, Doc: json.RawMessage(`{"数量":"1"}`)}, nil)
	if code(err) != CodeInternal || reached {
		t.Fatalf("记录写不进去时不该提交: 已提交=%v %v", reached, err)
	}
	if got := e.packages(); len(got) != 0 {
		t.Fatalf("没发出去的签发不该留下资料包: %v", got)
	}
}
