// Package scan 是区块浏览器的后端：跟随一个节点，在内存里建索引，
// 再以 HTTP 接口提供给前端。
//
// 节点本身只按 ID 和高度存取，没有“某个地址的全部交易”“全部仓单”这类索引。
// 把这些索引加进节点会改变它的磁盘占用，而磁盘占用是实验要测的量，所以索引
// 放在这个独立的进程里，节点一行不改。
//
// 索引只在内存里，启动时从第 1 块重新同步。演示链和实验链都很短，这样最省事。
package scan

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// U64 是输出成十进制字符串的 uint64。金额可能超过 JavaScript 能精确表示的
// 2^53，所以不以数字输出。
type U64 uint64

// MarshalJSON 输出带引号的十进制数。
func (u U64) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, strconv.FormatUint(uint64(u), 10)), nil
}

// UnmarshalJSON 接受带引号的十进制数，也接受节点接口里那种不带引号的数字。
func (u *U64) UnmarshalJSON(raw []byte) error {
	s := string(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return fmt.Errorf("金额 %s 不是非负整数", raw)
	}
	*u = U64(v)
	return nil
}

// ErrChainChanged 表示节点上的链与索引接不上：链被重置过。
var ErrChainChanged = errors.New("节点上的链与已有索引接不上")

// BlockRow 是区块列表里的一行。
type BlockRow struct {
	Height          uint64        `json:"height"`
	ID              codec.Hash    `json:"id"`
	TimeMs          int64         `json:"time_ms"`
	Proposer        types.Address `json:"proposer"`
	TxCount         int           `json:"tx_count"`
	TxBytes         uint64        `json:"tx_bytes"`
	BlockBytes      int           `json:"block_bytes"`
	LastCommitBytes int           `json:"last_commit_bytes"`
	// IntervalMs 是与上一块的时间差，第 1 块为 0。
	IntervalMs int64 `json:"interval_ms"`
	// 以下三项来自确认这个区块的提交证书。
	Round      uint32 `json:"round"`
	Signers    int    `json:"signers"`
	Power      uint64 `json:"power"`
	TotalPower uint64 `json:"total_power"`
	// SingleTxs 和 DualTxs 是块内带一个签名和带两个签名的交易笔数。
	SingleTxs int `json:"single_txs"`
	DualTxs   int `json:"dual_txs"`
	// SigBytes 是块内各算法的签名字节数。
	SigBytes map[string]uint64 `json:"sig_bytes"`
}

// TxRow 是交易列表里的一行。
type TxRow struct {
	// Seq 是交易在链上的序号，从 0 起，用作翻页游标。
	Seq     int           `json:"seq"`
	ID      codec.Hash    `json:"txid"`
	Type    string        `json:"type"`
	Sender  types.Address `json:"sender"`
	Nonce   uint64        `json:"nonce"`
	Fee     U64           `json:"fee"`
	Size    int           `json:"size"`
	SigAlgs []string      `json:"sig_algs"`
	Height  uint64        `json:"height"`
	Index   uint32        `json:"index"`
	TimeMs  int64         `json:"time_ms"`
	// To 是对方地址：PAY 的收款方、ISSUE 的持有人、TRANSFER 的受让人。
	To *types.Address `json:"to,omitempty"`
	// Amount 只有 PAY 有。
	Amount *U64 `json:"amount,omitempty"`
	// AssetID 只有仓单交易有。
	AssetID    *codec.Hash `json:"asset_id,omitempty"`
	Simulation bool        `json:"simulation,omitempty"`
}

// AssetStep 是仓单流转路线上的一步。
type AssetStep struct {
	Simulation bool `json:"simulation,omitempty"`
	// Version 是这一步之后的资产版本号，0 是签发。
	Version uint64        `json:"version"`
	TxID    codec.Hash    `json:"txid"`
	Type    string        `json:"type"`
	From    types.Address `json:"from"`
	// To 是这一步之后的持有人。核销没有新的持有人。
	To      *types.Address `json:"to,omitempty"`
	SigAlgs []string       `json:"sig_algs"`
	Size    int            `json:"size"`
	Fee     U64            `json:"fee"`
	Height  uint64         `json:"height"`
	TimeMs  int64          `json:"time_ms"`
}

