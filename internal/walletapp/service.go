// Package walletapp 是钱包的服务层：把密钥库、节点 RPC、资料包和审计
// 组合成一个个完整的操作，每个操作返回结构化的结果。
//
// 图形钱包通过 `rwa serve --stdio` 调用它。命令行的各个子命令目前仍用
// cmd/rwa 里自己的流程，两边调用的是同一批底层包（internal/wallet、
// internal/material、internal/audit），所以签出的交易逐字节相同。
package walletapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// 错误类别。界面按类别决定怎么提示。
const (
	// CodeInvalid：请求本身不成立（缺参数、余额不足、不是持有人……），没有发给节点。
	CodeInvalid = "invalid"
	// CodeLocked：账户没有解锁。
	CodeLocked = "locked"
	// CodeBadPassword：口令不对。
	CodeBadPassword = "bad_password"
	// CodeNotFound：要找的东西不存在。
	CodeNotFound = "not_found"
	// CodeRejected：节点明确拒绝了交易，它不会上链。
	CodeRejected = "rejected"
	// CodeUncertain：提交途中连接断了，不知道节点是否收到。
	CodeUncertain = "uncertain"
	// CodeNode：节点连不上，或者返回了意外的错误。
	CodeNode = "node"
	// CodeCheckFailed：核验没有通过（资料、证明或证据包对不上）。
	CodeCheckFailed = "check_failed"
	// CodeInternal：本机出错（读写文件等）。
	CodeInternal = "internal"
)

// Error 是带类别的错误。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// MarshalJSON 在输出时带上英文说明 message_en，由界面按当前语言取用。
func (e *Error) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		MessageEN string `json:"message_en"`
	}{e.Code, e.Message, english(e.Message)})
}

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsError 把任意错误归类。已经归过类的原样返回。
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case rpc.CodeNotFound:
			return &Error{Code: CodeNotFound, Message: rpcErr.Message}
		case rpc.CodeTxRejected:
			return &Error{Code: CodeRejected, Message: rpcErr.Message}
		}
		return errf(CodeNode, "节点返回错误：%v", rpcErr)
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

// nodeErr 归类一次节点调用的错误：节点给了答复的按答复归类，其余都算连不上。
func nodeErr(err error) *Error {
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) {
		return AsError(err)
	}
	// 客户端自己已经说了“无法连接节点”，不再重复一遍。
	if msg := err.Error(); strings.HasPrefix(msg, "无法连接节点") {
		return &Error{Code: CodeNode, Message: msg}
	}
	return errf(CodeNode, "连不上节点：%v", err)
}

func isNotFound(err error) bool {
	var rpcErr *rpc.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound
}

// Amount 是金额（最小单位）。输出成十进制字符串，免得界面里丢精度。
type Amount uint64

func (a Amount) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatUint(uint64(a), 10) + `"`), nil
}

func (a *Amount) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) >= 2 && s[0] == '"' {
		s = s[1 : len(s)-1]
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return err
	}
	*a = Amount(v)
	return nil
}

// Settings 是保存在本机的钱包设置。
type Settings struct {
	// RPCURL 是节点的 JSON-RPC 地址。
	RPCURL string `json:"rpc_url"`
	// ExplorerURL 是区块浏览器的地址，用来生成“在浏览器中查看”的链接。
	ExplorerURL string `json:"explorer_url"`
	// AutoLockMinutes 是闲置多久自动上锁，0 表示不自动上锁。
	AutoLockMinutes int `json:"auto_lock_minutes"`
	// Theme 是界面主题：dark 或 light。
	Theme string `json:"theme"`
	// Lang 是界面语言：zh 或 en，空表示没选过，界面用英文。
	Lang string `json:"lang"`
	// OmitSLHDSA 是演示开关：转让、核销时即使仓单要求双签也只带 ML-DSA-44 签名。
	// 节点应当拒绝这样的交易。
	OmitSLHDSA bool `json:"omit_slhdsa"`
}

// 默认的节点和区块浏览器地址，指向本机。给别人用的安装包在编译时用 -ldflags -X
// 换成线上的，见 web/apps/wallet/scripts/build-sidecar.mjs。
var (
	DefaultRPC      = "http://127.0.0.1:8545"
	DefaultExplorer = "http://127.0.0.1:8088"
)

// DefaultSettings 返回默认设置。rpcURL 为空时用 DefaultRPC。
func DefaultSettings(rpcURL string) Settings {
	if rpcURL == "" {
		rpcURL = DefaultRPC
	}
	return Settings{RPCURL: rpcURL, ExplorerURL: DefaultExplorer, AutoLockMinutes: 10, Theme: "dark"}
}

