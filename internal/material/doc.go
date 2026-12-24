// Package material 处理仓单的链下资料：把资料规范化、计算写上链的承诺、
// 加密成只有获授权账户能打开的资料包。
//
// 链上只有承诺。资料原文、盐和资料包都在链下，由钱包保管和交接。
package material

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"eondeed/internal/codec"
)

const (
	// SaltSize 是承诺用的随机盐的长度。
	SaltSize = 32
	// MaxDocBytes 是规范化后资料的最大长度。
	MaxDocBytes = 64 << 10
	// maxDepth 是资料允许的嵌套层数。
	maxDepth = 12
)

// Canonicalize 把一份 JSON 资料转成规范编码。承诺是对这份字节算的。
//
// 规范化之后，键的顺序、缩进和换行都不再影响结果；任何一个值的改动都会
// 改变结果。规则：
//   - 最外层必须是 JSON 对象。
//   - 数字必须是 64 位整数。金额请用最小单位，或写成字符串。
//   - 嵌套不超过 12 层，规范化后不超过 64 KiB。
//
// 字符串按原样比较，不做 Unicode 归一化。
func Canonicalize(jsonDoc []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(jsonDoc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("资料不是合法的 JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("资料的 JSON 对象之后还有多余内容")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("资料的最外层必须是一个 JSON 对象")
	}
	norm, err := normalize(obj, 0)
	if err != nil {
		return nil, err
	}
	out, err := codec.Marshal(norm)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxDocBytes {
		return nil, fmt.Errorf("资料规范化后为 %d 字节，超过上限 %d", len(out), MaxDocBytes)
	}
	return out, nil
}

func normalize(v any, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("资料嵌套超过 %d 层", maxDepth)
	}
	switch x := v.(type) {
	case nil, bool, string:
		return x, nil
	case json.Number:
		s := x.String()
		if strings.ContainsAny(s, ".eE") {
			return nil, fmt.Errorf("资料里的数字必须是整数：%s 请改用最小单位或写成字符串", s)
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i, nil
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return u, nil
		}
		return nil, fmt.Errorf("数字 %s 超出 64 位整数的范围", s)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			n, err := normalize(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			n, err := normalize(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = n
		}
		return out, nil
	default:
		return nil, fmt.Errorf("资料里有不支持的类型 %T", v)
	}
}

// ToJSON 把规范编码的资料还原成带缩进的 JSON，供人阅读。
// 展示给审计方的内容从承诺覆盖的那份字节还原，不依赖发行人另给的文本。
func ToJSON(doc []byte) ([]byte, error) {
	var v any
	if err := codec.Unmarshal(doc, &v); err != nil {
		return nil, fmt.Errorf("资料不是规范编码: %w", err)
	}
	j, err := toJSONValue(v, 0)
	if err != nil {
		return nil, err
	}
	if _, ok := j.(map[string]any); !ok {
		return nil, errors.New("资料的最外层不是对象")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(j); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func toJSONValue(v any, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("资料嵌套超过 %d 层", maxDepth)
	}
	switch x := v.(type) {
	case nil, bool, string, int64, uint64:
		return x, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			j, err := toJSONValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = j
		}
		return out, nil
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("资料里对象的键必须是字符串")
			}
			j, err := toJSONValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[key] = j
		}
		return out, nil
	default:
		return nil, fmt.Errorf("资料里有不支持的类型 %T", v)
	}
}

// NewSalt 生成一份 256 位随机盐。每张仓单用独立的盐。
func NewSalt() ([]byte, error) {
	salt := make([]byte, SaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return salt, nil
}

// Commitment 计算写上链的资料承诺：
//
//	H("rwa/v1/doc", 资产 ID, 盐, 规范化资料)
//
// 资产 ID 把承诺绑在一张仓单上，同一份资料不能被挪给另一张仓单。
// 盐保证资料内容可猜时，别人也无法从承诺反推出内容。
func Commitment(assetID codec.Hash, salt, doc []byte) codec.Hash {
	return codec.Sum(codec.TagDoc, assetID[:], salt, doc)
}

// PlainFile 是解密后导出的明文资料文件。它含有盐，等同于资料本身，
// 只应交给有权查看资料的人。
type PlainFile struct {
	ChainID  string          `json:"chain_id"`
	AssetID  codec.Hash      `json:"asset_id"`
	Salt     codec.HexBytes  `json:"salt"`
	Document json.RawMessage `json:"document"`
}

// NewPlainFile 把资料包解出的内容整理成明文资料文件。
func NewPlainFile(chainID string, assetID codec.Hash, c *Content) (*PlainFile, error) {
	j, err := ToJSON(c.Doc)
	if err != nil {
		return nil, err
	}
	return &PlainFile{ChainID: chainID, AssetID: assetID, Salt: c.Salt, Document: j}, nil
}

// Content 规范化文件里的资料并返回盐和规范编码。
func (f *PlainFile) Content() (*Content, error) {
	if len(f.Salt) != SaltSize {
		return nil, fmt.Errorf("盐应为 %d 字节，实际 %d", SaltSize, len(f.Salt))
	}
	doc, err := Canonicalize(f.Document)
	if err != nil {
		return nil, err
	}
	return &Content{Salt: f.Salt, Doc: doc}, nil
}
