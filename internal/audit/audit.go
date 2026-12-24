// Package audit 核验一张仓单的完整历史。
//
// 证据包把仓单从签发到当前的每一笔交易连同签名者的公钥收在一起。
// 核验只用这些交易本身：逐笔验签，按顺序重建仓单记录，确认每一步的
// 签名都达到了仓单的等级。它不依赖节点执行过这些交易这一事实，
// 所以若干年后仍可以独立重做。
package audit

import (
	"errors"
	"fmt"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/types"
)

// BundleVersion 是证据包格式版本。
const BundleVersion = 1

// Step 是仓单历史里的一步及其证据。
type Step struct {
	// Tx 是完整的签名交易。
	Tx codec.HexBytes `json:"tx"`
	// SenderKeys 是签名者登记的公钥。地址是它们的哈希，所以无法替换。
	SenderKeys types.AccountKeys `json:"sender_keys"`
	// 以下四项说明交易在哪个区块的第几笔。
	Header    types.Header `json:"block_header"`
	Index     uint32       `json:"index"`
	TxCount   int          `json:"block_tx_count"`
	Inclusion []codec.Hash `json:"inclusion_proof"`
}

// Final 是仓单记录在某个高度的状态证明。
type Final struct {
	Header types.Header   `json:"block_header"`
	Value  codec.HexBytes `json:"value"`
	Proof  smt.Proof      `json:"proof"`
}

// Bundle 是一张仓单的证据包。
type Bundle struct {
	Version int    `json:"version"`
	ChainID string `json:"chain_id"`
	// DualSigMinDays 是这条链的创世参数，决定签发时的签名等级。
	DualSigMinDays uint64     `json:"dual_sig_min_days"`
	AssetID        codec.Hash `json:"asset_id"`
	// Steps 按资产版本升序：第 0 步是签发，之后每步是一次转移或核销。
	Steps []Step `json:"steps"`
	Final Final  `json:"final"`
}

// Anchor 是核验所依赖的一个区块头。核验确认了证据与这些区块头相符，
// 这些区块头本身是否属于这条链，要由调用方对照可信来源确认。
type Anchor struct {
	Height  uint64
	BlockID codec.Hash
}

// StepReport 是一步的核验结果。
type StepReport struct {
	Version uint64
	Type    types.TxType
	TxID    codec.Hash
	Sender  types.Address
	// Holder 是这一步之后的持有人。
	Holder  types.Address
	SigAlgs []crypto.AlgID
	Height  uint64
	TimeMs  int64
	// TxBytes 是交易长度，SigBytes 是其中签名占的长度。
	TxBytes  int
	SigBytes int
}

// Report 是整份证据包的核验结果。
type Report struct {
	// Asset 是由交易重建、并与状态证明核对一致的仓单记录。
	Asset       types.Asset
	Steps       []StepReport
	FinalHeight uint64
	StateRoot   codec.Hash
	Anchors     []Anchor
	// TxBytes 和 SigBytes 是全部历史交易的总长度和其中签名的总长度。
	TxBytes  int
	SigBytes int
}

