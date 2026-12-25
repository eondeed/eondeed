package walletapp

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/doctemplate"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// 交易的种类。
const (
	KindRegister = "register"
	KindPay      = "pay"
	KindIssue    = "issue"
	KindTransfer = "transfer"
	KindRedeem   = "redeem"
)

// TxRequest 描述一笔要发的交易。预览和发送用同一份请求。
type TxRequest struct {
	Kind string `json:"kind"`
	// From 是本机账户名。
	From string `json:"from"`
	// To 是账户名或地址：转账的收款方、转让的受让人、签发的初始持有人。
	To string `json:"to,omitempty"`
	// Amount 是转账金额，写法同命令行：最小单位，或带 rwc 后缀。
	Amount  string `json:"amount,omitempty"`
	AssetID string `json:"asset_id,omitempty"`
	// Days 是签发时的存证天数。
	Days uint32 `json:"days,omitempty"`
	// Doc 是签发时的仓单资料（JSON）。
	Doc json.RawMessage `json:"doc,omitempty"`
	// Files 是签发时要附上的文件在本机的位置。
	Files []string `json:"files,omitempty"`
	// DocHash 是预览时给出的 Preview.DocHash。发送时带上它，附件在用户确认之后
	// 又被改动过的话就不会签名。
	DocHash string `json:"doc_hash,omitempty"`
	// Tip 是在最低手续费之上多付的数额。
	Tip uint64 `json:"tip,omitempty"`
	// OmitSLHDSA 是演示开关：转让、核销时即使仓单要求双签也只带 ML-DSA-44 签名。
	OmitSLHDSA bool `json:"omit_slhdsa,omitempty"`
}

// SigInfo 是交易要带的一份签名。
type SigInfo struct {
	Alg   string `json:"alg"`
	Bytes int    `json:"bytes"`
}

// Preview 是签名之前就能确定的交易摘要。
type Preview struct {
	Kind    string         `json:"kind"`
	Type    string         `json:"type"`
	From    string         `json:"from"`
	Sender  types.Address  `json:"sender"`
	To      *types.Address `json:"to,omitempty"`
	Amount  *Amount        `json:"amount,omitempty"`
	Nonce   uint64         `json:"nonce"`
	Fee     Amount         `json:"fee"`
	Size    int            `json:"size"`
	Sigs    []SigInfo      `json:"sigs"`
	Balance Amount         `json:"balance"`
	// Total 是这笔交易一共要从余额里扣掉多少：手续费加转账金额。
	Total Amount `json:"total"`
	// Enough 表示余额够付 Total。
	Enough bool `json:"enough"`

	AssetID       *codec.Hash `json:"asset_id,omitempty"`
	Tier          string      `json:"tier,omitempty"`
	RetentionDays uint32      `json:"retention_days,omitempty"`
	// DualSigMinDays 是链的双签阈值，签发时给出，界面用它解释档位。
	DualSigMinDays uint64 `json:"dual_sig_min_days"`
	// Document 是签发时将要承诺的整份资料，附件清单已经写在里面。界面照它显示给用户核对，
	// 而不是照表单里填的显示。
	Document json.RawMessage `json:"document,omitempty"`
	DocHash  *codec.Hash     `json:"doc_hash,omitempty"`
	// Files 是附件清单。
	Files []material.FileInfo `json:"files,omitempty"`
	// AssetVersion 是转让、核销作用的资产版本。
	AssetVersion *uint64 `json:"asset_version,omitempty"`
	// OmitsRequired 表示这笔交易按演示开关少带了仓单要求的签名，节点应当拒绝。
	OmitsRequired bool `json:"omits_required_sig,omitempty"`
	// Unresolved 是这个账户之前提交后没有等到答复的交易，Status 是现在向节点问到的结果。
	// 不为空时，界面要让用户看过并确认之后才能签名：这一次会另发一笔新的。
	Unresolved []Activity `json:"unresolved,omitempty"`
}

