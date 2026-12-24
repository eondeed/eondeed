// Package chain 把存储、状态机和交易池接成一条链：
// 初始化创世、组块、校验区块、原子提交、查询。
package chain

import (
	"errors"
	"fmt"
	"sync"

	"eondeed/internal/codec"
	"eondeed/internal/mempool"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// ErrNotFound 表示查询的对象不存在。
var ErrNotFound = errors.New("未找到")

// Config 是节点本地配置，不影响共识。
type Config struct {
	Mempool mempool.Config
	// SigCacheSize 是验签缓存的容量，0 表示关闭。
	SigCacheSize int
}

// DefaultConfig 返回默认配置。
func DefaultConfig() Config {
	return Config{Mempool: mempool.DefaultConfig(), SigCacheSize: 200_000}
}

// Chain 是一条链在本节点上的全部状态。
type Chain struct {
	st      *store.Store
	gen     *types.Genesis
	genHash codec.Hash
	genRoot codec.Hash
	valHash codec.Hash
	exec    *state.Executor
	pool    *mempool.Pool

	mu   sync.RWMutex // 保护 head
	head store.Head

	// indexMu 让“持有索引”和链头一起变化。索引只有最新的一份，不像状态树
	// 那样按高度可读，所以读索引时要同时知道它对应哪个链头。
	indexMu sync.RWMutex

	commitMu sync.Mutex // 串行化组块和提交
	built    *builtBlock
}

// builtBlock 记住本节点刚组出的区块的执行结果，提交时不必再执行一遍。
type builtBlock struct {
	id  codec.Hash
	txs []*types.Tx
	res *state.Result
}

// Open 在存储之上打开一条链。
//
// 存储为空时用 gen 初始化创世状态。存储非空时，如果同时给了 gen，
// 它必须与存储里的创世配置一致。
func Open(st *store.Store, gen *types.Genesis, cfg Config) (*Chain, error) {
	stored, err := st.Genesis()
	if err != nil {
		return nil, err
	}
	if stored == nil {
		if gen == nil {
			return nil, errors.New("数据目录为空，需要创世文件")
		}
		if err := gen.Validate(); err != nil {
			return nil, fmt.Errorf("创世配置无效: %w", err)
		}
		if err := initGenesis(st, gen); err != nil {
			return nil, err
		}
	} else {
		var have types.Genesis
		if err := codec.Unmarshal(stored, &have); err != nil {
			return nil, fmt.Errorf("存储里的创世配置损坏: %w", err)
		}
		if gen != nil && gen.Hash() != have.Hash() {
			return nil, errors.New("创世文件与数据目录不属于同一条链")
		}
		gen = &have
	}

	genRes, err := state.GenesisState(gen)
	if err != nil {
		return nil, err
	}
	c := &Chain{
		st:      st,
		gen:     gen,
		genHash: gen.Hash(),
		genRoot: genRes.StateRoot,
		valHash: types.ValidatorSetHash(gen.Validators),
		exec:    state.NewExecutor(gen.ChainID, gen.Params, state.NewSigCache(cfg.SigCacheSize)),
	}
	head, ok, err := st.Head()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("存储缺少链头记录")
	}
	c.head = head
	if err := c.checkHead(); err != nil {
		return nil, fmt.Errorf("启动自检失败: %w", err)
	}
	c.pool = mempool.New(cfg.Mempool, c.exec, func() mempool.StateReader { return c.View() })
	return c, nil
}

func initGenesis(st *store.Store, gen *types.Genesis) error {
	res, err := state.GenesisState(gen)
	if err != nil {
		return err
	}
	b := st.NewBatch()
	b.SetGenesis(codec.MustMarshal(gen))
	for h, raw := range res.Nodes {
		b.PutNode(h, raw)
	}
	for addr, k := range res.NewKeys {
		b.PutAccountKeys(addr, k)
	}
	b.SetHead(store.Head{Height: 0, BlockID: gen.Hash(), StateRoot: res.StateRoot, TimeMs: gen.TimeMs})
	return b.Commit()
}

// checkHead 在启动时确认链头记录、链头区块和状态根互相一致。
func (c *Chain) checkHead() error {
	h := c.head
	if h.Height == 0 {
		if h.BlockID != c.genHash || h.StateRoot != c.genRoot {
			return errors.New("高度 0 的链头与创世配置不符")
		}
	} else {
		raw, err := c.st.Block(h.Height)
		if err != nil {
			return err
		}
		if raw == nil {
			return fmt.Errorf("缺少链头区块 %d", h.Height)
		}
		b, err := types.DecodeBlock(raw)
		if err != nil {
			return err
		}
		if b.Header.ID() != h.BlockID || b.Header.StateRoot != h.StateRoot {
			return errors.New("链头记录与链头区块不符")
		}
	}
	if !h.StateRoot.IsZero() {
		node, err := c.st.GetNode(h.StateRoot)
		if err != nil {
			return err
		}
		if node == nil {
			return errors.New("链头状态根对应的节点缺失")
		}
	}
	return nil
}

