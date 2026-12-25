package material

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// 资料包的格式版本。没有附件的资料包仍用版本 1，旧版钱包打得开。
const (
	PackageVersion = 1
	// PackageVersionFiles 是带附件的资料包，见 files.go。
	PackageVersionFiles = 2
)

const (
	dekSize   = 32
	nonceSize = 12
	gcmTag    = 16
)

// ErrNotRecipient 表示资料包没有发给这个账户。
var ErrNotRecipient = errors.New("资料包没有授权给这个账户")

// ErrOpenFailed 表示资料包打不开：密钥不对，或者资料包被改动过。
var ErrOpenFailed = errors.New("资料包无法打开：密钥不对，或资料包被改动过")

// Recipient 是一个获授权账户的密钥封装。
type Recipient struct {
	Address types.Address `json:"address"`
	// KEMCiphertext 是对接收方 ML-KEM-768 公钥的封装密文。
	KEMCiphertext codec.HexBytes `json:"kem_ciphertext"`
	// WrappedKey 是用封装出的共享秘密派生的密钥加密后的数据密钥。
	WrappedKey codec.HexBytes `json:"wrapped_key"`
}

// Package 是一份加密资料包。
//
// 资料和盐用一把随机数据密钥以 AES-256-GCM 加密，数据密钥只用这一次。
// 对每个获授权的账户，用 ML-KEM-768 建立共享秘密，经 HKDF-SHA-384 派生出
// 密钥和 nonce，再以 AES-256-GCM 加密数据密钥。追加授权不改动资料密文。
//
// 链 ID、资产 ID 和承诺是两层加密的附加认证数据，改动任何一个都会让解密失败。
type Package struct {
	Version    int            `json:"version"`
	ChainID    string         `json:"chain_id"`
	AssetID    codec.Hash     `json:"asset_id"`
	Commitment codec.Hash     `json:"commitment"`
	Nonce      codec.HexBytes `json:"nonce"`
	Ciphertext codec.HexBytes `json:"ciphertext"`
	Recipients []Recipient    `json:"recipients"`
	// Files 是逐个加密的附件，次序与资料里的附件清单相同。它必须是最后一个字段：
	// LoadHeader 读到这里就停，列仓单时不用把附件读进来。
	Files [][]byte `json:"files,omitempty"`
}

// Content 是资料包里的明文：承诺用的盐和规范化资料。
type Content struct {
	_    struct{} `cbor:",toarray"`
	Salt []byte
	Doc  []byte
	// fileKey 是附件的密钥，只有带附件的资料包才有。它单独编码，见 contentWithFiles。
	fileKey []byte
}

// RecipientKey 是授权对象的地址和 ML-KEM-768 公钥。
type RecipientKey struct {
	Address types.Address
	KEMPub  []byte
}