// AssetRow 是一张仓单在索引里的记录。
type AssetRow struct {
	Simulation bool `json:"simulation,omitempty"`
	// Seq 是签发的先后序号，用作翻页游标。
	Seq           int           `json:"seq"`
	ID            codec.Hash    `json:"id"`
	Issuer        types.Address `json:"issuer"`
	Holder        types.Address `json:"holder"`
	Commitment    codec.Hash    `json:"commitment"`
	RetentionDays uint32        `json:"retention_days"`
	Tier          string        `json:"tier"`
	RequiredSigs  []string      `json:"required_sigs"`
	Status        string        `json:"status"`
	Version       uint64        `json:"version"`
	IssuedHeight  uint64        `json:"issued_height"`
	IssuedTimeMs  int64         `json:"issued_time_ms"`
	UpdatedHeight uint64        `json:"updated_height"`
	UpdatedTimeMs int64         `json:"updated_time_ms"`
	Steps         []AssetStep   `json:"steps,omitempty"`
}

// 仓单状态名，与 rpc.Asset 一致。
const (
	StatusActive   = "active"
	StatusRedeemed = "redeemed"
)

// ValidatorStat 是一个验证者的出块和签名统计。
type ValidatorStat struct {
	Proposed uint64 `json:"proposed"`
	Signed   uint64 `json:"signed"`
}

// Totals 是全链累计。
type Totals struct {
	Txs            int               `json:"txs"`
	TxBytes        uint64            `json:"tx_bytes"`
	ByType         map[string]int    `json:"by_type"`
	BytesByType    map[string]uint64 `json:"bytes_by_type"`
	SingleTxs      int               `json:"single_txs"`
	DualTxs        int               `json:"dual_txs"`
	SingleBytes    uint64            `json:"single_bytes"`
	DualBytes      uint64            `json:"dual_bytes"`
	SigBytes       map[string]uint64 `json:"sig_bytes"`
	Fees           U64               `json:"fees"`
	Assets         int               `json:"assets"`
	AssetsActive   int               `json:"assets_active"`
	AssetsRedeemed int               `json:"assets_redeemed"`
	AssetsSingle   int               `json:"assets_single"`
	AssetsDual     int               `json:"assets_dual"`
	Addresses      int               `json:"addresses"`
}

// Index 是内存里的全部索引。
type Index struct {
	mu sync.RWMutex

	// chain 是当前索引对应的链。空值表示还没有同步过。
	genesis codec.Hash
	chainID string
	params  types.Params
	vals    []types.Validator
	// epoch 每次清空加一。前端据此知道链被重置过。
	epoch uint64

	blocks   []BlockRow // blocks[i] 是高度 i+1
	blockIDs map[codec.Hash]uint64
	lastID   codec.Hash
	lastTime int64

	txs    []TxRow
	txIDs  map[codec.Hash]int
	byAddr map[types.Address][]int // 地址 -> 相关交易的序号，升序

	assets   []*AssetRow // 按签发先后
	assetIDs map[codec.Hash]*AssetRow

	valStats map[types.Address]*ValidatorStat
	totals   Totals
}

// NewIndex 返回一个空索引。
func NewIndex() *Index {
	x := &Index{}
	x.clear()
	return x
}

func (x *Index) clear() {
	x.blocks = nil
	x.blockIDs = map[codec.Hash]uint64{}
	x.lastID = codec.Hash{}
	x.lastTime = 0
	x.txs = nil
	x.txIDs = map[codec.Hash]int{}
	x.byAddr = map[types.Address][]int{}
	x.assets = nil
	x.assetIDs = map[codec.Hash]*AssetRow{}
	x.valStats = map[types.Address]*ValidatorStat{}
	x.totals = Totals{
		ByType:      map[string]int{},
		BytesByType: map[string]uint64{},
		SigBytes:    map[string]uint64{},
	}
}