// Genesis 返回创世配置。
func (c *Chain) Genesis() *types.Genesis { return c.gen }

// GenesisHash 返回创世哈希。
func (c *Chain) GenesisHash() codec.Hash { return c.genHash }

// Executor 返回交易执行器。
func (c *Chain) Executor() *state.Executor { return c.exec }

// Pool 返回交易池。
func (c *Chain) Pool() *mempool.Pool { return c.pool }

// Head 返回当前链头。
func (c *Chain) Head() store.Head {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.head
}

// View 返回链头的状态。
func (c *Chain) View() *state.View {
	return state.NewView(c.st, c.Head().StateRoot)
}

// StateRootAt 返回指定高度提交后的状态根。高度 0 是创世状态。
func (c *Chain) StateRootAt(height uint64) (codec.Hash, error) {
	if height == 0 {
		return c.genRoot, nil
	}
	b, err := c.BlockAt(height)
	if err != nil {
		return codec.Hash{}, err
	}
	return b.Header.StateRoot, nil
}

// SubmitTx 解码一笔交易并放入交易池，返回交易 ID。
func (c *Chain) SubmitTx(raw []byte) (codec.Hash, error) {
	if uint64(len(raw)) > c.gen.Params.MaxTxBytes {
		return codec.Hash{}, state.ErrTxTooLarge
	}
	tx, err := types.DecodeTx(raw)
	if err != nil {
		return codec.Hash{}, err
	}
	if err := c.pool.Add(tx); err != nil {
		return codec.Hash{}, err
	}
	return tx.ID(), nil
}

// BuildBlock 在链头之上组一个新区块。交易从交易池按优先级取，
// 逐笔在临时状态上试执行，区块只按字节数限制。
func (c *Chain) BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()

	head := c.Head()
	o := state.NewOverlay(state.NewView(c.st, head.StateRoot))
	txs := c.pool.Select(c.gen.Params.MaxBlockBytes, func(tx *types.Tx) error {
		return c.exec.Apply(o, tx)
	})
	if err := c.exec.Finalize(o, proposer); err != nil {
		return nil, err
	}
	res, err := o.Commit()
	if err != nil {
		return nil, err
	}

	raws := make([][]byte, len(txs))
	for i, tx := range txs {
		raws[i] = tx.Raw()
	}
	// 时间戳只要求严格递增，不参与任何协议规则。
	timeMs := nowMs
	if timeMs <= head.TimeMs {
		timeMs = head.TimeMs + 1
	}
	b := &types.Block{
		Header: types.Header{
			Version:            types.BlockVersion,
			ChainID:            c.gen.ChainID,
			Height:             head.Height + 1,
			TimeMs:             timeMs,
			PrevHash:           head.BlockID,
			TxRoot:             types.TxRoot(raws),
			StateRoot:          res.StateRoot,
			ValidatorsHash:     c.valHash,
			NextValidatorsHash: c.valHash,
			LastCommitHash:     types.CommitHash(nil),
			Proposer:           proposer,
		},
		Txs: raws,
	}
	c.built = &builtBlock{id: b.Header.ID(), txs: txs, res: res}
	return b, nil
}

// ValidateBlock 独立检查一个区块能否接在当前链头之后：
// 区块头各字段、字节限额、交易根，然后重放全部交易并比对状态根。
func (c *Chain) ValidateBlock(b *types.Block) ([]*types.Tx, *state.Result, error) {
	head := c.Head()
	h := &b.Header
	switch {
	case h.Version != types.BlockVersion:
		return nil, nil, fmt.Errorf("不支持的区块版本 %d", h.Version)
	case h.ChainID != c.gen.ChainID:
		return nil, nil, state.ErrChainID
	case h.Height != head.Height+1:
		return nil, nil, fmt.Errorf("高度应为 %d，实际 %d", head.Height+1, h.Height)
	case h.PrevHash != head.BlockID:
		return nil, nil, errors.New("前块哈希与链头不符")
	case h.TimeMs <= head.TimeMs:
		return nil, nil, errors.New("时间戳没有递增")
	case h.ValidatorsHash != c.valHash || h.NextValidatorsHash != c.valHash:
		return nil, nil, errors.New("验证者集合哈希不符")
	case h.LastCommitHash != types.CommitHash(b.LastCommit):
		return nil, nil, errors.New("提交证书哈希不符")
	}
	if !c.isValidator(h.Proposer) {
		return nil, nil, errors.New("提议者不在验证者集合中")
	}
	if b.TxBytes() > c.gen.Params.MaxBlockBytes {
		return nil, nil, errors.New("区块超过字节上限")
	}
	if types.TxRoot(b.Txs) != h.TxRoot {
		return nil, nil, errors.New("交易根不符")
	}
	txs := make([]*types.Tx, len(b.Txs))
	for i, raw := range b.Txs {
		tx, err := types.DecodeTx(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("第 %d 笔交易无法解码: %w", i, err)
		}
		txs[i] = tx
	}
	res, err := c.exec.ExecuteBlock(state.NewView(c.st, head.StateRoot), h.Proposer, txs)
	if err != nil {
		return nil, nil, err
	}
	if res.StateRoot != h.StateRoot {
		return nil, nil, errors.New("状态根不符")
	}
	return txs, res, nil
}

