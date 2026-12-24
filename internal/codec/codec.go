// Package codec 提供全链统一的确定性编码和带用途标识的哈希。
//
// 所有参与签名和哈希的字节都经由本包产生：
//   - 编码采用 RFC 8949 第 4.2 节的核心确定性编码。
//   - 解码是严格的：解码后重新编码必须与输入逐字节相同。
//   - 哈希为 SHA3-384，输入前缀一个用途标识，各段数据带长度前缀。
package codec

import (
	"bytes"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/fxamacker/cbor/v2"
)

// HashSize 是 SHA3-384 的输出长度。
const HashSize = 48

// Hash 是一个 SHA3-384 摘要。
type Hash [HashSize]byte

// ErrNonCanonical 表示输入能被解码，但不是唯一的规范编码。
var ErrNonCanonical = errors.New("codec: 输入不是规范编码")

var (
	encMode cbor.EncMode
	decMode cbor.DecMode
)

// MaxArrayElements 是解码时一个数组最多有多少个元素。编码不受这个限制，
// 所以凡是要存下来再读回的列表，写入之前都要检查长度不超过它。
const MaxArrayElements = 131072

func init() {
	eo := cbor.CoreDetEncOptions()
	// nil 和空切片编码相同，避免同一逻辑值有两种字节表示。
	eo.NilContainers = cbor.NilContainerAsEmpty
	eo.TagsMd = cbor.TagsForbidden
	em, err := eo.EncMode()
	if err != nil {
		panic(fmt.Sprintf("codec: 初始化编码器失败: %v", err))
	}
	do := cbor.DecOptions{
		DupMapKey:         cbor.DupMapKeyEnforcedAPF,
		IndefLength:       cbor.IndefLengthForbidden,
		TagsMd:            cbor.TagsForbidden,
		ExtraReturnErrors: cbor.ExtraDecErrorUnknownField,
		MaxNestedLevels:   16,
		MaxArrayElements:  MaxArrayElements,
	}
	dm, err := do.DecMode()
	if err != nil {
		panic(fmt.Sprintf("codec: 初始化解码器失败: %v", err))
	}
	encMode, decMode = em, dm
}

// Marshal 返回 v 的规范编码。
func Marshal(v any) ([]byte, error) {
	return encMode.Marshal(v)
}

// MustMarshal 与 Marshal 相同，编码失败时 panic。只用于本项目自己定义的、
// 不可能编码失败的类型。
func MustMarshal(v any) []byte {
	b, err := encMode.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("codec: 编码失败: %v", err))
	}
	return b
}

// Unmarshal 把 data 严格解码到 v（必须是指向零值的指针）。
// 尾随字节、重复键、不定长、标签、未知字段和任何非最短编码都会被拒绝。
func Unmarshal(data []byte, v any) error {
	if err := decMode.Unmarshal(data, v); err != nil {
		return fmt.Errorf("codec: 解码失败: %w", err)
	}
	re, err := encMode.Marshal(v)
	if err != nil {
		return fmt.Errorf("codec: 重编码失败: %w", err)
	}
	if !bytes.Equal(re, data) {
		return ErrNonCanonical
	}
	return nil
}

// Sum 计算带用途标识的 SHA3-384。
//
// 输入为：标识长度（1 字节）‖ 标识 ‖ 对每段数据：长度（8 字节大端）‖ 数据。
// 长度前缀保证不同的分段方式不会得到相同的哈希输入。
func Sum(tag string, parts ...[]byte) Hash {
	if len(tag) == 0 || len(tag) > 255 {
		panic("codec: 用途标识长度必须在 1 到 255 之间")
	}
	h := sha3.New384()
	h.Write([]byte{byte(len(tag))})
	h.Write([]byte(tag))
	var lb [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(lb[:], uint64(len(p)))
		h.Write(lb[:])
		h.Write(p)
	}
	var out Hash
	h.Sum(out[:0])
	return out
}

// IsZero 报告 h 是否全零。
func (h Hash) IsZero() bool {
	return h == Hash{}
}

// String 返回小写十六进制。
func (h Hash) String() string {
	return hex.EncodeToString(h[:])
}

// Short 返回前 8 个字节的十六进制，用于日志。
func (h Hash) Short() string {
	return hex.EncodeToString(h[:8])
}

// MarshalText 让 Hash 在 JSON 里显示为十六进制字符串。
func (h Hash) MarshalText() ([]byte, error) {
	return []byte(h.String()), nil
}

// UnmarshalText 解析十六进制字符串。
func (h *Hash) UnmarshalText(text []byte) error {
	b, err := ParseFixedHex(string(text), HashSize)
	if err != nil {
		return err
	}
	copy(h[:], b)
	return nil
}

// MarshalCBOR 把 Hash 编码为 48 字节的字节串。
func (h Hash) MarshalCBOR() ([]byte, error) {
	return MarshalFixed48(h[:]), nil
}

// UnmarshalCBOR 只接受恰好 48 字节的字节串。
func (h *Hash) UnmarshalCBOR(data []byte) error {
	return UnmarshalFixed48(data, h[:])
}

// ParseHash 解析 96 个十六进制字符。
func ParseHash(s string) (Hash, error) {
	var h Hash
	err := h.UnmarshalText([]byte(s))
	return h, err
}

// ParseFixedHex 解析十六进制并检查字节长度。
func ParseFixedHex(s string, size int) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("codec: 十六进制无效: %w", err)
	}
	if len(b) != size {
		return nil, fmt.Errorf("codec: 长度应为 %d 字节，实际 %d", size, len(b))
	}
	return b, nil
}

// MarshalFixed48 返回 48 字节字节串的 CBOR 编码。
func MarshalFixed48(b []byte) []byte {
	if len(b) != HashSize {
		panic("codec: MarshalFixed48 需要 48 字节")
	}
	out := make([]byte, 0, 2+HashSize)
	// 0x58 表示字节串且长度占 1 字节。
	out = append(out, 0x58, HashSize)
	return append(out, b...)
}

// UnmarshalFixed48 把 CBOR 字节串解到 dst，长度不是 48 时报错。
func UnmarshalFixed48(data, dst []byte) error {
	if len(data) != 2+HashSize || data[0] != 0x58 || data[1] != HashSize {
		return errors.New("codec: 需要 48 字节的字节串")
	}
	copy(dst, data[2:])
	return nil
}