// Reset 清空索引并换到一条新的链上。
func (x *Index) Reset(chainID string, genesis codec.Hash, params types.Params, vals []types.Validator) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.clear()
	x.chainID, x.genesis, x.params = chainID, genesis, params
	x.vals = append([]types.Validator(nil), vals...)
	x.epoch++
}

// Chain 返回索引对应的链。还没有同步过时 ok 为 false。
func (x *Index) Chain() (chainID string, genesis codec.Hash, epoch uint64, ok bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.chainID, x.genesis, x.epoch, x.epoch > 0
}

// Params 返回链参数和验证者集合。
func (x *Index) Params() (types.Params, []types.Validator) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.params, append([]types.Validator(nil), x.vals...)
}

// Height 返回已索引到的高度。
func (x *Index) Height() uint64 {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return uint64(len(x.blocks))
}

// Head 返回已索引到的高度和那一块的 ID。还没有区块时 ID 为零值。
func (x *Index) Head() (height uint64, id codec.Hash) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return uint64(len(x.blocks)), x.lastID
}

// Apply 把下一个区块加进索引。rb 是节点 block_get 带 raw 的结果。
// 区块必须正好接在已有索引之后，否则返回 ErrChainChanged。
func (x *Index) Apply(rb *rpc.Block) (BlockRow, error) {
	blk, err := types.DecodeBlock(rb.Raw)
	if err != nil {
		return BlockRow{}, fmt.Errorf("区块 %d 无法解码: %w", rb.Header.Height, err)
	}
	h := blk.Header
	if h.ID() != rb.ID {
		return BlockRow{}, fmt.Errorf("区块 %d 的原始字节与节点给出的 ID 不符", h.Height)
	}
	txs := make([]*types.Tx, len(blk.Txs))
	for i, raw := range blk.Txs {
		if txs[i], err = types.DecodeTx(raw); err != nil {
			return BlockRow{}, fmt.Errorf("区块 %d 的第 %d 笔交易无法解码: %w", h.Height, i, err)
		}
	}

	x.mu.Lock()
	defer x.mu.Unlock()
	if h.Height != uint64(len(x.blocks))+1 {
		return BlockRow{}, ErrChainChanged
	}
	if h.Height == 1 {
		if h.PrevHash != x.genesis {
			return BlockRow{}, ErrChainChanged
		}
	} else if h.PrevHash != x.lastID {
		return BlockRow{}, ErrChainChanged
	}

	row := BlockRow{
		Height: h.Height, ID: rb.ID, TimeMs: h.TimeMs, Proposer: h.Proposer,
		TxCount: len(txs), TxBytes: blk.TxBytes(),
		BlockBytes: len(rb.Raw), LastCommitBytes: len(blk.LastCommit),
		SigBytes: map[string]uint64{},
	}
	if x.lastTime > 0 {
		row.IntervalMs = h.TimeMs - x.lastTime
	}
	if c := rb.Commit; c != nil {
		row.Round, row.Signers, row.Power, row.TotalPower = c.Round, len(c.Signers), c.Power, c.TotalPower
		for _, v := range c.Signers {
			x.valStat(v).Signed++
		}
	}
	x.valStat(h.Proposer).Proposed++

	for i, tx := range txs {
		x.applyTx(&row, tx, uint32(i))
	}

	x.blocks = append(x.blocks, row)
	x.blockIDs[rb.ID] = h.Height
	x.lastID, x.lastTime = rb.ID, h.TimeMs
	x.totals.Addresses = len(x.byAddr)
	return row, nil
}

func (x *Index) valStat(a types.Address) *ValidatorStat {
	s := x.valStats[a]
	if s == nil {
		s = &ValidatorStat{}
		x.valStats[a] = s
	}
	return s
}

