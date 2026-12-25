package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"eondeed/internal/audit"
	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/doctemplate"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/smt"
	"eondeed/internal/types"
)

func (a *app) asset(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: rwa asset issue|transfer|redeem|show|list|history|audit")
	}
	switch args[0] {
	case "issue":
		return a.assetIssue(args[1:])
	case "transfer":
		return a.assetMove(args[1:], true)
	case "redeem":
		return a.assetMove(args[1:], false)
	case "show":
		return a.assetShow(args[1:])
	case "list":
		return a.assetList(args[1:])
	case "history":
		return a.assetHistory(args[1:])
	case "audit":
		return a.assetAudit(args[1:])
	default:
		return fmt.Errorf("未知的 asset 子命令 %q", args[0])
	}
}

func statusName(s string) string {
	switch s {
	case "active":
		return "有效"
	case "redeemed":
		return "已核销"
	default:
		return s
	}
}

func tierName(tier string, sigs []string) string {
	name := "单签"
	if tier == types.TierDual.String() {
		name = "双签"
	}
	return fmt.Sprintf("%s（%s）", name, strings.Join(sigs, " + "))
}

func algStrings(algs []crypto.AlgID) []string {
	out := make([]string, len(algs))
	for i, alg := range algs {
		out[i] = alg.String()
	}
	return out
}

func isNotFound(err error) bool {
	var rpcErr *rpc.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound
}

// fetchAsset 向节点查询仓单。height 为 nil 时取链头。
func (a *app) fetchAsset(id codec.Hash, height *uint64) (*rpc.Asset, error) {
	var out rpc.Asset
	if err := a.client().Call(rpc.MethodAsset, rpc.AssetParam{ID: id, Height: height}, &out); err != nil {
		if isNotFound(err) {
			return nil, errors.New("仓单不存在。如果它刚签发，请等交易确认后再试")
		}
		return nil, err
	}
	return &out, nil
}

// fetchKeys 向节点取账户登记的公钥，并核对它们确实对应这个地址。
// 地址是三把公钥的哈希，所以节点无法用别的公钥冒充。
func (a *app) fetchKeys(addr types.Address) (*types.AccountKeys, error) {
	var keys types.AccountKeys
	if err := a.client().Call(rpc.MethodAccountKeys, rpc.AddressParam{Address: addr}, &keys); err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("账户 %s 尚未登记公钥", addr.Short())
		}
		return nil, err
	}
	if keys.Address() != addr {
		return nil, errors.New("节点返回的公钥与地址不符")
	}
	return &keys, nil
}

func (a *app) packagePath(id codec.Hash) (string, error) {
	dir := filepath.Join(a.home, "packages")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, id.String()+".json"), nil
}

// savePackage 把新签发的资料包存进钱包目录，返回路径。已有的文件从不覆盖。
//
// 文件以资产 ID 命名，而资产 ID 由发行人和序号决定。同名文件已经存在，说明这个
// 序号上签发过一次：那笔交易可能已经上链，只是这次问的节点还没同步到，或者
// 另一个钱包进程正在用同一个序号。原文件里的盐是核对那张仓单的唯一依据，
// 所以这一次的资料包换一个带承诺的名字另存。
func (a *app) savePackage(pkg *material.Package, id codec.Hash) (string, error) {
	path, err := a.packagePath(id)
	if err != nil {
		return "", err
	}
	err = pkg.SaveNew(path)
	if !errors.Is(err, os.ErrExist) {
		return path, err
	}
	alt := filepath.Join(filepath.Dir(path), fmt.Sprintf("%s.%s.json", id, pkg.Commitment.String()[:16]))
	if err := pkg.SaveNew(alt); err != nil {
		return "", err
	}
	fmt.Fprintf(os.Stderr, "注意：钱包里已经有这个资产 ID 的资料包 %s。\n"+
		"这个序号上签发过一次，节点可能还没同步到那笔交易。原资料包没有改动，这一次的另存为 %s。\n", path, alt)
	return alt, nil
}

