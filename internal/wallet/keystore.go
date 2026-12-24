// Package wallet 是钱包的本地部分：密钥库、交易构造和手续费估算。
// 私钥只在本机使用，不会发给节点。
package wallet

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha3"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/crypto/argon2"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// Account 是一个钱包账户，持有三把私钥。
type Account struct {
	Name    string
	Address types.Address
	Keys    types.AccountKeys

	mldsa *crypto.Signer
	slh   *crypto.Signer
	kem   *crypto.KEMKey
}

// NewAccount 生成一个新账户：一把 ML-DSA-44、一把 SLH-DSA-SHA2-128s
// 和一把 ML-KEM-768，三者互相独立。
func NewAccount(name string) (*Account, error) {
	m, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		return nil, err
	}
	s, err := crypto.GenerateSigner(crypto.AlgSLHDSA128s)
	if err != nil {
		return nil, err
	}
	k, err := crypto.GenerateKEM()
	if err != nil {
		return nil, err
	}
	return assemble(name, m, s, k), nil
}

// DeriveAccount 从种子确定地导出一个账户：同一个种子总是得到同样的三把密钥
// 和同一个地址。只用于生成可复现的实验负载，不要用它创建真实账户。
func DeriveAccount(name string, seed []byte) (*Account, error) {
	m, err := crypto.DeriveSigner(crypto.AlgMLDSA44, seed)
	if err != nil {
		return nil, err
	}
	s, err := crypto.DeriveSigner(crypto.AlgSLHDSA128s, seed)
	if err != nil {
		return nil, err
	}
	x := sha3.NewSHAKE256()
	x.Write([]byte("rwa/v1/derive-kem"))
	x.Write(seed)
	kemSeed := make([]byte, crypto.KEMSeedSize)
	if _, err := x.Read(kemSeed); err != nil {
		return nil, err
	}
	k, err := crypto.NewKEM(kemSeed)
	if err != nil {
		return nil, err
	}
	return assemble(name, m, s, k), nil
}

func assemble(name string, m, s *crypto.Signer, k *crypto.KEMKey) *Account {
	a := &Account{Name: name, mldsa: m, slh: s, kem: k}
	a.Keys = types.AccountKeys{MLDSAPub: m.Public(), SLHDSAPub: s.Public(), KEMPub: k.Public()}
	a.Address = a.Keys.Address()
	return a
}

// Signer 返回指定算法的签名器。
func (a *Account) Signer(alg crypto.AlgID) (*crypto.Signer, error) {
	switch alg {
	case crypto.AlgMLDSA44:
		return a.mldsa, nil
	case crypto.AlgSLHDSA128s:
		return a.slh, nil
	default:
		return nil, crypto.ErrUnknownAlg
	}
}

// KEM 返回账户的 ML-KEM-768 解封密钥，用来打开发给本账户的资料包。
func (a *Account) KEM() *crypto.KEMKey { return a.kem }

// secrets 是加密保存的私钥材料。
type secrets struct {
	_          struct{} `cbor:",toarray"`
	MLDSASeed  []byte
	SLHDSAPriv []byte
	KEMSeed    []byte
}

// KDFParams 是口令派生参数。
type KDFParams struct {
	Name      string         `json:"name"`
	Time      uint32         `json:"time"`
	MemoryKiB uint32         `json:"memory_kib"`
	Threads   uint8          `json:"threads"`
	Salt      codec.HexBytes `json:"salt"`
}

// DefaultKDF 返回默认的 Argon2id 参数：3 轮、64 MiB、4 线程。
func DefaultKDF() KDFParams {
	return KDFParams{Name: "argon2id", Time: 3, MemoryKiB: 64 << 10, Threads: 4}
}

// keyFile 是密钥文件的格式。公钥和地址是明文，私钥材料用口令加密。
type keyFile struct {
	Version    int               `json:"version"`
	Name       string            `json:"name"`
	Address    types.Address     `json:"address"`
	Keys       types.AccountKeys `json:"public_keys"`
	KDF        KDFParams         `json:"kdf"`
	Cipher     string            `json:"cipher"`
	Nonce      codec.HexBytes    `json:"nonce"`
	Ciphertext codec.HexBytes    `json:"ciphertext"`
}

const (
	keyFileVersion = 1
	cipherName     = "aes-256-gcm"
	keyFileSuffix  = ".key.json"
)

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)

// Keystore 是一个存放密钥文件的目录。
type Keystore struct {
	dir string
	kdf KDFParams
}

// OpenKeystore 打开目录下的密钥库，目录不存在时创建。
func OpenKeystore(dir string) (*Keystore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Keystore{dir: dir, kdf: DefaultKDF()}, nil
}

// SetKDF 更换新建密钥文件时使用的派生参数。测试用较轻的参数节省时间。
func (ks *Keystore) SetKDF(p KDFParams) { ks.kdf = p }

func (ks *Keystore) path(name string) string {
	return filepath.Join(ks.dir, name+keyFileSuffix)
}