// applyTx 把一笔已确认的交易记进索引。调用方持有写锁。
func (x *Index) applyTx(blk *BlockRow, tx *types.Tx, index uint32) {
	seq := len(x.txs)
	typ := tx.Body.Type.String()
	row := TxRow{
		Seq: seq, ID: tx.ID(), Type: typ, Sender: tx.Body.Sender, Nonce: tx.Body.Nonce,
		Fee: U64(tx.Body.Fee), Size: tx.Size(),
		Height: blk.Height, Index: index, TimeMs: blk.TimeMs,
	}
	for _, s := range tx.Sigs {
		name := s.Alg.String()
		row.SigAlgs = append(row.SigAlgs, name)
		blk.SigBytes[name] += uint64(len(s.Sig))
		x.totals.SigBytes[name] += uint64(len(s.Sig))
	}

	related := []types.Address{tx.Body.Sender}
	addRelated := func(a types.Address) {
		if a != tx.Body.Sender {
			related = append(related, a)
		}
	}
	switch {
	case tx.Pay() != nil:
		p := tx.Pay()
		to, amt := p.To, U64(p.Amount)
		row.To, row.Amount = &to, &amt
		addRelated(to)
	case tx.Issue() != nil:
		p := tx.Issue()
		id, _ := tx.AssetID()
		holder := p.Holder
		row.To, row.AssetID = &holder, &id
		addRelated(holder)
		tier := types.TierFor(p.RetentionDays, x.params.DualSigMinDays)
		a := &AssetRow{
			Seq: len(x.assets), ID: id, Issuer: tx.Body.Sender, Holder: holder,
			Commitment: p.Commitment, RetentionDays: p.RetentionDays,
			Tier: tier.String(), Status: StatusActive,
			IssuedHeight: blk.Height, IssuedTimeMs: blk.TimeMs,
			UpdatedHeight: blk.Height, UpdatedTimeMs: blk.TimeMs,
		}
		for _, alg := range tier.Algs() {
			a.RequiredSigs = append(a.RequiredSigs, alg.String())
		}
		a.Steps = append(a.Steps, x.step(0, &row, &holder))
		x.assets = append(x.assets, a)
		x.assetIDs[id] = a
		x.totals.Assets++
		x.totals.AssetsActive++
		if tier == types.TierDual {
			x.totals.AssetsDual++
		} else {
			x.totals.AssetsSingle++
		}
	case tx.Transfer() != nil:
		p := tx.Transfer()
		id, to := p.AssetID, p.To
		row.To, row.AssetID = &to, &id
		addRelated(to)
		if a := x.assetIDs[id]; a != nil {
			a.Version++
			a.Holder = to
			a.UpdatedHeight, a.UpdatedTimeMs = blk.Height, blk.TimeMs
			a.Steps = append(a.Steps, x.step(a.Version, &row, &to))
		}
	case tx.Redeem() != nil:
		id := tx.Redeem().AssetID
		row.AssetID = &id
		if a := x.assetIDs[id]; a != nil {
			a.Version++
			a.Status = StatusRedeemed
			a.UpdatedHeight, a.UpdatedTimeMs = blk.Height, blk.TimeMs
			a.Steps = append(a.Steps, x.step(a.Version, &row, nil))
			x.totals.AssetsActive--
			x.totals.AssetsRedeemed++
		}
	}

	x.txs = append(x.txs, row)
	x.txIDs[row.ID] = seq
	for _, a := range related {
		x.byAddr[a] = append(x.byAddr[a], seq)
	}

	size := uint64(row.Size)
	x.totals.Txs++
	x.totals.TxBytes += size
	x.totals.ByType[typ]++
	x.totals.BytesByType[typ] += size
	x.totals.Fees += row.Fee
	if len(tx.Sigs) >= 2 {
		blk.DualTxs++
		x.totals.DualTxs++
		x.totals.DualBytes += size
	} else {
		blk.SingleTxs++
		x.totals.SingleTxs++
		x.totals.SingleBytes += size
	}
}

func (x *Index) step(version uint64, tx *TxRow, to *types.Address) AssetStep {
	return AssetStep{
		Version: version, TxID: tx.ID, Type: tx.Type, From: tx.Sender, To: to,
		SigAlgs: tx.SigAlgs, Size: tx.Size, Fee: tx.Fee, Height: tx.Height, TimeMs: tx.TimeMs,
	}
}

