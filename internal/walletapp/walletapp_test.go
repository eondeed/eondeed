package walletapp

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

const testPassword = "correct horse"

// env 是一条跑在内存里的单验证者链，外面套着真的 JSON-RPC 服务，
// 再加一个指向它的钱包服务。钱包面对的是和真节点一样的接口。
type env struct {
	t        *testing.T
	c        *chain.Chain
	chainID  string
	fees     wallet.FeeInputs
	operator types.Address
	cons     *crypto.Signer
	faucet   *wallet.Account
	now      int64
	srv      *httptest.Server
	svc      *Service
	home     string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cons, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	op, err := wallet.DeriveAccount("operator", []byte("walletapp-test/operator"))
	if err != nil {
		t.Fatal(err)
	}
	faucet, err := wallet.DeriveAccount("faucet", []byte("walletapp-test/faucet"))
	if err != nil {
		t.Fatal(err)
	}
	keys := faucet.Keys
	gen := &types.Genesis{
		ChainID:    "walletapp-test",
		TimeMs:     1_000,
		Params:     types.DefaultParams(),
		Validators: []types.Validator{{Operator: op.Address, ConsensusPub: cons.Public(), Power: 1}},
		Alloc:      []types.GenesisAccount{{Address: faucet.Address, Balance: 100_000 * types.UnitsPerRWC, Keys: &keys}},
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
	home := t.TempDir()
	svc, err := Open(home, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetKDF(wallet.KDFParams{Name: "argon2id", Time: 1, MemoryKiB: 64, Threads: 1})
	return &env{
		t: t, c: c, chainID: gen.ChainID,
		fees:     wallet.FeeInputs{BaseFee: gen.Params.BaseFee, RegisterFee: gen.Params.RegisterFee},
		operator: op.Address, cons: cons, faucet: faucet, now: 2_000, srv: srv, svc: svc, home: home,
	}
}

// mine 出一个块。
func (e *env) mine() {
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
}

// fund 从创世账户给 addr 打钱并出块。
func (e *env) fund(addrs ...types.Address) {
	e.t.Helper()
	for _, addr := range addrs {
		var acc rpc.Account
		if err := e.svc.rpc().Call(rpc.MethodAccount, rpc.AddressParam{Address: e.faucet.Address}, &acc); err != nil {
			e.t.Fatal(err)
		}
		tx, err := e.faucet.Pay(e.chainID, acc.PendingNonce, addr, 500*types.UnitsPerRWC, e.fees)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := e.c.SubmitTx(tx.Raw()); err != nil {
			e.t.Fatal(err)
		}
	}
	e.mine()
}

func (e *env) create(name string) types.Address {
	e.t.Helper()
	k, err := e.svc.KeysCreate(name, []byte(testPassword))
	if err != nil {
		e.t.Fatal(err)
	}
	return k.Address
}

// send 预览、发送、出块、等确认，并检查预览给出的手续费和长度与实际一致。
func (e *env) send(req TxRequest) *Sent {
	e.t.Helper()
	pre, err := e.svc.PreviewTx(req)
	if err != nil {
		e.t.Fatalf("预览 %s 失败: %v", req.Kind, err)
	}
	sent, err := e.svc.SendTx(req, nil)
	if err != nil {
		e.t.Fatalf("发送 %s 失败: %v", req.Kind, err)
	}
	if pre.Fee != sent.Fee || pre.Size != sent.Size {
		e.t.Fatalf("%s：预览手续费 %d 长度 %d，实际手续费 %d 长度 %d", req.Kind, pre.Fee, pre.Size, sent.Fee, sent.Size)
	}
	if len(pre.Sigs) != len(sent.SigAlgs) {
		e.t.Fatalf("%s：预览 %d 个签名，实际 %d 个", req.Kind, len(pre.Sigs), len(sent.SigAlgs))
	}
	e.mine()
	c, err := e.svc.WaitConfirmed(sent.TxID, 5*time.Second, nil)
	if err != nil || c.Status != ActivityConfirmed {
		e.t.Fatalf("%s 没有确认: %v", req.Kind, err)
	}
	return sent
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return AsError(err).Code
}

func TestWalletFlow(t *testing.T) {
	e := newEnv(t)
	svc := e.svc
	issuer, holder, auditor := e.create("issuer"), e.create("holder"), e.create("auditor")
	e.fund(issuer, holder, auditor)

	// 没登记之前只能登记。
	if _, err := svc.PreviewTx(TxRequest{Kind: KindPay, From: "issuer", To: "holder", Amount: "1rwc"}); code(err) != CodeInvalid {
		t.Fatalf("未登记的账户转账应被拦下，得到 %v", err)
	}
	pre, err := svc.PreviewTx(TxRequest{Kind: KindRegister, From: "issuer"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pre.Sigs) != 2 || !pre.Enough || pre.Fee == 0 {
		t.Fatalf("登记的预览不对: %+v", pre)
	}
	for _, name := range []string{"issuer", "holder", "auditor"} {
		e.send(TxRequest{Kind: KindRegister, From: name})
	}
	if _, err := svc.PreviewTx(TxRequest{Kind: KindRegister, From: "issuer"}); code(err) != CodeInvalid {
		t.Fatalf("重复登记应被拦下，得到 %v", err)
	}

	// 上锁之后不能签名；口令不对解不开。
	svc.Lock("issuer")
	if _, err := svc.SendTx(TxRequest{Kind: KindPay, From: "issuer", To: "holder", Amount: "1rwc"}, nil); code(err) != CodeLocked {
		t.Fatalf("上锁后发送应报 locked，得到 %v", err)
	}
	if _, err := svc.PreviewTx(TxRequest{Kind: KindPay, From: "issuer", To: "holder", Amount: "1rwc"}); err != nil {
		t.Fatalf("预览不需要解锁: %v", err)
	}
	if _, err := svc.Unlock("issuer", []byte("wrong password")); code(err) != CodeBadPassword {
		t.Fatalf("错口令应报 bad_password，得到 %v", err)
	}
	if _, err := svc.Unlock("issuer", []byte(testPassword)); err != nil {
		t.Fatal(err)
	}

	// 转账。
	before, _ := svc.Account("holder")
	paid := e.send(TxRequest{Kind: KindPay, From: "issuer", To: "holder", Amount: "1.5rwc"})
	after, err := svc.Account("holder")
	if err != nil {
		t.Fatal(err)
	}
	if after.Balance-before.Balance != 1_500_000 || len(paid.SigAlgs) != 1 {
		t.Fatalf("转账后余额变化 %d，签名 %v", after.Balance-before.Balance, paid.SigAlgs)
	}
	if _, err := svc.SendTx(TxRequest{Kind: KindPay, From: "issuer", To: "holder", Amount: "999999rwc"}, nil); code(err) != CodeInvalid {
		t.Fatalf("余额不足应在本地拦下，得到 %v", err)
	}

	// 签发：一张短期（单签），一张长期（双签）。
	doc := json.RawMessage(`{"品名":"电解铜","数量":"25.000","单位":"吨","仓库":"上海 3 号库"}`)
	short := e.send(TxRequest{Kind: KindIssue, From: "issuer", To: "holder", Days: 365, Doc: doc})
	long := e.send(TxRequest{Kind: KindIssue, From: "issuer", To: "holder", Days: 3650, Doc: doc})
	if short.Tier != "single" || len(short.SigAlgs) != 1 || long.Tier != "dual" || len(long.SigAlgs) != 2 {
		t.Fatalf("签名等级不对: 短期 %s %v，长期 %s %v", short.Tier, short.SigAlgs, long.Tier, long.SigAlgs)
	}
	if long.Size <= short.Size+7000 {
		t.Fatalf("双签交易应比单签长出一份 SLH-DSA 签名: %d 对 %d", long.Size, short.Size)
	}
	if _, err := os.Stat(long.Package); err != nil {
		t.Fatalf("资料包应已落盘: %v", err)
	}
	lists, err := svc.AssetList("holder")
	if err != nil {
		t.Fatal(err)
	}
	if len(lists.Held) != 2 || lists.Held[0].Package == "" || len(lists.Held[0].Recipients) != 2 {
		t.Fatalf("持有人名下应有两张带资料包的仓单: %+v", lists)
	}
	if lists, _ := svc.AssetList("issuer"); len(lists.Held) != 0 || len(lists.Issued) != 2 {
		t.Fatalf("发行人应看到自己签发的两张仓单: %+v", lists)
	}
	longID := long.AssetID.String()

	// 核对资料：持有人能解开；审计方不在授权名单里，授权之后才能解开。
	res, err := svc.DocVerify(DocVerifyRequest{AssetID: longID, As: "holder"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Valid || !strings.Contains(string(res.Document), "电解铜") || res.Commitment != *long.Commitment {
		t.Fatalf("资料核验结果不对: %+v", res)
	}
	if _, err := svc.DocVerify(DocVerifyRequest{AssetID: longID, As: "auditor"}); code(err) != CodeInvalid {
		t.Fatalf("不在授权名单里的账户应被拦下，得到 %v", err)
	}
	grant, err := svc.DocGrant(DocGrantRequest{AssetID: longID, As: "holder", To: "auditor"})
	if err != nil || len(grant.Recipients) != 3 {
		t.Fatalf("追加授权失败: %v %+v", err, grant)
	}
	if _, err := svc.DocVerify(DocVerifyRequest{AssetID: longID, As: "auditor"}); err != nil {
		t.Fatalf("授权之后审计方应能核对资料: %v", err)
	}
	// 资料包被改动一个字节就核对不上。
	raw, _ := os.ReadFile(long.Package)
	tampered := filepath.Join(e.home, "tampered.json")
	i := strings.Index(string(raw), `"ciphertext": "`) + len(`"ciphertext": "`)
	flip := byte('0')
	if raw[i] == '0' {
		flip = '1'
	}
	bad := append([]byte(nil), raw...)
	bad[i] = flip
	if err := os.WriteFile(tampered, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DocVerify(DocVerifyRequest{Package: tampered, As: "holder"}); code(err) != CodeCheckFailed {
		t.Fatalf("改动过的资料包应核对失败，得到 %v", err)
	}

	// 演示开关：双签仓单只带 ML-DSA-44 去转让，节点拒绝。
	omit := TxRequest{Kind: KindTransfer, From: "holder", AssetID: longID, To: "auditor", OmitSLHDSA: true}
	pre, err = svc.PreviewTx(omit)
	if err != nil || !pre.OmitsRequired || len(pre.Sigs) != 1 {
		t.Fatalf("演示开关的预览不对: %v %+v", err, pre)
	}
	if _, err := svc.SendTx(omit, nil); code(err) != CodeRejected {
		t.Fatalf("缺 SLH-DSA 签名的转让应被节点拒绝，得到 %v", err)
	}
	// 正常双签转让，再由受让人核销。
	moved := e.send(TxRequest{Kind: KindTransfer, From: "holder", AssetID: longID, To: "auditor"})
	if len(moved.SigAlgs) != 2 {
		t.Fatalf("双签仓单的转让应带两个签名: %v", moved.SigAlgs)
	}
	if _, err := svc.PreviewTx(TxRequest{Kind: KindRedeem, From: "holder", AssetID: longID}); code(err) != CodeInvalid {
		t.Fatalf("前持有人不能核销，得到 %v", err)
	}
	e.send(TxRequest{Kind: KindRedeem, From: "auditor", AssetID: longID})
	got, err := svc.AssetGet(longID, nil)
	if err != nil || got.Status != "redeemed" || got.Version != 2 {
		t.Fatalf("核销后的仓单不对: %v %+v", err, got)
	}
	steps, err := svc.AssetHistory(longID)
	if err != nil || len(steps) != 3 {
		t.Fatalf("历史应有三步: %v %d", err, len(steps))
	}
	if steps[0].To == nil || *steps[0].To != holder || steps[1].To == nil || *steps[1].To != auditor || steps[2].To != nil || steps[1].TimeMs == 0 {
		t.Fatalf("历史里每一步之后的持有人不对: %+v", steps)
	}

	// 审计：向节点取证据并核验；保存成证据包后离线再核一遍。
	bundle := filepath.Join(e.home, "bundle.json")
	rep, err := svc.Audit(AuditRequest{AssetID: longID, Out: bundle})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Valid || len(rep.Steps) != 3 || rep.SigBytes == 0 || rep.Asset.Status != "redeemed" {
		t.Fatalf("审计结果不对: %+v", rep)
	}
	if rep2, err := svc.Audit(AuditRequest{File: bundle}); err != nil || len(rep2.Steps) != 3 {
		t.Fatalf("证据包应能再次核验: %v", err)
	}
	// 给了状态根就一定要比对，不管证据是刚从节点取的还是文件里的。
	last := rep.Asset.Height
	for _, req := range []AuditRequest{{AssetID: longID, Height: &last}, {File: bundle}} {
		req.Root = rep.StateRoot.String()
		if ok, err := svc.Audit(req); err != nil || !ok.Valid || ok.StateRoot != rep.StateRoot {
			t.Fatalf("状态根对得上时审计应通过: %v %+v", err, req)
		}
		req.Root = codec.Sum("x", nil).String()
		if _, err := svc.Audit(req); code(err) != CodeCheckFailed {
			t.Fatalf("状态根对不上时审计不能通过，得到 %v %+v", err, req)
		}
		req.Root = "zz"
		if _, err := svc.Audit(req); code(err) != CodeInvalid {
			t.Fatalf("状态根格式不对应报 invalid，得到 %v %+v", err, req)
		}
	}

	// 状态证明：取、存、再校验。
	proofFile := filepath.Join(e.home, "proof.json")
	info, err := svc.ProofGet(ProofGetRequest{AssetID: longID, Out: proofFile})
	if err != nil || !info.Exists || info.Asset == nil {
		t.Fatalf("状态证明不对: %v %+v", err, info)
	}
	if v, err := svc.ProofVerify(proofFile, ""); err != nil || !v.Valid || v.Anchor == "" {
		t.Fatalf("证明文件应通过校验: %v", err)
	}
	if _, err := svc.ProofVerify(proofFile, codec.Sum("x", nil).String()); code(err) != CodeCheckFailed {
		t.Fatalf("状态根对不上应失败，得到 %v", err)
	}
	if acc, err := svc.ProofGet(ProofGetRequest{Account: "holder"}); err != nil || acc.Account == nil || !acc.Account.Registered {
		t.Fatalf("账户的状态证明不对: %v", err)
	}

	// 活动记录：成功的都已确认，被拒绝的那一笔也留着。
	acts, err := svc.ActivityList("", 0)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, rejected := 0, 0
	for _, a := range acts {
		switch a.Status {
		case ActivityConfirmed:
			confirmed++
		case ActivityRejected:
			rejected++
		}
	}
	if confirmed != 8 || rejected != 1 || len(acts) != 9 {
		t.Fatalf("活动记录不对：%d 条，确认 %d，拒绝 %d", len(acts), confirmed, rejected)
	}
	if mine, _ := svc.ActivityList("auditor", 0); len(mine) != 2 {
		t.Fatalf("auditor 应有两条活动，得到 %d", len(mine))
	}
	if len(svc.Pending()) != 0 {
		t.Fatal("不应还有等确认的交易")
	}
}

func TestLocalFiles(t *testing.T) {
	e := newEnv(t)
	svc := e.svc
	addr := e.create("alice")

	// 地址簿。
	if _, err := svc.BookPut(Contact{Address: addr, Label: "  "}); code(err) != CodeInvalid {
		t.Fatalf("空名字应被拦下，得到 %v", err)
	}
	if _, err := svc.BookPut(Contact{Address: addr, Label: "中储上海库", Verified: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BookPut(Contact{Address: addr, Label: "中储上海三号库"}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.BookList()
	if err != nil || len(list) != 1 || list[0].Label != "中储上海三号库" || list[0].Verified {
		t.Fatalf("地址簿应以地址为准更新: %v %+v", err, list)
	}
	if err := svc.BookRemove(addr); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.BookList(); len(list) != 0 {
		t.Fatal("删除后地址簿应为空")
	}

	// 新建账户的限制。
	if _, err := svc.KeysCreate("bob", []byte("short")); code(err) != CodeInvalid {
		t.Fatalf("太短的口令应被拦下，得到 %v", err)
	}
	if _, err := svc.KeysCreate("alice", []byte(testPassword)); code(err) != CodeInvalid {
		t.Fatalf("重名应被拦下，得到 %v", err)
	}
	if _, err := svc.KeysCreate("no spaces", []byte(testPassword)); code(err) != CodeInvalid {
		t.Fatalf("不合规的名字应被拦下，得到 %v", err)
	}

	// 备份密钥文件：不覆盖已有文件。
	dest := filepath.Join(e.home, "backup.key.json")
	if _, err := svc.KeysExport("alice", dest); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.KeysExport("alice", dest); code(err) != CodeInvalid {
		t.Fatalf("备份不应覆盖已有文件，得到 %v", err)
	}

	// 设置保存后重新打开仍在。
	set := svc.GetSettings()
	set.AutoLockMinutes, set.Theme, set.Lang, set.OmitSLHDSA = 3, "light", "en", true
	if _, err := svc.SetSettings(set); err != nil {
		t.Fatal(err)
	}
	again, err := Open(e.home, "http://ignored.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if got := again.GetSettings(); got != set {
		t.Fatalf("设置没有保存下来: %+v", got)
	}
	if list, _ := again.KeysList(); len(list) != 1 || list[0].Unlocked {
		t.Fatalf("重新打开后账户应是上锁的: %+v", list)
	}

	// 闲置上锁。
	if names := svc.LockIdle(time.Now().Add(2 * time.Minute)); names != nil {
		t.Fatalf("还没到时间不应上锁: %v", names)
	}
	if names := svc.LockIdle(time.Now().Add(4 * time.Minute)); len(names) != 1 {
		t.Fatalf("闲置超时应上锁: %v", names)
	}
}

// TestServe 通过标准输入输出的协议走一遍：查询、发交易、收进度和确认通知。
func TestServe(t *testing.T) {
	e := newEnv(t)
	addr := e.create("alice")
	e.fund(addr)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(e.svc, inR, outW)
		outW.Close()
	}()

	type message struct {
		ID     *int            `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	msgs := make(chan message, 64)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64<<10), maxLine)
		for sc.Scan() {
			var m message
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("输出不是 JSON: %s", sc.Text())
				continue
			}
			msgs <- m
		}
		close(msgs)
	}()

	events := map[string][]json.RawMessage{}
	// wait 读消息直到 stop 返回 true。通知都记在 events 里。
	wait := func(what string, stop func(m message) bool) message {
		t.Helper()
		timeout := time.After(20 * time.Second)
		for {
			select {
			case m, ok := <-msgs:
				if !ok {
					t.Fatalf("等 %s 时输出被关闭", what)
				}
				if m.Method != "" {
					events[m.Method] = append(events[m.Method], m.Params)
				}
				if stop(m) {
					return m
				}
			case <-timeout:
				t.Fatalf("等 %s 超时", what)
			}
		}
	}
	next := 0
	call := func(method string, params any) message {
		t.Helper()
		next++
		id := next
		line, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		if _, err := inW.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
		return wait(method, func(m message) bool { return m.ID != nil && *m.ID == id })
	}

	// 查询。
	var list []KeyEntry
	if m := call("keys.list", nil); m.Error != nil || json.Unmarshal(m.Result, &list) != nil || len(list) != 1 || !list[0].Unlocked {
		t.Fatalf("keys.list 不对: %+v", m)
	}
	if m := call("no.such", nil); m.Error == nil || m.Error.Code != CodeInvalid {
		t.Fatalf("未知方法应报错: %+v", m)
	}
	if m := call("session.unlock", map[string]string{"name": "alice", "password": "nope nope"}); m.Error == nil || m.Error.Code != CodeBadPassword {
		t.Fatalf("错口令应报 bad_password: %+v", m)
	}
	var info ChainInfo
	if m := call("chain.status", nil); m.Error != nil || json.Unmarshal(m.Result, &info) != nil || info.Status.ChainID != e.chainID {
		t.Fatalf("chain.status 不对: %+v", m)
	}

	// 发一笔登记交易：先有进度通知，再有应答；出块之后有确认通知。
	m := call("tx.send", TxRequest{Kind: KindRegister, From: "alice"})
	if m.Error != nil {
		t.Fatalf("tx.send 失败: %+v", m.Error)
	}
	var sent Sent
	if err := json.Unmarshal(m.Result, &sent); err != nil || sent.Status != rpc.TxPending {
		t.Fatalf("tx.send 的结果不对: %s", m.Result)
	}
	if len(events["tx.progress"]) != 3 {
		t.Fatalf("应有三条进度通知，得到 %d", len(events["tx.progress"]))
	}
	e.mine()
	wait("tx.confirmed", func(m message) bool { return m.Method == "tx.confirmed" })
	var c Confirmation
	if err := json.Unmarshal(events["tx.confirmed"][0], &c); err != nil || c.TxID != sent.TxID || c.Kind != KindRegister {
		t.Fatalf("确认通知不对: %s", events["tx.confirmed"][0])
	}
	if len(events["chain.head"]) == 0 {
		t.Fatal("应收到过链头通知")
	}

	// 提交时答复丢了：报 uncertain，但后台接着等，节点其实收到了的话仍有确认通知。
	node, _ := e.twoNodes()
	node.onSubmit(dropReply)
	m = call("tx.send", TxRequest{Kind: KindPay, From: "alice", To: e.faucet.Address.String(), Amount: "1rwc"})
	if m.Error == nil || m.Error.Code != CodeUncertain || len(m.Result) != 0 {
		t.Fatalf("断线应报 uncertain: %+v", m)
	}
	e.mine()
	wait("断线之后的 tx.confirmed", func(m message) bool { return m.Method == "tx.confirmed" })
	if err := json.Unmarshal(events["tx.confirmed"][1], &c); err != nil || c.Kind != KindPay || c.Status != ActivityConfirmed {
		t.Fatalf("断线之后的确认通知不对: %s", events["tx.confirmed"][1])
	}

	// 关掉输入，服务退出并上锁。
	inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("关掉输入后服务没有退出")
	}
	if list, _ := e.svc.KeysList(); list[0].Unlocked {
		t.Fatal("退出时应上锁")
	}
}

func TestAmountJSON(t *testing.T) {
	data, _ := json.Marshal(struct {
		A Amount `json:"a"`
	}{A: 1<<63 + 7})
	if string(data) != `{"a":"9223372036854775815"}` {
		t.Fatalf("金额应输出成字符串: %s", data)
	}
	var back struct {
		A Amount `json:"a"`
	}
	if err := json.Unmarshal(data, &back); err != nil || back.A != 1<<63+7 {
		t.Fatalf("金额读不回来: %v %d", err, back.A)
	}
}
