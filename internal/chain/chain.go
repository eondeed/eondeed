// Package chain 把存储、状态机和交易池接成一条链：
// 初始化创世、组块、校验区块、原子提交、查询。
package chain

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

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
	vals    *types.ValidatorSet
	valHash codec.Hash
	exec    *state.Executor
	pool    *mempool.Pool

	mu   sync.RWMutex // 保护 head
	head store.Head

	// indexMu 让“持有索引”和链头一起变化。索引只有最新的一份，不像状态树
	// 那样按高度可读，所以读索引时要同时知道它对应哪个链头。
	indexMu sync.RWMutex

	// clock 返回当前时刻（毫秒），测试里会换掉。
	clock func() int64

	commitMu sync.Mutex // 串行化组块、校验和提交
	// cands 记住在当前链头之上组出或校验过的候选区块的执行结果，提交时不必
	// 再执行一遍。一个高度可能有多个候选（共识换轮时），提交后清空。
	cands map[codec.Hash]*candidate
}

// candidate 是一个候选区块的执行结果。
type candidate struct {
	txs []*types.Tx
	res *state.Result
}

// maxCandidates 限制同时记住的候选区块个数。
const maxCandidates = 8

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
		vals:    types.NewValidatorSet(gen.Validators),
		valHash: types.ValidatorSetHash(gen.Validators),
		cands:   map[codec.Hash]*candidate{},
		exec:    state.NewExecutor(gen.ChainID, gen.Params, state.NewSigCache(cfg.SigCacheSize)),
		clock:   func() int64 { return time.Now().UnixMilli() },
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

// Validators 返回验证者集合。目前集合在创世时固定。
func (c *Chain) Validators() *types.ValidatorSet { return c.vals }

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

// Snapshot 返回链头和它的状态。两者取自同一时刻：分别调用 Head 和 View
// 的话，中间可能提交了一个区块，高度和状态就对不上了。
func (c *Chain) Snapshot() (store.Head, *state.View) {
	head := c.Head()
	return head, state.NewView(c.st, head.StateRoot)
}

// DroppedError 表示一笔交易曾在这个节点的交易池里，后来被移出，没有上链。
// 它满足 errors.Is(err, ErrNotFound)。
type DroppedError struct {
	Kind   mempool.DropKind
	Reason string
	// Final 为 true 表示这笔交易在哪个节点上都不会再上链：它的序号已被别的交易
	// 用掉，或者它要操作的仓单已经变了。
	Final bool
}

func (e *DroppedError) Error() string {
	return "交易曾进入交易池，后来被移出，没有上链：" + e.Reason
}

// Is 让 errors.Is(err, ErrNotFound) 成立。
func (e *DroppedError) Is(target error) bool { return target == ErrNotFound }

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
// 交易能解码但没有进入交易池时，交易 ID 仍然返回，调用方可以据此查它的状态。
func (c *Chain) SubmitTx(raw []byte) (codec.Hash, error) {
	if uint64(len(raw)) > c.gen.Params.MaxTxBytes {
		return codec.Hash{}, state.ErrTxTooLarge
	}
	tx, err := types.DecodeTx(raw)
	if err != nil {
		return codec.Hash{}, err
	}
	if err := c.pool.Add(tx); err != nil {
		return tx.ID(), err
	}
	return tx.ID(), nil
}

// BuildBlock 在链头之上组一个新区块。交易从交易池按优先级取，
// 逐笔在临时状态上试执行，区块只按字节数限制。区块携带链头区块的提交证书。
func (c *Chain) BuildBlock(proposer types.Address, nowMs int64) (*types.Block, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()

	head := c.Head()
	// 这里组出来的区块会记在缓存里，CheckBlock 遇到它不再重新校验。
	// 所以独立校验会查的区块头条件，这里要先查。
	if _, ok := c.vals.Get(proposer); !ok {
		return nil, errors.New("提议者不在验证者集合中")
	}
	if head.TimeMs == math.MaxInt64 {
		return nil, errors.New("链头的时间戳已经是 64 位整数的上限，无法再组出时间戳更大的区块")
	}
	var lastCommit []byte
	if head.Height > 0 {
		var err error
		if lastCommit, err = c.st.Commit(head.Height); err != nil {
			return nil, err
		}
		if lastCommit == nil {
			return nil, fmt.Errorf("缺少高度 %d 的提交证书", head.Height)
		}
	}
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
			LastCommitHash:     types.CommitHash(lastCommit),
			Proposer:           proposer,
		},
		Txs:        raws,
		LastCommit: lastCommit,
	}
	c.remember(b.Header.ID(), &candidate{txs: txs, res: res})
	return b, nil
}

func (c *Chain) remember(id codec.Hash, cand *candidate) {
	if len(c.cands) >= maxCandidates {
		for k := range c.cands {
			delete(c.cands, k)
			break
		}
	}
	c.cands[id] = cand
}

// CheckBlock 校验一个候选区块能否接在当前链头之后，并记住执行结果。
// 共识在给区块投票之前调用它。
func (c *Chain) CheckBlock(b *types.Block) error {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	_, err := c.candidateFor(b)
	return err
}

// candidateFor 返回区块的执行结果，没有记住的就现在校验。
// 调用方持有 commitMu。
func (c *Chain) candidateFor(b *types.Block) (*candidate, error) {
	id := b.Header.ID()
	head := c.Head()
	// 区块 ID 只覆盖区块头。复用执行结果之前必须确认区块体确实是区块头
	// 承诺的那一份，否则换掉交易的区块会借着相同的 ID 混进来。
	if cand, ok := c.cands[id]; ok &&
		b.Header.Height == head.Height+1 && b.Header.PrevHash == head.BlockID &&
		types.TxRoot(b.Txs) == b.Header.TxRoot &&
		types.CommitHash(b.LastCommit) == b.Header.LastCommitHash {
		return cand, nil
	}
	txs, res, err := c.validateBlock(b)
	if err != nil {
		return nil, err
	}
	cand := &candidate{txs: txs, res: res}
	c.remember(id, cand)
	return cand, nil
}