// Verify 核验证据包。返回 nil 错误表示：
//
//  1. 第 0 步是签发，资产 ID 由它的发行人和 Nonce 得出。
//  2. 每笔交易的签名者公钥与发送者地址相符，交易带的每个签名都验证通过。
//  3. 每笔交易带的签名算法恰好等于仓单的等级，没有一步缺签或降级。
//  4. 每一步的发送者是上一步之后的持有人，签署的版本号与上一步衔接。
//  5. 每笔交易都在它声明的区块里，各步的先后与区块顺序一致。
//  6. 重建出的仓单记录与状态证明里的记录逐字段相同，历史没有缺步。
//
// 它不判断区块头是否可信，依赖的区块头列在 Report.Anchors 里。
func Verify(b *Bundle) (*Report, error) {
	if b.Version != BundleVersion {
		return nil, fmt.Errorf("不支持的证据包版本 %d", b.Version)
	}
	if len(b.Steps) == 0 {
		return nil, errors.New("证据包里没有交易")
	}
	rep := &Report{}
	anchors := map[uint64]codec.Hash{}
	addAnchor := func(h *types.Header) error {
		id := h.ID()
		if have, ok := anchors[h.Height]; ok && have != id {
			return fmt.Errorf("证据包里高度 %d 出现了两个不同的区块头", h.Height)
		}
		if _, ok := anchors[h.Height]; !ok {
			rep.Anchors = append(rep.Anchors, Anchor{Height: h.Height, BlockID: id})
		}
		anchors[h.Height] = id
		return nil
	}

	var asset types.Asset
	var lastHeight uint64
	var lastIndex uint32
	for i := range b.Steps {
		step := &b.Steps[i]
		tx, err := verifyTx(b, step)
		if err != nil {
			return nil, fmt.Errorf("第 %d 步：%w", i, err)
		}
		if err := applyStep(b, &asset, i, tx); err != nil {
			return nil, fmt.Errorf("第 %d 步：%w", i, err)
		}
		// 签名集合必须恰好等于仓单的等级。签发时等级刚由天数算出，
		// 之后各步用的是签发时写下的等级。
		if !sameAlgs(tx.SigAlgs(), asset.Tier.Algs()) {
			return nil, fmt.Errorf("第 %d 步：交易带的签名是 %v，仓单要求 %v", i, tx.SigAlgs(), asset.Tier.Algs())
		}
		if err := verifyInclusion(b, step, tx); err != nil {
			return nil, fmt.Errorf("第 %d 步：%w", i, err)
		}
		h := step.Header.Height
		if i > 0 && (h < lastHeight || (h == lastHeight && step.Index <= lastIndex)) {
			return nil, fmt.Errorf("第 %d 步在链上的位置不在上一步之后", i)
		}
		lastHeight, lastIndex = h, step.Index
		if err := addAnchor(&step.Header); err != nil {
			return nil, err
		}

		sigBytes := 0
		for _, s := range tx.Sigs {
			sigBytes += len(s.Sig)
		}
		rep.Steps = append(rep.Steps, StepReport{
			Version: asset.Version, Type: tx.Body.Type, TxID: tx.ID(),
			Sender: tx.Body.Sender, Holder: asset.Holder, SigAlgs: tx.SigAlgs(),
			Height: h, TimeMs: step.Header.TimeMs, TxBytes: tx.Size(), SigBytes: sigBytes,
		})
		rep.TxBytes += tx.Size()
		rep.SigBytes += sigBytes
	}

	// 状态证明：重建出的记录必须就是链上那一份。
	fh := &b.Final.Header
	if fh.ChainID != b.ChainID {
		return nil, errors.New("状态证明的区块头不属于这条链")
	}
	if fh.Height < lastHeight {
		return nil, errors.New("状态证明的高度早于最后一步")
	}
	if err := smt.VerifyProof(fh.StateRoot, state.AssetPath(b.AssetID), b.Final.Value, &b.Final.Proof); err != nil {
		return nil, fmt.Errorf("状态证明未通过: %w", err)
	}
	if len(b.Final.Value) == 0 {
		return nil, errors.New("状态证明显示该高度下仓单不存在")
	}
	onChain, err := types.DecodeAsset(b.Final.Value)
	if err != nil {
		return nil, err
	}
	if *onChain != asset {
		if onChain.Version != asset.Version {
			return nil, fmt.Errorf("证据包有 %d 步，链上的仓单已到版本 %d：历史不完整", len(b.Steps), onChain.Version)
		}
		return nil, errors.New("由交易重建的仓单记录与链上的记录不同")
	}
	if err := addAnchor(fh); err != nil {
		return nil, err
	}
	rep.Asset = asset
	rep.FinalHeight = fh.Height
	rep.StateRoot = fh.StateRoot
	return rep, nil
}

// verifyTx 解码一步里的交易，核对签名者公钥与地址的绑定，并验证每个签名。
func verifyTx(b *Bundle, step *Step) (*types.Tx, error) {
	tx, err := types.DecodeTx(step.Tx)
	if err != nil {
		return nil, fmt.Errorf("交易无法解码: %w", err)
	}
	if tx.Body.ChainID != b.ChainID {
		return nil, errors.New("交易不属于这条链")
	}
	if err := step.SenderKeys.Validate(); err != nil {
		return nil, fmt.Errorf("签名者公钥无效: %w", err)
	}
	if step.SenderKeys.Address() != tx.Body.Sender {
		return nil, errors.New("给出的公钥与交易发送者的地址不符")
	}
	for _, s := range tx.Sigs {
		pub, err := step.SenderKeys.SigningKey(s.Alg)
		if err != nil {
			return nil, err
		}
		if err := crypto.Verify(s.Alg, pub, tx.SignBytes(), s.Sig, codec.CtxTx); err != nil {
			return nil, fmt.Errorf("%s 签名未通过: %w", s.Alg, err)
		}
	}
	return tx, nil
}

// applyStep 把一笔交易作用到重建中的仓单记录上。规则与节点的状态机相同。
func applyStep(b *Bundle, asset *types.Asset, i int, tx *types.Tx) error {
	sender := tx.Body.Sender
	if i == 0 {
		p := tx.Issue()
		if p == nil {
			return errors.New("第一笔交易必须是签发")
		}
		if types.NewAssetID(b.ChainID, sender, tx.Body.Nonce) != b.AssetID {
			return errors.New("这笔签发交易产生的不是这张仓单")
		}
		if p.RetentionDays == 0 || p.RetentionDays > types.MaxRetentionDays {
			return errors.New("存证天数无效")
		}
		*asset = types.Asset{
			Issuer:        sender,
			Holder:        p.Holder,
			Commitment:    p.Commitment,
			RetentionDays: p.RetentionDays,
			PolicyVersion: types.PolicyVersion,
			Tier:          types.TierFor(p.RetentionDays, b.DualSigMinDays),
			Status:        types.AssetActive,
		}
		return nil
	}

	var id codec.Hash
	var expected uint64
	switch tx.Body.Type {
	case types.TxTransfer:
		id, expected = tx.Transfer().AssetID, tx.Transfer().ExpectedVersion
	case types.TxRedeem:
		id, expected = tx.Redeem().AssetID, tx.Redeem().ExpectedVersion
	default:
		return fmt.Errorf("仓单历史里不应出现 %s 交易", tx.Body.Type)
	}
	if id != b.AssetID {
		return errors.New("交易作用的不是这张仓单")
	}
	if asset.Status != types.AssetActive {
		return errors.New("仓单在上一步已经核销")
	}
	if sender != asset.Holder {
		return errors.New("发送者不是上一步之后的持有人")
	}
	if expected != asset.Version {
		return fmt.Errorf("交易签署的版本号是 %d，上一步之后应为 %d", expected, asset.Version)
	}
	if t := tx.Transfer(); t != nil {
		if t.To == sender {
			return errors.New("仓单不能转给自己")
		}
		asset.Holder = t.To
	} else {
		asset.Status = types.AssetRedeemed
	}
	asset.Version++
	return nil
}

