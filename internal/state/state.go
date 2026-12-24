// Package state 实现账户和仓单的状态机：读取已确认状态、在临时覆盖层上
// 执行交易、计算新的状态根。本包不写磁盘，执行结果由调用方与区块一起原子提交。
package state

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"sort"

	"eondeed/internal/codec"
	"eondeed/internal/smt"
	"eondeed/internal/types"
)

// 状态树里的命名空间。
const (
	NSAccount   byte = 'a'
	NSValidator byte = 'v'
	NSParams    byte = 'p'
	NSAsset     byte = 'r'
)

var paramsKey = []byte("params")

// Account 是状态树里的账户记录。公钥不在这里：地址本身就是公钥的哈希，
// 公钥存在树外，取出后与地址核对即可。
type Account struct {
	_          struct{} `cbor:",toarray"`
	Nonce      uint64
	Balance    uint64
	Registered bool
}

func (a Account) isZero() bool { return a == Account{} }

// Path 返回命名空间 ns 下键 key 在状态树里的路径。
func Path(ns byte, key []byte) codec.Hash {
	return codec.Sum(codec.TagSMTKey, []byte{ns}, key)
}

// AccountPath 返回账户在状态树里的路径。
func AccountPath(addr types.Address) codec.Hash { return Path(NSAccount, addr[:]) }

// AssetPath 返回仓单在状态树里的路径。
func AssetPath(id codec.Hash) codec.Hash { return Path(NSAsset, id[:]) }

// Backend 是状态读取所需的底层存储。
type Backend interface {
	smt.NodeReader
	AccountKeys(addr types.Address) (*types.AccountKeys, error)
}

// View 是某个状态根下的只读状态。
type View struct {
	backend Backend
	root    codec.Hash
}

// NewView 创建 root 下的只读视图。
func NewView(backend Backend, root codec.Hash) *View {
	return &View{backend: backend, root: root}
}

// Root 返回视图的状态根。
func (v *View) Root() codec.Hash { return v.root }

// Account 读取账户。不存在的账户返回零值。
func (v *View) Account(addr types.Address) (Account, error) {
	raw, err := smt.New(v.backend).Get(v.root, AccountPath(addr))
	if err != nil {
		return Account{}, err
	}
	return decodeAccount(raw)
}

// Keys 返回账户登记的公钥，未登记时返回 nil。
func (v *View) Keys(addr types.Address) (*types.AccountKeys, error) {
	// 公钥存在状态树之外，不分高度。所以先看这个状态根下账户登记了没有：
	// 没登记就没有公钥，不能把后来才登记的公钥算到更早的高度上。
	acc, err := v.Account(addr)
	if err != nil {
		return nil, err
	}
	if !acc.Registered {
		return nil, nil
	}
	return v.backend.AccountKeys(addr)
}

// Asset 读取仓单，不存在时返回 nil。
func (v *View) Asset(id codec.Hash) (*types.Asset, error) {
	raw, err := smt.New(v.backend).Get(v.root, AssetPath(id))
	if err != nil {
		return nil, err
	}
	return decodeAsset(raw)
}

// ProveAccount 返回账户记录的原始字节（不存在时为 nil）和对应的证明。
func (v *View) ProveAccount(addr types.Address) ([]byte, *smt.Proof, error) {
	return v.Prove(AccountPath(addr))
}

// ProveAsset 返回仓单记录的原始字节（不存在时为 nil）和对应的证明。
func (v *View) ProveAsset(id codec.Hash) ([]byte, *smt.Proof, error) {
	return v.Prove(AssetPath(id))
}

// Prove 返回状态树里某条路径上的值和对应的证明。
func (v *View) Prove(path codec.Hash) ([]byte, *smt.Proof, error) {
	tree := smt.New(v.backend)
	raw, err := tree.Get(v.root, path)
	if err != nil {
		return nil, nil, err
	}
	proof, err := tree.Prove(v.root, path)
	if err != nil {
		return nil, nil, err
	}
	return raw, proof, nil
}

