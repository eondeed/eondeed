package material

import (
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"eondeed/internal/codec"
)

// 本文件管仓单的附件：质检报告、照片、合同扫描件之类的文件。
//
// 附件不上链。每个附件的文件名、长度和 SHA3-384 写进资料的 attachments 清单，
// 资料的承诺因此也覆盖了附件：签发交易签的是承诺，附件改动一个字节就对不上。
// 附件本身加密后放在同一个资料包文件里，能解开资料的账户就能解开附件。

const (
	// MaxFiles 是一张仓单最多带几个附件。
	MaxFiles = 20
	// MaxFileBytes 是一个附件的最大长度。
	MaxFileBytes = 20 << 20
	// MaxFilesBytes 是全部附件合计的最大长度。
	MaxFilesBytes = 50 << 20

	filesKey     = "attachments"
	maxNameBytes = 200
)

// FileInfo 是资料里登记的一个附件。
type FileInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	// SHA3 是文件内容的 SHA3-384，不加任何用途标识，
	// 用 openssl dgst -sha3-384 就能自己算出来核对。
	SHA3 codec.Hash `json:"sha3_384"`
}

// File 是一个附件的内容。
type File struct {
	FileInfo
	Data []byte
}

// NewFile 由文件名和内容得到一个附件。
func NewFile(name string, data []byte) (*File, error) {
	if err := checkFileName(name); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("附件 %q 是空文件", name)
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("附件 %q 超过 %d MB", name, MaxFileBytes>>20)
	}
	return &File{FileInfo{name, int64(len(data)), sha3.Sum384(data)}, data}, nil
}

// checkFileName 检查附件的文件名。名字来自签发的人，核验的人要用它存文件，
// 所以不能带路径，也不能是某个系统上存不了或者会误导人的名字。
func checkFileName(name string) error {
	bad := name == "" || len(name) > maxNameBytes || !utf8.ValidString(name) ||
		strings.ContainsAny(name, `/\:*?"<>|`) ||
		strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name ||
		strings.ContainsFunc(name, func(r rune) bool {
			// 改变文字方向的控制符能把 exe 显示成 pdf。
			return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
		})
	if !bad {
		stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
		switch strings.TrimSpace(stem) {
		case "CON", "PRN", "AUX", "NUL":
			bad = true
		default:
			bad = len(stem) == 4 && (stem[:3] == "COM" || stem[:3] == "LPT") && stem[3] >= '0' && stem[3] <= '9'
		}
	}
	if bad {
		return fmt.Errorf("附件的文件名 %q 不能用，请改名后再选", name)
	}
	return nil
}

// ReadFiles 从磁盘读入要附上的文件。
func ReadFiles(paths []string) ([]File, error) {
	if len(paths) > MaxFiles {
		return nil, fmt.Errorf("附件最多 %d 个", MaxFiles)
	}
	var out []File
	total := 0
	for _, path := range paths {
		f, err := readFile(path)
		if err != nil {
			return nil, err
		}
		if total += len(f.Data); total > MaxFilesBytes {
			return nil, fmt.Errorf("附件合计超过 %d MB", MaxFilesBytes>>20)
		}
		out = append(out, *f)
	}
	return out, nil
}

func readFile(path string) (*File, error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("附件 %q 读不出来：%w", name, err)
	}
	// 管道、设备之类的读起来可能没有尽头。
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("附件 %q 不是普通文件", name)
	}
	r, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("附件 %q 读不出来：%w", name, err)
	}
	defer r.Close()
	// 多读一个字节，超过上限的由 NewFile 报出来。
	data, err := io.ReadAll(io.LimitReader(r, MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("附件 %q 读不出来：%w", name, err)
	}
	return NewFile(name, data)
}

