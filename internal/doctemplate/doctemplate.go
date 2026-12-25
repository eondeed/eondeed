// Package doctemplate 规定结构化的链下资料有哪些项目，并在签发之前检查填得对不对。
//
// 一份资料用 schema 字段说明自己按哪个模板填。模板写在 templates.json 里，图形钱包的
// 表单也由同一份内容生成（eondeed/wallet 仓库的 src/templates.json，那边的测试保证两份相同）。
// 目前只有仓单一种。
//
// 仓单模板不跟某一国的法律走。必填的是联合国贸法会和统法协会《仓单示范法》（2024）第 10 条
// 要求载明的项目；其中第三方权利、固定的存储期限是“有才写”，所以选填，签给谁由链上的
// 持有人决定，名称也选填。第 11、12 条提到的和各地常见的其他项目都是选填。
//
// 没有 schema 的资料不按模板检查，仍可以自由填写。
package doctemplate

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Prefix 是本项目的模板名的开头。schema 不以它开头的资料当作没有模板。
const Prefix = "eondeed/"

// ExtraKey 是补充项目所在的键：一个 {label, value} 的列表，放模板里没有的内容。
const ExtraKey = "extra"

const (
	schemaKey = "schema"
	maxExtra  = 50
	maxLabel  = 40
	maxValue  = 500
)

// 项目的类型。所有的值在资料里都是字符串：资料里的数字只能是整数，
// 而“25.000”这样的写法本身就说明了计量到哪一位。
const (
	TypeText    = "text"
	TypeDecimal = "decimal"
	TypeInteger = "integer"
	TypeDate    = "date"
	TypeChoice  = "choice"
	// TypeCurrency 是 ISO 4217 的三个大写字母。
	TypeCurrency = "currency"
)

// Field 是模板里的一个项目。
type Field struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Max      int      `json:"max,omitempty"`
	Options  []string `json:"options,omitempty"`
	// OnlyWith 是同一节里的另一个项目。那一项没填时，这个项目不出现，也不能填。
	OnlyWith string `json:"only_with,omitempty"`
	// NotBefore 是同一节里的另一个日期，这个日期不能比它早。
	NotBefore string `json:"not_before,omitempty"`
}

// Section 是模板里的一节。
type Section struct {
	Key    string  `json:"key"`
	Fields []Field `json:"fields"`
}

// Template 是一种资料的模板。
type Template struct {
	ID       string    `json:"id"`
	Sections []Section `json:"sections"`
}

//go:embed templates.json
var source []byte

// All 返回全部模板。
var All = sync.OnceValue(func() []Template {
	var out []Template
	if err := json.Unmarshal(source, &out); err != nil {
		panic("templates.json: " + err.Error())
	}
	return out
})

var (
	decimalRe  = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,6})?$`)
	integerRe  = regexp.MustCompile(`^[1-9][0-9]{0,14}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
)

// Check 检查一份 JSON 资料是否符合它声明的模板。没有声明模板的资料直接通过。
func Check(doc []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(doc, &top); err != nil {
		return nil // 不是对象之类的毛病由规范化那一步报出来
	}
	var id string
	if raw, ok := top[schemaKey]; !ok || json.Unmarshal(raw, &id) != nil || !strings.HasPrefix(id, Prefix) {
		return nil
	}
	i := slices.IndexFunc(All(), func(t Template) bool { return t.ID == id })
	if i < 0 {
		return fmt.Errorf("不认识的资料模板 %q", id)
	}
	t := All()[i]
	for key := range top {
		known := key == schemaKey || key == ExtraKey ||
			slices.ContainsFunc(t.Sections, func(s Section) bool { return s.Key == key })
		if !known {
			return fmt.Errorf("%s 不是模板里的项目", key)
		}
	}
	for _, s := range t.Sections {
		values := map[string]string{}
		if raw, ok := top[s.Key]; ok {
			if err := json.Unmarshal(raw, &values); err != nil || values == nil {
				return fmt.Errorf("%s 的每一项都必须是文字", s.Key)
			}
		}
		if err := s.check(values); err != nil {
			return err
		}
	}
	return checkExtra(top[ExtraKey])
}

func (s *Section) check(values map[string]string) error {
	for key := range values {
		if !slices.ContainsFunc(s.Fields, func(f Field) bool { return f.Key == key }) {
			return fmt.Errorf("%s 不是模板里的项目", s.Key+"."+key)
		}
	}
	for _, f := range s.Fields {
		at := s.Key + "." + f.Key
		v, given := values[f.Key]
		if f.OnlyWith != "" && values[f.OnlyWith] == "" {
			if given {
				return fmt.Errorf("填了 %s，却没有填 %s", at, s.Key+"."+f.OnlyWith)
			}
			continue
		}
		if !given {
			if f.Required {
				return fmt.Errorf("没有填 %s", at)
			}
			continue
		}
		if err := f.check(at, v); err != nil {
			return err
		}
		// 两个日期都是固定写法，比较字符串就是比较先后。
		if from := values[f.NotBefore]; f.NotBefore != "" && v < from {
			return fmt.Errorf("%s 不能早于 %s", at, s.Key+"."+f.NotBefore)
		}
	}
	return nil
}

func (f *Field) check(at, v string) error {
	switch f.Type {
	case TypeText:
		return checkText(at, v, f.Max)
	case TypeDecimal:
		if !decimalRe.MatchString(v) || strings.Trim(v, "0.") == "" {
			return fmt.Errorf("%s 必须是大于 0 的数，整数部分最多 15 位，小数最多 6 位", at)
		}
	case TypeInteger:
		if !integerRe.MatchString(v) {
			return fmt.Errorf("%s 必须是大于 0 的整数，最多 15 位", at)
		}
	case TypeDate:
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return fmt.Errorf("%s 不是有效的日期，要写成 2026-12-25 这样", at)
		}
	case TypeChoice:
		if !slices.Contains(f.Options, v) {
			return fmt.Errorf("%s 不能填 %q，它不在可选的范围里", at, v)
		}
	case TypeCurrency:
		if !currencyRe.MatchString(v) {
			return fmt.Errorf("%s 要写三个大写字母的货币代码，例如 USD", at)
		}
	}
	return nil
}

func checkText(at, v string, limit int) error {
	if v == "" || strings.TrimSpace(v) != v || strings.ContainsFunc(v, unicode.IsControl) {
		return fmt.Errorf("%s 不能是空的，首尾不能有空白，中间不能换行", at)
	}
	if utf8.RuneCountInString(v) > limit {
		return fmt.Errorf("%s 超过了 %d 个字", at, limit)
	}
	return nil
}

func checkExtra(raw json.RawMessage) error {
	if raw == nil {
		return nil
	}
	var list []map[string]string
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 || len(list) > maxExtra {
		return errors.New("补充项目的格式不对")
	}
	seen := map[string]bool{}
	for _, x := range list {
		label, okL := x["label"]
		value, okV := x["value"]
		if !okL || !okV || len(x) != 2 {
			return errors.New("补充项目的格式不对")
		}
		if err := checkText(ExtraKey+".label", label, maxLabel); err != nil {
			return err
		}
		if err := checkText(ExtraKey+".value", value, maxValue); err != nil {
			return err
		}
		if seen[label] {
			return fmt.Errorf("补充项目 %q 出现了不止一次", label)
		}
		seen[label] = true
	}
	return nil
}
