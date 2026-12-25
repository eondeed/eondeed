package material

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"eondeed/internal/codec"
)

func newFile(t *testing.T, name, data string) File {
	t.Helper()
	f, err := NewFile(name, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return *f
}

func sealFiles(t *testing.T, files []File, to ...*party) *Package {
	t.Helper()
	salt, _ := NewSalt()
	doc, err := CanonicalizeWithFiles([]byte(sampleDoc), files)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]RecipientKey, len(to))
	for i, p := range to {
		keys[i] = p.key
	}
	pkg, err := SealWithFiles("rwa-test-1", codec.Sum(codec.TagAsset, []byte("f")), &Content{Salt: salt, Doc: doc}, files, keys...)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

// 附件随资料包往返：存盘、读回、追加授权之后，新授权的账户也解得开，内容一字节不差。
func TestFilesRoundTrip(t *testing.T) {
	issuer, holder, auditor := newParty(t), newParty(t), newParty(t)
	files := []File{newFile(t, "质检报告.pdf", "%PDF 报告"), newFile(t, "入库照片.jpg", strings.Repeat("\x00\xff", 5000))}
	pkg := sealFiles(t, files, issuer, holder)
	if pkg.Version != PackageVersionFiles {
		t.Fatalf("带附件的资料包应是版本 %d", PackageVersionFiles)
	}
	path := filepath.Join(t.TempDir(), "p.json")
	if err := pkg.SaveNew(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("质检报告")) || bytes.Contains(raw, []byte("PDF 报告")) {
		t.Fatal("资料包里能看到附件的名字或内容")
	}
	loaded, err := LoadPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.Grant(holder.key.Address, holder.kem, auditor.key); err != nil {
		t.Fatal(err)
	}
	c, err := loaded.Open(auditor.key.Address, auditor.kem)
	if err != nil {
		t.Fatal(err)
	}
	var got []File
	listed, err := loaded.OpenFiles(c, func(f *File) error { got = append(got, *f); return nil })
	if err != nil || len(listed) != 2 || len(got) != 2 {
		t.Fatalf("附件解不开: %v", err)
	}
	for i := range files {
		if got[i].FileInfo != files[i].FileInfo || !bytes.Equal(got[i].Data, files[i].Data) {
			t.Fatalf("第 %d 个附件不对", i)
		}
	}

	// 导出：不覆盖已有的同名文件。
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "质检报告.pdf"), []byte("原来的"), 0o644); err != nil {
		t.Fatal(err)
	}
	saved, err := loaded.SaveFiles(c, dir)
	if err != nil || len(saved) != 2 || filepath.Base(saved[0]) != "质检报告 (2).pdf" {
		t.Fatalf("导出附件不对: %v %v", err, saved)
	}
	if old, _ := os.ReadFile(filepath.Join(dir, "质检报告.pdf")); string(old) != "原来的" {
		t.Fatal("导出附件盖掉了已有的文件")
	}
	if data, _ := os.ReadFile(saved[1]); !bytes.Equal(data, files[1].Data) {
		t.Fatal("导出的内容不对")
	}
}

