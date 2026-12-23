package crypto

import (
	"crypto/mlkem"
	"fmt"
)

// ML-KEM-768 的各项长度（字节）。
const (
	KEMPubSize    = mlkem.EncapsulationKeySize768
	KEMCtSize     = mlkem.CiphertextSize768
	KEMSeedSize   = mlkem.SeedSize
	KEMSharedSize = mlkem.SharedKeySize
)

// KEMKey 持有一把 ML-KEM-768 解封私钥。
type KEMKey struct {
	dk *mlkem.DecapsulationKey768
}

// GenerateKEM 生成新的 ML-KEM-768 密钥。
func GenerateKEM() (*KEMKey, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	return &KEMKey{dk: dk}, nil
}

// NewKEM 从 64 字节种子恢复密钥。
func NewKEM(seed []byte) (*KEMKey, error) {
	dk, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		return nil, fmt.Errorf("crypto: ML-KEM 种子无效: %w", err)
	}
	return &KEMKey{dk: dk}, nil
}

// Secret 返回 64 字节种子，只供密钥库加密保存。
func (k *KEMKey) Secret() []byte { return k.dk.Bytes() }

// Public 返回 1,184 字节的封装公钥。
func (k *KEMKey) Public() []byte { return k.dk.EncapsulationKey().Bytes() }

// Decapsulate 从密文恢复 32 字节共享秘密。
func (k *KEMKey) Decapsulate(ct []byte) ([]byte, error) {
	return k.dk.Decapsulate(ct)
}

// Encapsulate 对接收方公钥做封装，返回共享秘密和密文。
func Encapsulate(pub []byte) (shared, ct []byte, err error) {
	ek, err := mlkem.NewEncapsulationKey768(pub)
	if err != nil {
		return nil, nil, fmt.Errorf("crypto: ML-KEM 公钥无效: %w", err)
	}
	shared, ct = ek.Encapsulate()
	return shared, ct, nil
}

// ValidateKEMPublicKey 检查封装公钥能否被解析。
func ValidateKEMPublicKey(pub []byte) error {
	if len(pub) != KEMPubSize {
		return fmt.Errorf("crypto: ML-KEM 公钥应为 %d 字节，实际 %d", KEMPubSize, len(pub))
	}
	if _, err := mlkem.NewEncapsulationKey768(pub); err != nil {
		return fmt.Errorf("crypto: ML-KEM 公钥无效: %w", err)
	}
	return nil
}
