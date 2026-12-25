package walletapp

import (
	"bytes"
	"encoding/json"
	"os"

	"eondeed/internal/codec"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/state"
	"eondeed/internal/types"
)

// DocVerifyRequest 说明要核对哪份资料。
type DocVerifyRequest struct {
	// AssetID：用本机默认位置上的资料包。和 Package 给一个即可。
	AssetID string `json:"asset_id,omitempty"`
	// Package：资料包文件。
	Package string `json:"package,omitempty"`
	// As：用哪个账户解密，必须已解锁。
	As string `json:"as"`
	// Height：对照哪个高度的链上记录，默认链头。
	Height *uint64 `json:"height,omitempty"`
	// Root：从可信渠道取得的状态根；不给时向节点取区块头比对。
	Root string `json:"root,omitempty"`
	// Out：校验通过后把明文资料（含盐）写到这个文件。
	Out string `json:"out,omitempty"`
	// FilesDir：校验通过后把附件解开存到这个目录。
	FilesDir string `json:"files_dir,omitempty"`
}

// DocVerifyResult 是一次通过了的资料核验。没有通过时返回 CodeCheckFailed 错误。
type DocVerifyResult struct {
	Valid      bool       `json:"valid"`
	Asset      rpc.Asset  `json:"asset"`
	Commitment codec.Hash `json:"commitment"`
	StateRoot  codec.Hash `json:"state_root"`
	Anchor     string     `json:"anchor"`
	AnchorEN   string     `json:"anchor_en"`
	// Document 是解密出来的资料。
	Document json.RawMessage `json:"document"`
	// Files 是附件清单。每一个都已经解开，核对过与资料里登记的一致。
	Files   []material.FileInfo `json:"files,omitempty"`
	Package string              `json:"package"`
	Out     string              `json:"out,omitempty"`
	// SavedFiles 是按 FilesDir 存出的文件。
	SavedFiles []string `json:"saved_files,omitempty"`
}

func (s *Service) packageFor(assetID, path string) (string, *material.Package, error) {
	if path == "" {
		if assetID == "" {
			return "", nil, errf(CodeInvalid, "资产 ID 和资料包文件至少给一个")
		}
		id, err := codec.ParseHash(assetID)
		if err != nil {
			return "", nil, errf(CodeInvalid, "资产 ID 无效")
		}
		paths := s.packagePaths(id)
		if len(paths) == 0 {
			return "", nil, errf(CodeNotFound, "本机没有这张仓单的资料包。资料包由发行人保存，可以请对方发一份过来")
		}
		path = paths[0]
		if len(paths) > 1 {
			// 同一个资产 ID 签发过不止一次，只有一次上了链。以链上的承诺为准，不猜。
			as, err := s.fetchAsset(id, nil)
			if err != nil {
				return "", nil, err
			}
			if match, _ := s.packageOf(id, as.Commitment); match != "" {
				path = match
			}
		}
	}
	pkg, err := material.LoadPackage(path)
	if err != nil {
		return "", nil, errf(CodeInvalid, "资料包读不出来：%v", err)
	}
	return path, pkg, nil
}