// plan 是一笔交易在签名之前确定下来的全部内容。
type plan struct {
	req     TxRequest
	entry   *wallet.Entry
	chainID string
	params  types.Params
	account rpc.Account
	fees    wallet.FeeInputs
	body    types.TxBody // Fee 还没填
	algs    []crypto.AlgID
	fee     uint64
	size    int

	to      *types.Address
	amount  uint64
	asset   *rpc.Asset
	assetID *codec.Hash
	tier    types.SigTier
	doc     []byte // 规范化后的资料
	files   []material.File
	// holderKeys 是签发时持有人的公钥（持有人不是发行人自己时）。
	holderKeys *types.AccountKeys
	omits      bool
}

// docHash 是整份资料的哈希，只用来比对预览和发送的是不是同一份，不上链。
func docHash(doc []byte) codec.Hash { return codec.Sum("rwa/wallet/doc", doc) }

func (s *Service) plan(req TxRequest) (*plan, error) {
	entry, err := s.entry(req.From)
	if err != nil {
		return nil, err
	}
	p := &plan{req: req, entry: entry}
	var chain rpc.ChainParams
	if err := s.call(rpc.MethodParams, nil, &chain); err != nil {
		return nil, err
	}
	if err := s.call(rpc.MethodAccount, rpc.AddressParam{Address: entry.Address}, &p.account); err != nil {
		return nil, err
	}
	p.chainID, p.params = chain.ChainID, chain.Params
	p.fees = wallet.FeeInputs{BaseFee: chain.Params.BaseFee, RegisterFee: chain.Params.RegisterFee, Tip: req.Tip}
	nonce := p.account.PendingNonce
	p.body = types.TxBody{Version: types.TxVersion, ChainID: p.chainID, Sender: entry.Address, Nonce: nonce}

	if req.Kind != KindRegister && !p.account.Registered {
		return nil, errf(CodeInvalid, "账户 %s 还没有登记公钥，请先登记", entry.Name)
	}

	switch req.Kind {
	case KindRegister:
		if p.account.Registered {
			return nil, errf(CodeInvalid, "这个账户已经登记过了")
		}
		p.body.Type = types.TxRegister
		p.body.Payload = codec.MustMarshal(entry.Keys)
		p.algs = []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgSLHDSA128s}

	case KindPay:
		if req.To == "" || req.Amount == "" {
			return nil, errf(CodeInvalid, "收款方和金额都要填")
		}
		amount, err := types.ParseAmount(req.Amount)
		if err != nil {
			return nil, errf(CodeInvalid, "金额写法不对：%v", err)
		}
		if amount == 0 {
			return nil, errf(CodeInvalid, "转账金额必须大于 0")
		}
		to, err := s.resolve(req.To)
		if err != nil {
			return nil, err
		}
		p.to, p.amount = &to, amount
		p.body.Type = types.TxPay
		p.body.Payload = codec.MustMarshal(types.PayPayload{To: to, Amount: amount})
		p.algs = []crypto.AlgID{crypto.AlgMLDSA44}

	case KindIssue:
		if req.To == "" {
			return nil, errf(CodeInvalid, "没有填持有人")
		}
		if req.Days == 0 || req.Days > types.MaxRetentionDays {
			return nil, errf(CodeInvalid, "存证天数必须在 1 到 %d 之间", types.MaxRetentionDays)
		}
		if len(req.Doc) == 0 {
			return nil, errf(CodeInvalid, "没有填仓单资料")
		}
		if err := doctemplate.Check(req.Doc); err != nil {
			return nil, errf(CodeInvalid, "仓单资料不合规范：%v", err)
		}
		files, err := material.ReadFiles(req.Files)
		if err != nil {
			return nil, errf(CodeInvalid, "%v", err)
		}
		doc, err := material.CanonicalizeWithFiles(req.Doc, files)
		if err != nil {
			return nil, errf(CodeInvalid, "仓单资料不合规范：%v", err)
		}
		if req.DocHash != "" && req.DocHash != docHash(doc).String() {
			return nil, errf(CodeInvalid, "确认之后附件有改动，没有签名。请返回重新核对")
		}
		holder, err := s.resolve(req.To)
		if err != nil {
			return nil, err
		}
		if holder != entry.Address {
			// 资料包要授权给持有人，所以持有人必须已经登记了公钥。
			keys, err := s.fetchKeys(holder)
			if err != nil {
				var e *Error
				if errors.As(err, &e) && e.Code == CodeInvalid {
					return nil, errf(CodeInvalid, "持有人还没有登记公钥，无法把资料授权给他")
				}
				return nil, err
			}
			p.holderKeys = keys
		}
		// 资产 ID 由发行人和 Nonce 决定，签名前就能算出。
		id := types.NewAssetID(p.chainID, entry.Address, nonce)
		p.to, p.assetID, p.doc, p.files = &holder, &id, doc, files
		p.tier = types.TierFor(req.Days, p.params.DualSigMinDays)
		p.body.Type = types.TxIssue
		// 承诺要到封装资料时才有。它的长度是固定的，估算长度和手续费时用全零代替。
		p.body.Payload = codec.MustMarshal(types.IssuePayload{Holder: holder, RetentionDays: req.Days})
		p.algs = p.tier.Algs()

	case KindTransfer, KindRedeem:
		id, err := codec.ParseHash(req.AssetID)
		if err != nil {
			return nil, errf(CodeInvalid, "资产 ID 无效")
		}
		asset, err := s.fetchAsset(id, nil)
		if err != nil {
			return nil, err
		}
		// 这些条件节点都会再查一遍。在本地先查，是为了给出明确的原因，
		// 而不是让交易进了交易池再悄悄被丢弃。
		if asset.Status != types.AssetActive.String() {
			return nil, errf(CodeInvalid, "仓单已核销，不能再转让或核销")
		}
		if asset.Holder != entry.Address {
			return nil, errf(CodeInvalid, "账户 %s 不是这张仓单的当前持有人", entry.Name)
		}
		p.asset, p.assetID = asset, &id
		p.tier = types.TierSingle
		if asset.Tier == types.TierDual.String() {
			p.tier = types.TierDual
		}
		p.algs = p.tier.Algs()
		if p.tier == types.TierDual && req.OmitSLHDSA {
			p.algs, p.omits = types.TierSingle.Algs(), true
		}
		if req.Kind == KindTransfer {
			if req.To == "" {
				return nil, errf(CodeInvalid, "没有填受让人")
			}
			to, err := s.resolve(req.To)
			if err != nil {
				return nil, err
			}
			if to == entry.Address {
				return nil, errf(CodeInvalid, "不能把仓单转给自己")
			}
			var recv rpc.Account
			if err := s.call(rpc.MethodAccount, rpc.AddressParam{Address: to}, &recv); err != nil {
				return nil, err
			}
			if !recv.Registered {
				return nil, errf(CodeInvalid, "受让人还没有登记公钥，不能接收仓单")
			}
			p.to = &to
			p.body.Type = types.TxTransfer
			p.body.Payload = codec.MustMarshal(types.TransferPayload{AssetID: id, To: to, ExpectedVersion: asset.Version})
		} else {
			p.body.Type = types.TxRedeem
			p.body.Payload = codec.MustMarshal(types.RedeemPayload{AssetID: id, ExpectedVersion: asset.Version})
		}

	default:
		return nil, errf(CodeInvalid, "不认识的交易种类 %q", req.Kind)
	}

	if p.fee, err = wallet.EstimateFee(p.body, p.fees, p.algs...); err != nil {
		return nil, AsError(err)
	}
	body := p.body
	body.Fee = p.fee
	if p.size, err = types.SignedSize(body, p.algs...); err != nil {
		return nil, AsError(err)
	}
	return p, nil
}