// Service 是一个钱包目录上的服务。方法可以并发调用。
type Service struct {
	home string
	ks   *wallet.Keystore

	mu       sync.Mutex
	settings Settings
	client   *rpc.Client
	unlocked map[string]*wallet.Account
	lastUse  time.Time
	// fileMu 串行化对地址簿和活动记录的读改写。
	fileMu sync.Mutex
}

// Open 打开 home 目录上的钱包。defaultRPC 只在还没有保存过设置时生效。
func Open(home, defaultRPC string) (*Service, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	ks, err := wallet.OpenKeystore(filepath.Join(home, "keys"))
	if err != nil {
		return nil, err
	}
	s := &Service{home: home, ks: ks, unlocked: map[string]*wallet.Account{}, lastUse: time.Now()}
	s.settings = DefaultSettings(defaultRPC)
	if err := readJSON(s.path("settings.json"), &s.settings); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取设置失败: %w", err)
	}
	s.client = rpc.NewClient(s.settings.RPCURL)
	return s, nil
}

// SetKDF 换掉新建账户时用的口令派生参数。只给测试用。
func (s *Service) SetKDF(p wallet.KDFParams) { s.ks.SetKDF(p) }

func (s *Service) path(name string) string { return filepath.Join(s.home, name) }

func (s *Service) rpc() *rpc.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

func (s *Service) rpcURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.RPCURL
}

// call 调用节点的一个 RPC 方法，并把错误归类。
func (s *Service) call(method string, params, result any) error {
	if err := s.rpc().Call(method, params, result); err != nil {
		return nodeErr(err)
	}
	return nil
}

// GetSettings 返回当前设置。
func (s *Service) GetSettings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// SetSettings 保存设置。
func (s *Service) SetSettings(next Settings) (Settings, error) {
	if next.RPCURL == "" {
		return Settings{}, errf(CodeInvalid, "节点地址不能为空")
	}
	if next.AutoLockMinutes < 0 || next.AutoLockMinutes > 24*60 {
		return Settings{}, errf(CodeInvalid, "自动上锁时间必须在 0 到 1440 分钟之间")
	}
	if next.Theme != "light" {
		next.Theme = "dark"
	}
	if next.Lang != "zh" && next.Lang != "en" {
		next.Lang = ""
	}
	if err := writeJSON(s.path("settings.json"), next, 0o600); err != nil {
		return Settings{}, AsError(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if next.RPCURL != s.settings.RPCURL {
		s.client = rpc.NewClient(next.RPCURL)
	}
	s.settings = next
	return next, nil
}

// ---------------------------------------------------------------------------
// 密钥与会话

// KeyEntry 是一个本机账户的公开信息。
type KeyEntry struct {
	Name     string        `json:"name"`
	Address  types.Address `json:"address"`
	Unlocked bool          `json:"unlocked"`
}

// KeyDetail 多带三把公钥的长度。
type KeyDetail struct {
	KeyEntry
	MLDSA44Bytes int `json:"mldsa44_bytes"`
	SLHDSABytes  int `json:"slhdsa_sha2_128s_bytes"`
	MLKEMBytes   int `json:"mlkem768_bytes"`
	// File 是加密密钥文件的位置，备份时复制它。
	File string `json:"file"`
}

func (s *Service) entries() ([]wallet.Entry, error) {
	list, err := s.ks.List()
	if err != nil {
		return nil, AsError(err)
	}
	return list, nil
}

func (s *Service) entry(name string) (*wallet.Entry, error) {
	if name == "" {
		return nil, errf(CodeInvalid, "没有指定账户")
	}
	list, err := s.entries()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, errf(CodeNotFound, "本机没有账户 %q", name)
}

// KeysList 列出本机账户。
func (s *Service) KeysList() ([]KeyEntry, error) {
	list, err := s.entries()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]KeyEntry, 0, len(list))
	for _, e := range list {
		_, ok := s.unlocked[e.Name]
		out = append(out, KeyEntry{Name: e.Name, Address: e.Address, Unlocked: ok})
	}
	return out, nil
}

// KeysShow 返回一个账户的公开信息。
func (s *Service) KeysShow(name string) (*KeyDetail, error) {
	e, err := s.entry(name)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	_, ok := s.unlocked[e.Name]
	s.mu.Unlock()
	return &KeyDetail{
		KeyEntry:     KeyEntry{Name: e.Name, Address: e.Address, Unlocked: ok},
		MLDSA44Bytes: len(e.Keys.MLDSAPub), SLHDSABytes: len(e.Keys.SLHDSAPub), MLKEMBytes: len(e.Keys.KEMPub),
		File: s.keyFile(e.Name),
	}, nil
}

