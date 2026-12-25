package doctemplate

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

type sections = map[string]map[string]string

// 只填必填项的仓单。
func sample() sections {
	return sections{
		"receipt":   {"number": "WR-2026-000187", "issue_date": "2026-12-25", "issue_place": "Rotterdam", "contract_date": "2026-12-01"},
		"operator":  {"name": "Example Storage Ltd", "address": "1 Dock Road, Rotterdam"},
		"depositor": {"name": "示例贸易有限公司", "address": "上海市示例路 2 号"},
		"goods":     {"name": "电解铜", "quantity": "25.000", "unit": "t"},
		"storage":   {"address": "1 Dock Road, Rotterdam"},
	}
}

func encode(t *testing.T, s sections, more map[string]any) []byte {
	t.Helper()
	out := map[string]any{"schema": "eondeed/warehouse-receipt/1"}
	for k, v := range s {
		out[k] = v
	}
	maps.Copy(out, more)
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// 图形钱包的表单和这里的检查必须按同一份模板来。
func TestSameAsWeb(t *testing.T) {
	web, err := os.ReadFile("../../web/apps/wallet/src/templates.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(web, source) {
		t.Fatal("web/apps/wallet/src/templates.json 与 internal/doctemplate/templates.json 不同，改了一份要把另一份也换掉")
	}
}

// 模板自身：名字不重复，条件和日期引用的项目要在同一节里、排在前面。
func TestTemplatesAreSound(t *testing.T) {
	for _, tpl := range All() {
		if !strings.HasPrefix(tpl.ID, Prefix) {
			t.Errorf("%s 不以 %s 开头", tpl.ID, Prefix)
		}
		for _, s := range tpl.Sections {
			if s.Key == schemaKey || s.Key == ExtraKey || s.Key == "attachments" {
				t.Errorf("%s 用了保留的键 %s", tpl.ID, s.Key)
			}
			before := map[string]Field{}
			for _, f := range s.Fields {
				at := tpl.ID + " " + s.Key + "." + f.Key
				if _, dup := before[f.Key]; dup {
					t.Errorf("%s 重复", at)
				}
				if !slices.Contains([]string{TypeText, TypeDecimal, TypeInteger, TypeDate, TypeChoice, TypeCurrency}, f.Type) {
					t.Errorf("%s 的类型 %q 不认识", at, f.Type)
				}
				if (f.Type == TypeText) != (f.Max > 0) || (f.Type == TypeChoice) != (len(f.Options) > 0) {
					t.Errorf("%s 的 max 或 options 不对", at)
				}
				if _, ok := before[f.OnlyWith]; f.OnlyWith != "" && !ok {
					t.Errorf("%s 的 only_with 引用了不在它前面的 %s", at, f.OnlyWith)
				}
				if f.NotBefore != "" && (f.Type != TypeDate || before[f.NotBefore].Type != TypeDate) {
					t.Errorf("%s 的 not_before 不对", at)
				}
				before[f.Key] = f
			}
		}
	}
}

func TestCheck(t *testing.T) {
	if err := Check(encode(t, sample(), nil)); err != nil {
		t.Fatalf("填全的仓单应通过: %v", err)
	}
	full := sample()
	full["goods"]["value"], full["goods"]["currency"] = "1875000.50", "BRL"
	full["goods"]["pieces"], full["goods"]["packaging"] = "10", "bundle"
	full["storage"]["start_date"], full["storage"]["end_date"] = "2026-12-20", "2026-12-20"
	full["insurance"] = map[string]string{"insurer": "Example Mutual", "amount": "2000000", "currency": "EUR"}
	if err := Check(encode(t, full, map[string]any{"extra": []map[string]string{{"label": "质押", "value": "无"}}})); err != nil {
		t.Fatalf("填了选填项和补充项目的仓单应通过: %v", err)
	}
	set := func(section, key, value string) func(sections) {
		return func(s sections) { s[section][key] = value }
	}
	unset := func(section, key string) func(sections) {
		return func(s sections) { delete(s[section], key) }
	}
	for name, c := range map[string]struct {
		change func(sections)
		where  string
	}{
		"少一项":      {unset("goods", "name"), "goods.name"},
		"少一整节":     {func(s sections) { delete(s, "storage") }, "storage.address"},
		"空字符串":     {set("goods", "spec", ""), "goods.spec"},
		"首尾有空白":    {set("goods", "name", "铜 "), "goods.name"},
		"换行":       {set("goods", "name", "铜\n铝"), "goods.name"},
		"太长":       {set("receipt", "number", strings.Repeat("9", 65)), "receipt.number"},
		"数量不是数":    {set("goods", "quantity", "二十五"), "goods.quantity"},
		"数量为零":     {set("goods", "quantity", "0.000"), "goods.quantity"},
		"数量为负":     {set("goods", "quantity", "-1"), "goods.quantity"},
		"数量有前导零":   {set("goods", "quantity", "025"), "goods.quantity"},
		"件数是小数":    {set("goods", "pieces", "1.5"), "goods.pieces"},
		"单位不在范围里":  {set("goods", "unit", "吨"), "goods.unit"},
		"日期不存在":    {set("receipt", "issue_date", "2026-02-30"), "receipt.issue_date"},
		"日期写法不对":   {set("storage", "start_date", "2026/12/20"), "storage.start_date"},
		"到期早于开始":   {func(s sections) { s["storage"]["start_date"], s["storage"]["end_date"] = "2026-12-20", "2026-12-19" }, "storage.end_date"},
		"有货值没有币种":  {set("goods", "value", "100"), "goods.currency"},
		"有币种没有货值":  {set("goods", "currency", "USD"), "goods.value"},
		"币种不是三个字母": {func(s sections) { s["goods"]["value"], s["goods"]["currency"] = "100", "usd" }, "goods.currency"},
		"多出一项":     {set("goods", "colour", "红"), "goods.colour"},
		"多出一节":     {func(s sections) { s["other"] = map[string]string{} }, "other"},
	} {
		s := sample()
		c.change(s)
		if err := Check(encode(t, s, nil)); err == nil || !strings.Contains(err.Error(), c.where) {
			t.Errorf("%s：应指出 %s，得到 %v", name, c.where, err)
		}
	}

	for name, more := range map[string]map[string]any{
		"不认识的模板":   {"schema": "eondeed/warehouse-receipt/99"},
		"一节不是对象":   {"goods": "铜"},
		"一节是空值":    {"insurance": nil},
		"值不是文字":    {"goods": map[string]any{"quantity": 25}},
		"自己写附件清单":  {"attachments": []any{}},
		"补充项目是空的":  {"extra": []any{}},
		"补充项目少内容":  {"extra": []any{map[string]string{"label": "a"}}},
		"补充项目多一个键": {"extra": []any{map[string]string{"label": "a", "value": "b", "c": "d"}}},
		"补充项目重名":   {"extra": []any{map[string]string{"label": "a", "value": "b"}, map[string]string{"label": "a", "value": "c"}}},
	} {
		if Check(encode(t, sample(), more)) == nil {
			t.Errorf("%s：应被拒绝", name)
		}
	}
}

// 没有声明模板的资料照旧可以自由填写。
func TestFreeForm(t *testing.T) {
	for _, doc := range []string{`{"品名":"铜"}`, `{"schema":"别家的格式","goods":1}`, `{"schema":3}`, `[1]`, `{`} {
		if err := Check([]byte(doc)); err != nil {
			t.Errorf("%s 不该按模板检查: %v", doc, err)
		}
	}
}
