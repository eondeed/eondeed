package walletapp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const receiptDoc = `{
  "schema": "eondeed/warehouse-receipt/1",
  "receipt": {"number": "WR-1", "issue_date": "2026-12-25", "issue_place": "Rotterdam", "contract_date": "2026-12-01"},
  "operator": {"name": "Example Storage Ltd", "address": "1 Dock Road"},
  "depositor": {"name": "示例贸易有限公司", "address": "示例路 2 号"},
  "goods": {"name": "电解铜", "quantity": "25.000", "unit": "t"},
  "storage": {"address": "1 Dock Road"}
}`

// 带附件的仓单从预览走到核验：预览给出的就是要承诺的，附件改过就不签，
// 持有人解得开，存出来的文件与原来的一样。
func TestIssueWithFiles(t *testing.T) {
	e := newEnv(t)
	issuer, holder := e.create("issuer"), e.create("holder")
	e.fund(issuer, holder)
	for _, name := range []string{"issuer", "holder"} {
		if _, err := e.svc.Unlock(name, []byte(testPassword)); err != nil {
			t.Fatal(err)
		}
		e.send(TxRequest{Kind: KindRegister, From: name})
	}
	dir := t.TempDir()
	report, photo := filepath.Join(dir, "质检报告.pdf"), filepath.Join(dir, "photo.jpg")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(report, "%PDF-1")
	write(photo, "jpeg")

	req := TxRequest{Kind: KindIssue, From: "issuer", To: "holder", Days: 365, Doc: json.RawMessage(receiptDoc), Files: []string{report, photo}}
	pre, err := e.svc.PreviewTx(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(pre.Files) != 2 || pre.Files[0].Name != "质检报告.pdf" || pre.DocHash == nil ||
		!strings.Contains(string(pre.Document), pre.Files[1].SHA3.String()) || !strings.Contains(string(pre.Document), "电解铜") {
		t.Fatalf("预览没有给出完整的资料: %+v", pre)
	}

	// 界面按这几个字段名取。
	wire, err := json.Marshal(pre)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"files":[{"name":"质检报告.pdf","size":6,"sha3_384":"` + pre.Files[0].SHA3.String() + `"}`,
		`"doc_hash":"` + pre.DocHash.String() + `"`, `"document":{`,
	} {
		if !strings.Contains(string(wire), want) {
			t.Fatalf("预览的 JSON 里没有 %s：%s", want, wire)
		}
	}

	// 确认之后附件被改动：不签名，也不留下资料包。
	req.DocHash = pre.DocHash.String()
	write(photo, "another")
	if _, err := e.svc.SendTx(req, nil); code(err) != CodeInvalid || !strings.Contains(err.Error(), "有改动") {
		t.Fatalf("附件改动之后不该签名: %v", err)
	}
	if got := e.packages(); len(got) != 0 {
		t.Fatalf("没有签名却留下了资料包 %v", got)
	}
	write(photo, "jpeg")
	sent := e.send(req)

	id := sent.AssetID.String()
	out := t.TempDir()
	res, err := e.svc.DocVerify(DocVerifyRequest{AssetID: id, As: "holder", FilesDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 2 || len(res.SavedFiles) != 2 {
		t.Fatalf("核验没有给出附件: %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(out, "质检报告.pdf")); !bytes.Equal(data, []byte("%PDF-1")) {
		t.Fatalf("存出的附件不对: %q", data)
	}
	// 只核验、不存文件。
	if res, err = e.svc.DocVerify(DocVerifyRequest{AssetID: id, As: "issuer"}); err != nil || len(res.Files) != 2 || res.SavedFiles != nil {
		t.Fatalf("发行人核验不对: %v %+v", err, res)
	}
	lists, err := e.svc.AssetList("holder")
	if err != nil || len(lists.Held) != 1 || lists.Held[0].Package == "" || len(lists.Held[0].Recipients) != 2 {
		t.Fatalf("仓单列表里应有资料包和授权名单: %v %+v", err, lists)
	}

	// 资料包里的附件被换掉，核验要指出来。
	raw, err := os.ReadFile(res.Package)
	if err != nil {
		t.Fatal(err)
	}
	var pkg map[string]any
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	list := pkg["files"].([]any)
	list[0], list[1] = list[1], list[0]
	raw, _ = json.Marshal(pkg)
	bad := filepath.Join(dir, "bad.json")
	write(bad, string(raw))
	if _, err := e.svc.DocVerify(DocVerifyRequest{Package: bad, As: "holder"}); code(err) != CodeCheckFailed {
		t.Fatalf("换过附件的资料包应核验不过: %v", err)
	}
}

// 按模板填的资料要填得对，附件要读得出来；这些都在签名之前指出来。
func TestIssueRejectsBadForm(t *testing.T) {
	e := newEnv(t)
	e.fund(e.create("issuer"))
	if _, err := e.svc.Unlock("issuer", []byte(testPassword)); err != nil {
		t.Fatal(err)
	}
	e.send(TxRequest{Kind: KindRegister, From: "issuer"})
	empty := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		doc   string
		files []string
		want  string
	}{
		"少填一项":  {strings.Replace(receiptDoc, `"name": "电解铜", `, "", 1), nil, "goods.name"},
		"数量不对":  {strings.Replace(receiptDoc, `25.000`, "25,000", 1), nil, "goods.quantity"},
		"空附件":   {receiptDoc, []string{empty}, "empty.txt"},
		"没有的附件": {receiptDoc, []string{empty + ".none"}, "empty.txt.none"},
	} {
		_, err := e.svc.PreviewTx(TxRequest{Kind: KindIssue, From: "issuer", To: "issuer", Days: 30, Doc: json.RawMessage(c.doc), Files: c.files})
		if code(err) != CodeInvalid || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：应指出 %s，得到 %v", name, c.want, err)
		}
		if en := english(err.Error()); strings.Contains(en, "没有") || strings.Contains(en, "必须") || strings.Contains(en, "附件") || strings.Contains(en, "不合") {
			t.Errorf("%s：英文说明里还有中文：%s", name, en)
		}
	}
}