func (s *Service) keyFile(name string) string {
	return filepath.Join(s.home, "keys", name+".key.json")
}

// MinPasswordLen 是图形钱包新建账户时要求的最短口令长度。
const MinPasswordLen = 8

// KeysCreate 生成一个新账户，加密保存，并直接解锁。
func (s *Service) KeysCreate(name string, password []byte) (*KeyEntry, error) {
	if len(password) < MinPasswordLen {
		return nil, errf(CodeInvalid, "口令至少 %d 个字符", MinPasswordLen)
	}
	if list, err := s.entries(); err != nil {
		return nil, err
	} else {
		for _, e := range list {
			if e.Name == name {
				return nil, errf(CodeInvalid, "已经有一个叫 %q 的账户", name)
			}
		}
	}
	acc, err := wallet.NewAccount(name)
	if err != nil {
		return nil, AsError(err)
	}
	if err := s.ks.Save(acc, password); err != nil {
		return nil, errf(CodeInvalid, "%v", err)
	}
	s.mu.Lock()
	s.unlocked[acc.Name] = acc
	s.lastUse = time.Now()
	s.mu.Unlock()
	return &KeyEntry{Name: acc.Name, Address: acc.Address, Unlocked: true}, nil
}

// KeysExport 把加密的密钥文件复制到 dest，作为备份。不覆盖已有文件。
func (s *Service) KeysExport(name, dest string) (string, error) {
	if _, err := s.entry(name); err != nil {
		return "", err
	}
	if dest == "" {
		return "", errf(CodeInvalid, "没有指定保存位置")
	}
	data, err := os.ReadFile(s.keyFile(name))
	if err != nil {
		return "", AsError(err)
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", errf(CodeInvalid, "%s 已存在，请换一个文件名", dest)
		}
		return "", AsError(err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", AsError(err)
	}
	if err := f.Close(); err != nil {
		return "", AsError(err)
	}
	return dest, nil
}

// Unlock 用口令解开一个账户的私钥，留在内存里直到上锁。
func (s *Service) Unlock(name string, password []byte) (*KeyEntry, error) {
	if _, err := s.entry(name); err != nil {
		return nil, err
	}
	acc, err := s.ks.Load(name, password)
	if err != nil {
		return nil, errf(CodeBadPassword, "口令不对，或者密钥文件已损坏")
	}
	s.mu.Lock()
	s.unlocked[acc.Name] = acc
	s.lastUse = time.Now()
	s.mu.Unlock()
	return &KeyEntry{Name: acc.Name, Address: acc.Address, Unlocked: true}, nil
}

// Lock 上锁。name 为空时锁上全部账户。返回被锁上的账户名。
func (s *Service) Lock(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for n := range s.unlocked {
		if name == "" || n == name {
			out = append(out, n)
			delete(s.unlocked, n)
		}
	}
	return out
}

// LockIdle 在闲置超过设置的时间后锁上全部账户，返回被锁上的账户名。
func (s *Service) LockIdle(now time.Time) []string {
	s.mu.Lock()
	idle := s.settings.AutoLockMinutes > 0 && len(s.unlocked) > 0 &&
		now.Sub(s.lastUse) >= time.Duration(s.settings.AutoLockMinutes)*time.Minute
	s.mu.Unlock()
	if !idle {
		return nil
	}
	return s.Lock("")
}

// Touch 记一次使用，推迟自动上锁。
func (s *Service) Touch() {
	s.mu.Lock()
	s.lastUse = time.Now()
	s.mu.Unlock()
}

// account 返回已解锁的账户。
func (s *Service) account(name string) (*wallet.Account, error) {
	if name == "" {
		return nil, errf(CodeInvalid, "没有指定账户")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.unlocked[name]
	if !ok {
		return nil, errf(CodeLocked, "账户 %s 已上锁，请先输入口令解锁", name)
	}
	s.lastUse = time.Now()
	return acc, nil
}

// resolve 把账户名或地址解析成地址。
func (s *Service) resolve(nameOrAddr string) (types.Address, error) {
	addr, err := s.ks.Resolve(nameOrAddr)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return types.Address{}, errf(CodeInvalid, "%q 不是地址，本机也没有叫这个名字的账户", nameOrAddr)
		}
		return types.Address{}, errf(CodeInvalid, "%v", err)
	}
	return addr, nil
}

