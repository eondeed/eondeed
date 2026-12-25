package material

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

const sampleDoc = `{
  "仓单编号": "WR-2026-000187",
  "仓储机构": "示例仓储有限公司",
  "存货人": {"名称": "示例贸易有限公司", "证件号": "模拟-91310000MA1K"},
  "货物": [
    {"品名": "电解铜", "规格": "Cu-CATH-1", "数量": 25000, "单位": "千克"},
    {"品名": "铝锭", "规格": "Al99.70", "数量": 40000, "单位": "千克"}
  ],
  "估值": {"币种": "CNY", "金额_分": 187500000},
  "入库日期": "2026-12-20",
  "存放天数": 90,
  "已质押": false,
  "备注": null
}`

// party 是测试里的一个账户：地址和解封密钥。
type party struct {
	kem *crypto.KEMKey
	key RecipientKey
}

func newParty(t *testing.T) *party {
	t.Helper()
	m, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		t.Fatal(err)
	}
	// SLH-DSA 密钥生成较慢，这里用固定的 32 字节占位；地址只是三把公钥的哈希。
	k, err := crypto.GenerateKEM()
	if err != nil {
		t.Fatal(err)
	}
	keys := &types.AccountKeys{MLDSAPub: m.Public(), SLHDSAPub: make([]byte, 32), KEMPub: k.Public()}
	rk, err := RecipientOf(keys)
	if err != nil {
		t.Fatal(err)
	}
	return &party{kem: k, key: rk}
}