// removePackage 删掉这次签发生成、没有用上的资料包 pkg，它当时存在 path。
//
// 等节点答复的时候，path 上可能已经换成了别的文件，比如另一张仓单唯一的资料包。
// 所以先看它是不是这一份：盐是随机的，两次签发的承诺不会相同。不是就不动它。
func removePackage(path string, pkg *material.Package) {
	h, err := material.LoadHeader(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil || h.AssetID != pkg.AssetID || h.Commitment != pkg.Commitment:
		fmt.Fprintf(os.Stderr, "注意：%s 已经不是这次签发生成的资料包，没有删除它。\n", path)
	default:
		_ = os.Remove(path)
	}
}

func (a *app) assetIssue(args []string) error {
	fs := flag.NewFlagSet("asset issue", flag.ExitOnError)
	from := fs.String("from", "", "发行人账户名")
	holder := fs.String("holder", "", "初始持有人的账户名或地址")
	days := fs.Uint("days", 0, "存证天数")
	docPath := fs.String("doc", "", "仓单资料（JSON 文件）")
	var filePaths []string
	fs.Func("file", "随仓单附上的文件，可以给多次", func(p string) error {
		filePaths = append(filePaths, p)
		return nil
	})
	outPath := fs.String("out", "", "资料包的保存位置，默认在钱包目录的 packages 下")
	tip := fs.Uint64("tip", 0, "在最低手续费之上多付的数额（最小单位）")
	wait := fs.Bool("wait", false, "等待交易确认")
	fresh := fs.Bool("new", false, newFlagUsage)
	_ = fs.Parse(args)
	if err := noExtra(fs); err != nil {
		return err
	}
	if *holder == "" || *docPath == "" {
		return errors.New("--holder 和 --doc 必填")
	}
	if *days == 0 || *days > types.MaxRetentionDays {
		return fmt.Errorf("--days 必须在 1 到 %d 之间", types.MaxRetentionDays)
	}
	raw, err := os.ReadFile(*docPath)
	if err != nil {
		return err
	}
	if err := doctemplate.Check(raw); err != nil {
		return fmt.Errorf("仓单资料不合规范：%w", err)
	}
	files, err := material.ReadFiles(filePaths)
	if err != nil {
		return err
	}
	doc, err := material.CanonicalizeWithFiles(raw, files)
	if err != nil {
		return err
	}
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	holderAddr, err := ks.Resolve(*holder)
	if err != nil {
		return err
	}
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	// 同一份资料、同一个持有人、同样的天数算同一个请求。上一次发出后结果未知时，
	// 接着处理那一笔（连同它的资料包），不另造一张仓单。
	intent := intentOf("issue", holderAddr, *days, docDigest(doc))
	// kept 是这一次新建、已经随交易发出去的资料包。
	kept := ""
	err = a.transact(acc.Address, intent, *wait, *fresh, *tip, func(ctx *txContext) (*draft, error) {
		if !ctx.account.Registered {
			return nil, errors.New("发行人尚未登记公钥，请先执行 rwa register")
		}
		// 资料包授权给发行人和持有人。持有人的公钥从节点取，地址核对无误后才使用。
		self, err := material.RecipientOf(&acc.Keys)
		if err != nil {
			return nil, err
		}
		recipients := []material.RecipientKey{self}
		if holderAddr != acc.Address {
			keys, err := a.fetchKeys(holderAddr)
			if err != nil {
				return nil, fmt.Errorf("持有人：%w", err)
			}
			r, err := material.RecipientOf(keys)
			if err != nil {
				return nil, err
			}
			recipients = append(recipients, r)
		}

		// 资产 ID 由发行人和 Nonce 决定，签名前就能算出，承诺里要用到它。
		nonce := ctx.account.PendingNonce
		id := types.NewAssetID(ctx.chainID, acc.Address, nonce)
		salt, err := material.NewSalt()
		if err != nil {
			return nil, err
		}
		content := &material.Content{Salt: salt, Doc: doc}
		pkg, err := material.SealWithFiles(ctx.chainID, id, content, files, recipients...)
		if err != nil {
			return nil, err
		}
		tier := types.TierFor(uint32(*days), ctx.params.DualSigMinDays)
		tx, err := acc.Issue(ctx.chainID, nonce, types.IssuePayload{
			Holder: holderAddr, Commitment: pkg.Commitment, RetentionDays: uint32(*days),
		}, tier.Algs(), ctx.fees)
		if err != nil {
			return nil, err
		}

		// 先把资料包落盘再提交交易：盐只存在于资料包里，交易上链之后它才丢失就
		// 再也无法证明资料与承诺相符。保存从不覆盖已有的文件。
		path := *outPath
		if path == "" {
			path, err = a.savePackage(pkg, id)
		} else if err = pkg.SaveNew(path); errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("%s 已存在，请换一个文件名", path)
		}
		if err != nil {
			return nil, fmt.Errorf("保存资料包失败: %w", err)
		}
		// 记下绝对路径：这笔交易结果未知的话，之后可能在别的目录里接着处理它。
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		kept = path
		return &draft{
			tx: tx,
			extra: []field{
				{"asset_id", "资产 ID   ", id},
				{"retention_days", "存证天数  ", *days},
				{"tier", "签名等级  ", tier.String()},
				{"commitment", "资料承诺  ", pkg.Commitment},
				{"files", "附件个数  ", len(files)},
				{"package", "资料包    ", path},
			},
			// 这笔交易没有进过任何节点，为它准备的资料包没有用处了。
			discard: func() { removePackage(path, pkg); kept = "" },
		}, nil
	})
	var unknown *unknownResult
	if errors.As(err, &unknown) && kept != "" {
		// 连接中断之类：交易可能已经到了节点。宁可多留一个文件。
		err = fmt.Errorf("%w\n资料包保留在 %s。如果这笔交易其实已被节点收到，核对资料时还需要它", err, kept)
	}
	return err
}