func (p *plan) total() uint64 { return p.fee + p.amount }

func (p *plan) preview() (*Preview, error) {
	out := &Preview{
		Kind: p.req.Kind, Type: p.body.Type.String(), From: p.entry.Name, Sender: p.entry.Address,
		To: p.to, Nonce: p.body.Nonce, Fee: Amount(p.fee), Size: p.size,
		Balance: Amount(p.account.Balance), Total: Amount(p.total()), Enough: p.account.Balance >= p.total(),
		AssetID: p.assetID, DualSigMinDays: p.params.DualSigMinDays, OmitsRequired: p.omits,
	}
	for _, alg := range p.algs {
		out.Sigs = append(out.Sigs, SigInfo{Alg: alg.String(), Bytes: alg.SigSize()})
	}
	if p.amount > 0 {
		a := Amount(p.amount)
		out.Amount = &a
	}
	if p.assetID != nil {
		out.Tier = p.tier.String()
	}
	if p.req.Kind == KindIssue {
		out.RetentionDays = p.req.Days
		j, err := material.ToJSON(p.doc)
		if err != nil {
			return nil, AsError(err)
		}
		h := docHash(p.doc)
		out.Document, out.DocHash = j, &h
		for _, f := range p.files {
			out.Files = append(out.Files, f.FileInfo)
		}
	}
	if p.asset != nil {
		v := p.asset.Version
		out.AssetVersion = &v
		out.RetentionDays = p.asset.RetentionDays
	}
	return out, nil
}

