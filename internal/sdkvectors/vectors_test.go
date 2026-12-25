// Package sdkvectors 生成 TypeScript SDK 用的对照数据，并保证它和 Go 的实现一致。
//
// SDK 用另一种语言重写了编码、哈希、签名和资料承诺。两边必须逐字节相同，
// 否则 SDK 签的交易节点不认。这里的数据由 Go 算出，SDK 的测试照着核对。
// 改了协议之后用 go test ./internal/sdkvectors -update 重新生成，再把文件复制到 SDK 仓库。
package sdkvectors

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/material"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

var (
	update = flag.Bool("update", false, "重新生成 testdata/vectors.json")
	fuzz   = flag.String("fuzz-out", "", "另外生成一批随机数据写到这个文件")
	fuzzN  = flag.Int("fuzz-n", 3000, "随机数据的条数")
)

const vectorFile = "testdata/vectors.json"

type accountVec struct {
	Name       string            `json:"name"`
	MLDSASeed  codec.HexBytes    `json:"mldsa_seed"`
	SLHDSAPriv codec.HexBytes    `json:"slhdsa_private"`
	KEMSeed    codec.HexBytes    `json:"mlkem_seed"`
	Keys       types.AccountKeys `json:"public_keys"`
	Address    types.Address     `json:"address"`
}

// opVec 是一笔交易的内容。64 位整数写成十进制字符串。
type opVec struct {
	Type            string         `json:"type"`
	To              *types.Address `json:"to,omitempty"`
	Amount          string         `json:"amount,omitempty"`
	Holder          *types.Address `json:"holder,omitempty"`
	Commitment      *codec.Hash    `json:"commitment,omitempty"`
	RetentionDays   uint32         `json:"retention_days,omitempty"`
	AssetID         *codec.Hash    `json:"asset_id,omitempty"`
	ExpectedVersion string         `json:"expected_version,omitempty"`
}

type txVec struct {
	Name        string `json:"name"`
	Account     int    `json:"account"`
	ChainID     string `json:"chain_id"`
	Nonce       string `json:"nonce"`
	BaseFee     string `json:"base_fee"`
	RegisterFee string `json:"register_fee"`
	Tip         string `json:"tip"`
	Op          opVec  `json:"op"`
	Dual        bool   `json:"dual"`

	Fee       string         `json:"fee"`
	Size      int            `json:"size"`
	SignBytes codec.HexBytes `json:"sign_bytes"`
	TxID      codec.Hash     `json:"txid"`
	WID       codec.Hash     `json:"wid"`
	AssetID   *codec.Hash    `json:"asset_id,omitempty"`
	Raw       codec.HexBytes `json:"raw,omitempty"`
}

type badTxVec struct {
	Name string         `json:"name"`
	Raw  codec.HexBytes `json:"raw"`
}

type docVec struct {
	Name string `json:"name"`
	JSON string `json:"json"`
	// Canonical 为空表示这份资料必须被拒绝。
	Canonical codec.HexBytes `json:"canonical,omitempty"`
}

type commitVec struct {
	AssetID    codec.Hash     `json:"asset_id"`
	Salt       codec.HexBytes `json:"salt"`
	Doc        codec.HexBytes `json:"doc"`
	Commitment codec.Hash     `json:"commitment"`
}

type fileVec struct {
	Name string         `json:"name"`
	Data codec.HexBytes `json:"data"`
}

type filesVec struct {
	Files []fileVec `json:"files"`
	// Canonical 是带上附件清单的资料。为空表示这组附件必须被拒绝。
	Canonical codec.HexBytes `json:"canonical,omitempty"`
}

type amountVec struct {
	Text string `json:"text"`
	// Units 为空表示这种写法必须被拒绝。
	Units string `json:"units,omitempty"`
}

type hashVec struct {
	Tag   string           `json:"tag"`
	Parts []codec.HexBytes `json:"parts"`
	Hash  codec.Hash       `json:"hash"`
}

type vectors struct {
	Accounts []accountVec    `json:"accounts"`
	Hashes   []hashVec       `json:"hashes"`
	Txs      []txVec         `json:"txs"`
	BadTxs   []badTxVec      `json:"bad_txs"`
	Docs     []docVec        `json:"documents"`
	Commits  []commitVec     `json:"commitments"`
	Amounts  []amountVec     `json:"amounts"`
	Formats  []amountVec     `json:"formats"`
	Files    []filesVec      `json:"attachments"`
	Package  json.RawMessage `json:"package"`
	PkgDoc   string          `json:"package_document"`
	// PkgFiles 是带附件的资料包，附件是 Files 的第一组。
	PkgFiles json.RawMessage `json:"package_with_files"`
	KeyFile  json.RawMessage `json:"keyfile"`
	KeyPass  string          `json:"keyfile_password"`
}

