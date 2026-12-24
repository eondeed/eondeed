// Package crypto 封装本项目用到的后量子算法。
//
// 签名：ML-DSA-44 和 ML-DSA-65 来自 Go 标准库 crypto/mldsa，
// SLH-DSA-SHA2-128s 来自 Cloudflare CIRCL。密钥封装：ML-KEM-768 来自标准库。
//
// 所有签名都用确定性模式，同一密钥对同一消息和上下文总是得到相同字节。
// 这样预签名的实验负载可以逐字节复现。
package crypto

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha3"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cloudflare/circl/sign/slhdsa"
)

// AlgID 是写进交易和投票里的签名算法标识。
type AlgID uint8

const (
	// AlgMLDSA44 用于普通交易。
	AlgMLDSA44 AlgID = 1
	// AlgSLHDSA128s 是 SLH-DSA-SHA2-128s，用于长期仓单的第二重签名。
	AlgSLHDSA128s AlgID = 2
	// AlgMLDSA65 用于验证者的提议和投票。
	AlgMLDSA65 AlgID = 3
)

// 各算法的公钥、签名和私钥材料长度（字节）。
const (
	MLDSA44PubSize = mldsa.MLDSA44PublicKeySize
	MLDSA44SigSize = mldsa.MLDSA44SignatureSize
	MLDSA65PubSize = mldsa.MLDSA65PublicKeySize
	MLDSA65SigSize = mldsa.MLDSA65SignatureSize
	MLDSASeedSize  = mldsa.PrivateKeySize

	SLHDSAPubSize  = 32
	SLHDSASigSize  = 7856
	SLHDSAPrivSize = 64
)

var (
	// ErrUnknownAlg 表示算法标识不在本协议版本的支持范围内。
	ErrUnknownAlg = errors.New("crypto: 未知的签名算法")
	// ErrBadSignature 表示验签失败。
	ErrBadSignature = errors.New("crypto: 签名无效")
)

// Valid 报告标识是否受支持。
func (a AlgID) Valid() bool {
	return a == AlgMLDSA44 || a == AlgSLHDSA128s || a == AlgMLDSA65
}

// String 返回算法的标准名称。
func (a AlgID) String() string {
	switch a {
	case AlgMLDSA44:
		return "ML-DSA-44"
	case AlgSLHDSA128s:
		return "SLH-DSA-SHA2-128s"
	case AlgMLDSA65:
		return "ML-DSA-65"
	default:
		return fmt.Sprintf("alg(%d)", uint8(a))
	}
}

// SigSize 返回签名长度，未知算法返回 0。
func (a AlgID) SigSize() int {
	switch a {
	case AlgMLDSA44:
		return MLDSA44SigSize
	case AlgSLHDSA128s:
		return SLHDSASigSize
	case AlgMLDSA65:
		return MLDSA65SigSize
	default:
		return 0
	}
}

// PubKeySize 返回公钥长度，未知算法返回 0。
func (a AlgID) PubKeySize() int {
	switch a {
	case AlgMLDSA44:
		return MLDSA44PubSize
	case AlgSLHDSA128s:
		return SLHDSAPubSize
	case AlgMLDSA65:
		return MLDSA65PubSize
	default:
		return 0
	}
}

// SecretSize 返回 NewSigner 需要的私钥材料长度，未知算法返回 0。
func (a AlgID) SecretSize() int {
	switch a {
	case AlgMLDSA44, AlgMLDSA65:
		return MLDSASeedSize
	case AlgSLHDSA128s:
		return SLHDSAPrivSize
	default:
		return 0
	}
}

func mldsaParams(a AlgID) (mldsa.Parameters, bool) {
	switch a {
	case AlgMLDSA44:
		return mldsa.MLDSA44(), true
	case AlgMLDSA65:
		return mldsa.MLDSA65(), true
	default:
		return mldsa.Parameters{}, false
	}
}

// Signer 持有一把签名私钥。
type Signer struct {
	alg    AlgID
	mldsa  *mldsa.PrivateKey
	slh    *slhdsa.PrivateKey
	secret []byte
	pub    []byte
}