// ---------------------------------------------------------------------------
// 查询。返回的都是副本，调用方可以随意使用。

// Page 是翻页参数。Before 是上一页最后一项的游标，取比它更早的；为负表示从最新的开始，
// 为 0 时没有比它更早的，是空的一页。
type Page struct {
	Before int64
	Limit  int
}

// MaxPageSize 是一页最多返回的条数。
const MaxPageSize = 200

func (p Page) limit() int {
	if p.Limit <= 0 {
		return 25
	}
	if p.Limit > MaxPageSize {
		return MaxPageSize
	}
	return p.Limit
}

// Blocks 按高度从高到低返回一页区块。游标是高度。next 为 0 表示没有更早的了。
func (x *Index) Blocks(p Page) (rows []BlockRow, next uint64) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	top := uint64(len(x.blocks))
	if p.Before >= 0 {
		top = min(top, uint64(max(p.Before-1, 0)))
	}
	n := p.limit()
	rows = make([]BlockRow, 0, n)
	h := top
	for ; h >= 1 && len(rows) < n; h-- {
		rows = append(rows, x.blocks[h-1])
	}
	if h >= 1 {
		next = h + 1
	}
	return rows, next
}

// Block 返回一个高度的区块行。
func (x *Index) Block(height uint64) (BlockRow, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if height == 0 || height > uint64(len(x.blocks)) {
		return BlockRow{}, false
	}
	return x.blocks[height-1], true
}

// BlockHeight 按区块 ID 查高度。
func (x *Index) BlockHeight(id codec.Hash) (uint64, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	h, ok := x.blockIDs[id]
	return h, ok
}