// PreviewTx 检查一笔交易能不能发，并给出签名之前就能确定的摘要：
// 手续费、长度、要带哪些签名，签发时还有资产 ID 和签名等级。不需要解锁。
func (s *Service) PreviewTx(req TxRequest) (*Preview, error) {
	p, err := s.plan(req)
	if err != nil {
		return nil, err
	}
	out, err := p.preview()
	if err != nil {
		return nil, err
	}
	if out.Unresolved, err = s.unresolved(p); err != nil {
		return nil, err
	}
	return out, nil
}

// Sent 是一笔已经被节点接受的交易。
type Sent struct {
	TxID    codec.Hash     `json:"txid"`
	Kind    string         `json:"kind"`
	Type    string         `json:"type"`
	Sender  types.Address  `json:"sender"`
	To      *types.Address `json:"to,omitempty"`
	Amount  *Amount        `json:"amount,omitempty"`
	Fee     Amount         `json:"fee"`
	Size    int            `json:"size"`
	SigAlgs []string       `json:"sig_algs"`
	// SignMs 是本机签名用的时间。
	SignMs int64  `json:"sign_ms"`
	Status string `json:"status"`

	AssetID      *codec.Hash `json:"asset_id,omitempty"`
	Tier         string      `json:"tier,omitempty"`
	AssetVersion *uint64     `json:"asset_version,omitempty"`
	Commitment   *codec.Hash `json:"commitment,omitempty"`
	// Package 是签发时保存的资料包的位置。
	Package string `json:"package,omitempty"`
}

// 发送交易的各个阶段，通过回调告诉界面。
const (
	StageSigning    = "signing"
	StageSigned     = "signed"
	StageSubmitting = "submitting"
)

// Progress 在发送交易的过程中被调用。
type Progress func(stage string, detail map[string]any)