func u(v uint64) string { return strconv.FormatUint(v, 10) }

func derive(t testing.TB, name string) *wallet.Account {
	t.Helper()
	a, err := wallet.DeriveAccount(name, []byte("sdk-vectors/"+name))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func secret(t testing.TB, a *wallet.Account, alg crypto.AlgID) []byte {
	t.Helper()
	s, err := a.Signer(alg)
	if err != nil {
		t.Fatal(err)
	}
	return s.Secret()
}

// txCase 描述要生成的一笔交易。
type txCase struct {
	name          string
	account       int
	chain         string
	nonce         uint64
	base, reg     uint64
	tip           uint64
	op            opVec
	dual, keepRaw bool
}

func build(t testing.TB, accounts []*wallet.Account, c txCase) (txVec, *types.Tx) {
	t.Helper()
	a := accounts[c.account]
	in := wallet.FeeInputs{BaseFee: c.base, RegisterFee: c.reg, Tip: c.tip}
	algs := []crypto.AlgID{crypto.AlgMLDSA44}
	if c.dual {
		algs = append(algs, crypto.AlgSLHDSA128s)
	}
	num := func(s string) uint64 {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	var tx *types.Tx
	var err error
	switch c.op.Type {
	case "REGISTER":
		tx, err = a.Register(c.chain, c.nonce, in)
	case "PAY":
		tx, err = a.Pay(c.chain, c.nonce, *c.op.To, num(c.op.Amount), in)
	case "ISSUE":
		tx, err = a.Issue(c.chain, c.nonce, types.IssuePayload{Holder: *c.op.Holder, Commitment: *c.op.Commitment, RetentionDays: c.op.RetentionDays}, algs, in)
	case "TRANSFER":
		tx, err = a.Transfer(c.chain, c.nonce, types.TransferPayload{AssetID: *c.op.AssetID, To: *c.op.To, ExpectedVersion: num(c.op.ExpectedVersion)}, algs, in)
	case "REDEEM":
		tx, err = a.Redeem(c.chain, c.nonce, types.RedeemPayload{AssetID: *c.op.AssetID, ExpectedVersion: num(c.op.ExpectedVersion)}, algs, in)
	default:
		t.Fatalf("未知的类型 %s", c.op.Type)
	}
	if err != nil {
		t.Fatalf("%s: %v", c.name, err)
	}
	v := txVec{
		Name: c.name, Account: c.account, ChainID: c.chain, Nonce: u(c.nonce),
		BaseFee: u(c.base), RegisterFee: u(c.reg), Tip: u(c.tip), Op: c.op, Dual: c.dual,
		Fee: u(tx.Body.Fee), Size: tx.Size(), SignBytes: tx.SignBytes(), TxID: tx.ID(), WID: tx.WID(),
	}
	if c.op.Type == "ISSUE" {
		id, _ := tx.AssetID()
		v.AssetID = &id
	}
	if c.keepRaw {
		v.Raw = tx.Raw()
	}
	return v, tx
}

func hashOf(s string) *codec.Hash { h := codec.Sum("rwa/v1/test", []byte(s)); return &h }

func txCases(accounts []*wallet.Account) []txCase {
	bob, carol := accounts[1].Address, accounts[2].Address
	pay := func(amount uint64) opVec { return opVec{Type: "PAY", To: &bob, Amount: u(amount)} }
	const base, reg = 1000, 10000
	out := []txCase{
		{"register", 0, "rwa-lab-1", 0, base, reg, 0, opVec{Type: "REGISTER"}, true, true},
		{"pay", 0, "rwa-lab-1", 1, base, reg, 0, pay(1_500_000), false, true},
		{"issue single", 0, "rwa-lab-1", 2, base, reg, 0, opVec{Type: "ISSUE", Holder: &bob, Commitment: hashOf("a"), RetentionDays: 365}, false, true},
		{"issue dual", 0, "rwa-lab-1", 3, base, reg, 0, opVec{Type: "ISSUE", Holder: &bob, Commitment: hashOf("b"), RetentionDays: 3650}, true, true},
		{"transfer single", 1, "rwa-lab-1", 1, base, reg, 0, opVec{Type: "TRANSFER", AssetID: hashOf("x"), To: &carol, ExpectedVersion: "0"}, false, true},
		{"transfer dual", 1, "rwa-lab-1", 2, base, reg, 0, opVec{Type: "TRANSFER", AssetID: hashOf("y"), To: &carol, ExpectedVersion: "7"}, true, true},
		{"redeem single", 2, "rwa-lab-1", 1, base, reg, 0, opVec{Type: "REDEEM", AssetID: hashOf("x"), ExpectedVersion: "1"}, false, true},
		{"redeem dual", 2, "rwa-lab-1", 2, base, reg, 0, opVec{Type: "REDEEM", AssetID: hashOf("y"), ExpectedVersion: "300"}, true, true},
		{"retention max", 0, "rwa-lab-1", 9, base, reg, 0, opVec{Type: "ISSUE", Holder: &carol, Commitment: hashOf("c"), RetentionDays: types.MaxRetentionDays}, true, false},
		{"tip", 0, "rwa-lab-1", 4, base, reg, 123_456_789, pay(1), false, false},
		{"zero base fee", 0, "rwa-lab-1", 4, 0, 0, 0, pay(1), false, false},
		{"register with other fees", 1, "rwa-lab-1", 5, 7, 1 << 33, 11, opVec{Type: "REGISTER"}, true, false},
		{"chain id 1 byte", 0, "x", 4, base, reg, 0, pay(1), false, false},
		{"chain id 23 bytes", 0, strings.Repeat("a", 23), 4, base, reg, 0, pay(1), false, false},
		{"chain id 24 bytes", 0, strings.Repeat("b", 24), 4, base, reg, 0, pay(1), false, false},
		{"chain id 32 bytes", 0, strings.Repeat("c", 32), 4, base, reg, 0, pay(1), false, false},
	}
	// 整数编码在这些边界上变长，手续费的估算也跟着变。
	edges := []uint64{0, 1, 23, 24, 255, 256, 65535, 65536, 1<<32 - 1, 1 << 32, 1<<53 - 1, 1 << 53, 1<<53 + 1, 1<<63 - 1, 1 << 63, math.MaxUint64}
	for _, e := range edges {
		out = append(out, txCase{"nonce " + u(e), 0, "rwa-lab-1", e, base, reg, 0, pay(5), false, false})
		if e > 0 {
			out = append(out, txCase{"amount " + u(e), 0, "rwa-lab-1", 5, base, reg, 0, pay(e), false, false})
		}
		out = append(out, txCase{"version " + u(e), 1, "rwa-lab-1", 5, base, reg, 0, opVec{Type: "REDEEM", AssetID: hashOf("z"), ExpectedVersion: u(e)}, false, false})
	}
	// 手续费自己跨过编码长度的边界。
	for _, target := range []uint64{255, 256, 65535, 65536, 1<<32 - 1, 1 << 32} {
		for d := uint64(0); d < 6; d++ {
			if target > 2600+d {
				out = append(out, txCase{fmt.Sprintf("fee near %d (%d)", target, d), 0, "rwa-lab-1", 5, target - 2540 - d*3, reg, 0, pay(5), false, false})
			}
		}
	}
	return out
}

func badTxs(t testing.TB, tx, reg *types.Tx) []badTxVec {
	raw := tx.Raw()
	var out []badTxVec
	add := func(name string, b []byte) {
		if _, err := types.DecodeTx(b); err == nil {
			t.Fatalf("%s：Go 接受了这笔本应拒绝的交易", name)
		}
		out = append(out, badTxVec{name, b})
	}
	// mutate 改动解码后的交易再编码：编码本身是规范的，内容不合规则。
	mutate := func(name string, f func(*types.SignedTx)) {
		st := tx.SignedTx
		st.Sigs = append([]types.Signature(nil), st.Sigs...)
		f(&st)
		add(name, codec.MustMarshal(st))
	}
	replace := func(name string, src, from, to []byte) {
		if bytes.Count(src, from) != 1 {
			t.Fatalf("%s：要替换的片段出现了 %d 次", name, bytes.Count(src, from))
		}
		add(name, bytes.Replace(src, from, to, 1))
	}
	add("empty", []byte{})
	add("trailing byte", append(append([]byte(nil), raw...), 0))
	add("truncated", raw[:len(raw)-1])
	add("not an array", []byte{0x01})
	mutate("version 2", func(s *types.SignedTx) { s.Body.Version = 2 })
	mutate("type 9", func(s *types.SignedTx) { s.Body.Type = 9 })
	mutate("empty chain id", func(s *types.SignedTx) { s.Body.ChainID = "" })
	mutate("chain id 33 bytes", func(s *types.SignedTx) { s.Body.ChainID = strings.Repeat("a", 33) })
	mutate("no signature", func(s *types.SignedTx) { s.Sigs = nil })
	mutate("algorithm 3", func(s *types.SignedTx) { s.Sigs[0] = types.Signature{Alg: 3, Sig: make([]byte, crypto.MLDSA65SigSize)} })
	mutate("short signature", func(s *types.SignedTx) { s.Sigs[0].Sig = s.Sigs[0].Sig[1:] })
	mutate("duplicate signature", func(s *types.SignedTx) { s.Sigs = append(s.Sigs, s.Sigs[0]) })
	mutate("signatures out of order", func(s *types.SignedTx) {
		s.Sigs = []types.Signature{{Alg: 2, Sig: make([]byte, crypto.SLHDSASigSize)}, s.Sigs[0]}
	})
	mutate("payload of another type", func(s *types.SignedTx) { s.Body.Type = types.TxTransfer })
	mutate("payload with trailing byte", func(s *types.SignedTx) { s.Body.Payload = append(append([]byte(nil), s.Body.Payload...), 0) })
	mutate("empty payload", func(s *types.SignedTx) { s.Body.Payload = nil })
	bob := tx.Pay().To
	payload := func(tail ...byte) []byte {
		return append(append([]byte{0x82, 0x58, 48}, bob[:]...), tail...)
	}
	mutate("payload integer not shortest", func(s *types.SignedTx) { s.Body.Payload = payload(0x18, 0x05) })
	mutate("payload float", func(s *types.SignedTx) { s.Body.Payload = payload(0xf9, 0x3c, 0x00) })
	mutate("payload negative", func(s *types.SignedTx) { s.Body.Payload = payload(0x20) })
	mutate("payload bignum tag", func(s *types.SignedTx) { s.Body.Payload = payload(0xc2, 0x41, 0x05) })
	mutate("payload null", func(s *types.SignedTx) { s.Body.Payload = payload(0xf6) })
	mutate("payload address 47 bytes", func(s *types.SignedTx) {
		s.Body.Payload = append(append([]byte{0x82, 0x58, 47}, bob[:47]...), 0x05)
	})
	mutate("payload extra field", func(s *types.SignedTx) {
		s.Body.Payload = append(append(append([]byte{0x83, 0x58, 48}, bob[:]...), 0x05), 0x05)
	})
	mutate("retention days over 32 bits", func(s *types.SignedTx) {
		h := *hashOf("a")
		p := append([]byte{0x83, 0x58, 48}, bob[:]...)
		p = append(append(p, 0x58, 48), h[:]...)
		s.Body.Type, s.Body.Payload = types.TxIssue, append(p, 0x1b, 0, 0, 0, 1, 0, 0, 0, 0)
	})
	chain := append([]byte{0x69}, "rwa-lab-1"...)
	replace("chain id length not shortest", raw, chain, append([]byte{0x78, 9}, "rwa-lab-1"...))
	replace("chain id as bytes", raw, chain, append([]byte{0x49}, "rwa-lab-1"...))
	replace("chain id invalid utf-8", raw, chain, append([]byte{0x69}, "rwa-lab-\xff"...))
	add("outer array indefinite", append(append([]byte{0x9f}, raw[1:]...), 0xff))
	add("outer array length not shortest", append([]byte{0x98, 2}, raw[1:]...))
	add("tagged", append([]byte{0xd9, 0xd9, 0xf7}, raw...))
	// REGISTER 的载荷是三把公钥，少一把不行。
	keys := reg.Register()
	st := reg.SignedTx
	st.Body.Payload = codec.MustMarshal([]any{[]byte(keys.MLDSAPub), []byte(keys.SLHDSAPub)})
	add("register with two keys", codec.MustMarshal(st))
	return out
}

func nested(depth int, inner string) string {
	return strings.Repeat(`{"a":`, depth) + inner + strings.Repeat("}", depth)
}

func docCases() [][2]string {
	s := func(n int) string { return strings.Repeat("x", n) }
	out := [][2]string{
		{"empty object", `{}`},
		{"warehouse receipt", "{\n  \"仓单编号\": \"WR-2026-0001\",\n  \"货物\": [{\"品名\": \"电解铜\", \"数量\": 25000, \"单位\": \"千克\"}],\n  \"估值_分\": 187500000,\n  \"已质押\": false,\n  \"备注\": null\n}"},
		{"key order", `{"b":1,"aa":2,"a":3,"":4,"B":5,"bb":6}`},
		{"key order by utf-8 bytes", `{"😀":1,"～a":2,"é":3,"zz":4}`},
		{"escapes", `{"\u0061":"\n\t\"\\\/\u00e9\ud83d\ude00"}`},
		// 落单的代理项不表示任何字符，这样的资料被拒绝；资料里本来就写着的 U+FFFD 照常接受。
		{"lone surrogate", `{"a":"x\ud800y"}`},
		{"lone low surrogate", `{"a":"x\udc01y"}`},
		{"two lone surrogates", `{"a":"\ud800\ud801\udc00\udc00"}`},
		{"replacement character", "{\"a\":\"x\ufffdy\"}"},
		{"replacement character escaped", `{"a":"x\ufffdy"}`},
		{"spaces", " \t\r\n{ \"a\" : [ 1 , 2 ] } \n"},
		{"proto key", `{"__proto__":{"x":1},"constructor":2}`},
		{"numeric keys", `{"10":1,"9":2,"1":3}`},
		{"negative zero", `{"a":-0}`},
		{"nested arrays", `{"a":[[],[[]],{},[{}]]}`},
		{"depth 12", nested(12, `1`)},
		{"depth 12 empty", nested(12, `{}`)},
		{"depth 13", nested(13, `1`)},
		{"depth 13 empty", nested(13, `{}`)},
		{"array depth 12", `{"a":` + strings.Repeat("[", 11) + `1` + strings.Repeat("]", 11) + `}`},
		{"array depth 13", `{"a":` + strings.Repeat("[", 12) + `1` + strings.Repeat("]", 12) + `}`},
		{"largest allowed", `{"a":"` + s(65530) + `"}`},
		{"one byte too large", `{"a":"` + s(65531) + `"}`},
		{"duplicate key", `{"a":1,"a":2}`},
		{"duplicate nested key", `{"a":[{"b":1,"b":1}]}`},
		{"duplicate key by escape", `{"a":1,"\u0061":2}`},
		{"duplicate key by surrogate", `{"\ud800":1,"\ud801":2}`},
		{"fraction", `{"a":1.5}`}, {"fraction zero", `{"a":1.0}`}, {"exponent", `{"a":1e3}`}, {"exponent upper", `{"a":1E3}`},
		{"leading zero", `{"a":01}`}, {"plus sign", `{"a":+1}`}, {"bare minus", `{"a":-}`}, {"nan", `{"a":NaN}`},
		{"trailing comma", `{"a":1,}`}, {"trailing comma array", `{"a":[1,]}`}, {"missing colon", `{"a" 1}`}, {"missing comma", `{"a":1 "b":2}`},
		{"missing value", `{"a":}`}, {"unclosed", `{"a":1`}, {"single quotes", `{'a':1}`}, {"comment", `{"a":1}//x`},
		{"trailing content", `{"a":1} {}`}, {"trailing bracket", `{"a":1}]`}, {"mismatched bracket", `{"a":[1}`},
		{"top array", `[1]`}, {"top string", `"a"`}, {"top null", `null`}, {"empty input", ``}, {"spaces only", `  `},
		{"byte order mark", "\ufeff{}"}, {"control character", "{\"a\":\"x\ny\"}"}, {"bad escape", `{"a":"\x"}`}, {"short unicode escape", `{"a":"\u12"}`},
		{"no-break space", "{\u00a0\"a\":1}"}, {"key not string", `{1:2}`}, {"bad literal", `{"a":tru}`}, {"literal case", `{"a":True}`},
	}
	for _, n := range []string{"0", "1", "23", "24", "255", "256", "65535", "65536", "4294967295", "4294967296", "9007199254740991", "9007199254740992", "9007199254740993",
		"9223372036854775807", "9223372036854775808", "18446744073709551615", "18446744073709551616",
		"-1", "-24", "-25", "-256", "-257", "-65536", "-65537", "-4294967296", "-4294967297", "-9007199254740991", "-9007199254740993", "-9223372036854775808", "-9223372036854775809"} {
		out = append(out, [2]string{"integer " + n, `{"a":` + n + `}`})
	}
	for _, n := range []int{23, 24, 255, 256} {
		out = append(out, [2]string{fmt.Sprintf("string of %d", n), `{"` + s(n) + `":"` + s(n) + `"}`})
	}
	items := strings.TrimSuffix(strings.Repeat("0,", 24), ",")
	return append(out, [2]string{"array of 24", `{"a":[` + items + `]}`})
}

// filesDoc 是附件用例共用的资料，附件清单加在它上面。
const filesDoc = `{"z":1,"品名":"电解铜"}`

func filesOf(vec []fileVec) ([]material.File, error) {
	var out []material.File
	for _, f := range vec {
		m, err := material.NewFile(f.Name, f.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, nil
}

// fileCases 是各种附件名，接受和拒绝由 Go 的实现说了算。
func fileCases() []filesVec {
	named := func(names ...string) filesVec {
		var v filesVec
		for i, n := range names {
			v.Files = append(v.Files, fileVec{n, codec.HexBytes(fmt.Sprintf("内容 %d", i))})
		}
		return v
	}
	many := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("%d.txt", i))
		}
		return out
	}
	out := []filesVec{named("质检报告.pdf", "a.b.c", "photo 1.jpg"), named(many(20)...), named(many(21)...), {Files: []fileVec{{"empty.txt", nil}}},
		named("a.pdf", "a.pdf"), named("A.pdf", "a.PDF"), named("İ.pdf", "i.pdf"), named("Σ.pdf", "ς.pdf"), named("ΑΣ", "ας"), named("ΑΣ", "ασ"), named("ß", "SS"), named("K", "\u212a")}
	for _, n := range []string{"", ".", "..", ".hidden", "a.", "a ", " a", "a\u3000", "\u00a0a", "\ufeffa", "a\u2028", "a\u0085", "a/b", `a\b`, "a:b", "a*b", "a?b", `a"b`, "a<b", "a>b", "a|b", "a\tb", "a\x00b", "a\x7fb",
		"a\u202eb", "a\u200eb", "a\u061cb", "a\u2069b", "a\u200bb", "CON", "con.txt", "Con .txt", "CON .x.y", "CONS", "nul", "aux.tar.gz", "prn.", "COM1", "com9.log", "COM10", "COM", "lpt0", "LPT1 .txt", "ｃｏｎ", "com¹",
		strings.Repeat("a", 200), strings.Repeat("a", 201), strings.Repeat("字", 66) + "ab", strings.Repeat("字", 67), "😀.png", "e\u0301.txt", "%2e%2e", "-rf", "~", "a;b", "a'b", "a&b"} {
		out = append(out, named(n))
	}
	for i := range out {
		if files, err := filesOf(out[i].Files); err == nil {
			out[i].Canonical, _ = material.CanonicalizeWithFiles([]byte(filesDoc), files)
		}
	}
	return out
}

func docVecOf(name, text string) docVec {
	v := docVec{Name: name, JSON: text}
	if c, err := material.Canonicalize([]byte(text)); err == nil {
		v.Canonical = c
	}
	return v
}

func generate(t testing.TB) *vectors {
	v := &vectors{}
	var accounts []*wallet.Account
	for _, name := range []string{"alice", "bob", "carol"} {
		a := derive(t, name)
		accounts = append(accounts, a)
		v.Accounts = append(v.Accounts, accountVec{
			Name: name, MLDSASeed: secret(t, a, crypto.AlgMLDSA44), SLHDSAPriv: secret(t, a, crypto.AlgSLHDSA128s),
			KEMSeed: a.KEM().Secret(), Keys: a.Keys, Address: a.Address,
		})
	}
	for _, c := range []struct {
		tag   string
		parts []string
	}{{"rwa/v1/tx", nil}, {"rwa/v1/tx", []string{""}}, {"rwa/v1/tx", []string{"a", "bc"}}, {"rwa/v1/tx", []string{"ab", "c"}}, {"rwa/v1/doc", []string{strings.Repeat("z", 300)}}} {
		h := hashVec{Tag: c.tag, Parts: []codec.HexBytes{}}
		var parts [][]byte
		for _, p := range c.parts {
			h.Parts, parts = append(h.Parts, codec.HexBytes(p)), append(parts, []byte(p))
		}
		h.Hash = codec.Sum(c.tag, parts...)
		v.Hashes = append(v.Hashes, h)
	}
	built := map[string]*types.Tx{}
	for _, c := range txCases(accounts) {
		tv, tx := build(t, accounts, c)
		v.Txs, built[c.name] = append(v.Txs, tv), tx
	}
	v.BadTxs = badTxs(t, built["pay"], built["register"])
	for _, c := range docCases() {
		v.Docs = append(v.Docs, docVecOf(c[0], c[1]))
	}
	v.Files = fileCases()
	for i, d := range v.Docs {
		if d.Canonical == nil || len(d.Canonical) > 1000 {
			continue
		}
		id, salt := *hashOf(fmt.Sprint("asset", i)), codec.Sum("rwa/v1/test", []byte(fmt.Sprint("salt", i)))
		v.Commits = append(v.Commits, commitVec{id, salt[:32], d.Canonical, material.Commitment(id, salt[:32], d.Canonical)})
	}
	for _, s := range []string{"0", "1", "1500000", "1.5rwc", "1.5 RWC", " 1.5 rwc ", "0rwc", ".5rwc", "5.rwc", "5rwc", "0.000001rwc", "0.0000001rwc", "1.0000000rwc", "007", "007rwc",
		"18446744073709.551615rwc", "18446744073709.551616rwc", "18446744073710rwc", "18446744073709551615", "18446744073709551616", "99999999999999999999999rwc",
		"", " ", "rwc", ".rwc", ".", "-1", "+1", "-1rwc", "+1rwc", "1e3", "1_000", "1,000", "0x10", "１", "1.5", "1..5rwc", "1.5.5rwc", "1.+5rwc", "1. 5rwc", "1 .5rwc", "1.5rwcrwc", "rwc1", "1 5rwc", "\t2rwc\n"} {
		a := amountVec{Text: s}
		if n, err := types.ParseAmount(s); err == nil {
			a.Units = u(n)
		}
		v.Amounts = append(v.Amounts, a)
	}
	for _, n := range []uint64{0, 1, 10, 999_999, 1_000_000, 1_000_001, 1_500_000, 123_456_789, 1 << 53, 1<<53 + 1, math.MaxUint64} {
		v.Formats = append(v.Formats, amountVec{types.FormatAmount(n), u(n)})
	}
	return v
}

// sealed 生成资料包和密钥文件。它们带有随机数，每次不同，所以只在 -update 时生成。
func sealed(t testing.TB, v *vectors) {
	alice, bob := derive(t, "alice"), derive(t, "bob")
	v.PkgDoc = v.Docs[1].JSON
	doc, err := material.Canonicalize([]byte(v.PkgDoc))
	if err != nil {
		t.Fatal(err)
	}
	salt, err := material.NewSalt()
	if err != nil {
		t.Fatal(err)
	}
	var to []material.RecipientKey
	for _, a := range []*wallet.Account{alice, bob} {
		r, err := material.RecipientOf(&a.Keys)
		if err != nil {
			t.Fatal(err)
		}
		to = append(to, r)
	}
	id := types.NewAssetID("rwa-lab-1", alice.Address, 3)
	pkg, err := material.Seal("rwa-lab-1", id, &material.Content{Salt: salt, Doc: doc}, to...)
	if err != nil {
		t.Fatal(err)
	}
	if v.Package, err = json.Marshal(pkg); err != nil {
		t.Fatal(err)
	}
	files, err := filesOf(v.Files[0].Files)
	if err != nil {
		t.Fatal(err)
	}
	withFiles, err := material.SealWithFiles("rwa-lab-1", id, &material.Content{Salt: salt, Doc: v.Files[0].Canonical}, files, to...)
	if err != nil {
		t.Fatal(err)
	}
	if v.PkgFiles, err = json.Marshal(withFiles); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ks, err := wallet.OpenKeystore(dir)
	if err != nil {
		t.Fatal(err)
	}
	v.KeyPass = "测试口令 only-for-tests"
	if err := ks.Save(alice, []byte(v.KeyPass)); err != nil {
		t.Fatal(err)
	}
	if v.KeyFile, err = os.ReadFile(filepath.Join(dir, "alice.key.json")); err != nil {
		t.Fatal(err)
	}
}

func encode(t testing.TB, v *vectors) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestVectors(t *testing.T) {
	got := generate(t)
	if *update {
		sealed(t, got)
		if err := os.MkdirAll(filepath.Dir(vectorFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vectorFile, encode(t, got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(vectorFile)
	if err != nil {
		t.Fatal(err)
	}
	var want vectors
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	got.Package, got.PkgDoc, got.PkgFiles, got.KeyFile, got.KeyPass = want.Package, want.PkgDoc, want.PkgFiles, want.KeyFile, want.KeyPass
	if !bytes.Equal(encode(t, got), encode(t, &want)) {
		t.Fatal("对照数据和现在的实现不一致。协议确实改了的话，用 -update 重新生成，并同步到 SDK 仓库")
	}
	// 资料包和密钥文件带随机数，不能重新生成来比，改为确认现在的实现仍打得开。
	var pkg material.Package
	if err := json.Unmarshal(want.Package, &pkg); err != nil {
		t.Fatal(err)
	}
	bob := derive(t, "bob")
	c, err := pkg.Open(bob.Address, bob.KEM())
	if err != nil {
		t.Fatal(err)
	}
	if doc, err := material.Canonicalize([]byte(want.PkgDoc)); err != nil || !bytes.Equal(doc, c.Doc) {
		t.Fatal("资料包里的内容不对", err)
	}
	var withFiles material.Package
	if err := json.Unmarshal(want.PkgFiles, &withFiles); err != nil {
		t.Fatal(err)
	}
	if c, err = withFiles.Open(bob.Address, bob.KEM()); err != nil {
		t.Fatal(err)
	}
	if listed, err := withFiles.OpenFiles(c, nil); err != nil || len(listed) != len(want.Files[0].Files) {
		t.Fatal("资料包里的附件不对", err)
	}
}

// ---------------------------------------------------------------- 随机数据

type fuzzFile struct {
	Accounts []accountVec `json:"accounts"`
	Txs      []txVec      `json:"txs"`
	Docs     []docVec     `json:"documents"`
}

func randUint(r *rand.Rand) uint64 { return r.Uint64() >> r.IntN(64) }

func randString(r *rand.Rand) string {
	pool := []string{"a", "b", "Z", "0", " ", "\"", "\\", "\n", "é", "仓", "单", "～", "😀", "𠮷", "\u0000", "\u2028", "/", "<"}
	var b strings.Builder
	for range r.IntN(8) {
		b.WriteString(pool[r.IntN(len(pool))])
	}
	return b.String()
}

func randValue(r *rand.Rand, depth int) string {
	switch k := r.IntN(12); {
	case k < 3:
		s, _ := json.Marshal(randString(r))
		return string(s)
	case k < 6:
		n := u(randUint(r))
		if r.IntN(2) == 0 {
			n = strconv.FormatInt(-int64(randUint(r)>>1), 10)
		}
		return n
	case k == 6:
		return []string{"true", "false", "null", "1.5", "1e2", "18446744073709551616", "-9223372036854775809"}[r.IntN(7)]
	case k < 9 && depth < 14:
		return randObject(r, depth)
	case depth < 14:
		var items []string
		for range r.IntN(4) {
			items = append(items, randValue(r, depth+1))
		}
		return "[" + strings.Join(items, ", ") + "]"
	default:
		return "0"
	}
}

func randObject(r *rand.Rand, depth int) string {
	var items []string
	for range r.IntN(6) {
		k, _ := json.Marshal(randString(r))
		items = append(items, string(k)+": "+randValue(r, depth+1))
	}
	return "{" + strings.Join(items, " ,") + "}"
}

// mangle 随机改动一个字节，得到多半不合法、偶尔仍合法的 JSON。
func mangle(r *rand.Rand, s string) string {
	b := []byte(s)
	i := r.IntN(len(b))
	switch r.IntN(3) {
	case 0:
		b[i] = "{}[]:,\"0-9.eE tn\\"[r.IntN(16)]
	case 1:
		b = append(b[:i], b[i+1:]...)
	default:
		b = append(b[:i], append([]byte{b[i]}, b[i:]...)...)
	}
	return strings.ToValidUTF8(string(b), "?")
}

func TestFuzzOut(t *testing.T) {
	if *fuzz == "" {
		t.Skip("没有给 -fuzz-out")
	}
	r := rand.New(rand.NewPCG(20261225, 7))
	var out fuzzFile
	var accounts []*wallet.Account
	for i := range 4 {
		a := derive(t, fmt.Sprint("fuzz", i))
		accounts = append(accounts, a)
		out.Accounts = append(out.Accounts, accountVec{Name: a.Name, MLDSASeed: secret(t, a, crypto.AlgMLDSA44),
			SLHDSAPriv: secret(t, a, crypto.AlgSLHDSA128s), KEMSeed: a.KEM().Secret(), Keys: a.Keys, Address: a.Address})
	}
	for i := range *fuzzN {
		from := r.IntN(4)
		to := accounts[(from+1+r.IntN(3))%4].Address
		c := txCase{name: fmt.Sprint(i), account: from, chain: hex.EncodeToString([]byte(u(randUint(r))))[:1+r.IntN(2)] + "-" + u(randUint(r)), nonce: randUint(r),
			base: randUint(r) >> 8, reg: randUint(r) >> 8, tip: randUint(r) >> 8}
		c.dual = i%60 == 0 // 双签慢，少做一些
		switch r.IntN(5) {
		case 0:
			c.op = opVec{Type: "ISSUE", Holder: &to, Commitment: hashOf(c.name), RetentionDays: 1 + uint32(randUint(r)%types.MaxRetentionDays)}
		case 1:
			c.op = opVec{Type: "TRANSFER", AssetID: hashOf(c.name), To: &to, ExpectedVersion: u(randUint(r))}
		case 2:
			c.op = opVec{Type: "REDEEM", AssetID: hashOf(c.name), ExpectedVersion: u(randUint(r))}
		case 3:
			if c.dual {
				c.op = opVec{Type: "REGISTER"}
				break
			}
			fallthrough
		default:
			c.op, c.dual = opVec{Type: "PAY", To: &to, Amount: u(1 + randUint(r)>>1)}, false
		}
		v, _ := build(t, accounts, c)
		out.Txs = append(out.Txs, v)
	}
	for i := range *fuzzN * 5 {
		s := randObject(r, 0)
		if i%2 == 1 {
			s = mangle(r, s)
		}
		out.Docs = append(out.Docs, docVecOf(fmt.Sprint(i), s))
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(*fuzz, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