// submitted 包装交易已被节点接受之后才出现的错误（例如等待确认超时）。
type submitted struct{ err error }

func (s *submitted) Error() string { return s.err.Error() }
func (s *submitted) Unwrap() error { return s.err }

func isSubmitted(err error) bool {
	var s *submitted
	return errors.As(err, &s)
}

// isRejected 报告错误是不是说明节点确定没有收下这次提交的交易。
//
// 只认两种错误码：交易被拒绝、参数无效。这两种节点都是在处理交易之前答的，交易
// 没有进交易池，而且答复里的请求 ID 对得上这次提交（对不上的，rpc.Client 不当成
// 节点的错误）。连接中断、响应读不出来不算，别的错误码也不算：“内部错误”说的是
// 节点（或者它前面的网关）自己出了问题，交易收没收下并不知道。把它当成拒绝，就会
// 删掉一笔其实已经在交易池里的交易的记录和它的资料包。
//
// 限流也不算。它的答复不带请求 ID，看不出说的是不是这次提交；按结果未知处理，记录
// 和资料包留着，稍后重新执行同样的命令就把这一笔原样重发。
//
// 钱包只能按错误码判断。节点前面的网关如果在转发之后自己合成这两种错误码、又填上
// 了正确的请求 ID，钱包分辨不出来。
func isRejected(err error) bool {
	var rpcErr *rpc.Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	switch rpcErr.Code {
	case rpc.CodeTxRejected, rpc.CodeInvalidParams:
		return true
	}
	return false
}