// SendTx 签名并提交一笔交易。账户必须已经解锁。
//
// 返回时交易已被节点接受（进了交易池），还没有确认。等确认用 WaitConfirmed。
//
// 提交时断了线，不知道节点是否收到，返回 CodeUncertain 错误，同时仍返回这笔交易，
// 调用方可以接着等它确认。其他错误都表示交易没有发出去或被拒绝，返回的交易为 nil。
func (s *Service) SendTx(req TxRequest, progress Progress) (*Sent, error) {
	if progress == nil {
		progress = func(string, map[string]any) {}
	}
	acc, err := s.account(req.From)
	if err != nil {
		return nil, err
	}
	p, err := s.plan(req)
	if err != nil {
		return nil, err
	}
	if p.account.Balance < p.total() {
		return nil, errf(CodeInvalid, "余额不足：这笔交易要 %s，账户里只有 %s",
			types.FormatAmount(p.total()), types.FormatAmount(p.account.Balance))
	}
	earlier, err := s.unresolved(p)
	if err != nil {
		return nil, err
	}

	names := make([]string, len(p.algs))
	for i, alg := range p.algs {
		names[i] = alg.String()
	}
	progress(StageSigning, map[string]any{"sig_algs": names})
	started := time.Now()

	nonce := p.body.Nonce
	var tx *types.Tx
	var pkg *material.Package
	switch req.Kind {
	case KindRegister:
		tx, err = acc.Register(p.chainID, nonce, p.fees)
	case KindPay:
		tx, err = acc.Pay(p.chainID, nonce, *p.to, p.amount, p.fees)
	case KindIssue:
		// 资料包授权给发行人和持有人。
		self, rerr := material.RecipientOf(&acc.Keys)
		if rerr != nil {
			return nil, AsError(rerr)
		}
		recipients := []material.RecipientKey{self}
		if p.holderKeys != nil {
			r, rerr := material.RecipientOf(p.holderKeys)
			if rerr != nil {
				return nil, AsError(rerr)
			}
			recipients = append(recipients, r)
		}
		salt, serr := material.NewSalt()
		if serr != nil {
			return nil, AsError(serr)
		}
		if pkg, err = material.SealWithFiles(p.chainID, *p.assetID, &material.Content{Salt: salt, Doc: p.doc}, p.files, recipients...); err != nil {
			return nil, AsError(err)
		}
		tx, err = acc.Issue(p.chainID, nonce, types.IssuePayload{
			Holder: *p.to, Commitment: pkg.Commitment, RetentionDays: req.Days,
		}, p.algs, p.fees)
	case KindTransfer:
		tx, err = acc.Transfer(p.chainID, nonce, types.TransferPayload{AssetID: *p.assetID, To: *p.to, ExpectedVersion: p.asset.Version}, p.algs, p.fees)
	case KindRedeem:
		tx, err = acc.Redeem(p.chainID, nonce, types.RedeemPayload{AssetID: *p.assetID, ExpectedVersion: p.asset.Version}, p.algs, p.fees)
	}
	if err != nil {
		return nil, errf(CodeInvalid, "%v", err)
	}
	signMs := time.Since(started).Milliseconds()
	progress(StageSigned, map[string]any{"sign_ms": signMs, "size": tx.Size()})

	// 签发：先把资料包落盘再提交交易。盐只存在于资料包里，交易上链之后它才丢失，
	// 就再也无法证明资料与承诺相符。
	var pkgPath string
	if pkg != nil {
		if pkgPath, err = s.savePackage(pkg); err != nil {
			return nil, errf(CodeInternal, "保存资料包失败：%v", err)
		}
	}

	act := Activity{
		TxID: tx.ID(), ChainID: p.chainID, Nonce: nonce, Kind: req.Kind, Account: acc.Name, Sender: acc.Address, To: p.to,
		AssetID: p.assetID, Fee: Amount(tx.Body.Fee), Size: tx.Size(), SigAlgs: names,
		TimeMs: time.Now().UnixMilli(), Status: ActivityUnknown, NoReply: true,
	}
	if p.amount > 0 {
		a := Amount(p.amount)
		act.Amount = &a
	}
	if p.assetID != nil {
		act.Tier = p.tier.String()
	}

	out := &Sent{
		TxID: act.TxID, Kind: req.Kind, Type: tx.Body.Type.String(), Sender: acc.Address, To: p.to,
		Amount: act.Amount, Fee: Amount(tx.Body.Fee), Size: tx.Size(), SigAlgs: names, SignMs: signMs,
		Status: rpc.TxPending, AssetID: p.assetID, Tier: act.Tier, Package: pkgPath,
	}
	if pkg != nil {
		c := pkg.Commitment
		out.Commitment = &c
	}
	if p.asset != nil {
		v := p.asset.Version
		out.AssetVersion = &v
	}

	// 发出之前先记下来，状态是“结果未知”，得到答复之后再改。提交途中钱包被关掉或崩溃的话，
	// 重新打开时就靠这条记录去查结果、提醒用户。写不进去就不发。
	if err := s.record(act); err != nil {
		if pkgPath != "" {
			_ = os.Remove(pkgPath)
		}
		return nil, errf(CodeInternal, "交易没有发出：写不了本机的活动记录：%v", err)
	}

	progress(StageSubmitting, nil)
	var res rpc.SubmitResult
	if err := s.rpc().Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res); err != nil {
		var rpcErr *rpc.Error
		if errors.As(err, &rpcErr) {
			// 节点明确拒绝，这笔交易不会上链。pkgPath 是这一次新建的文件，没有用处了；
			// 同一个资产 ID 的其他资料包不能动。
			if pkgPath != "" {
				_ = os.Remove(pkgPath)
			}
			// 例外：这正是之前断线的那一笔，原样又发了一次。这个节点这次不收，
			// 不说明上一次没有到别的节点，所以结果仍是未知。
			if slices.ContainsFunc(earlier, func(a Activity) bool { return a.TxID == act.TxID }) {
				return out, errf(CodeUncertain, "节点这次没有收下：%s。同一笔交易之前提交过，仍可能上链", rpcErr.Message)
			}
			_ = s.updateActivity(act.TxID, func(a *Activity) {
				a.Status, a.Error, a.NoReply = ActivityRejected, rpcErr.Message, false
			})
			return nil, errf(CodeRejected, "节点拒绝了交易：%s", rpcErr.Message)
		}
		// 连接中断之类：交易可能已经到了节点。资料包留着，宁可多留一个文件。
		_ = s.updateActivity(act.TxID, func(a *Activity) {
			if a.Status == ActivityUnknown {
				a.Error = err.Error()
			}
		})
		if pkgPath != "" {
			return out, errf(CodeUncertain, "提交交易时连接出了问题，无法确定节点是否已经收到：%v。资料包保留在 %s", err, pkgPath)
		}
		return out, errf(CodeUncertain, "提交交易时连接出了问题，无法确定节点是否已经收到：%v", err)
	}
	_ = s.updateActivity(act.TxID, func(a *Activity) {
		a.NoReply = false
		// 原样重发的那种，可能有人正等着它确认，并且已经等到了。
		if a.Status == ActivityUnknown {
			a.Status = ActivityPending
		}
	})
	s.told(earlier)
	return out, nil
}

