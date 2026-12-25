package walletapp

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 对照表自身：不能重复，英文里不能有中文，引用的参数要和中文格式串里的一样多。
func TestMessagesENTable(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range messagesEN {
		zh, en := m[0], m[1]
		if seen[zh] {
			t.Errorf("重复: %s", zh)
		}
		seen[zh] = true
		if han.MatchString(en) || en == "" {
			t.Errorf("英文不对: %s → %s", zh, en)
		}
		n := len(verb.FindAllString(zh, -1))
		for i := 1; i <= n; i++ {
			if c := strings.Count(en, "{"+strconv.Itoa(i)+"}"); c != 1 {
				t.Errorf("参数 %d 在英文里出现了 %d 次: %s → %s", i, c, zh, en)
			}
		}
		if len(slot.FindAllString(en, -1)) != n {
			t.Errorf("参数个数不同: %s → %s", zh, en)
		}
	}
}

// 会显示给用户的说明都要有英文。直接从源码里找字符串，新加一条忘了写英文，这里就会失败。
func TestEveryMessageHasEnglish(t *testing.T) {
	for _, dir := range []string{".", "../state", "../mempool", "../wallet", "../material", "../audit", "../doctemplate"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s 里没有源码: %v", dir, err)
		}
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") || filepath.Base(name) == "messages_en.go" {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					// panic 里的话是写给开发者的，不会显示在界面上。
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "panic" {
						return false
					}
				}
				// 用加号拼起来的说明按拼好的整句查，中间的变量当作一个参数。
				e, ok := n.(ast.Expr)
				if !ok {
					return true
				}
				s, ok := message(e)
				if !ok {
					return true
				}
				if !han.MatchString(s) || strings.HasPrefix(s, "state: ") {
					return false
				}
				sample := strings.ReplaceAll(s, "%d", "7")
				sample = verb.ReplaceAllString(sample, "x")
				if en := english(sample); han.MatchString(en) {
					t.Errorf("%s: 没有英文: %s", fset.Position(e.Pos()), s)
				}
				return false
			})
		}
	}
}

// message 取出一个字符串字面量，或者几段用加号拼成的字符串；拼进去的变量写成 %v。
// 不是这两种，或者里面没有字面量，返回 false。
func message(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		a, okA := message(x.X)
		b, okB := message(x.Y)
		if !okA && !okB {
			return "", false
		}
		if !okA {
			a = "%v"
		}
		if !okB {
			b = "%v"
		}
		return a + b, true
	}
	return "", false
}

func TestEnglish(t *testing.T) {
	for _, c := range [][2]string{
		// 具体的规则先于笼统的
		{"校验失败：状态证明不是这张仓单的", "Check failed: the state proof isn't for this receipt"},
		// 逐层翻译
		{"节点拒绝了交易：签名算法集合不符合该交易的要求：该仓单要求 [ML-DSA-44 SLH-DSA-SHA2-128s]",
			"The node rejected the transaction: The signatures don't match what this transaction requires: this receipt requires [ML-DSA-44 SLH-DSA-SHA2-128s]"},
		{"连不上节点：节点返回了无法解析的响应（HTTP 502）",
			"Can't reach the node: The node sent a response that couldn't be parsed (HTTP 502)"},
		{"无法连接节点 http://127.0.0.1:1: connection refused", "Can't reach node http://127.0.0.1:1: connection refused"},
		{`仓单资料不合规范：资料不符合规则：键 "货物.数量" 出现了不止一次`,
			`The receipt's documents aren't valid: The documents don't follow the rules: the key "货物.数量" appears more than once`},
		{"同一账户排在它前面的交易 1a2b 执行失败（余额不足），后面的交易一并移出",
			"An earlier transaction from the same account, 1a2b, failed (Not enough balance), so the ones after it were removed too"},
		// 参数换了顺序
		{"节点 http://a 上高度 12 的区块头", "Block header at height 12 on node http://a"},
		{"节点 http://a 上高度 12 的区块头。各步所在的区块头没有另外核对",
			"Block header at height 12 on node http://a. The block headers of the individual steps weren't checked separately"},
		// 用户起的中文名字照原样
		{`本机没有账户 "仓库"`, `There is no account "仓库" on this computer`},
		// 不认识的不猜
		{"存储缺少链头记录", "存储缺少链头记录"},
		{"open /x: permission denied", "open /x: permission denied"},
	} {
		if got := english(c[0]); got != c[1] {
			t.Errorf("english(%q)\n得到 %q\n应为 %q", c[0], got, c[1])
		}
	}
}

func TestErrorJSONHasEnglish(t *testing.T) {
	got, err := json.Marshal(errf(CodeInvalid, "口令至少 %d 个字符", 8))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"code":"invalid","message":"口令至少 8 个字符","message_en":"The password must be at least 8 characters"}`
	if string(got) != want {
		t.Errorf("得到 %s", got)
	}
}