// assetMove 处理 transfer 和 redeem。两者都是持有人对一张仓单的操作，
// 签名要求都取自仓单记录里的等级。
func (a *app) assetMove(args []string, transfer bool) error {
	name := "asset redeem"
	if transfer {
		name = "asset transfer"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	from := fs.String("from", "", "持有人账户名")
	idHex := fs.String("id", "", "资产 ID")
	to := fs.String("to", "", "接收方的账户名或地址")
	tip := fs.Uint64("tip", 0, "在最低手续费之上多付的数额（最小单位）")
	wait := fs.Bool("wait", false, "等待交易确认")
	omit := fs.Bool("omit-slhdsa", false, "演示用：即使仓单要求双签也只带 ML-DSA-44 签名，节点应当拒绝")
	fresh := fs.Bool("new", false, newFlagUsage)
	_ = fs.Parse(args)
	if err := noExtra(fs); err != nil {
		return err
	}
	id, err := codec.ParseHash(*idHex)
	if err != nil {
		return fmt.Errorf("--id 无效: %w", err)
	}
	var toAddr types.Address
	if transfer {
		if *to == "" {
			return errors.New("--to 必填")
		}
		ks, err := a.keystore()
		if err != nil {
			return err
		}
		if toAddr, err = ks.Resolve(*to); err != nil {
			return err
		}
	}
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	intent := intentOf("redeem", id)
	if transfer {
		intent = intentOf("transfer", id, toAddr)
	}
	// 下面的检查放在处理结果未知的交易之后（transact 先做那一步）：上一次的转移
	// 其实已经生效时，应当报告那一笔，而不是说“这个账户不是当前持有人”。
	return a.transact(acc.Address, intent, *wait, *fresh, *tip, func(ctx *txContext) (*draft, error) {
		asset, err := a.fetchAsset(id, nil)
		if err != nil {
			return nil, err
		}
		// 这些条件节点都会再查一遍。在本地先查，是为了给出明确的原因，
		// 而不是让交易进了交易池再悄悄被丢弃。
		if asset.Status != types.AssetActive.String() {
			return nil, errors.New("仓单已核销，不能再转移或核销")
		}
		if asset.Holder != acc.Address {
			return nil, errors.New("这个账户不是仓单的当前持有人")
		}
		if transfer {
			if toAddr == acc.Address {
				return nil, errors.New("不能把仓单转给自己")
			}
			var recv rpc.Account
			if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: toAddr}, &recv); err != nil {
				return nil, err
			}
			if !recv.Registered {
				return nil, errors.New("接收方尚未登记公钥")
			}
		}

		algs := types.TierSingle.Algs()
		if asset.Tier == types.TierDual.String() && !*omit {
			algs = types.TierDual.Algs()
		}
		nonce := ctx.account.PendingNonce
		var tx *types.Tx
		if transfer {
			tx, err = acc.Transfer(ctx.chainID, nonce, types.TransferPayload{AssetID: id, To: toAddr, ExpectedVersion: asset.Version}, algs, ctx.fees)
		} else {
			tx, err = acc.Redeem(ctx.chainID, nonce, types.RedeemPayload{AssetID: id, ExpectedVersion: asset.Version}, algs, ctx.fees)
		}
		if err != nil {
			return nil, err
		}
		return &draft{tx: tx, extra: []field{
			{"asset_id", "资产 ID   ", id},
			{"asset_version", "资产版本  ", fmt.Sprintf("%d → %d", asset.Version, asset.Version+1)},
			{"tier", "签名等级  ", asset.Tier},
		}}, nil
	})
}

func (a *app) printAsset(as *rpc.Asset) {
	fmt.Printf("资产 ID     %s\n", as.ID)
	fmt.Printf("发行人      %s\n", as.Issuer)
	fmt.Printf("持有人      %s\n", as.Holder)
	fmt.Printf("状态        %s，版本 %d\n", statusName(as.Status), as.Version)
	fmt.Printf("存证天数    %d\n", as.RetentionDays)
	fmt.Printf("签名等级    %s\n", tierName(as.Tier, as.RequiredSigs))
	fmt.Printf("资料承诺    %s\n", as.Commitment)
	fmt.Printf("读取高度    %d\n", as.Height)
}

func (a *app) assetShow(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("用法: rwa asset show <资产 ID> [--height H]")
	}
	fs := flag.NewFlagSet("asset show", flag.ExitOnError)
	height := fs.Int64("height", -1, "高度，默认取链头")
	_ = fs.Parse(args[1:])
	if err := noExtra(fs); err != nil {
		return err
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("资产 ID 无效: %w", err)
	}
	var h *uint64
	if *height >= 0 {
		v := uint64(*height)
		h = &v
	}
	as, err := a.fetchAsset(id, h)
	if err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(as)
	}
	a.printAsset(as)
	return nil
}

