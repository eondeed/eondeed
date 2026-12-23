// Package types 定义链上对象：地址、交易、区块和创世配置。
package types

import (
	"errors"
	"fmt"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

// Address 是账户地址：三把公钥的 SHA3-384，保留完整 48 字节。
type Address [codec.HashSize]byte

// String 返回小写十六进制。
func (a Address) String() string { return codec.Hash(a).String() }

// Short 返回前 8 个字节的十六进制，用于日志。
func (a Address) Short() string { return codec.Hash(a).Short() }

// IsZero 报告地址是否全零。
func (a Address) IsZero() bool { return a == Address{} }

// MarshalText 让地址在 JSON 里显示为十六进制。
func (a Address) MarshalText() ([]byte, error) { return []byte(a.String()), nil }

// UnmarshalText 解析十六进制地址。
func (a *Address) UnmarshalText(text []byte) error {
	b, err := codec.ParseFixedHex(string(text), codec.HashSize)
	if err != nil {
		return fmt.Errorf("地址无效: %w", err)
	}
	copy(a[:], b)
	return nil
}

// MarshalCBOR 编码为 48 字节的字节串。
func (a Address) MarshalCBOR() ([]byte, error) { return codec.MarshalFixed48(a[:]), nil }

// UnmarshalCBOR 只接受恰好 48 字节的字节串。
func (a *Address) UnmarshalCBOR(data []byte) error { return codec.UnmarshalFixed48(data, a[:]) }

// ParseAddress 解析 96 个十六进制字符。
func ParseAddress(s string) (Address, error) {
	var a Address
	err := a.UnmarshalText([]byte(s))
	return a, err
}

// AccountKeys 是一个账户登记的三把公钥。它同时是 REGISTER 交易的载荷。
// 三把公钥一次登记，之后不可更换。
type AccountKeys struct {
	_         struct{}       `cbor:",toarray"`
	MLDSAPub  codec.HexBytes `json:"mldsa44"`
	SLHDSAPub codec.HexBytes `json:"slhdsa_sha2_128s"`
	KEMPub    codec.HexBytes `json:"mlkem768"`
}

// Address 返回由这三把公钥决定的地址。
func (k *AccountKeys) Address() Address {
	return Address(codec.Sum(codec.TagAddress, k.MLDSAPub, k.SLHDSAPub, k.KEMPub))
}

// Validate 检查三把公钥的长度并确认它们能被各自的算法解析。
func (k *AccountKeys) Validate() error {
	if err := crypto.ValidatePublicKey(crypto.AlgMLDSA44, k.MLDSAPub); err != nil {
		return err
	}
	if err := crypto.ValidatePublicKey(crypto.AlgSLHDSA128s, k.SLHDSAPub); err != nil {
		return err
	}
	return crypto.ValidateKEMPublicKey(k.KEMPub)
}

// SigningKey 返回指定签名算法对应的公钥。
func (k *AccountKeys) SigningKey(alg crypto.AlgID) ([]byte, error) {
	switch alg {
	case crypto.AlgMLDSA44:
		return k.MLDSAPub, nil
	case crypto.AlgSLHDSA128s:
		return k.SLHDSAPub, nil
	default:
		return nil, errors.New("账户没有该算法的签名公钥")
	}
}