func (c *Chain) isValidator(addr types.Address) bool {
	for _, v := range c.gen.Validators {
		if v.Operator == addr {
			return true
		}
	}
	return false
}

// CommitBlock 把区块接到链头并落盘。区块如果不是本节点刚组出的，先完整校验。
// 区块、交易索引、状态树节点、新登记的公钥、仓单索引和链头记录在同一个批次里
// 同步写入。
func (c *Chain) CommitBlock(b *types.Block) error {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()

	id := b.Header.ID()
	head := c.Head()
	var txs []*types.Tx
	var res *state.Result
	// 区块 ID 只覆盖区块头。复用执行结果之前必须确认区块体确实是区块头
	// 承诺的那一份，否则换掉交易的区块会借着相同的 ID 混进来。
	if c.built != nil && c.built.id == id &&
		b.Header.Height == head.Height+1 && b.Header.PrevHash == head.BlockID &&
		types.TxRoot(b.Txs) == b.Header.TxRoot &&
		types.CommitHash(b.LastCommit) == b.Header.LastCommitHash {
		txs, res = c.built.txs, c.built.res
	} else {
		var err error
		txs, res, err = c.ValidateBlock(b)
		if err != nil {
			return fmt.Errorf("区块 %d 无效: %w", b.Header.Height, err)
		}
	}
	c.built = nil

	batch := c.st.NewBatch()
	batch.PutBlock(b.Header.Height, id, b.Encode())
	for i, tx := range txs {
		batch.PutTxLocation(tx.ID(), store.TxLocation{Height: b.Header.Height, Index: uint32(i)})
	}
	for h, raw := range res.Nodes {
		batch.PutNode(h, raw)
	}
	for addr, k := range res.NewKeys {
		batch.PutAccountKeys(addr, k)
	}
	// 仓单索引按变动发生的顺序写。同一张仓单在一个块里转手多次时，
	// 批次里靠后的写入覆盖靠前的，最后留下的就是最终持有人。
	for _, ev := range res.AssetEvents {
		batch.PutAssetStep(ev.ID, ev.Version, ev.TxID)
		switch ev.Kind {
		case state.AssetIssued:
			batch.PutHolding(ev.To, ev.ID)
		case state.AssetTransferred:
			batch.DeleteHolding(ev.From, ev.ID)
			batch.PutHolding(ev.To, ev.ID)
		}
	}
	newHead := store.Head{Height: b.Header.Height, BlockID: id, StateRoot: res.StateRoot, TimeMs: b.Header.TimeMs}
	batch.SetHead(newHead)

	c.indexMu.Lock()
	if err := batch.Commit(); err != nil {
		c.indexMu.Unlock()
		return err
	}
	c.mu.Lock()
	c.head = newHead
	c.mu.Unlock()
	c.indexMu.Unlock()

	c.pool.Committed(txs)
	return nil
}

// BlockAt 返回指定高度的区块。
func (c *Chain) BlockAt(height uint64) (*types.Block, error) {
	raw, err := c.st.Block(height)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, ErrNotFound
	}
	return types.DecodeBlock(raw)
}