func decodeAccount(raw []byte) (Account, error) {
	// 空值表示账户不存在。经过 JSON 往返后它可能是长度为 0 的非 nil 切片。
	if len(raw) == 0 {
		return Account{}, nil
	}
	var a Account
	if err := codec.Unmarshal(raw, &a); err != nil {
		return Account{}, fmt.Errorf("state: 账户记录损坏: %w", err)
	}
	return a, nil
}

// DecodeAccount 解码状态证明里携带的账户记录。
func DecodeAccount(raw []byte) (Account, error) { return decodeAccount(raw) }

func decodeAsset(raw []byte) (*types.Asset, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	a, err := types.DecodeAsset(raw)
	if err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}
	return a, nil
}

// AssetEventKind 是仓单变动的种类。
type AssetEventKind uint8

const (
	AssetIssued AssetEventKind = iota + 1
	AssetTransferred
	AssetRedeemedEvent
)

// AssetEvent 记录一次仓单变动，供存储层建立“资产的历史交易”和
// “账户持有的资产”两个索引。它不进状态树。
type AssetEvent struct {
	Kind AssetEventKind
	ID   codec.Hash
	// Version 是这次变动之后的资产版本号。
	Version uint64
	TxID    codec.Hash
	// From 是变动前的持有人（签发时为空），To 是变动后的持有人。
	From, To types.Address
}

// Overlay 是叠在 View 上的临时写入层。区块执行期间的所有改动都落在这里，
// 执行失败就整个丢弃，已确认状态不受影响。
type Overlay struct {
	base     *View
	tree     *smt.Tree
	accounts map[types.Address]Account
	keys     map[types.Address]*types.AccountKeys
	assets   map[codec.Hash]types.Asset
	events   []AssetEvent
	raw      map[codec.Hash][]byte // 创世时的直接写入，按路径
	fees     uint64
}

// NewOverlay 在 base 上创建空的覆盖层。
func NewOverlay(base *View) *Overlay {
	return &Overlay{
		base:     base,
		tree:     smt.New(base.backend),
		accounts: map[types.Address]Account{},
		keys:     map[types.Address]*types.AccountKeys{},
		assets:   map[codec.Hash]types.Asset{},
		raw:      map[codec.Hash][]byte{},
	}
}

// Account 读取账户，优先返回覆盖层里的版本。
func (o *Overlay) Account(addr types.Address) (Account, error) {
	if a, ok := o.accounts[addr]; ok {
		return a, nil
	}
	raw, err := o.tree.Get(o.base.root, AccountPath(addr))
	if err != nil {
		return Account{}, err
	}
	return decodeAccount(raw)
}

// SetAccount 写入账户。
func (o *Overlay) SetAccount(addr types.Address, a Account) { o.accounts[addr] = a }

// Keys 返回账户公钥，包括本覆盖层里刚登记的。
func (o *Overlay) Keys(addr types.Address) (*types.AccountKeys, error) {
	if k, ok := o.keys[addr]; ok {
		return k, nil
	}
	return o.base.Keys(addr)
}

// SetKeys 记录新登记的公钥。
func (o *Overlay) SetKeys(addr types.Address, k *types.AccountKeys) { o.keys[addr] = k }

// Asset 读取仓单，优先返回覆盖层里的版本。不存在时返回 nil。
// 返回的是副本，修改它不会影响覆盖层。
func (o *Overlay) Asset(id codec.Hash) (*types.Asset, error) {
	if a, ok := o.assets[id]; ok {
		return &a, nil
	}
	raw, err := o.tree.Get(o.base.root, AssetPath(id))
	if err != nil {
		return nil, err
	}
	return decodeAsset(raw)
}