// 登记的 SHA3-384 是标准算法，外人不用本项目的程序也能核对。
func TestFileDigestIsStandard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(path, []byte("仓单附件"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := ReadFiles([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("openssl", "dgst", "-sha3-384", path).Output()
	if err != nil {
		t.Skipf("没有支持 SHA3 的 openssl: %v", err)
	}
	if !strings.Contains(string(out), files[0].SHA3.String()) {
		t.Fatalf("与 openssl 的结果不同:\n%s%s", out, files[0].SHA3)
	}
}

func TestFilesTamper(t *testing.T) {
	who := newParty(t)
	files := []File{newFile(t, "a.txt", "aaaa"), newFile(t, "b.txt", "bbbb")}
	raw, _ := json.Marshal(sealFiles(t, files, who))
	for name, change := range map[string]func(*Package){
		"附件改一位":   func(p *Package) { p.Files[0][0] ^= 1 },
		"两个附件对调":  func(p *Package) { p.Files[0], p.Files[1] = p.Files[1], p.Files[0] },
		"少一个附件":   func(p *Package) { p.Files = p.Files[:1] },
		"多一个附件":   func(p *Package) { p.Files = append(p.Files, p.Files[0]) },
		"附件全部去掉":  func(p *Package) { p.Files = nil },
		"冒充没有附件的": func(p *Package) { p.Files, p.Version = nil, PackageVersion },
	} {
		var p Package
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		change(&p)
		c, err := p.Open(who.key.Address, who.kem)
		if err == nil {
			_, err = p.OpenFiles(c, nil)
		}
		if err == nil {
			t.Errorf("%s：没有发现", name)
		}
	}
	// 换掉附件要连同清单一起换，承诺就变了。
	salt := make([]byte, SaltSize)
	id := codec.Sum("x")
	a, _ := CanonicalizeWithFiles([]byte(`{"n":1}`), files[:1])
	other := newFile(t, "a.txt", "aaab")
	b, _ := CanonicalizeWithFiles([]byte(`{"n":1}`), []File{other})
	if Commitment(id, salt, a) == Commitment(id, salt, b) {
		t.Fatal("附件的内容变了，承诺应当不同")
	}
}

func TestFileRules(t *testing.T) {
	for _, name := range []string{"", ".hidden", "a/b", `a\b`, "..", "a:b", "a.", " a", "a\nb", "报告\u202Efdp.exe", "con.txt", "LPT1", strings.Repeat("长", 67), "\xff"} {
		if _, err := NewFile(name, []byte("x")); err == nil {
			t.Errorf("文件名 %q 应被拒绝", name)
		}
	}
	for _, name := range []string{"质检报告 (2).pdf", "console.txt", "a.b.c", "無副檔名", "com10.txt"} {
		if _, err := NewFile(name, []byte("x")); err != nil {
			t.Errorf("文件名 %q 不该被拒绝: %v", name, err)
		}
	}
	if _, err := NewFile("a", nil); err == nil {
		t.Error("空文件应被拒绝")
	}
	if _, err := NewFile("a", make([]byte, MaxFileBytes+1)); err == nil {
		t.Error("过大的文件应被拒绝")
	}
	if _, err := ReadFiles([]string{t.TempDir()}); err == nil {
		t.Error("目录应被拒绝")
	}
	if _, err := ReadFiles(make([]string, MaxFiles+1)); err == nil {
		t.Error("附件太多应被拒绝")
	}
	x := newFile(t, "a.txt", "x")
	if _, err := CanonicalizeWithFiles([]byte(`{}`), []File{x, newFile(t, "A.TXT", "y")}); err == nil {
		t.Error("同名的附件应被拒绝")
	}
	if _, err := CanonicalizeWithFiles([]byte(`{"attachments":[]}`), []File{x}); err == nil {
		t.Error("资料自己带着附件清单时应被拒绝")
	}
	// 封包时附件与资料里登记的对不上。
	doc, _ := CanonicalizeWithFiles([]byte(`{}`), []File{x})
	c := &Content{Salt: make([]byte, SaltSize), Doc: doc}
	if _, err := SealWithFiles("c", codec.Sum("x"), c, []File{newFile(t, "a.txt", "y")}, newParty(t).key); err == nil {
		t.Error("附件与登记的不一致时不该封包")
	}
	// 没有附件时与原来的格式完全一样。
	plain, _ := CanonicalizeWithFiles([]byte(sampleDoc), nil)
	if !bytes.Equal(plain, mustCanon(t, sampleDoc)) {
		t.Error("没有附件时规范编码不该变")
	}
}

// LoadHeader 不读附件，所以附件那一段坏了它也不知道；其余部分与 LoadPackage 一致。
func TestLoadHeader(t *testing.T) {
	who := newParty(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	pkg := sealFiles(t, []File{newFile(t, "a.bin", strings.Repeat("x", 1<<20))}, who)
	if err := pkg.SaveNew(path); err != nil {
		t.Fatal(err)
	}
	h, err := LoadHeader(path)
	if err != nil || h.Commitment != pkg.Commitment || h.AssetID != pkg.AssetID || h.ChainID != pkg.ChainID ||
		len(h.Recipients) != 1 || h.Recipients[0].Address != who.key.Address {
		t.Fatalf("读出的开头不对: %v %+v", err, h)
	}
	raw, _ := os.ReadFile(path)
	cut := filepath.Join(dir, "cut.json")
	if err := os.WriteFile(cut, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHeader(cut); err != nil {
		t.Fatalf("附件在最后，读开头不该碰到它: %v", err)
	}
	if _, err := LoadPackage(cut); err == nil {
		t.Fatal("残缺的资料包应读不出来")
	}
	// 附件排在前面（别的程序改写过）也认得。
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw, &top)
	front := []byte(`{"files":` + string(top["files"]))
	for _, k := range []string{"version", "chain_id", "asset_id", "commitment", "nonce", "ciphertext", "recipients"} {
		front = append(front, `,"`+k+`":`+string(top[k])...)
	}
	odd := filepath.Join(dir, "odd.json")
	if err := os.WriteFile(odd, append(front, '}'), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, err := LoadHeader(odd); err != nil || h.Commitment != pkg.Commitment {
		t.Fatalf("字段次序不同也应读得出来: %v", err)
	}
	old, _, _ := sealSample(t, who)
	v1 := filepath.Join(dir, "v1.json")
	_ = old.SaveNew(v1)
	if h, err := LoadHeader(v1); err != nil || h.Commitment != old.Commitment {
		t.Fatalf("没有附件的资料包也应读得出来: %v", err)
	}
	for name, text := range map[string]string{"空文件": "", "数组": "[]", "空对象": "{}", "版本不对": `{"version":9}`} {
		p := filepath.Join(dir, "bad.json")
		_ = os.WriteFile(p, []byte(text), 0o600)
		if _, err := LoadHeader(p); err == nil {
			t.Errorf("%s 应报错", name)
		}
	}
}