// BlockByID 按区块 ID 查区块。
func (c *Chain) BlockByID(id codec.Hash) (*types.Block, error) {
	height, ok, err := c.st.BlockHeight(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	return c.BlockAt(height)
}

// TxInfo 是一笔交易的查询结果。
type TxInfo struct {
	Tx *types.Tx
	// Confirmed 为 false 表示交易还在交易池里，后面的字段无意义。
	Confirmed bool
	Height    uint64
	Index     uint32
	BlockID   codec.Hash
	// Total 是所在区块的交易笔数，Proof 是到区块交易根的包含证明。
	Total int
	Proof []codec.Hash
}

// Tx 按交易 ID 查交易，先查已确认的，再查交易池。
func (c *Chain) Tx(id codec.Hash) (*TxInfo, error) {
	loc, ok, err := c.st.TxLocation(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		if tx := c.pool.Get(id); tx != nil {
			return &TxInfo{Tx: tx}, nil
		}
		return nil, ErrNotFound
	}
	b, err := c.BlockAt(loc.Height)
	if err != nil {
		return nil, err
	}
	if int(loc.Index) >= len(b.Txs) {
		return nil, errors.New("交易索引与区块不符")
	}
	tx, err := types.DecodeTx(b.Txs[loc.Index])
	if err != nil {
		return nil, err
	}
	proof, err := types.TxProof(b.Txs, int(loc.Index))
	if err != nil {
		return nil, err
	}
	return &TxInfo{
		Tx: tx, Confirmed: true, Height: loc.Height, Index: loc.Index,
		BlockID: b.Header.ID(), Total: len(b.Txs), Proof: proof,
	}, nil
}

// StateProof 是状态树里一条记录在某个高度的证明。
type StateProof struct {
	Height    uint64
	StateRoot codec.Hash
	// Value 是记录的规范编码，记录不存在时为空。
	Value []byte
	Proof *smt.Proof
}

// ViewAt 返回指定高度提交后的状态。高度超过链头时返回 ErrNotFound。
func (c *Chain) ViewAt(height uint64) (*state.View, error) {
	if height > c.Head().Height {
		return nil, ErrNotFound
	}
	root, err := c.StateRootAt(height)
	if err != nil {
		return nil, err
	}
	return state.NewView(c.st, root), nil
}

func (c *Chain) prove(path codec.Hash, height uint64) (*StateProof, error) {
	v, err := c.ViewAt(height)
	if err != nil {
		return nil, err
	}
	value, proof, err := v.Prove(path)
	if err != nil {
		return nil, err
	}
	return &StateProof{Height: height, StateRoot: v.Root(), Value: value, Proof: proof}, nil
}

// ProveAccount 生成账户在指定高度的状态证明。
func (c *Chain) ProveAccount(addr types.Address, height uint64) (*StateProof, error) {
	return c.prove(state.AccountPath(addr), height)
}

// ProveAsset 生成仓单在指定高度的状态证明。
func (c *Chain) ProveAsset(id codec.Hash, height uint64) (*StateProof, error) {
	return c.prove(state.AssetPath(id), height)
}

// AssetAt 返回仓单在指定高度的记录，不存在时返回 ErrNotFound。
func (c *Chain) AssetAt(id codec.Hash, height uint64) (*types.Asset, error) {
	v, err := c.ViewAt(height)
	if err != nil {
		return nil, err
	}
	a, err := v.Asset(id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrNotFound
	}
	return a, nil
}

// AssetHistory 返回仓单从版本 from 起的历史交易，按版本升序，最多 limit 步。
// 版本 0 对应签发，之后每一步对应一次转移或核销。
func (c *Chain) AssetHistory(id codec.Hash, from uint64, limit int) ([]store.AssetStep, error) {
	return c.st.AssetHistory(id, from, limit)
}

// Holdings 返回账户在链头持有的仓单（含已核销的），最多 limit 个，
// 以及这份结果对应的链头。
func (c *Chain) Holdings(holder types.Address, limit int) ([]codec.Hash, store.Head, error) {
	c.indexMu.RLock()
	defer c.indexMu.RUnlock()
	ids, err := c.st.Holdings(holder, limit)
	return ids, c.Head(), err
}

// ReplayReport 是一次重放的结果。
type ReplayReport struct {
	Blocks    uint64
	Txs       uint64
	BlockID   codec.Hash
	StateRoot codec.Hash
}

// Replay 把 src 里的区块从第 1 块起逐块在 dst 上重新校验并提交。
// dst 必须是同一创世配置下的空链。每一块都会重新验签、重新执行并比对状态根，
// 任何不一致都会让重放在该高度失败。
func Replay(src *store.Store, dst *Chain, progress func(height uint64)) (*ReplayReport, error) {
	srcHead, ok, err := src.Head()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("源数据目录为空")
	}
	if dst.Head().Height != 0 {
		return nil, errors.New("目标链必须是空链")
	}
	rep := &ReplayReport{}
	for h := uint64(1); h <= srcHead.Height; h++ {
		raw, err := src.Block(h)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return nil, fmt.Errorf("源数据缺少区块 %d", h)
		}
		b, err := types.DecodeBlock(raw)
		if err != nil {
			return nil, fmt.Errorf("区块 %d 无法解码: %w", h, err)
		}
		if err := dst.CommitBlock(b); err != nil {
			return nil, err
		}
		rep.Blocks++
		rep.Txs += uint64(len(b.Txs))
		if progress != nil {
			progress(h)
		}
	}
	got := dst.Head()
	if got.Height != srcHead.Height || got.BlockID != srcHead.BlockID || got.StateRoot != srcHead.StateRoot {
		return nil, errors.New("重放后的链头与源链头不符")
	}
	rep.BlockID, rep.StateRoot = got.BlockID, got.StateRoot
	return rep, nil
}