// DocVerify 核对一份资料是不是仓单上链时承诺的那一份。
//
// 步骤：解密资料包取得资料和盐；重新计算承诺；取仓单在指定高度的状态证明
// 并确认状态根可信；比对两个承诺。改动资料的任何一个字段都会失败。
func (s *Service) DocVerify(req DocVerifyRequest) (*DocVerifyResult, error) {
	path, pkg, err := s.packageFor(req.AssetID, req.Package)
	if err != nil {
		return nil, err
	}
	acc, err := s.account(req.As)
	if err != nil {
		return nil, err
	}
	if !pkg.IsRecipient(acc.Address) {
		return nil, errf(CodeInvalid, "账户 %s 不在这份资料包的授权名单里，解不开它", acc.Name)
	}
	content, err := pkg.Open(acc.Address, acc.KEM())
	if err != nil {
		return nil, errf(CodeCheckFailed, "校验失败：%v", err)
	}
	commitment := material.Commitment(pkg.AssetID, content.Salt, content.Doc)

	var params rpc.ChainParams
	if err := s.call(rpc.MethodParams, nil, &params); err != nil {
		return nil, err
	}
	if params.ChainID != pkg.ChainID {
		return nil, errf(CodeInvalid, "资料属于链 %s，节点是 %s", pkg.ChainID, params.ChainID)
	}
	assetID := pkg.AssetID
	var proof rpc.StateProof
	if err := s.call(rpc.MethodStateProof, rpc.StateProofParam{AssetID: &assetID, Height: req.Height}, &proof); err != nil {
		return nil, err
	}
	if proof.AssetID == nil || proof.Address != nil || *proof.AssetID != assetID {
		return nil, errf(CodeCheckFailed, "校验失败：状态证明不是这张仓单的")
	}
	anchor, err := s.trustRoot(proof.Height, proof.StateRoot, req.Root)
	if err != nil {
		return nil, err
	}
	if err := proof.Verify(); err != nil {
		return nil, errf(CodeCheckFailed, "校验失败：状态证明未通过：%v", err)
	}
	if len(proof.Value) == 0 {
		return nil, errf(CodeCheckFailed, "校验失败：高度 %d 时这张仓单还不存在", proof.Height)
	}
	rec, err := types.DecodeAsset(proof.Value)
	if err != nil {
		return nil, errf(CodeCheckFailed, "校验失败：%v", err)
	}
	if rec.Commitment != commitment {
		return nil, errf(CodeCheckFailed, "校验失败：资料与链上的承诺不一致，资料被改动过，或者不是签发时的那一份")
	}

	docJSON, err := material.ToJSON(content.Doc)
	if err != nil {
		return nil, AsError(err)
	}
	// 资料已经和链上的承诺对上，再用资料里登记的 SHA3-384 核对每个附件。
	files, err := pkg.OpenFiles(content, nil)
	if err != nil {
		return nil, errf(CodeCheckFailed, "校验失败：%v", err)
	}
	var saved []string
	if req.FilesDir != "" {
		if saved, err = pkg.SaveFiles(content, req.FilesDir); err != nil {
			return nil, AsError(err)
		}
	}
	if req.Out != "" {
		plain, err := material.NewPlainFile(pkg.ChainID, assetID, content)
		if err != nil {
			return nil, AsError(err)
		}
		// 明文资料含有盐，等同于资料本身，只给本人读。
		if err := writeJSON(req.Out, plain, 0o600); err != nil {
			return nil, AsError(err)
		}
	}
	return &DocVerifyResult{
		Valid: true, Asset: rpc.NewAsset(assetID, proof.Height, rec), Commitment: commitment,
		StateRoot: proof.StateRoot, Anchor: anchor, AnchorEN: english(anchor), Document: docJSON,
		Files: files, SavedFiles: saved, Package: path, Out: req.Out,
	}, nil
}

// DocGrantRequest 说明把哪份资料包授权给谁。
type DocGrantRequest struct {
	AssetID string `json:"asset_id,omitempty"`
	Package string `json:"package,omitempty"`
	// As：已获授权的本机账户，必须已解锁。
	As string `json:"as"`
	// To：要授权的账户名或地址。
	To string `json:"to"`
	// Out：写到另一个文件；不给时更新原文件。
	Out string `json:"out,omitempty"`
}

// DocGrantResult 是追加授权的结果。
type DocGrantResult struct {
	Package    string          `json:"package"`
	AssetID    codec.Hash      `json:"asset_id"`
	GrantedTo  types.Address   `json:"granted_to"`
	Recipients []types.Address `json:"recipients"`
}