// ValidateBlock 独立检查一个区块能否接在当前链头之后：区块头各字段、
// 上一块的提交证书、字节限额、交易根，然后重放全部交易并比对状态根。
func (c *Chain) ValidateBlock(b *types.Block) ([]*types.Tx, *state.Result, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	return c.validateBlock(b)
}

func (c *Chain) validateBlock(b *types.Block) ([]*types.Tx, *state.Result, error) {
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
	if _, ok := c.vals.Get(h.Proposer); !ok {
		return nil, nil, errors.New("提议者不在验证者集合中")
	}
	// 第 1 块之前没有区块，证书必须为空。之后的每一块都必须带着上一块的
	// 提交证书：它证明上一块确实得到了超过三分之二投票权的预提交。
	if h.Height == 1 {
		if len(b.LastCommit) != 0 {
			return nil, nil, errors.New("第 1 块不应携带提交证书")
		}
	} else {
		lc, err := types.DecodeCommit(b.LastCommit)
		if err != nil {
			return nil, nil, err
		}
		if err := c.vals.VerifyCommit(c.gen.ChainID, lc, head.Height, head.BlockID); err != nil {
			return nil, nil, fmt.Errorf("上一块的提交证书无效: %w", err)
		}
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

// CommitBlock 把区块接到链头并落盘。commit 是这个区块自己的提交证书。
// 区块如果没有在本节点组出或校验过，先完整校验。
//
// 区块、提交证书、交易索引、状态树节点、新登记的公钥、仓单索引和链头记录
// 在同一个批次里同步写入，同时清掉这个高度的共识签名记录。
func (c *Chain) CommitBlock(b *types.Block, commit *types.Commit) error {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()

	id := b.Header.ID()
	if commit == nil {
		return fmt.Errorf("区块 %d 没有提交证书", b.Header.Height)
	}
	if err := c.vals.VerifyCommit(c.gen.ChainID, commit, b.Header.Height, id); err != nil {
		return fmt.Errorf("区块 %d 的提交证书无效: %w", b.Header.Height, err)
	}
	cand, err := c.candidateFor(b)
	if err != nil {
		return fmt.Errorf("区块 %d 无效: %w", b.Header.Height, err)
	}
	txs, res := cand.txs, cand.res
	c.cands = map[codec.Hash]*candidate{}

	batch := c.st.NewBatch()
	batch.PutBlock(b.Header.Height, id, b.Encode())
	batch.PutCommit(b.Header.Height, commit.Encode())
	batch.DeleteJournalThrough(b.Header.Height)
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

	// 交易池据此判断哪些交易“本可以进这个区块却没有进”。追块时取回的旧区块不算：
	// 它是在本节点有机会把交易传出去之前组出来的，一口气取回上百个的话，会把
	// 重新广播的间隔白白推到最长。
	room := c.gen.Params.MaxBlockBytes - b.TxBytes()
	if c.clock()-b.Header.TimeMs > staleBlockMs {
		room = 0
	}
	c.pool.Committed(txs, room)
	return nil
}

// staleBlockMs 是区块时间戳比本机时钟落后多少就算旧区块（毫秒）。
const staleBlockMs = 30_000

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

// CommitAt 返回指定高度区块的提交证书。
func (c *Chain) CommitAt(height uint64) (*types.Commit, error) {
	raw, err := c.st.Commit(height)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, ErrNotFound
	}
	return types.DecodeCommit(raw)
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
		// 查索引和查交易池之间，这笔交易可能正好上了链、从池里移走了。
		// 提交区块时先写索引、后清交易池，所以再查一次索引就不会漏。
		if loc, ok, err = c.st.TxLocation(id); err != nil {
			return nil, err
		}
	}
	if !ok {
		d, was := c.pool.Dropped(id)
		if !was {
			return nil, ErrNotFound
		}
		// 移出记录对照的是此刻已确认的序号。这笔交易自己在别的节点打包、刚刚上了链
		// 的话，它的序号同样已经用掉，记录会说“被另一笔交易用掉”。索引是先于链头
		// 写的，所以看过记录之后再查一次索引，就不会把已确认的交易说成不会上链。
		if loc, ok, err = c.st.TxLocation(id); err != nil {
			return nil, err
		}
		if !ok {
			return nil, &DroppedError{Kind: d.Kind, Reason: d.Reason, Final: d.Final()}
		}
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
func (c *Chain) Holdings(holder types.Address, after *codec.Hash, limit int) ([]codec.Hash, store.Head, error) {
	c.indexMu.RLock()
	defer c.indexMu.RUnlock()
	ids, err := c.st.Holdings(holder, after, limit)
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
// dst 必须是同一创世配置下的空链。每一块都会重新核对提交证书、重新验签、
// 重新执行并比对状态根，任何不一致都会让重放在该高度失败。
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
		rawCommit, err := src.Commit(h)
		if err != nil {
			return nil, err
		}
		if rawCommit == nil {
			return nil, fmt.Errorf("源数据缺少区块 %d 的提交证书", h)
		}
		commit, err := types.DecodeCommit(rawCommit)
		if err != nil {
			return nil, fmt.Errorf("区块 %d: %w", h, err)
		}
		if err := dst.CommitBlock(b, commit); err != nil {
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
