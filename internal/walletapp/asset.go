package walletapp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"eondeed/internal/audit"
	"eondeed/internal/codec"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/smt"
	"eondeed/internal/types"
)

// AssetView 是一张仓单的链上记录，加上本机有没有它的资料包。
type AssetView struct {
	rpc.Asset
	// Package 是本机资料包的位置；没有时为空。
	Package string `json:"package,omitempty"`
	// Recipients 是资料包的授权名单；没有资料包时为空。
	Recipients []types.Address `json:"recipients,omitempty"`
}

func (s *Service) view(a *rpc.Asset) AssetView {
	out := AssetView{Asset: *a}
	path := s.PackagePath(a.ID)
	if pkg, err := material.LoadPackage(path); err == nil && pkg.AssetID == a.ID {
		out.Package = path
		for _, r := range pkg.Recipients {
			out.Recipients = append(out.Recipients, r.Address)
		}
	}
	return out
}

// AssetLists 是一个账户相关的仓单。
type AssetLists struct {
	// Held 是这个账户现在持有的仓单（含它持有期间核销的）。
	Held []AssetView `json:"held"`
	// Issued 是这个钱包用这个账户签发、现在不在它名下的仓单。取自本机的活动记录。
	Issued []AssetView `json:"issued"`
	// Truncated 表示节点只返回了前一部分。
	Truncated bool `json:"truncated"`
}

// AssetList 列出一个账户名下的仓单，以及它签发后已经转出去的仓单。
func (s *Service) AssetList(nameOrAddr string) (*AssetLists, error) {
	addr, err := s.resolve(nameOrAddr)
	if err != nil {
		return nil, err
	}
	var list []rpc.Asset
	if err := s.call(rpc.MethodAssetList, rpc.AssetListParam{Holder: addr}, &list); err != nil {
		return nil, err
	}
	out := &AssetLists{Held: make([]AssetView, 0, len(list)), Issued: []AssetView{}, Truncated: len(list) == rpc.MaxListLimit}
	seen := map[codec.Hash]bool{}
	for i := range list {
		seen[list[i].ID] = true
		out.Held = append(out.Held, s.view(&list[i]))
	}
	s.fileMu.Lock()
	acts, _ := s.loadActivity()
	s.fileMu.Unlock()
	for _, a := range acts {
		if a.Kind != KindIssue || a.Sender != addr || a.AssetID == nil || seen[*a.AssetID] || a.Status == ActivityRejected {
			continue
		}
		seen[*a.AssetID] = true
		as, err := s.fetchAsset(*a.AssetID, nil)
		if err != nil {
			continue // 还没确认，或者这笔签发最终没有上链
		}
		out.Issued = append(out.Issued, s.view(as))
	}
	return out, nil
}

// AssetGet 查询一张仓单。height 为 nil 时取链头。
func (s *Service) AssetGet(idHex string, height *uint64) (*AssetView, error) {
	id, err := codec.ParseHash(idHex)
	if err != nil {
		return nil, errf(CodeInvalid, "资产 ID 无效")
	}
	as, err := s.fetchAsset(id, height)
	if err != nil {
		return nil, err
	}
	v := s.view(as)
	return &v, nil
}

// HistoryStep 是仓单历史里的一步，比节点给的多带这一步之后的持有人和时间，
// 界面用它画流转路线。
type HistoryStep struct {
	rpc.AssetStep
	// To 是这一步之后的持有人；核销没有。
	To *types.Address `json:"to,omitempty"`
	// TimeMs 是所在区块的时间。
	TimeMs int64 `json:"time_ms"`
}