// GenerateSigner 用系统随机源生成新密钥。
func GenerateSigner(alg AlgID) (*Signer, error) {
	switch alg {
	case AlgMLDSA44, AlgMLDSA65:
		seed := make([]byte, MLDSASeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		return NewSigner(alg, seed)
	case AlgSLHDSA128s:
		_, priv, err := slhdsa.GenerateKey(rand.Reader, slhdsa.SHA2_128s)
		if err != nil {
			return nil, err
		}
		secret, err := priv.MarshalBinary()
		if err != nil {
			return nil, err
		}
		return NewSigner(alg, secret)
	default:
		return nil, ErrUnknownAlg
	}
}

// DeriveSigner 从种子确定地导出一把密钥：同一个算法和种子总是得到同一把。
// 只用于生成可复现的实验负载。钱包和验证者的密钥用 GenerateSigner。
func DeriveSigner(alg AlgID, seed []byte) (*Signer, error) {
	x := sha3.NewSHAKE256()
	x.Write([]byte("rwa/v1/derive-signer"))
	x.Write([]byte{byte(alg)})
	x.Write(seed)
	switch alg {
	case AlgMLDSA44, AlgMLDSA65:
		secret := make([]byte, MLDSASeedSize)
		if _, err := x.Read(secret); err != nil {
			return nil, err
		}
		return NewSigner(alg, secret)
	case AlgSLHDSA128s:
		_, priv, err := slhdsa.GenerateKey(x, slhdsa.SHA2_128s)
		if err != nil {
			return nil, err
		}
		secret, err := priv.MarshalBinary()
		if err != nil {
			return nil, err
		}
		return NewSigner(alg, secret)
	default:
		return nil, ErrUnknownAlg
	}
}

// NewSigner 从私钥材料恢复签名器。
// ML-DSA 的材料是 32 字节种子，SLH-DSA 的材料是 64 字节私钥。
func NewSigner(alg AlgID, secret []byte) (*Signer, error) {
	if !alg.Valid() {
		return nil, ErrUnknownAlg
	}
	if len(secret) != alg.SecretSize() {
		return nil, fmt.Errorf("crypto: %s 私钥材料应为 %d 字节，实际 %d", alg, alg.SecretSize(), len(secret))
	}
	s := &Signer{alg: alg, secret: append([]byte(nil), secret...)}
	if params, ok := mldsaParams(alg); ok {
		sk, err := mldsa.NewPrivateKey(params, secret)
		if err != nil {
			return nil, err
		}
		s.mldsa = sk
		s.pub = sk.PublicKey().Bytes()
		return s, nil
	}
	sk := &slhdsa.PrivateKey{ID: slhdsa.SHA2_128s}
	if err := sk.UnmarshalBinary(secret); err != nil {
		return nil, fmt.Errorf("crypto: SLH-DSA 私钥无效: %w", err)
	}
	pk := sk.PublicKey()
	pub, err := pk.MarshalBinary()
	if err != nil {
		return nil, err
	}
	s.slh = sk
	s.pub = pub
	return s, nil
}

// Alg 返回算法标识。
func (s *Signer) Alg() AlgID { return s.alg }

// Public 返回公钥字节的副本。
func (s *Signer) Public() []byte { return append([]byte(nil), s.pub...) }

// Secret 返回私钥材料的副本，只供密钥库加密保存。
func (s *Signer) Secret() []byte { return append([]byte(nil), s.secret...) }

// Sign 对 msg 做确定性签名。ctx 是用途上下文，最长 255 字节。
func (s *Signer) Sign(msg []byte, ctx string) ([]byte, error) {
	if len(ctx) > 255 {
		return nil, errors.New("crypto: 上下文超过 255 字节")
	}
	if s.mldsa != nil {
		return s.mldsa.SignDeterministic(msg, &mldsa.Options{Context: ctx})
	}
	return slhdsa.SignDeterministic(s.slh, slhdsa.NewMessage(msg), []byte(ctx))
}

// VerifyStat 是进程启动以来某个算法的验签次数和累计耗时。
type VerifyStat struct {
	Alg   AlgID
	Count uint64
	Nanos uint64
}

var verifyCount, verifyNanos [4]atomic.Uint64

// VerifyStats 返回各算法的验签统计。计数覆盖本进程里所有的验签：
// 交易、投票、提议和证书。耗时包含公钥解析。
func VerifyStats() []VerifyStat {
	out := make([]VerifyStat, 0, 3)
	for _, alg := range []AlgID{AlgMLDSA44, AlgSLHDSA128s, AlgMLDSA65} {
		out = append(out, VerifyStat{Alg: alg, Count: verifyCount[alg].Load(), Nanos: verifyNanos[alg].Load()})
	}
	return out
}

// Verify 检查 sig 是否是 pub 对 msg 在上下文 ctx 下的有效签名。
// 公钥或签名长度不对、算法未知、验签不过都返回错误。
func Verify(alg AlgID, pub, msg, sig []byte, ctx string) error {
	if !alg.Valid() {
		return ErrUnknownAlg
	}
	start := time.Now()
	defer func() {
		verifyCount[alg].Add(1)
		verifyNanos[alg].Add(uint64(time.Since(start)))
	}()
	if len(pub) != alg.PubKeySize() {
		return fmt.Errorf("crypto: %s 公钥应为 %d 字节，实际 %d", alg, alg.PubKeySize(), len(pub))
	}
	if len(sig) != alg.SigSize() {
		return fmt.Errorf("crypto: %s 签名应为 %d 字节，实际 %d", alg, alg.SigSize(), len(sig))
	}
	if len(ctx) > 255 {
		return errors.New("crypto: 上下文超过 255 字节")
	}
	if params, ok := mldsaParams(alg); ok {
		pk, err := mldsa.NewPublicKey(params, pub)
		if err != nil {
			return fmt.Errorf("crypto: %s 公钥无效: %w", alg, err)
		}
		if err := mldsa.Verify(pk, msg, sig, &mldsa.Options{Context: ctx}); err != nil {
			return ErrBadSignature
		}
		return nil
	}
	pk := &slhdsa.PublicKey{ID: slhdsa.SHA2_128s}
	if err := pk.UnmarshalBinary(pub); err != nil {
		return fmt.Errorf("crypto: SLH-DSA 公钥无效: %w", err)
	}
	if !slhdsa.Verify(pk, slhdsa.NewMessage(msg), sig, []byte(ctx)) {
		return ErrBadSignature
	}
	return nil
}

// ValidatePublicKey 检查公钥字节能否被对应算法解析。
func ValidatePublicKey(alg AlgID, pub []byte) error {
	if !alg.Valid() {
		return ErrUnknownAlg
	}
	if len(pub) != alg.PubKeySize() {
		return fmt.Errorf("crypto: %s 公钥应为 %d 字节，实际 %d", alg, alg.PubKeySize(), len(pub))
	}
	if params, ok := mldsaParams(alg); ok {
		if _, err := mldsa.NewPublicKey(params, pub); err != nil {
			return fmt.Errorf("crypto: %s 公钥无效: %w", alg, err)
		}
		return nil
	}
	pk := &slhdsa.PublicKey{ID: slhdsa.SHA2_128s}
	if err := pk.UnmarshalBinary(pub); err != nil {
		return fmt.Errorf("crypto: SLH-DSA 公钥无效: %w", err)
	}
	return nil
}