// BlockTxs 返回一个区块里的全部交易，按块内顺序。
func (x *Index) BlockTxs(height uint64) []TxRow {
	x.mu.RLock()
	defer x.mu.RUnlock()
	// 交易按链上顺序存放，同一块的交易是连续的一段。二分找到这一段的起点。
	lo, hi := 0, len(x.txs)
	for lo < hi {
		mid := (lo + hi) / 2
		if x.txs[mid].Height < height {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	var out []TxRow
	for i := lo; i < len(x.txs) && x.txs[i].Height == height; i++ {
		out = append(out, x.txs[i])
	}
	return out
}

// TxFilter 筛选交易。零值表示不筛。
type TxFilter struct {
	Type string
	Addr *types.Address
}

// Txs 按从新到旧返回一页交易。游标是交易序号。next 为负表示没有更早的了。
func (x *Index) Txs(f TxFilter, p Page) (rows []TxRow, next int64) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	n := p.limit()
	rows = make([]TxRow, 0, n)
	next = -1
	match := func(t *TxRow) bool { return f.Type == "" || t.Type == f.Type }

	if f.Addr != nil {
		seqs := x.byAddr[*f.Addr]
		i := len(seqs) - 1
		if p.Before >= 0 {
			// 找到序号小于 Before 的最后一项。
			lo, hi := 0, len(seqs)
			for lo < hi {
				mid := (lo + hi) / 2
				if int64(seqs[mid]) < p.Before {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			i = lo - 1
		}
		for ; i >= 0; i-- {
			t := &x.txs[seqs[i]]
			if !match(t) {
				continue
			}
			if len(rows) == n {
				next = int64(rows[n-1].Seq)
				break
			}
			rows = append(rows, *t)
		}
		return rows, next
	}

	i := len(x.txs) - 1
	if p.Before >= 0 && p.Before-1 < int64(i) {
		i = int(p.Before - 1)
	}
	for ; i >= 0; i-- {
		t := &x.txs[i]
		if !match(t) {
			continue
		}
		if len(rows) == n {
			next = int64(rows[n-1].Seq)
			break
		}
		rows = append(rows, *t)
	}
	return rows, next
}

// Tx 按 ID 查一笔已确认的交易。
func (x *Index) Tx(id codec.Hash) (TxRow, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	seq, ok := x.txIDs[id]
	if !ok {
		return TxRow{}, false
	}
	return x.txs[seq], true
}

// AccountAt 返回一个地址在高度 height 时的三个数：相关的交易笔数、名下有效的仓单数、
// 签发过的仓单数。三个数取自同一时刻的索引；索引已经超过 height 时只算到 height
// 为止，还没到 height 时有多少算多少。block 是同一时刻索引里 height 那个区块的 ID，
// 索引还没到 height 时为零。
//
// 地址页上的余额和序号来自节点，这三个数来自索引。节点说明了它读的是哪个高度，
// 这里就按那个高度算；调用方再核对节点在那个高度上的区块也是 block，两部分才是
// 同一条链、同一个时刻的。
func (x *Index) AccountAt(addr types.Address, height uint64) (txs, held, issued int, block codec.Hash) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	block = x.blockID(height)
	// 交易按链上顺序存放，一个地址的交易序号也就按高度排好了。
	seqs := x.byAddr[addr]
	txs = sort.Search(len(seqs), func(i int) bool { return x.txs[seqs[i]].Height > height })
	for _, a := range x.assets {
		if a.IssuedHeight > height {
			break // 仓单按签发先后存放，后面的更晚。
		}
		if a.Issuer == addr {
			issued++
		}
		holder, active := a.Holder, a.Status == StatusActive
		if a.UpdatedHeight > height {
			holder, active = holderAt(a.Steps, height)
		}
		if active && holder == addr {
			held++
		}
	}
	return txs, held, issued, block
}

// blockID 返回一个高度的区块 ID，索引里没有时返回零。调用方持有锁。
func (x *Index) blockID(height uint64) codec.Hash {
	if height == 0 || height > uint64(len(x.blocks)) {
		return codec.Hash{}
	}
	return x.blocks[height-1].ID
}

// stepsUpTo 返回流转路线上高度不超过 height 的那一段。路线按高度从低到高。
func stepsUpTo(steps []AssetStep, height uint64) []AssetStep {
	n := sort.Search(len(steps), func(i int) bool { return steps[i].Height > height })
	return steps[:n]
}

// holderAt 沿着流转路线走到高度 height，返回那时的持有人和仓单是否还有效。
func holderAt(steps []AssetStep, height uint64) (holder types.Address, active bool) {
	active = true
	for _, st := range stepsUpTo(steps, height) {
		if st.To != nil {
			holder = *st.To
		}
		if st.Type == types.TxRedeem.String() {
			active = false
		}
	}
	return holder, active
}

// AssetFilter 筛选仓单。零值表示不筛。
type AssetFilter struct {
	Status string
	Tier   string
	Issuer *types.Address
	Holder *types.Address
}

func (f *AssetFilter) match(a *AssetRow) bool {
	return (f.Status == "" || a.Status == f.Status) &&
		(f.Tier == "" || a.Tier == f.Tier) &&
		(f.Issuer == nil || a.Issuer == *f.Issuer) &&
		(f.Holder == nil || a.Holder == *f.Holder)
}

// Assets 按签发从新到旧返回一页仓单，不带流转路线。total 是符合条件的总数。
func (x *Index) Assets(f AssetFilter, p Page) (rows []AssetRow, next int64, total int) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	n := p.limit()
	rows = make([]AssetRow, 0, n)
	next = -1
	for i := len(x.assets) - 1; i >= 0; i-- {
		a := x.assets[i]
		if !f.match(a) {
			continue
		}
		total++
		if p.Before >= 0 && int64(a.Seq) >= p.Before {
			continue
		}
		if len(rows) == n {
			if next < 0 {
				next = int64(rows[n-1].Seq)
			}
			continue
		}
		row := *a
		row.Steps = nil
		rows = append(rows, row)
	}
	return rows, next, total
}

// Asset 返回一张仓单和它的流转路线。
func (x *Index) Asset(id codec.Hash) (AssetRow, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	a := x.assetIDs[id]
	if a == nil {
		return AssetRow{}, false
	}
	row := *a
	row.Steps = append([]AssetStep(nil), a.Steps...)
	return row, true
}

// AssetAt 返回一张仓单在高度 height 时的样子：流转路线、版本、状态、持有人和最近变更
// 都只算到 height。block 是路线最后一步所在的区块，和仓单取自同一时刻的索引。
func (x *Index) AssetAt(id codec.Hash, height uint64) (row AssetRow, block codec.Hash, ok bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	a := x.assetIDs[id]
	if a == nil {
		return AssetRow{}, codec.Hash{}, false
	}
	steps := stepsUpTo(a.Steps, height)
	if len(steps) == 0 {
		return AssetRow{}, codec.Hash{}, false
	}
	last := &steps[len(steps)-1]
	row = *a
	row.Steps = append([]AssetStep(nil), steps...)
	row.Version, row.UpdatedHeight, row.UpdatedTimeMs = last.Version, last.Height, last.TimeMs
	active := false
	if row.Holder, active = holderAt(steps, height); active {
		row.Status = StatusActive
	}
	return row, x.blockID(last.Height), true
}

// ValidatorStats 返回各验证者的出块和签名次数，以及已索引的区块数。
func (x *Index) ValidatorStats() (map[types.Address]ValidatorStat, uint64) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make(map[types.Address]ValidatorStat, len(x.valStats))
	for a, s := range x.valStats {
		out[a] = *s
	}
	return out, uint64(len(x.blocks))
}