// ---------------------------------------------------------------------------
// 链与账户

// ChainInfo 是节点的状态加上链参数。
type ChainInfo struct {
	Status rpc.Status   `json:"status"`
	Params types.Params `json:"params"`
	RPCURL string       `json:"rpc_url"`
}

// Chain 取节点状态和链参数。
func (s *Service) Chain() (*ChainInfo, error) {
	out := &ChainInfo{RPCURL: s.rpcURL()}
	if err := s.call(rpc.MethodStatus, nil, &out.Status); err != nil {
		return nil, err
	}
	var p rpc.ChainParams
	if err := s.call(rpc.MethodParams, nil, &p); err != nil {
		return nil, err
	}
	out.Params = p.Params
	return out, nil
}

// Status 只取节点状态。
func (s *Service) Status() (*rpc.Status, error) {
	var st rpc.Status
	if err := s.call(rpc.MethodStatus, nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// AccountView 是账户在链上的状态。
type AccountView struct {
	Address      types.Address `json:"address"`
	Height       uint64        `json:"height"`
	Nonce        uint64        `json:"nonce"`
	PendingNonce uint64        `json:"pending_nonce"`
	Balance      Amount        `json:"balance"`
	Registered   bool          `json:"registered"`
}

func accountView(a *rpc.Account) *AccountView {
	return &AccountView{
		Address: a.Address, Height: a.Height, Nonce: a.Nonce, PendingNonce: a.PendingNonce,
		Balance: Amount(a.Balance), Registered: a.Registered,
	}
}

// Account 查询账户。参数是账户名或地址。
func (s *Service) Account(nameOrAddr string) (*AccountView, error) {
	addr, err := s.resolve(nameOrAddr)
	if err != nil {
		return nil, err
	}
	var acc rpc.Account
	if err := s.call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		return nil, err
	}
	return accountView(&acc), nil
}

// fetchKeys 向节点取账户登记的公钥，并核对它们确实对应这个地址。
// 地址是三把公钥的哈希，所以节点无法用别的公钥冒充。
func (s *Service) fetchKeys(addr types.Address) (*types.AccountKeys, error) {
	var keys types.AccountKeys
	if err := s.rpc().Call(rpc.MethodAccountKeys, rpc.AddressParam{Address: addr}, &keys); err != nil {
		if isNotFound(err) {
			return nil, errf(CodeInvalid, "账户 %s 还没有登记公钥", addr.Short())
		}
		return nil, nodeErr(err)
	}
	if keys.Address() != addr {
		return nil, errf(CodeCheckFailed, "节点返回的公钥与地址不符")
	}
	return &keys, nil
}

// fetchAsset 向节点查询仓单。height 为 nil 时取链头。
func (s *Service) fetchAsset(id codec.Hash, height *uint64) (*rpc.Asset, error) {
	var out rpc.Asset
	if err := s.rpc().Call(rpc.MethodAsset, rpc.AssetParam{ID: id, Height: height}, &out); err != nil {
		if isNotFound(err) {
			if height != nil {
				return nil, errf(CodeNotFound, "高度 %d 时这张仓单还不存在", *height)
			}
			return nil, errf(CodeNotFound, "仓单不存在。如果它刚签发，请等交易确认后再试")
		}
		return nil, nodeErr(err)
	}
	return &out, nil
}

// ---------------------------------------------------------------------------
// 文件

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// writeTemp 把 v 完整写进 path 旁边的一个临时文件并同步到磁盘，返回它的名字。
func writeTemp(path string, v any, mode os.FileMode) (string, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return "", err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// writeJSON 先写临时文件再改名，写到一半断电也不会留下半个文件。
func writeJSON(path string, v any, mode os.FileMode) error {
	tmp, err := writeTemp(path, v, mode)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeNewJSON 与 writeJSON 相同，但只新建文件：path 已经存在时不动它，
// 返回的错误满足 errors.Is(err, os.ErrExist)。
func writeNewJSON(path string, v any, mode os.FileMode) error {
	tmp, err := writeTemp(path, v, mode)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	// 硬链接在目标已存在时会失败，改名则会直接盖掉。
	err = os.Link(tmp, path)
	if errors.Is(err, os.ErrExist) {
		return err
	}
	if err == nil {
		syncDir(filepath.Dir(path))
		return nil
	}
	// 文件系统不支持硬链接：先独占地占住名字，再用写好的临时文件换上去。
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_ = f.Close()
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// syncDir 让新建的文件名也落盘。有的文件系统不支持，出错不影响文件本身。
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