// Confirmation 是一笔交易的确认结果。
type Confirmation struct {
	TxID   codec.Hash `json:"txid"`
	Status string     `json:"status"`
	Height uint64     `json:"height,omitempty"`
	// Kind、AssetID 取自本机的活动记录，界面用它们决定刷新什么。
	Kind    string      `json:"kind,omitempty"`
	Account string      `json:"account,omitempty"`
	AssetID *codec.Hash `json:"asset_id,omitempty"`
}

// WaitConfirmed 等一笔交易被打包确认，并更新活动记录。
// 超时返回 CodeNotFound 之外的错误；stop 被关闭时提前返回 nil, nil。
func (s *Service) WaitConfirmed(id codec.Hash, timeout time.Duration, stop <-chan struct{}) (*Confirmation, error) {
	deadline := time.Now().Add(timeout)
	for {
		var info rpc.Tx
		err := s.rpc().Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info)
		if err == nil && info.Status == rpc.TxConfirmed {
			out := &Confirmation{TxID: id, Status: ActivityConfirmed, Height: info.Height}
			if a, _ := s.settle(id, ActivityConfirmed, info.Height); a != nil {
				out.Kind, out.Account, out.AssetID = a.Kind, a.Account, a.AssetID
			}
			return out, nil
		}
		// 节点不认识这笔交易、暂时连不上，都接着等。
		if time.Now().After(deadline) {
			return nil, errf(CodeUncertain, "等了 %s，交易还没有确认", timeout)
		}
		select {
		case <-stop:
			return nil, nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Pending 返回本机记录里还没有确认结果的交易。
func (s *Service) Pending() []codec.Hash { return s.pendingActivity() }