// SetAsset 写入仓单并记录这次变动。
func (o *Overlay) SetAsset(id codec.Hash, a types.Asset, ev AssetEvent) {
	o.assets[id] = a
	ev.ID, ev.Version = id, a.Version
	o.events = append(o.events, ev)
}

// setRaw 直接写入某个命名空间下的值，供创世初始化使用。
func (o *Overlay) setRaw(ns byte, key, value []byte) { o.raw[Path(ns, key)] = value }

// AddFee 累计本区块收到的手续费。
func (o *Overlay) AddFee(fee uint64) error {
	sum, carry := bits.Add64(o.fees, fee, 0)
	if carry != 0 {
		return errors.New("state: 手续费累计溢出")
	}
	o.fees = sum
	return nil
}

// Fees 返回已累计的手续费。
func (o *Overlay) Fees() uint64 { return o.fees }

// Credit 给账户增加余额，溢出时报错。
func (o *Overlay) Credit(addr types.Address, amount uint64) error {
	a, err := o.Account(addr)
	if err != nil {
		return err
	}
	sum, carry := bits.Add64(a.Balance, amount, 0)
	if carry != 0 {
		return errors.New("state: 余额溢出")
	}
	a.Balance = sum
	o.SetAccount(addr, a)
	return nil
}

// Result 是一次执行的产出，由调用方写入存储。
type Result struct {
	StateRoot codec.Hash
	Nodes     map[codec.Hash][]byte
	NewKeys   map[types.Address]*types.AccountKeys
	// AssetEvents 是本次执行里的仓单变动，按发生顺序。
	AssetEvents []AssetEvent
	Fees        uint64
}

// Commit 把覆盖层的改动折算成状态树更新，返回新的状态根和待写入的节点。
// 它不修改已确认状态。
func (o *Overlay) Commit() (*Result, error) {
	updates := make([]smt.Update, 0, len(o.accounts)+len(o.assets)+len(o.raw))
	for addr, a := range o.accounts {
		var value []byte // 零值账户不占叶子，与“不存在”是同一状态
		if !a.isZero() {
			value = codec.MustMarshal(a)
		}
		updates = append(updates, smt.Update{Path: AccountPath(addr), Value: value})
	}
	for id, a := range o.assets {
		updates = append(updates, smt.Update{Path: AssetPath(id), Value: codec.MustMarshal(a)})
	}
	for path, value := range o.raw {
		updates = append(updates, smt.Update{Path: path, Value: value})
	}
	sort.Slice(updates, func(i, j int) bool {
		return bytes.Compare(updates[i].Path[:], updates[j].Path[:]) < 0
	})
	root, err := o.tree.Update(o.base.root, updates)
	if err != nil {
		return nil, err
	}
	return &Result{
		StateRoot:   root,
		Nodes:       o.tree.Pending(),
		NewKeys:     o.keys,
		AssetEvents: o.events,
		Fees:        o.fees,
	}, nil
}

// emptyBackend 是没有任何数据的存储，用来计算创世状态。
type emptyBackend struct{}

func (emptyBackend) GetNode(codec.Hash) ([]byte, error) { return nil, nil }
func (emptyBackend) AccountKeys(types.Address) (*types.AccountKeys, error) {
	return nil, nil
}

// GenesisState 根据创世配置算出初始状态。
// 状态树包含：创世分配的账户、验证者集合、协议参数。
func GenesisState(g *types.Genesis) (*Result, error) {
	o := NewOverlay(NewView(emptyBackend{}, codec.Hash{}))
	for _, a := range g.Alloc {
		acc := Account{Balance: a.Balance}
		if a.Keys != nil {
			acc.Registered = true
			o.SetKeys(a.Address, a.Keys)
		}
		o.SetAccount(a.Address, acc)
	}
	for i := range g.Validators {
		v := g.Validators[i]
		o.setRaw(NSValidator, v.Operator[:], codec.MustMarshal(v))
	}
	o.setRaw(NSParams, paramsKey, codec.MustMarshal(g.Params))
	return o.Commit()
}