func (a *app) assetList(args []string) error {
	if len(args) != 1 {
		return errors.New("用法: rwa asset list <名字或地址>")
	}
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	addr, err := ks.Resolve(args[0])
	if err != nil {
		return err
	}
	// 节点一次最多给 MaxListLimit 张，一页一页取完。
	var list []rpc.Asset
	var after *codec.Hash
	for {
		var page []rpc.Asset
		p := rpc.AssetListParam{Holder: addr, Limit: rpc.MaxListLimit, After: after}
		if err := a.client().Call(rpc.MethodAssetList, p, &page); err != nil {
			return err
		}
		list = append(list, page...)
		if len(page) < rpc.MaxListLimit {
			break
		}
		last := page[len(page)-1].ID
		if after != nil && *after == last {
			return errors.New("节点不支持翻页（返回了同一页），列表不完整")
		}
		after = &last
	}
	if a.jsonOut {
		if list == nil {
			list = []rpc.Asset{}
		}
		return a.printJSON(list)
	}
	if len(list) == 0 {
		fmt.Println("这个账户名下没有仓单。")
		return nil
	}
	for _, as := range list {
		fmt.Printf("%s  %s  版本 %d  存证 %d 天  %s\n",
			as.ID, statusName(as.Status), as.Version, as.RetentionDays, tierName(as.Tier, as.RequiredSigs))
	}
	if n := len(list); n > rpc.MaxListLimit && list[0].Height != list[n-1].Height {
		fmt.Printf("共 %d 张，分几次取得。期间链头从高度 %d 走到了 %d，列表不是同一时刻的。\n",
			n, list[0].Height, list[n-1].Height)
	}
	return nil
}