func verifyInclusion(b *Bundle, step *Step, tx *types.Tx) error {
	if step.Header.ChainID != b.ChainID {
		return errors.New("区块头不属于这条链")
	}
	if !types.VerifyTxProof(step.Header.TxRoot, tx.WID(), int(step.Index), step.TxCount, step.Inclusion) {
		return fmt.Errorf("交易不在高度 %d 的区块里", step.Header.Height)
	}
	return nil
}

func sameAlgs(a, b []crypto.AlgID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TxEvidence 是数据源给出的一笔已确认交易及其位置。
type TxEvidence struct {
	Raw       []byte
	Height    uint64
	Index     uint32
	TxCount   int
	Inclusion []codec.Hash
}

// Source 是收集证据包所需的数据来源。节点的 RPC 和本地链都可以实现它。
type Source interface {
	// History 返回仓单从版本 from 起各步的交易 ID，按版本升序，可以分批返回。
	History(id codec.Hash, from uint64) ([]codec.Hash, error)
	Tx(txID codec.Hash) (*TxEvidence, error)
	Keys(addr types.Address) (*types.AccountKeys, error)
	Header(height uint64) (*types.Header, error)
	// AssetProof 返回仓单在指定高度的记录和状态证明。
	AssetProof(id codec.Hash, height uint64) (value []byte, proof *smt.Proof, err error)
}

// Collect 从数据源收集一张仓单的证据包。height 是状态证明所在的高度，
// 必须不早于仓单最后一次变动。收集到的证据包还没有经过核验。
func Collect(src Source, chainID string, dualSigMinDays uint64, id codec.Hash, height uint64) (*Bundle, error) {
	b := &Bundle{Version: BundleVersion, ChainID: chainID, DualSigMinDays: dualSigMinDays, AssetID: id}
	headers := map[uint64]*types.Header{}
	header := func(h uint64) (*types.Header, error) {
		if hd, ok := headers[h]; ok {
			return hd, nil
		}
		hd, err := src.Header(h)
		if err != nil {
			return nil, fmt.Errorf("取高度 %d 的区块头: %w", h, err)
		}
		headers[h] = hd
		return hd, nil
	}
	keys := map[types.Address]*types.AccountKeys{}

	for from := uint64(0); ; {
		ids, err := src.History(id, from)
		if err != nil {
			return nil, fmt.Errorf("取仓单历史: %w", err)
		}
		if len(ids) == 0 {
			break
		}
		for _, txID := range ids {
			ev, err := src.Tx(txID)
			if err != nil {
				return nil, fmt.Errorf("取交易 %s: %w", txID.Short(), err)
			}
			if ev.Height > height {
				// 这一步发生在所取高度之后，不属于这份证据包。
				return finish(src, b, header, height)
			}
			tx, err := types.DecodeTx(ev.Raw)
			if err != nil {
				return nil, fmt.Errorf("交易 %s 无法解码: %w", txID.Short(), err)
			}
			k := keys[tx.Body.Sender]
			if k == nil {
				if k, err = src.Keys(tx.Body.Sender); err != nil {
					return nil, fmt.Errorf("取账户 %s 的公钥: %w", tx.Body.Sender.Short(), err)
				}
				keys[tx.Body.Sender] = k
			}
			hd, err := header(ev.Height)
			if err != nil {
				return nil, err
			}
			b.Steps = append(b.Steps, Step{
				Tx: ev.Raw, SenderKeys: *k, Header: *hd,
				Index: ev.Index, TxCount: ev.TxCount, Inclusion: ev.Inclusion,
			})
		}
		from += uint64(len(ids))
	}
	return finish(src, b, header, height)
}

func finish(src Source, b *Bundle, header func(uint64) (*types.Header, error), height uint64) (*Bundle, error) {
	if len(b.Steps) == 0 {
		return nil, errors.New("该高度之前没有这张仓单的交易")
	}
	hd, err := header(height)
	if err != nil {
		return nil, err
	}
	value, proof, err := src.AssetProof(b.AssetID, height)
	if err != nil {
		return nil, fmt.Errorf("取仓单的状态证明: %w", err)
	}
	b.Final = Final{Header: *hd, Value: value, Proof: *proof}
	return b, nil
}
