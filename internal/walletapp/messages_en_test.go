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
	for _, dir := range []string{".", "../state", "../mempool", "../wallet", "../material", "../audit"} {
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
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil || !han.MatchString(s) || strings.HasPrefix(s, "state: ") {
					return true
				}
				sample := strings.ReplaceAll(s, "%d", "7")
				sample = verb.ReplaceAllString(sample, "x")
				if en := english(sample); han.MatchString(en) {
					t.Errorf("%s: 没有英文: %s", fset.Position(lit.Pos()), s)
				}
				return true
			})
		}
	}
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