// RecipientOf 从账户登记的公钥得出授权对象。地址由公钥算出，
// 所以调用方只要核对过地址，就不会把资料封给别人的公钥。
func RecipientOf(keys *types.AccountKeys) (RecipientKey, error) {
	if err := crypto.ValidateKEMPublicKey(keys.KEMPub); err != nil {
		return RecipientKey{}, err
	}
	return RecipientKey{Address: keys.Address(), KEMPub: keys.KEMPub}, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal 把盐和规范化资料加密成资料包，授权给 to 里的每个账户。
func Seal(chainID string, assetID codec.Hash, c *Content, to ...RecipientKey) (*Package, error) {
	return seal(PackageVersion, chainID, assetID, c, codec.MustMarshal(c), to)
}

func seal(version int, chainID string, assetID codec.Hash, c *Content, plain []byte, to []RecipientKey) (*Package, error) {
	if len(c.Salt) != SaltSize {
		return nil, fmt.Errorf("盐应为 %d 字节，实际 %d", SaltSize, len(c.Salt))
	}
	if len(c.Doc) == 0 || len(c.Doc) > MaxDocBytes {
		return nil, errors.New("资料为空或超过长度上限")
	}
	if len(to) == 0 {
		return nil, errors.New("资料包至少要授权给一个账户")
	}
	p := &Package{
		Version:    version,
		ChainID:    chainID,
		AssetID:    assetID,
		Commitment: Commitment(assetID, c.Salt, c.Doc),
	}
	// 数据密钥和 nonce 都是新生成的随机数，同一把密钥只加密这一份明文。
	dek := make([]byte, dekSize)
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(dek); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	gcm, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	p.Nonce = nonce
	p.Ciphertext = gcm.Seal(nil, nonce, plain, p.aad())
	for _, r := range to {
		if err := p.addRecipient(dek, r); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// aad 是资料密文的附加认证数据，覆盖版本、链 ID、资产 ID 和承诺。
func (p *Package) aad() []byte {
	h := codec.Sum(codec.TagPkg, []byte{byte(p.Version)}, []byte(p.ChainID), p.AssetID[:], p.Commitment[:])
	return h[:]
}

// wrapParams 从 ML-KEM 的共享秘密派生加密数据密钥用的密钥和 nonce。
//
// 派生时带入的上下文覆盖资料包的附加认证数据、接收方地址和封装密文，
// 同一份上下文也作为这一层的附加认证数据。每次封装的共享秘密都不同，
// 所以派生出的密钥和 nonce 不会重复。
func (p *Package) wrapParams(shared, kemCt []byte, addr types.Address) (key, nonce, ctx []byte, err error) {
	h := codec.Sum(codec.TagPkgWrap, p.aad(), addr[:], kemCt)
	okm, err := hkdf.Key(sha512.New384, shared, nil, string(h[:]), dekSize+nonceSize)
	if err != nil {
		return nil, nil, nil, err
	}
	return okm[:dekSize], okm[dekSize:], h[:], nil
}

func (p *Package) addRecipient(dek []byte, r RecipientKey) error {
	for _, have := range p.Recipients {
		if have.Address == r.Address {
			return fmt.Errorf("账户 %s 已在授权名单里", r.Address.Short())
		}
	}
	shared, kemCt, err := crypto.Encapsulate(r.KEMPub)
	if err != nil {
		return err
	}
	key, nonce, ctx, err := p.wrapParams(shared, kemCt, r.Address)
	if err != nil {
		return err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return err
	}
	p.Recipients = append(p.Recipients, Recipient{
		Address:       r.Address,
		KEMCiphertext: kemCt,
		WrappedKey:    gcm.Seal(nil, nonce, dek, ctx),
	})
	return nil
}

// Validate 检查资料包的结构：版本、各字段长度、授权名单不为空且不重复。
func (p *Package) Validate() error {
	switch {
	case p.Version != PackageVersion && p.Version != PackageVersionFiles:
		return fmt.Errorf("不支持的资料包版本 %d", p.Version)
	case (p.Version == PackageVersionFiles) != (len(p.Files) > 0):
		return errors.New("资料包的附件不全")
	}
	return p.validateHeader()
}

// validateHeader 检查附件以外的部分。
func (p *Package) validateHeader() error {
	if len(p.ChainID) == 0 || len(p.ChainID) > types.MaxChainIDLen {
		return errors.New("资料包的链 ID 无效")
	}
	if len(p.Nonce) != nonceSize || len(p.Ciphertext) < gcmTag {
		return errors.New("资料包的密文字段长度不对")
	}
	if len(p.Recipients) == 0 {
		return errors.New("资料包没有授权名单")
	}
	seen := map[types.Address]bool{}
	for _, r := range p.Recipients {
		if len(r.KEMCiphertext) != crypto.KEMCtSize || len(r.WrappedKey) != dekSize+gcmTag {
			return errors.New("资料包的授权条目长度不对")
		}
		if seen[r.Address] {
			return errors.New("资料包的授权名单有重复")
		}
		seen[r.Address] = true
	}
	return nil
}

// unwrap 用账户的解封密钥取出数据密钥。
func (p *Package) unwrap(addr types.Address, kem *crypto.KEMKey) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	for _, r := range p.Recipients {
		if r.Address != addr {
			continue
		}
		shared, err := kem.Decapsulate(r.KEMCiphertext)
		if err != nil {
			return nil, ErrOpenFailed
		}
		key, nonce, ctx, err := p.wrapParams(shared, r.KEMCiphertext, addr)
		if err != nil {
			return nil, err
		}
		gcm, err := newGCM(key)
		if err != nil {
			return nil, err
		}
		dek, err := gcm.Open(nil, nonce, r.WrappedKey, ctx)
		if err != nil {
			return nil, ErrOpenFailed
		}
		return dek, nil
	}
	return nil, ErrNotRecipient
}

func (p *Package) openWith(dek []byte) (*Content, error) {
	gcm, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, p.Nonce, p.Ciphertext, p.aad())
	if err != nil {
		return nil, ErrOpenFailed
	}
	var c Content
	if p.Version == PackageVersionFiles {
		err = c.unmarshalWithFiles(plain)
	} else {
		err = codec.Unmarshal(plain, &c)
	}
	if err != nil {
		return nil, fmt.Errorf("资料包内容格式错误: %w", err)
	}
	if len(c.Salt) != SaltSize {
		return nil, errors.New("资料包里的盐长度不对")
	}
	// 资料包自己声明的承诺必须与内容相符。它是否等于链上的承诺由调用方核对。
	if Commitment(p.AssetID, c.Salt, c.Doc) != p.Commitment {
		return nil, errors.New("资料包的内容与它声明的承诺不符")
	}
	if p.Version == PackageVersionFiles {
		listed, err := ListFiles(c.Doc)
		if err != nil {
			return nil, err
		}
		if len(listed) != len(p.Files) {
			return nil, errors.New("资料包里的附件与资料登记的个数不同")
		}
	}
	return &c, nil
}

// Open 用账户的解封密钥打开资料包，返回盐和规范化资料。
//
// 打开成功只说明资料包没有被改动、内容与它声明的承诺相符。
// 这份承诺是不是仓单上链时的那一份，要另外对照链上的仓单记录。
func (p *Package) Open(addr types.Address, kem *crypto.KEMKey) (*Content, error) {
	dek, err := p.unwrap(addr, kem)
	if err != nil {
		return nil, err
	}
	return p.openWith(dek)
}

// Grant 由一个已获授权的账户把资料包追加授权给另一个账户。
// 资料密文不变，只在授权名单里多一条。
//
// 授权无法撤回：对方一旦解密，就已经拿到了资料和盐。
func (p *Package) Grant(addr types.Address, kem *crypto.KEMKey, to RecipientKey) error {
	dek, err := p.unwrap(addr, kem)
	if err != nil {
		return err
	}
	if _, err := p.openWith(dek); err != nil {
		return err
	}
	return p.addRecipient(dek, to)
}

// IsRecipient 报告账户是否在授权名单里。
func (p *Package) IsRecipient(addr types.Address) bool {
	for _, r := range p.Recipients {
		if r.Address == addr {
			return true
		}
	}
	return false
}

// LoadPackage 从文件读取资料包并检查结构。
func LoadPackage(path string) (*Package, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Package
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("资料包文件格式错误: %w", err)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *Package) fileBytes() ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// writeTemp 把数据写进 path 所在目录下的一个临时文件并同步到磁盘，返回它的路径。
// 资料包本身是密文，但文件权限仍设为仅本人可读。
func writeTemp(path string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".pkg-*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// syncDir 把目录项的变化同步到磁盘。有的系统不支持对目录这样做，失败不算错。
func syncDir(path string) {
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// SaveNew 把资料包写成一个新文件。path 已经存在时返回的错误满足
// errors.Is(err, os.ErrExist)，原文件不受影响。
//
// 新签发的资料包必须用它保存。盐只存在于资料包里：覆盖掉一张已上链仓单的
// 资料包，就再也无法证明资料与链上的承诺相符。内容先完整写进临时文件并
// 同步到磁盘，再以“不存在才创建”的方式起名，中途断电不会留下半个文件。
func (p *Package) SaveNew(path string) error {
	data, err := p.fileBytes()
	if err != nil {
		return err
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	err = os.Link(tmp, path)
	switch {
	case err == nil:
		syncDir(path)
		return nil
	case errors.Is(err, os.ErrExist):
		return fmt.Errorf("%s 已存在: %w", path, os.ErrExist)
	}
	// 文件系统不支持硬链接：直接以独占方式创建。
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s 已存在: %w", path, os.ErrExist)
		}
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	syncDir(path)
	return nil
}

// Save 把资料包写入文件，文件已存在时整个换成新内容。用于给已有的资料包
// 追加授权之后写回；新签发的资料包要用 SaveNew。
//
// 新内容先写进临时文件并同步到磁盘，再改名顶替原文件。任何时刻断电，
// path 上要么是完整的旧文件，要么是完整的新文件。
func (p *Package) Save(path string) error {
	data, err := p.fileBytes()
	if err != nil {
		return err
	}
	tmp, err := writeTemp(path, data)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(path)
	return nil
}