func deriveKey(password []byte, p KDFParams) ([]byte, error) {
	if p.Name != "argon2id" {
		return nil, fmt.Errorf("不支持的口令派生算法 %q", p.Name)
	}
	if p.Time == 0 || p.MemoryKiB < 8 || p.Threads == 0 || len(p.Salt) < 16 {
		return nil, errors.New("口令派生参数无效")
	}
	return argon2.IDKey(password, p.Salt, p.Time, p.MemoryKiB, p.Threads, 32), nil
}

// aad 把密文绑定到文件格式版本和账户地址，密文不能被挪到别的密钥文件里。
func aad(version int, addr types.Address) []byte {
	return append([]byte(fmt.Sprintf("rwa-keyfile-v%d:", version)), addr[:]...)
}

// Save 用口令加密账户并写入密钥库。同名账户已存在时报错。
func (ks *Keystore) Save(a *Account, password []byte) error {
	if !nameRE.MatchString(a.Name) {
		return errors.New("账户名只能包含字母、数字、下划线和连字符，最长 32 个字符")
	}
	if len(password) == 0 {
		return errors.New("口令不能为空")
	}
	path := ks.path(a.Name)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("账户 %q 已存在", a.Name)
	}
	kdf := ks.kdf
	kdf.Salt = make([]byte, 16)
	if _, err := rand.Read(kdf.Salt); err != nil {
		return err
	}
	key, err := deriveKey(password, kdf)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	plain := codec.MustMarshal(secrets{
		MLDSASeed:  a.mldsa.Secret(),
		SLHDSAPriv: a.slh.Secret(),
		KEMSeed:    a.kem.Secret(),
	})
	kf := keyFile{
		Version:    keyFileVersion,
		Name:       a.Name,
		Address:    a.Address,
		Keys:       a.Keys,
		KDF:        kdf,
		Cipher:     cipherName,
		Nonce:      nonce,
		Ciphertext: gcm.Seal(nil, nonce, plain, aad(keyFileVersion, a.Address)),
	}
	data, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func (ks *Keystore) read(name string) (*keyFile, error) {
	data, err := os.ReadFile(ks.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("密钥库里没有账户 %q", name)
		}
		return nil, err
	}
	var kf keyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, fmt.Errorf("密钥文件 %q 格式错误: %w", name, err)
	}
	if kf.Version != keyFileVersion || kf.Cipher != cipherName {
		return nil, fmt.Errorf("密钥文件 %q 的版本或加密算法不受支持", name)
	}
	return &kf, nil
}

// Load 用口令解密账户。
func (ks *Keystore) Load(name string, password []byte) (*Account, error) {
	kf, err := ks.read(name)
	if err != nil {
		return nil, err
	}
	key, err := deriveKey(password, kf.KDF)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(kf.Nonce) != gcm.NonceSize() {
		return nil, errors.New("密钥文件损坏")
	}
	plain, err := gcm.Open(nil, kf.Nonce, kf.Ciphertext, aad(kf.Version, kf.Address))
	if err != nil {
		return nil, errors.New("口令错误或密钥文件被改动")
	}
	var sec secrets
	if err := codec.Unmarshal(plain, &sec); err != nil {
		return nil, errors.New("密钥文件内容损坏")
	}
	m, err := crypto.NewSigner(crypto.AlgMLDSA44, sec.MLDSASeed)
	if err != nil {
		return nil, err
	}
	s, err := crypto.NewSigner(crypto.AlgSLHDSA128s, sec.SLHDSAPriv)
	if err != nil {
		return nil, err
	}
	k, err := crypto.NewKEM(sec.KEMSeed)
	if err != nil {
		return nil, err
	}
	a := assemble(kf.Name, m, s, k)
	if a.Address != kf.Address {
		return nil, errors.New("密钥文件里的地址与私钥不符")
	}
	return a, nil
}

// Entry 是密钥库里一个账户的公开信息。
type Entry struct {
	Name    string
	Address types.Address
	Keys    types.AccountKeys
}

// List 列出密钥库里的全部账户，按名字排序。不需要口令。
func (ks *Keystore) List() ([]Entry, error) {
	items, err := os.ReadDir(ks.dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, it := range items {
		if it.IsDir() || !strings.HasSuffix(it.Name(), keyFileSuffix) {
			continue
		}
		kf, err := ks.read(strings.TrimSuffix(it.Name(), keyFileSuffix))
		if err != nil {
			return nil, err
		}
		out = append(out, Entry{Name: kf.Name, Address: kf.Address, Keys: kf.Keys})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Resolve 把账户名或十六进制地址解析成地址。
func (ks *Keystore) Resolve(nameOrAddr string) (types.Address, error) {
	if len(nameOrAddr) == 2*codec.HashSize {
		if addr, err := types.ParseAddress(nameOrAddr); err == nil {
			return addr, nil
		}
	}
	if !nameRE.MatchString(nameOrAddr) {
		return types.Address{}, fmt.Errorf("%q 既不是地址也不是有效的账户名", nameOrAddr)
	}
	kf, err := ks.read(nameOrAddr)
	if err != nil {
		return types.Address{}, err
	}
	return kf.Address, nil
}