// CanonicalizeWithFiles 与 Canonicalize 相同，另外把附件清单写进资料。
func CanonicalizeWithFiles(jsonDoc []byte, files []File) ([]byte, error) {
	if len(files) == 0 {
		return Canonicalize(jsonDoc)
	}
	obj, err := parseDoc(jsonDoc)
	if err != nil {
		return nil, err
	}
	if _, ok := obj[filesKey]; ok {
		return nil, fmt.Errorf("资料里已经有 %s 这一项，它是留给附件清单的", filesKey)
	}
	list := make([]any, len(files))
	for i, f := range files {
		list[i] = map[string]any{
			"name": f.Name, "size": json.Number(fmt.Sprint(f.Size)), "sha3_384": f.SHA3.String(),
		}
	}
	obj[filesKey] = list
	doc, err := encodeDoc(obj)
	if err != nil {
		return nil, err
	}
	// 用读的那一套规则再读一遍，写出来的就一定读得回来。
	if _, err := ListFiles(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// ListFiles 读出规范化资料里的附件清单。只用于带附件的资料包：
// 没有附件的资料里，attachments 只是用户自己起的一个名字。
func ListFiles(doc []byte) ([]FileInfo, error) {
	j, err := ToJSON(doc)
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(j, &top); err != nil {
		return nil, err
	}
	var out []FileInfo
	dec := json.NewDecoder(bytes.NewReader(top[filesKey]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || len(out) == 0 || len(out) > MaxFiles {
		return nil, errors.New("资料里的附件清单格式不对")
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range out {
		if err := checkFileName(f.Name); err != nil {
			return nil, err
		}
		// 有的文件系统不分大小写。
		key := strings.ToLower(f.Name)
		if seen[key] {
			return nil, fmt.Errorf("有两个附件都叫 %q，请改名后再选", f.Name)
		}
		seen[key] = true
		if f.Size <= 0 || f.Size > MaxFileBytes {
			return nil, errors.New("资料里的附件清单格式不对")
		}
		total += f.Size
	}
	if total > MaxFilesBytes {
		return nil, fmt.Errorf("附件合计超过 %d MB", MaxFilesBytes>>20)
	}
	return out, nil
}

// contentWithFiles 是带附件的资料包的明文，比 Content 多一把附件密钥。
type contentWithFiles struct {
	_       struct{} `cbor:",toarray"`
	Salt    []byte
	Doc     []byte
	FileKey []byte
}

func (c *Content) unmarshalWithFiles(plain []byte) error {
	var w contentWithFiles
	if err := codec.Unmarshal(plain, &w); err != nil {
		return err
	}
	if len(w.FileKey) != dekSize {
		return errors.New("资料包里的附件密钥长度不对")
	}
	c.Salt, c.Doc, c.fileKey = w.Salt, w.Doc, w.FileKey
	return nil
}

// SealWithFiles 与 Seal 相同，另外把附件加密后放进资料包。
// c.Doc 必须是 CanonicalizeWithFiles 用同一批附件得出的。
//
// 附件用一把单独的随机密钥，它和资料一起加密。这样数据密钥仍然只加密一份明文，
// 每个附件也有各自的密钥和 nonce。
func SealWithFiles(chainID string, assetID codec.Hash, c *Content, files []File, to ...RecipientKey) (*Package, error) {
	if len(files) == 0 {
		return Seal(chainID, assetID, c, to...)
	}
	listed, err := ListFiles(c.Doc)
	if err != nil {
		return nil, err
	}
	if len(listed) != len(files) {
		return nil, errors.New("资料包里的附件与资料登记的个数不同")
	}
	for i, f := range files {
		if f.FileInfo != listed[i] {
			return nil, fmt.Errorf("附件 %q 与资料里登记的不一致", f.Name)
		}
	}
	key := make([]byte, dekSize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	plain := codec.MustMarshal(&contentWithFiles{Salt: c.Salt, Doc: c.Doc, FileKey: key})
	p, err := seal(PackageVersionFiles, chainID, assetID, c, plain, to)
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		k, nonce, ctx, err := p.fileParams(key, i, f.SHA3)
		if err != nil {
			return nil, err
		}
		gcm, err := newGCM(k)
		if err != nil {
			return nil, err
		}
		p.Files = append(p.Files, gcm.Seal(nil, nonce, f.Data, ctx))
	}
	return p, nil
}

// fileParams 派生第 i 个附件的密钥和 nonce。上下文同时是附加认证数据，
// 覆盖资料包的附加认证数据、附件的次序和它的 SHA3-384。
func (p *Package) fileParams(fileKey []byte, i int, digest codec.Hash) (key, nonce, ctx []byte, err error) {
	h := codec.Sum(codec.TagPkgFile, p.aad(), binary.BigEndian.AppendUint32(nil, uint32(i)), digest[:])
	okm, err := hkdf.Key(sha512.New384, fileKey, nil, string(h[:]), dekSize+nonceSize)
	if err != nil {
		return nil, nil, nil, err
	}
	return okm[:dekSize], okm[dekSize:], h[:], nil
}

// OpenFiles 逐个解开附件，核对长度和 SHA3-384 与资料里登记的一致，再交给 each。
// c 是 Open 从同一个资料包解出来的内容。没有附件的资料包什么也不做，返回空清单。
//
// 与 Open 一样，成功只说明附件与这份资料相符；资料是不是上链的那一份，要另外对照承诺。
func (p *Package) OpenFiles(c *Content, each func(*File) error) ([]FileInfo, error) {
	if p.Version != PackageVersionFiles {
		return nil, nil
	}
	listed, err := ListFiles(c.Doc)
	if err != nil {
		return nil, err
	}
	if len(listed) != len(p.Files) {
		return nil, errors.New("资料包里的附件与资料登记的个数不同")
	}
	for i, info := range listed {
		key, nonce, ctx, err := p.fileParams(c.fileKey, i, info.SHA3)
		if err != nil {
			return nil, err
		}
		gcm, err := newGCM(key)
		if err != nil {
			return nil, err
		}
		data, err := gcm.Open(nil, nonce, p.Files[i], ctx)
		if err != nil || int64(len(data)) != info.Size || sha3.Sum384(data) != info.SHA3 {
			return nil, fmt.Errorf("附件 %q 与资料里登记的不一致", info.Name)
		}
		if each != nil {
			if err := each(&File{info, data}); err != nil {
				return nil, err
			}
		}
	}
	return listed, nil
}

// SaveFiles 把附件解开存进 dir，返回各个文件的位置。同名的文件不覆盖，
// 新文件的名字后面加上序号。中途出错时删掉这一次写出的文件。
func (p *Package) SaveFiles(c *Content, dir string) ([]string, error) {
	var out []string
	_, err := p.OpenFiles(c, func(f *File) error {
		path, err := saveFile(dir, f)
		if err == nil {
			out = append(out, path)
		}
		return err
	})
	if err != nil {
		for _, path := range out {
			_ = os.Remove(path)
		}
		return nil, err
	}
	return out, nil
}

func saveFile(dir string, f *File) (string, error) {
	ext := filepath.Ext(f.Name)
	stem := strings.TrimSuffix(f.Name, ext)
	for n := 1; ; n++ {
		name := f.Name
		if n > 1 {
			name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		path := filepath.Join(dir, name)
		w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) && n < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = w.Write(f.Data)
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
}

// Header 是资料包里不用解密就能看到的部分，不含密文和附件。
type Header struct {
	ChainID    string
	AssetID    codec.Hash
	Commitment codec.Hash
	Recipients []Recipient
}

// LoadHeader 只读资料包的开头。附件排在文件最后，几十兆的附件不会被读进来，
// 列仓单时用它。要解密或改写资料包，用 LoadPackage。
func LoadHeader(path string) (*Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	wrong := func(err error) error { return fmt.Errorf("资料包文件格式错误: %w", err) }
	if tok, err := dec.Token(); err != nil {
		return nil, wrong(err)
	} else if tok != json.Delim('{') {
		return nil, wrong(errors.New("资料的最外层不是对象"))
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, wrong(err)
		}
		name, _ := key.(string)
		if name == "files" && fields["recipients"] != nil {
			break
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, wrong(err)
		}
		if name != "files" {
			fields[name] = raw
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return nil, wrong(err)
	}
	var p Package
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, wrong(err)
	}
	if p.Version != PackageVersion && p.Version != PackageVersionFiles {
		return nil, fmt.Errorf("不支持的资料包版本 %d", p.Version)
	}
	if err := p.validateHeader(); err != nil {
		return nil, err
	}
	return &Header{p.ChainID, p.AssetID, p.Commitment, p.Recipients}, nil
}