// Totals 返回全链累计的副本。
func (x *Index) Totals() Totals {
	x.mu.RLock()
	defer x.mu.RUnlock()
	t := x.totals
	t.ByType = cloneMap(x.totals.ByType)
	t.BytesByType = cloneMap(x.totals.BytesByType)
	t.SigBytes = cloneMap(x.totals.SigBytes)
	return t
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Recent 返回最近 n 个区块，按高度从低到高，用来画图和算出块间隔。
func (x *Index) Recent(n int) []BlockRow {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if n > len(x.blocks) {
		n = len(x.blocks)
	}
	return append([]BlockRow(nil), x.blocks[len(x.blocks)-n:]...)
}

// Match 是前缀搜索命中的一项。
type Match struct {
	Kind string `json:"kind"` // block、tx、asset、address
	Ref  string `json:"ref"`
}

// PrefixSearch 在已索引的区块、交易、仓单和地址里找以 prefix 开头的十六进制 ID。
// prefix 必须是小写十六进制。每一类最多返回 limit 项。
func (x *Index) PrefixSearch(prefix string, limit int) []Match {
	x.mu.RLock()
	defer x.mu.RUnlock()
	var out []Match
	has := func(h codec.Hash) bool {
		s := h.String()
		return len(s) >= len(prefix) && s[:len(prefix)] == prefix
	}
	n := 0
	for i := len(x.assets) - 1; i >= 0 && n < limit; i-- {
		if has(x.assets[i].ID) {
			out = append(out, Match{"asset", x.assets[i].ID.String()})
			n++
		}
	}
	n = 0
	for i := len(x.txs) - 1; i >= 0 && n < limit; i-- {
		if has(x.txs[i].ID) {
			out = append(out, Match{"tx", x.txs[i].ID.String()})
			n++
		}
	}
	n = 0
	for i := len(x.blocks) - 1; i >= 0 && n < limit; i-- {
		if has(x.blocks[i].ID) {
			out = append(out, Match{"block", strconv.FormatUint(x.blocks[i].Height, 10)})
			n++
		}
	}
	n = 0
	for a := range x.byAddr {
		if n >= limit {
			break
		}
		if has(codec.Hash(a)) {
			out = append(out, Match{"address", a.String()})
			n++
		}
	}
	return out
}

// KnownAddress 报告索引里有没有与这个地址相关的交易。
func (x *Index) KnownAddress(a types.Address) bool {
	x.mu.RLock()
	defer x.mu.RUnlock()
	_, ok := x.byAddr[a]
	return ok
}