func mustCanon(t *testing.T, doc string) []byte {
	t.Helper()
	out, err := Canonicalize([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sealSample(t *testing.T, to ...*party) (*Package, *Content, codec.Hash) {
	t.Helper()
	salt, err := NewSalt()
	if err != nil {
		t.Fatal(err)
	}
	c := &Content{Salt: salt, Doc: mustCanon(t, sampleDoc)}
	assetID := codec.Sum(codec.TagAsset, []byte("test"))
	keys := make([]RecipientKey, len(to))
	for i, p := range to {
		keys[i] = p.key
	}
	pkg, err := Seal("rwa-test-1", assetID, c, keys...)
	if err != nil {
		t.Fatal(err)
	}
	return pkg, c, assetID
}

// 键的顺序、缩进和换行不影响规范编码；任何一个值的改动都会改变它。
func TestCanonicalize(t *testing.T) {
	base := mustCanon(t, sampleDoc)

	reordered := `{"备注":null,"已质押":false,"存放天数":90,"入库日期":"2026-12-20",
		"估值":{"金额_分":187500000,"币种":"CNY"},
		"货物":[{"单位":"千克","数量":25000,"规格":"Cu-CATH-1","品名":"电解铜"},
		        {"品名":"铝锭","规格":"Al99.70","数量":40000,"单位":"千克"}],
		"存货人":{"证件号":"模拟-91310000MA1K","名称":"示例贸易有限公司"},
		"仓储机构":"示例仓储有限公司","仓单编号":"WR-2026-000187"}`
	if !bytes.Equal(base, mustCanon(t, reordered)) {
		t.Fatal("键的顺序和空白不应影响规范编码")
	}

	changes := map[string][2]string{
		"改一个数量":   {`"数量": 25000`, `"数量": 25001`},
		"改估值":     {`187500000`, `187500001`},
		"改一个字":    {`示例仓储有限公司`, `示例仓储有限公词`},
		"改布尔值":    {`"已质押": false`, `"已质押": true`},
		"空值改成空串":  {`"备注": null`, `"备注": ""`},
		"数字改成字符串": {`"存放天数": 90`, `"存放天数": "90"`},
		"两项货物对调": {`{"品名": "电解铜", "规格": "Cu-CATH-1", "数量": 25000, "单位": "千克"},
    {"品名": "铝锭", "规格": "Al99.70", "数量": 40000, "单位": "千克"}`, `{"品名": "铝锭", "规格": "Al99.70", "数量": 40000, "单位": "千克"},
    {"品名": "电解铜", "规格": "Cu-CATH-1", "数量": 25000, "单位": "千克"}`},
		"多一个字段":   {`"备注": null`, `"备注": null, "附件": "无"`},
		"键名多一个空格": {`"仓单编号"`, `"仓单编号 "`},
	}
	for name, c := range changes {
		if !strings.Contains(sampleDoc, c[0]) {
			t.Fatalf("%s：样例里找不到要替换的内容", name)
		}
		changed := mustCanon(t, strings.Replace(sampleDoc, c[0], c[1], 1))
		if bytes.Equal(base, changed) {
			t.Fatalf("%s：规范编码没有变化", name)
		}
	}

	// 还原成 JSON 再规范化，得到同一份字节。
	j, err := ToJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(base, mustCanon(t, string(j))) {
		t.Fatal("规范编码还原成 JSON 后再规范化，结果不同")
	}
	if !json.Valid(j) || !strings.Contains(string(j), "电解铜") {
		t.Fatalf("还原出的 JSON 不对:\n%s", j)
	}
}

func TestCanonicalizeRejects(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 20) + "1" + strings.Repeat("}", 20)
	bad := map[string]string{
		"小数":       `{"估值": 1875000.50}`,
		"科学计数法":    `{"估值": 1e6}`,
		"超出 64 位":  `{"n": 99999999999999999999}`,
		"最外层是数组":   `[1, 2]`,
		"最外层是字符串":  `"x"`,
		"对象后有多余内容": `{"a": 1} {"b": 2}`,
		"不是 JSON":  `{"a": }`,
		"嵌套太深":     deep,
		"超过长度上限":   `{"a": "` + strings.Repeat("x", MaxDocBytes) + `"}`,
	}
	for name, doc := range bad {
		if _, err := Canonicalize([]byte(doc)); err == nil {
			t.Fatalf("%s：应被拒绝", name)
		}
	}
	// 负数和 64 位无符号上限是允许的。
	if _, err := Canonicalize([]byte(`{"a": -5, "b": 18446744073709551615}`)); err != nil {
		t.Fatalf("合法的整数被拒绝: %v", err)
	}
}

// 同一个对象里重复的键要拒绝，并指出位置。标准库的做法是后一个盖掉前一个：
// 资料写着数量 10 和数量 20，算出的承诺却和只写数量 20 的一样。
func TestCanonicalizeRejectsDuplicateKeys(t *testing.T) {
	for doc, where := range map[string]string{
		`{"数量": 10, "数量": 20}`:                          `"数量"`,
		`{"货物": {"数量": 10, "单位": "千克", "数量": 20}}`:      `"货物.数量"`,
		`{"货物": [{"品名": "铜"}, {"品名": "铝", "品名": "铝"}]}`: `"货物[1].品名"`,
		`{"a": 1, "b": {"a": 2}, "a": 1}`:               `"a"`,
	} {
		_, err := Canonicalize([]byte(doc))
		if err == nil {
			t.Fatalf("%s：重复的键应被拒绝", doc)
		}
		if !strings.Contains(err.Error(), where) {
			t.Fatalf("%s：错误里应指出 %s，实际 %v", doc, where, err)
		}
	}
	// 不同对象里同名的键、数组里相同的值都不算重复。
	ok := `{"a": 1, "b": {"a": 2}, "c": [{"a": 3}, {"a": 3}], "d": [1, 1]}`
	if _, err := Canonicalize([]byte(ok)); err != nil {
		t.Fatalf("合法的资料被拒绝: %v", err)
	}
	// 明文资料文件走的是同一条路。
	plain := PlainFile{Salt: make([]byte, SaltSize), Document: json.RawMessage(`{"数量": 10, "数量": 20}`)}
	if _, err := plain.Content(); err == nil {
		t.Fatal("明文资料文件里重复的键应被拒绝")
	}
}

// 新签发的资料包只能存成新文件；已有的文件不会被它盖掉。
// 追加授权后的写回是整个替换，不会留下半个文件。
func TestPackageSaveNewIsExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	who := newParty(t)
	seal := func() *Package {
		t.Helper()
		pkg, _, _ := sealSample(t, who)
		return pkg
	}
	first, second := seal(), seal()
	if err := first.SaveNew(path); err != nil {
		t.Fatal(err)
	}
	if err := second.SaveNew(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("文件已存在时 SaveNew 应当拒绝，实际 %v", err)
	}
	got, err := LoadPackage(path)
	if err != nil || got.Commitment != first.Commitment {
		t.Fatalf("被拒绝的保存改动了原文件: %v", err)
	}
	if err := second.Save(path); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadPackage(path); err != nil || got.Commitment != second.Commitment {
		t.Fatalf("Save 应当整个换成新内容: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("资料包应当只有本人可读: %v", info.Mode())
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 1 {
		t.Fatalf("目录里留下了临时文件: %v", left)
	}
}

// 承诺绑定资产 ID、盐和资料三者。
func TestCommitmentBinds(t *testing.T) {
	doc := mustCanon(t, sampleDoc)
	salt, _ := NewSalt()
	id := codec.Sum(codec.TagAsset, []byte("a"))
	base := Commitment(id, salt, doc)

	if Commitment(codec.Sum(codec.TagAsset, []byte("b")), salt, doc) == base {
		t.Fatal("换一张仓单，承诺应不同")
	}
	salt2, _ := NewSalt()
	if Commitment(id, salt2, doc) == base {
		t.Fatal("换一份盐，承诺应不同")
	}
	changed := mustCanon(t, strings.Replace(sampleDoc, "25000", "25001", 1))
	if Commitment(id, salt, changed) == base {
		t.Fatal("改动资料里一个字段，承诺应不同")
	}
	if Commitment(id, salt, doc) != base {
		t.Fatal("同样的输入应得到同样的承诺")
	}
}

func TestSealOpenGrant(t *testing.T) {
	issuer, holder, auditor, stranger := newParty(t), newParty(t), newParty(t), newParty(t)
	pkg, want, assetID := sealSample(t, issuer, holder)

	for name, p := range map[string]*party{"发行人": issuer, "持有人": holder} {
		got, err := pkg.Open(p.key.Address, p.kem)
		if err != nil {
			t.Fatalf("%s应能打开: %v", name, err)
		}
		if !bytes.Equal(got.Salt, want.Salt) || !bytes.Equal(got.Doc, want.Doc) {
			t.Fatalf("%s解出的内容不对", name)
		}
		if Commitment(assetID, got.Salt, got.Doc) != pkg.Commitment {
			t.Fatal("解出的内容与承诺不符")
		}
	}

	// 没有授权的账户打不开。
	if _, err := pkg.Open(auditor.key.Address, auditor.kem); !errors.Is(err, ErrNotRecipient) {
		t.Fatalf("未授权账户应报没有授权，实际 %v", err)
	}
	// 冒用别人的地址、用自己的密钥，也打不开。
	if _, err := pkg.Open(holder.key.Address, stranger.kem); !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("密钥不对应打不开，实际 %v", err)
	}
	// 没有授权的账户不能替别人追加授权。
	if err := pkg.Grant(stranger.key.Address, stranger.kem, auditor.key); !errors.Is(err, ErrNotRecipient) {
		t.Fatalf("未授权账户不能追加授权，实际 %v", err)
	}

	// 持有人追加授权给审计方：密文不变，名单多一条。
	before := append([]byte(nil), pkg.Ciphertext...)
	if err := pkg.Grant(holder.key.Address, holder.kem, auditor.key); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, pkg.Ciphertext) || len(pkg.Recipients) != 3 {
		t.Fatal("追加授权不应改动资料密文")
	}
	got, err := pkg.Open(auditor.key.Address, auditor.kem)
	if err != nil || !bytes.Equal(got.Doc, want.Doc) {
		t.Fatalf("审计方获授权后应能打开: %v", err)
	}
	if err := pkg.Grant(holder.key.Address, holder.kem, auditor.key); err == nil {
		t.Fatal("重复授权应报错")
	}

	// 存盘再读回，仍能打开。
	path := filepath.Join(t.TempDir(), "pkg.json")
	if err := pkg.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPackage(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loaded.Open(auditor.key.Address, auditor.kem); err != nil {
		t.Fatalf("读回的资料包应能打开: %v", err)
	}

	// 明文文件往返：导出再读入，承诺不变。
	plain, err := NewPlainFile(pkg.ChainID, pkg.AssetID, got)
	if err != nil {
		t.Fatal(err)
	}
	back, err := plain.Content()
	if err != nil {
		t.Fatal(err)
	}
	if Commitment(plain.AssetID, back.Salt, back.Doc) != pkg.Commitment {
		t.Fatal("明文文件往返后承诺变了")
	}
}

// 资料包的任何一处被改动，都打不开。
func TestPackageTamper(t *testing.T) {
	issuer, holder := newParty(t), newParty(t)
	pkg, _, _ := sealSample(t, issuer, holder)
	raw, _ := json.Marshal(pkg)

	clone := func() *Package {
		var p Package
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	cases := map[string]func(p *Package){
		"密文改一位":     func(p *Package) { p.Ciphertext[10] ^= 1 },
		"密文末尾改一位":   func(p *Package) { p.Ciphertext[len(p.Ciphertext)-1] ^= 1 },
		"nonce 改一位": func(p *Package) { p.Nonce[0] ^= 1 },
		"承诺改一位":     func(p *Package) { p.Commitment[0] ^= 1 },
		"资产 ID 改一位": func(p *Package) { p.AssetID[0] ^= 1 },
		"链 ID 换掉":   func(p *Package) { p.ChainID = "another-chain" },
		"封装密文改一位":   func(p *Package) { p.Recipients[1].KEMCiphertext[5] ^= 1 },
		"数据密钥密文改一位": func(p *Package) { p.Recipients[1].WrappedKey[5] ^= 1 },
		"把别人的条目换到自己名下": func(p *Package) {
			p.Recipients[1].KEMCiphertext = p.Recipients[0].KEMCiphertext
			p.Recipients[1].WrappedKey = p.Recipients[0].WrappedKey
		},
		"调换两条授权的地址": func(p *Package) {
			p.Recipients[0].Address, p.Recipients[1].Address = p.Recipients[1].Address, p.Recipients[0].Address
		},
	}
	for name, mutate := range cases {
		p := clone()
		mutate(p)
		if _, err := p.Open(holder.key.Address, holder.kem); err == nil {
			t.Fatalf("%s：资料包仍能打开", name)
		}
	}
	// 没改动的副本可以打开。
	if _, err := clone().Open(holder.key.Address, holder.kem); err != nil {
		t.Fatalf("未改动的资料包应能打开: %v", err)
	}

	// 结构不对的资料包在读入时就被拒绝。
	bad := map[string]func(p *Package){
		"版本不对":     func(p *Package) { p.Version = 2 },
		"名单为空":     func(p *Package) { p.Recipients = nil },
		"名单重复":     func(p *Package) { p.Recipients = append(p.Recipients, p.Recipients[0]) },
		"nonce 太短": func(p *Package) { p.Nonce = p.Nonce[:8] },
		"封装密文太短":   func(p *Package) { p.Recipients[0].KEMCiphertext = p.Recipients[0].KEMCiphertext[:100] },
	}
	for name, mutate := range bad {
		p := clone()
		mutate(p)
		if err := p.Validate(); err == nil {
			t.Fatalf("%s：结构检查应失败", name)
		}
	}
}

// 同一份资料封两次，数据密钥和 nonce 都是新的，密文不同。
func TestSealIsFresh(t *testing.T) {
	a := newParty(t)
	salt, _ := NewSalt()
	c := &Content{Salt: salt, Doc: mustCanon(t, sampleDoc)}
	id := codec.Sum(codec.TagAsset, []byte("x"))
	p1, err := Seal("rwa-test-1", id, c, a.key)
	if err != nil {
		t.Fatal(err)
	}
	p2, _ := Seal("rwa-test-1", id, c, a.key)
	if bytes.Equal(p1.Nonce, p2.Nonce) || bytes.Equal(p1.Ciphertext, p2.Ciphertext) {
		t.Fatal("两次加密不应得到相同的 nonce 或密文")
	}
	if bytes.Equal(p1.Recipients[0].WrappedKey, p2.Recipients[0].WrappedKey) {
		t.Fatal("两次封装的数据密钥密文不应相同")
	}
	if p1.Commitment != p2.Commitment {
		t.Fatal("同样的资料和盐，承诺应相同")
	}
	if _, err := Seal("rwa-test-1", id, c); err == nil {
		t.Fatal("没有授权对象应报错")
	}
	if _, err := Seal("rwa-test-1", id, &Content{Salt: salt[:16], Doc: c.Doc}, a.key); err == nil {
		t.Fatal("盐长度不对应报错")
	}
}

// 不是合法 UTF-8 的资料、字符串里不成对的代理项转义都要拒绝。标准库遇到它们不
// 报错，而是换成 U+FFFD：一份按 GBK 保存的资料，“甲”和“乙”各两个字节，都会变成
// 两个替换字符，两份内容不同的资料就有了同一个承诺。
func TestCanonicalizeRejectsUnrepresentableText(t *testing.T) {
	gbk := func(two string) string { return `{"品名":"` + two + `"}` }
	bad := map[string]string{
		"GBK 的“甲”":    gbk("\xbc\xd7"),
		"GBK 的“乙”":    gbk("\xd2\xd2"),
		"键里的非法字节":     "{\"a\xff\":1}",
		"截断的 UTF-8":   "{\"a\":\"\xe4\xb8\"}",
		"UTF-8 写的代理项": "{\"a\":\"\xed\xa0\x80\"}",
		"落单的高位代理项":    `{"a":"x\ud800y"}`,
		"落单的低位代理项":    `{"a":"x\udc01y"}`,
		"高位在末尾":       `{"a":"\ud83d"}`,
		"高位后面不是低位":    `{"a":"\ud83d\u0041"}`,
		"高位后面是高位":     `{"a":"\ud83d\ud83d\udcc4"}`,
		"成对之后多一个低位":   `{"a":"\ud83d\udcc4\udcc4"}`,
		"键里的落单代理项":    `{"\ud800":1}`,
		"大写的转义":       `{"a":"\uD800"}`,
	}
	for name, doc := range bad {
		_, err := Canonicalize([]byte(doc))
		if err == nil || !errors.Is(err, errDocRule) {
			t.Fatalf("%s：应当因为不符合规则被拒绝，实际 %v", name, err)
		}
		if _, err := CanonicalizeWithFiles([]byte(doc), nil); err == nil {
			t.Fatalf("%s：带附件的规范化也应当拒绝", name)
		}
	}
	if a, b := gbk("\xbc\xd7"), gbk("\xd2\xd2"); a == b {
		t.Fatal("两份 GBK 资料应当不同")
	}

	// 合法的输入不受影响：资料里本来就写着的 U+FFFD、成对的代理项、反斜杠后面
	// 恰好跟着 u 的普通文字。
	same := func(a, b string) {
		t.Helper()
		ca, err := Canonicalize([]byte(a))
		if err != nil {
			t.Fatalf("%s 应当被接受: %v", a, err)
		}
		cb, err := Canonicalize([]byte(b))
		if err != nil {
			t.Fatalf("%s 应当被接受: %v", b, err)
		}
		if !bytes.Equal(ca, cb) {
			t.Fatalf("%s 和 %s 是同一份资料，规范编码却不同", a, b)
		}
	}
	same("{\"a\":\"x\ufffdy\"}", `{"a":"x\ufffdy"}`)
	same("{\"a\":\"📄\"}", `{"a":"\ud83d\udcc4"}`)
	same("{\"a\":\"📄\"}", `{"a":"\uD83D\uDCC4"}`)
	same("{\"📄\":\"📄📄\"}", `{"\ud83d\udcc4":"\ud83d\udcc4\ud83d\udcc4"}`)
	same(`{"a":"\\ud800"}`, `{"a":"\u005cud800"}`)
	same(`{"a":"\\\\","b":"\"\\udc00"}`, `{"b":"\u0022\u005cudc00","a":"\u005c\u005c"}`)
}