// AssetHistory 返回仓单从签发到现在的每一步。
func (s *Service) AssetHistory(idHex string) ([]HistoryStep, error) {
	id, err := codec.ParseHash(idHex)
	if err != nil {
		return nil, errf(CodeInvalid, "资产 ID 无效")
	}
	var all []rpc.AssetStep
	for {
		var page []rpc.AssetStep
		if err := s.call(rpc.MethodAssetHistory, rpc.AssetHistoryParam{ID: id, From: uint64(len(all))}, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < rpc.MaxListLimit {
			break
		}
	}
	if len(all) == 0 {
		return nil, errf(CodeNotFound, "仓单不存在")
	}
	out := make([]HistoryStep, len(all))
	times := map[uint64]int64{}
	for i, st := range all {
		out[i].AssetStep = st
		// 持有人写在交易的载荷里：签发是 holder，转让是 to。
		var info struct {
			Payload struct {
				Holder *types.Address `json:"holder"`
				To     *types.Address `json:"to"`
			} `json:"payload"`
		}
		if err := s.call(rpc.MethodTx, rpc.TxParam{TxID: st.TxID}, &info); err != nil {
			return nil, err
		}
		if out[i].To = info.Payload.Holder; out[i].To == nil {
			out[i].To = info.Payload.To
		}
		t, ok := times[st.Height]
		if !ok {
			var b rpc.Block
			h := st.Height
			if err := s.call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil {
				return nil, err
			}
			t = b.Header.TimeMs
			times[st.Height] = t
		}
		out[i].TimeMs = t
	}
	return out, nil
}

// rpcSource 让节点的 RPC 充当证据包的数据来源。
type rpcSource struct{ c *rpc.Client }

func (s rpcSource) History(id codec.Hash, from uint64) ([]codec.Hash, error) {
	var steps []rpc.AssetStep
	if err := s.c.Call(rpc.MethodAssetHistory, rpc.AssetHistoryParam{ID: id, From: from}, &steps); err != nil {
		return nil, err
	}
	out := make([]codec.Hash, len(steps))
	for i, st := range steps {
		out[i] = st.TxID
	}
	return out, nil
}

func (s rpcSource) Tx(id codec.Hash) (*audit.TxEvidence, error) {
	var info rpc.Tx
	if err := s.c.Call(rpc.MethodTx, rpc.TxParam{TxID: id, Raw: true}, &info); err != nil {
		return nil, err
	}
	if info.Status != rpc.TxConfirmed {
		return nil, errors.New("交易尚未确认")
	}
	return &audit.TxEvidence{Raw: info.Raw, Height: info.Height, Index: info.Index, TxCount: info.TxCount, Inclusion: info.Proof}, nil
}

func (s rpcSource) Keys(addr types.Address) (*types.AccountKeys, error) {
	var keys types.AccountKeys
	if err := s.c.Call(rpc.MethodAccountKeys, rpc.AddressParam{Address: addr}, &keys); err != nil {
		return nil, err
	}
	return &keys, nil
}

func (s rpcSource) Header(height uint64) (*types.Header, error) {
	var b rpc.Block
	if err := s.c.Call(rpc.MethodBlock, rpc.BlockParam{Height: &height}, &b); err != nil {
		return nil, err
	}
	return &b.Header, nil
}

func (s rpcSource) AssetProof(id codec.Hash, height uint64) ([]byte, *smt.Proof, error) {
	var p rpc.StateProof
	if err := s.c.Call(rpc.MethodStateProof, rpc.StateProofParam{AssetID: &id, Height: &height}, &p); err != nil {
		return nil, nil, err
	}
	return p.Value, &p.Proof, nil
}

// AuditRequest 说明要审计什么。AssetID 和 File 给且只给一个。
type AuditRequest struct {
	// AssetID：向节点取这张仓单的全部历史。
	AssetID string `json:"asset_id,omitempty"`
	// File：核验一个已经保存的证据包。
	File string `json:"file,omitempty"`
	// Height：取到哪个高度为止，默认链头。只和 AssetID 一起用。
	Height *uint64 `json:"height,omitempty"`
	// Root：从可信渠道取得的状态根。给了就与证据里最终高度的状态根比对，对不上不算通过。
	Root string `json:"root,omitempty"`
	// Out：把证据包写到这个文件。
	Out string `json:"out,omitempty"`
}

// AuditStep 是审计重放出来的一步。
type AuditStep struct {
	Version     uint64        `json:"version"`
	Type        string        `json:"type"`
	TxID        codec.Hash    `json:"txid"`
	Sender      types.Address `json:"sender"`
	HolderAfter types.Address `json:"holder_after"`
	SigAlgs     []string      `json:"sig_algs"`
	Height      uint64        `json:"height"`
	TimeMs      int64         `json:"time_ms"`
	Size        int           `json:"size"`
	SigBytes    int           `json:"sig_bytes"`
}

// AuditResult 是一次通过了的审计。没有通过时返回 CodeCheckFailed 错误。
type AuditResult struct {
	Valid bool        `json:"valid"`
	Asset rpc.Asset   `json:"asset"`
	Steps []AuditStep `json:"steps"`
	// TxBytes 和 SigBytes 是全部历史交易的总长度和其中签名的总长度。
	TxBytes   int        `json:"tx_bytes"`
	SigBytes  int        `json:"sig_bytes"`
	StateRoot codec.Hash `json:"state_root"`
	// Anchor 说明区块头凭什么可信。
	Anchor   string `json:"anchor"`
	AnchorEN string `json:"anchor_en"`
	// Headers 是核对过的区块头个数。
	Headers int    `json:"headers"`
	Out     string `json:"out,omitempty"`
}

// Audit 取出仓单的全部历史交易，逐笔验签并重建仓单，确认没有一步缺签或降级。
func (s *Service) Audit(req AuditRequest) (*AuditResult, error) {
	if (req.AssetID == "") == (req.File == "") {
		return nil, errf(CodeInvalid, "资产 ID 和证据包文件必须给且只给一个")
	}
	c, url := s.rpc(), s.rpcURL()
	var bundle *audit.Bundle
	if req.File != "" {
		data, err := os.ReadFile(req.File)
		if err != nil {
			return nil, AsError(err)
		}
		bundle = &audit.Bundle{}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(bundle); err != nil {
			return nil, errf(CodeInvalid, "证据包文件格式错误：%v", err)
		}
	} else {
		id, err := codec.ParseHash(req.AssetID)
		if err != nil {
			return nil, errf(CodeInvalid, "资产 ID 无效")
		}
		var params rpc.ChainParams
		if err := s.call(rpc.MethodParams, nil, &params); err != nil {
			return nil, err
		}
		var h uint64
		if req.Height != nil {
			h = *req.Height
		} else {
			var st rpc.Status
			if err := s.call(rpc.MethodStatus, nil, &st); err != nil {
				return nil, err
			}
			h = st.Height
		}
		if bundle, err = audit.Collect(rpcSource{c}, params.ChainID, params.Params.DualSigMinDays, id, h); err != nil {
			var rpcErr *rpc.Error
			if errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound {
				return nil, errf(CodeNotFound, "仓单不存在")
			}
			return nil, errf(CodeCheckFailed, "取证据时出错：%v", err)
		}
	}

	rep, err := audit.Verify(bundle)
	if err != nil {
		return nil, errf(CodeCheckFailed, "核验失败：%v", err)
	}

	// 核验确认了证据与区块头相符。区块头本身是否可信，还要找一个依据。
	var anchor string
	switch {
	// 状态根要最先看：只要给了就必须比对，不能因为证据来自节点就略过。
	case req.Root != "":
		if anchor, err = s.trustRoot(rep.FinalHeight, rep.StateRoot, req.Root); err != nil {
			return nil, err
		}
		anchor = fmt.Sprintf("%s。各步所在的区块头没有另外核对", anchor)
	case req.File == "":
		anchor = fmt.Sprintf("节点 %s（证据刚从它取得，共 %d 个区块头）", url, len(rep.Anchors))
	default:
		for _, an := range rep.Anchors {
			var b rpc.Block
			h := an.Height
			if err := s.call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil {
				return nil, err
			}
			if b.ID != an.BlockID {
				return nil, errf(CodeCheckFailed, "核验失败：证据包里高度 %d 的区块头与节点上的不同", h)
			}
		}
		anchor = fmt.Sprintf("节点 %s（%d 个区块头逐个比对一致）", url, len(rep.Anchors))
	}

	if req.Out != "" {
		if err := writeJSON(req.Out, bundle, 0o644); err != nil {
			return nil, AsError(err)
		}
	}

	out := &AuditResult{
		Valid: true, Asset: rpc.NewAsset(bundle.AssetID, rep.FinalHeight, &rep.Asset),
		TxBytes: rep.TxBytes, SigBytes: rep.SigBytes, StateRoot: rep.StateRoot,
		Anchor: anchor, AnchorEN: english(anchor), Headers: len(rep.Anchors), Out: req.Out,
	}
	for _, st := range rep.Steps {
		algs := make([]string, len(st.SigAlgs))
		for i, alg := range st.SigAlgs {
			algs[i] = alg.String()
		}
		out.Steps = append(out.Steps, AuditStep{
			Version: st.Version, Type: st.Type.String(), TxID: st.TxID, Sender: st.Sender, HolderAfter: st.Holder,
			SigAlgs: algs, Height: st.Height, TimeMs: st.TimeMs, Size: st.TxBytes, SigBytes: st.SigBytes,
		})
	}
	return out, nil
}

// trustRoot 确认 height 高度的状态根 root 可信，返回可信来源的说明。
// 给了 rootHex 就与它比对；否则向节点取该高度的区块头比对。
func (s *Service) trustRoot(height uint64, root codec.Hash, rootHex string) (string, error) {
	if rootHex != "" {
		want, err := codec.ParseHash(rootHex)
		if err != nil {
			return "", errf(CodeInvalid, "状态根无效")
		}
		if want != root {
			return "", errf(CodeCheckFailed, "校验失败：证据里的状态根与给出的状态根不同")
		}
		return "手工给出的状态根", nil
	}
	if height == 0 {
		return "", errf(CodeInvalid, "高度 0 没有区块头可比对，请给出创世状态根")
	}
	var b rpc.Block
	if err := s.call(rpc.MethodBlock, rpc.BlockParam{Height: &height}, &b); err != nil {
		return "", err
	}
	if b.Header.StateRoot != root {
		return "", errf(CodeCheckFailed, "校验失败：证明里的状态根与节点上高度 %d 的区块头不同", height)
	}
	return fmt.Sprintf("节点 %s 上高度 %d 的区块头", s.rpcURL(), height), nil
}