func (a *app) assetHistory(args []string) error {
	if len(args) != 1 {
		return errors.New("用法: rwa asset history <资产 ID>")
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("资产 ID 无效: %w", err)
	}
	var all []rpc.AssetStep
	for {
		var page []rpc.AssetStep
		if err := a.client().Call(rpc.MethodAssetHistory, rpc.AssetHistoryParam{ID: id, From: uint64(len(all))}, &page); err != nil {
			return err
		}
		all = append(all, page...)
		if len(page) < rpc.MaxListLimit {
			break
		}
	}
	if len(all) == 0 {
		return errors.New("仓单不存在")
	}
	if a.jsonOut {
		return a.printJSON(all)
	}
	for _, s := range all {
		fmt.Printf("版本 %-3d %-8s 高度 %-6d 发送者 %s  %s  %d 字节\n",
			s.Version, s.Type, s.Height, s.Sender.Short(), strings.Join(s.SigAlgs, " + "), s.Size)
		fmt.Printf("         交易 %s\n", s.TxID)
	}
	return nil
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

func (a *app) assetAudit(args []string) error {
	const usageLine = "用法: rwa asset audit <资产 ID> [--height H] [--root 状态根] [--out 证据包] | --file <证据包> [--height H] [--root 状态根]"
	fs := flag.NewFlagSet("asset audit", flag.ExitOnError)
	file := fs.String("file", "", "核验已保存的证据包，而不是向节点取")
	rootHex := fs.String("root", "", "从可信渠道取得的状态根（十六进制）。证据截止高度的状态根必须与它相同")
	height := fs.Int64("height", -1, "取到哪个高度为止，默认取链头。与 --file 一起用时，证据包必须正好截止在这个高度")
	out := fs.String("out", "", "把证据包写入一个新文件（不覆盖已有的文件）")
	var idArg string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		idArg, args = args[0], args[1:]
	}
	_ = fs.Parse(args)
	if (idArg == "") == (*file == "") || fs.NArg() != 0 {
		return errors.New(usageLine)
	}

	var bundle *audit.Bundle
	if *file != "" {
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		bundle = &audit.Bundle{}
		dec := json.NewDecoder(bytesReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(bundle); err != nil {
			return fmt.Errorf("证据包文件格式错误: %w", err)
		}
	} else {
		id, err := codec.ParseHash(idArg)
		if err != nil {
			return fmt.Errorf("资产 ID 无效: %w", err)
		}
		c := a.client()
		var params rpc.ChainParams
		if err := c.Call(rpc.MethodParams, nil, &params); err != nil {
			return err
		}
		var h uint64
		if *height >= 0 {
			h = uint64(*height)
		} else {
			var st rpc.Status
			if err := c.Call(rpc.MethodStatus, nil, &st); err != nil {
				return err
			}
			h = st.Height
		}
		if bundle, err = audit.Collect(rpcSource{c}, params.ChainID, params.Params.DualSigMinDays, id, h); err != nil {
			return err
		}
	}

	rep, err := audit.Verify(bundle)
	if err != nil {
		return fmt.Errorf("核验失败：%w", err)
	}
	// 用户给出的每个条件都要核对，对不上就不能说通过。
	if *height >= 0 && rep.FinalHeight != uint64(*height) {
		return fmt.Errorf("核验失败：证据截止在高度 %d，不是 --height 给出的 %d", rep.FinalHeight, *height)
	}

	// 核验确认了证据与区块头相符。区块头本身是否可信，还要找一个依据。
	// headers 说明各步所在的区块头有没有另外核对过。
	var anchor, headers string
	switch {
	case *rootHex != "":
		if anchor, err = a.trustRoot(rep.FinalHeight, rep.StateRoot, *rootHex); err != nil {
			return err
		}
		anchor += "。各步所在的区块头没有另外核对"
		headers = "not_checked"
	case *file == "":
		anchor = fmt.Sprintf("节点 %s（证据刚从它取得，共 %d 个区块头）", a.rpcURL, len(rep.Anchors))
		headers = "same_node_as_evidence"
	default:
		for _, an := range rep.Anchors {
			var b rpc.Block
			h := an.Height
			if err := a.client().Call(rpc.MethodBlock, rpc.BlockParam{Height: &h}, &b); err != nil {
				return fmt.Errorf("无法取得高度 %d 的区块头: %w", h, err)
			}
			if b.ID != an.BlockID {
				return fmt.Errorf("核验失败：证据包里高度 %d 的区块头与节点上的不同", h)
			}
		}
		anchor = fmt.Sprintf("节点 %s（%d 个区块头逐个比对一致）", a.rpcURL, len(rep.Anchors))
		headers = "compared_with_node"
	}

	if *out != "" {
		data, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			return err
		}
		if err := writeNew(*out, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}

	view := rpc.NewAsset(bundle.AssetID, rep.FinalHeight, &rep.Asset)
	if a.jsonOut {
		steps := make([]map[string]any, len(rep.Steps))
		for i, s := range rep.Steps {
			steps[i] = map[string]any{
				"version": s.Version, "type": s.Type.String(), "txid": s.TxID, "sender": s.Sender,
				"holder_after": s.Holder, "sig_algs": algStrings(s.SigAlgs), "height": s.Height,
				"time_ms": s.TimeMs, "size": s.TxBytes, "sig_bytes": s.SigBytes,
			}
		}
		return a.printJSON(map[string]any{
			"valid": true, "asset": view, "steps": steps,
			"tx_bytes": rep.TxBytes, "sig_bytes": rep.SigBytes,
			"state_root": rep.StateRoot, "anchor": anchor,
			// 分项结论。valid 为 true 只说明证据自身一致；区块头可信到什么程度看后两项。
			"checks": map[string]any{
				"signatures_and_tiers": true,
				"final_state_matches":  true,
				"final_height":         rep.FinalHeight,
				"state_root_source":    map[bool]string{true: "flag", false: "node"}[*rootHex != ""],
				"step_headers":         headers,
			},
		})
	}
	fmt.Println("核验通过")
	a.printAsset(&view)
	fmt.Printf("历史        %d 步，每一步的签名都验证通过，且都达到了仓单的签名等级\n", len(rep.Steps))
	for _, s := range rep.Steps {
		fmt.Printf("  版本 %-3d %-8s 高度 %-6d %s  发送者 %s  %s\n",
			s.Version, s.Type, s.Height, time.UnixMilli(s.TimeMs).Format("2006-01-02 15:04:05"),
			s.Sender.Short(), strings.Join(algStrings(s.SigAlgs), " + "))
	}
	fmt.Printf("证据大小    交易共 %d 字节，其中签名 %d 字节\n", rep.TxBytes, rep.SigBytes)
	fmt.Printf("状态根      %s\n", rep.StateRoot)
	fmt.Printf("区块头依据  %s\n", anchor)
	if *out != "" {
		fmt.Printf("证据包      已写入 %s\n", *out)
	}
	return nil
}