// DocGrant 把资料包追加授权给另一个账户，例如受让人或审计方。授权无法撤回。
func (s *Service) DocGrant(req DocGrantRequest) (*DocGrantResult, error) {
	if req.To == "" {
		return nil, errf(CodeInvalid, "没有填要授权给谁")
	}
	path, pkg, err := s.packageFor(req.AssetID, req.Package)
	if err != nil {
		return nil, err
	}
	to, err := s.resolve(req.To)
	if err != nil {
		return nil, err
	}
	if pkg.IsRecipient(to) {
		return nil, errf(CodeInvalid, "这个账户已经在授权名单里")
	}
	acc, err := s.account(req.As)
	if err != nil {
		return nil, err
	}
	if !pkg.IsRecipient(acc.Address) {
		return nil, errf(CodeInvalid, "账户 %s 不在这份资料包的授权名单里，不能替别人授权", acc.Name)
	}
	// 对方的公钥从节点取，地址核对无误后才使用。
	keys, err := s.fetchKeys(to)
	if err != nil {
		return nil, err
	}
	recipient, err := material.RecipientOf(keys)
	if err != nil {
		return nil, AsError(err)
	}
	if err := pkg.Grant(acc.Address, acc.KEM(), recipient); err != nil {
		return nil, errf(CodeCheckFailed, "%v", err)
	}
	if req.Out != "" {
		path = req.Out
	}
	if err := writeJSON(path, pkg, 0o600); err != nil {
		return nil, AsError(err)
	}
	out := &DocGrantResult{Package: path, AssetID: pkg.AssetID, GrantedTo: to}
	for _, r := range pkg.Recipients {
		out.Recipients = append(out.Recipients, r.Address)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 状态证明

// ProofGetRequest 说明要取哪条记录的证明。Account 和 AssetID 给且只给一个。
type ProofGetRequest struct {
	// Account 是账户名或地址。
	Account string  `json:"account,omitempty"`
	AssetID string  `json:"asset_id,omitempty"`
	Height  *uint64 `json:"height,omitempty"`
	// Out：把证明写到这个文件。
	Out string `json:"out,omitempty"`
}

// ProofInfo 是一份已经校验过的状态证明的结论。
type ProofInfo struct {
	Valid     bool           `json:"valid"`
	Address   *types.Address `json:"address,omitempty"`
	AssetID   *codec.Hash    `json:"asset_id,omitempty"`
	Height    uint64         `json:"height"`
	StateRoot codec.Hash     `json:"state_root"`
	// Exists 表示这条记录在这个高度存在。证明也能证明“不存在”。
	Exists bool `json:"exists"`
	// ProofBytes 是证明本身的字节数。
	ProofBytes int `json:"proof_bytes"`
	// Anchor 说明状态根凭什么可信。只在 ProofVerify 的结果里有。
	Anchor   string       `json:"anchor,omitempty"`
	AnchorEN string       `json:"anchor_en,omitempty"`
	Account  *AccountView `json:"account,omitempty"`
	Asset    *rpc.Asset   `json:"asset,omitempty"`
	File     string       `json:"file,omitempty"`
}

func proofInfo(p *rpc.StateProof) (*ProofInfo, error) {
	out := &ProofInfo{
		Valid: true, Address: p.Address, AssetID: p.AssetID, Height: p.Height, StateRoot: p.StateRoot,
		Exists: len(p.Value) > 0, ProofBytes: len(codec.MustMarshal(&p.Proof)),
	}
	if !out.Exists {
		return out, nil
	}
	if p.Address != nil {
		acc, err := state.DecodeAccount(p.Value)
		if err != nil {
			return nil, errf(CodeCheckFailed, "校验失败：%v", err)
		}
		out.Account = &AccountView{Address: *p.Address, Height: p.Height, Nonce: acc.Nonce, PendingNonce: acc.Nonce, Balance: Amount(acc.Balance), Registered: acc.Registered}
	} else if p.AssetID != nil {
		rec, err := types.DecodeAsset(p.Value)
		if err != nil {
			return nil, errf(CodeCheckFailed, "校验失败：%v", err)
		}
		v := rpc.NewAsset(*p.AssetID, p.Height, rec)
		out.Asset = &v
	}
	return out, nil
}

// ProofGet 向节点取一条记录的状态证明，自己先验一遍，再按需保存成文件。
func (s *Service) ProofGet(req ProofGetRequest) (*ProofInfo, error) {
	if (req.Account == "") == (req.AssetID == "") {
		return nil, errf(CodeInvalid, "账户和资产 ID 必须给且只给一个")
	}
	p := rpc.StateProofParam{Height: req.Height}
	if req.Account != "" {
		addr, err := s.resolve(req.Account)
		if err != nil {
			return nil, err
		}
		p.Address = &addr
	} else {
		id, err := codec.ParseHash(req.AssetID)
		if err != nil {
			return nil, errf(CodeInvalid, "资产 ID 无效")
		}
		p.AssetID = &id
	}
	var proof rpc.StateProof
	if err := s.call(rpc.MethodStateProof, p, &proof); err != nil {
		return nil, err
	}
	// 节点返回的证明必须正是所问的那条记录。
	same := false
	switch {
	case p.Address != nil:
		same = proof.Address != nil && proof.AssetID == nil && *proof.Address == *p.Address
	case p.AssetID != nil:
		same = proof.AssetID != nil && proof.Address == nil && *proof.AssetID == *p.AssetID
	}
	if !same {
		return nil, errf(CodeCheckFailed, "节点返回的证明不是所问的那条记录")
	}
	if err := proof.Verify(); err != nil {
		return nil, errf(CodeCheckFailed, "节点返回的证明未通过校验：%v", err)
	}
	out, err := proofInfo(&proof)
	if err != nil {
		return nil, err
	}
	if req.Out != "" {
		if err := writeJSON(req.Out, proof, 0o644); err != nil {
			return nil, AsError(err)
		}
		out.File = req.Out
	}
	return out, nil
}

// ProofVerify 校验一个证明文件：状态根必须可信，证明必须把记录连到这个状态根。
// root 为空时向节点取该高度的区块头比对。
func (s *Service) ProofVerify(file, root string) (*ProofInfo, error) {
	if file == "" {
		return nil, errf(CodeInvalid, "没有指定证明文件")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, AsError(err)
	}
	var proof rpc.StateProof
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&proof); err != nil {
		return nil, errf(CodeInvalid, "证明文件格式错误：%v", err)
	}
	if (proof.Address == nil) == (proof.AssetID == nil) {
		return nil, errf(CodeInvalid, "证明文件格式错误：看不出它证明的是哪条记录")
	}
	anchor, err := s.trustRoot(proof.Height, proof.StateRoot, root)
	if err != nil {
		return nil, err
	}
	if err := proof.Verify(); err != nil {
		return nil, errf(CodeCheckFailed, "校验失败：%v", err)
	}
	out, err := proofInfo(&proof)
	if err != nil {
		return nil, err
	}
	out.Anchor, out.AnchorEN, out.File = anchor, english(anchor), file
	return out, nil
}
