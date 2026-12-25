package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"eondeed/internal/codec"
	"eondeed/internal/filelock"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

func (a *app) doc(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: rwa doc verify|grant")
	}
	switch args[0] {
	case "verify":
		return a.docVerify(args[1:])
	case "grant":
		return a.docGrant(args[1:])
	default:
		return fmt.Errorf("未知的 doc 子命令 %q", args[0])
	}
}

// docVerify 核对一份资料是不是仓单上链时承诺的那一份。
//
// 步骤：取得资料和盐（解密资料包，或读明文文件）；重新计算承诺；
// 取仓单在指定高度的状态证明并确认状态根可信；比对两个承诺。
func (a *app) docVerify(args []string) error {
	fs := flag.NewFlagSet("doc verify", flag.ExitOnError)
	pkgPath := fs.String("package", "", "加密资料包")
	as := fs.String("as", "", "用哪个账户解密资料包")
	plainPath := fs.String("plain", "", "明文资料文件（由 --out 导出）")
	height := fs.Int64("height", -1, "对照哪个高度的链上记录，默认取链头")
	rootHex := fs.String("root", "", "从可信渠道取得的状态根（十六进制）")
	proofPath := fs.String("proof", "", "使用已保存的仓单证明文件，不向节点取")
	show := fs.Bool("show", false, "校验通过后显示资料内容")
	outPath := fs.String("out", "", "校验通过后把明文资料写入一个新文件（不覆盖已有的文件）")
	filesDir := fs.String("files-dir", "", "校验通过后把附件存到这个目录")
	_ = fs.Parse(args)
	if err := noExtra(fs); err != nil {
		return err
	}
	if (*pkgPath == "") == (*plainPath == "") {
		return errors.New("--package 和 --plain 必须给且只给一个")
	}
	if *filesDir != "" && *pkgPath == "" {
		return errors.New("附件在资料包里，--files-dir 要和 --package 一起用")
	}

	// 第一步：取得资料和盐。
	var chainID string
	var assetID codec.Hash
	var content *material.Content
	var pkg *material.Package
	if *pkgPath != "" {
		if *as == "" {
			return errors.New("--as 必填：用哪个账户解密资料包")
		}
		var err error
		if pkg, err = material.LoadPackage(*pkgPath); err != nil {
			return err
		}
		acc, err := a.loadAccount(*as)
		if err != nil {
			return err
		}
		if content, err = pkg.Open(acc.Address, acc.KEM()); err != nil {
			return fmt.Errorf("校验失败：%w", err)
		}
		chainID, assetID = pkg.ChainID, pkg.AssetID
	} else {
		data, err := os.ReadFile(*plainPath)
		if err != nil {
			return err
		}
		var plain material.PlainFile
		dec := json.NewDecoder(bytesReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&plain); err != nil {
			return fmt.Errorf("明文资料文件格式错误: %w", err)
		}
		if content, err = plain.Content(); err != nil {
			return err
		}
		chainID, assetID = plain.ChainID, plain.AssetID
	}
	commitment := material.Commitment(assetID, content.Salt, content.Doc)

	// 第二步：取仓单的状态证明，确认它连到一个可信的状态根。
	var proof *rpc.StateProof
	if *proofPath != "" {
		var err error
		if proof, err = loadProofFile(*proofPath); err != nil {
			return err
		}
		if *height >= 0 && proof.Height != uint64(*height) {
			return fmt.Errorf("证明文件的高度是 %d，不是 --height 给出的 %d", proof.Height, *height)
		}
		if *rootHex == "" {
			// 状态根要向节点核对：先确认节点跑的就是资料所属的那条链。
			// 给了 --root 时不联网，链是否相符由状态根的来源保证。
			var params rpc.ChainParams
			if err := a.client().Call(rpc.MethodParams, nil, &params); err != nil {
				return err
			}
			if params.ChainID != chainID {
				return fmt.Errorf("资料属于链 %s，节点是 %s", chainID, params.ChainID)
			}
		}
	} else {
		var params rpc.ChainParams
		if err := a.client().Call(rpc.MethodParams, nil, &params); err != nil {
			return err
		}
		if params.ChainID != chainID {
			return fmt.Errorf("资料属于链 %s，节点是 %s", chainID, params.ChainID)
		}
		p := rpc.StateProofParam{AssetID: &assetID}
		if *height >= 0 {
			h := uint64(*height)
			p.Height = &h
		}
		proof = &rpc.StateProof{}
		if err := a.client().Call(rpc.MethodStateProof, p, proof); err != nil {
			return err
		}
		if p.Height != nil && proof.Height != *p.Height {
			return fmt.Errorf("校验失败：节点返回的证明是高度 %d 的，不是所问的高度 %d", proof.Height, *p.Height)
		}
	}
	if proof.AssetID == nil || proof.Address != nil || *proof.AssetID != assetID {
		return errors.New("校验失败：状态证明不是这张仓单的")
	}
	anchor, err := a.trustRoot(proof.Height, proof.StateRoot, *rootHex)
	if err != nil {
		return err
	}
	if err := proof.Verify(); err != nil {
		return fmt.Errorf("校验失败：状态证明未通过：%w", err)
	}
	if len(proof.Value) == 0 {
		return fmt.Errorf("校验失败：高度 %d 时这张仓单还不存在", proof.Height)
	}
	rec, err := types.DecodeAsset(proof.Value)
	if err != nil {
		return fmt.Errorf("校验失败：%w", err)
	}

	// 第三步：比对承诺。
	if rec.Commitment != commitment {
		return errors.New("校验失败：资料与链上的承诺不一致，资料被改动过，或者不是签发时的那一份")
	}

	// 第四步：资料可信之后，用其中登记的 SHA3-384 核对每个附件。
	var files []material.FileInfo
	var saved []string
	unchecked := 0
	if pkg == nil {
		// 明文资料里只有附件的清单，没有附件本身。
		if listed, err := material.ListFiles(content.Doc); err == nil {
			unchecked = len(listed)
		}
	} else {
		if files, err = pkg.OpenFiles(content, nil); err != nil {
			return fmt.Errorf("校验失败：%w", err)
		}
		if *filesDir != "" {
			if saved, err = pkg.SaveFiles(content, *filesDir); err != nil {
				return err
			}
		}
	}

	view := rpc.NewAsset(assetID, proof.Height, rec)
	docJSON, err := material.ToJSON(content.Doc)
	if err != nil {
		return err
	}
	if *outPath != "" {
		plain, err := material.NewPlainFile(chainID, assetID, content)
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(plain, "", "  ")
		if err != nil {
			return err
		}
		// 明文资料含有盐，等同于资料本身，只给本人读。只写新文件：已有的文件可能是
		// 另一张仓单唯一的资料包，盖掉就找不回来了；它原来的权限也不一定只给本人读。
		if err := writeNew(*outPath, append(data, '\n'), 0o600); err != nil {
			return err
		}
	}
	if a.jsonOut {
		out := map[string]any{
			"valid": true, "asset": view, "commitment": commitment, "state_root": proof.StateRoot, "anchor": anchor,
			"chain_id": chainID, "height": proof.Height,
			// 给了 --root 又用了证明文件时全程不联网，链 ID 只是资料自己声明的。
			"chain_id_checked_with_node": *proofPath == "" || *rootHex == "",
		}
		if *show {
			out["document"] = json.RawMessage(docJSON)
		}
		if len(files) > 0 {
			out["files"] = files
		}
		if unchecked > 0 {
			out["files_unchecked"] = unchecked
		}
		if len(saved) > 0 {
			out["saved_files"] = saved
		}
		return a.printJSON(out)
	}
	fmt.Println("校验通过：资料与链上的承诺一致")
	a.printAsset(&view)
	fmt.Printf("状态根      %s\n", proof.StateRoot)
	fmt.Printf("状态根来源  %s\n", anchor)
	for _, f := range files {
		fmt.Printf("附件        %s（%d 字节，SHA3-384 %s）\n", f.Name, f.Size, f.SHA3)
	}
	if unchecked > 0 {
		fmt.Printf("附件        登记了 %d 个，都没有核对：附件在资料包里，要用 --package 核验\n", unchecked)
	}
	for _, path := range saved {
		fmt.Printf("附件已存到  %s\n", path)
	}
	if *outPath != "" {
		fmt.Printf("明文资料    已写入 %s（含盐，请妥善保管）\n", *outPath)
	}
	if *show {
		fmt.Printf("资料内容\n%s\n", docJSON)
	}
	return nil
}

func (a *app) docGrant(args []string) error {
	fs := flag.NewFlagSet("doc grant", flag.ExitOnError)
	pkgPath := fs.String("package", "", "加密资料包")
	as := fs.String("as", "", "已获授权的账户名")
	to := fs.String("to", "", "要授权的账户名或地址")
	outPath := fs.String("out", "", "写到另一个新文件（不覆盖已有的文件），默认更新原文件")
	_ = fs.Parse(args)
	if err := noExtra(fs); err != nil {
		return err
	}
	if *pkgPath == "" || *as == "" || *to == "" {
		return errors.New("--package、--as 和 --to 必填")
	}
	// 用户要授权的是此刻这个路径上的资料包：记下它是哪一张仓单的。
	asked, err := material.LoadPackage(*pkgPath)
	if err != nil {
		return err
	}
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	toAddr, err := ks.Resolve(*to)
	if err != nil {
		return err
	}
	// 对方的公钥从节点取，地址核对无误后才使用。
	keys, err := a.fetchKeys(toAddr)
	if err != nil {
		return err
	}
	recipient, err := material.RecipientOf(keys)
	if err != nil {
		return err
	}
	acc, err := a.loadAccount(*as)
	if err != nil {
		return err
	}
	path, inPlace := *outPath, false
	if path == "" || sameFile(path, *pkgPath) {
		path, inPlace = *pkgPath, true
	}

	// 就地更新是“读出来、加一个人、写回去”。两个钱包进程同时给同一个资料包授权时，
	// 后写的会把先写的那一个人抹掉。所以这三步在锁里做，而且在锁里重新读一遍：
	// 上面取公钥、解锁账户花的时间里，文件可能已经被别的进程改过。
	if inPlace {
		unlock, err := filelock.Lock(filepath.Join(filepath.Dir(path), ".rwa.lock"), lockWait, func() {
			fmt.Fprintln(os.Stderr, "另一个钱包进程正在改这个目录里的资料包，等它结束……")
		})
		if err != nil {
			if errors.Is(err, filelock.ErrTimeout) {
				return fmt.Errorf("等了 %s，另一个钱包进程仍在改 %s 里的资料包。资料包没有改动，稍后再试", lockWait, filepath.Dir(path))
			}
			return err
		}
		defer unlock()
	}
	pkg, err := material.LoadPackage(*pkgPath)
	if err != nil {
		return err
	}
	// 重新读到的得是同一张仓单的资料包，只是授权名单可能多了人。这个路径上的文件
	// 在取公钥、解锁账户、等锁的时候被换成了另一张仓单的，就不能接着授权：对方
	// 拿到的会是用户没有打算给的资料，而授权撤不回来。
	if pkg.ChainID != asked.ChainID || pkg.AssetID != asked.AssetID || pkg.Commitment != asked.Commitment {
		return fmt.Errorf("%s 在命令执行途中被换成了另一份资料包（开始时是仓单 %s 的，现在是 %s 的）。没有授权，资料包没有改动",
			*pkgPath, asked.AssetID.Short(), pkg.AssetID.Short())
	}
	if pkg.IsRecipient(toAddr) {
		return errors.New("这个账户已在授权名单里")
	}
	if err := pkg.Grant(acc.Address, acc.KEM(), recipient); err != nil {
		return err
	}
	if inPlace {
		err = pkg.Save(path)
	} else if err = pkg.SaveNew(path); errors.Is(err, os.ErrExist) {
		// 写到另一个文件时从不覆盖：那里可能是另一张仓单的资料包，盖掉就找不回来了。
		return fmt.Errorf("%s 已存在，没有覆盖它。请换一个文件名；要更新原来的资料包，不加 --out", path)
	}
	if err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(map[string]any{"package": path, "asset_id": pkg.AssetID, "granted_to": toAddr, "recipients": len(pkg.Recipients)})
	}
	fmt.Printf("已授权给 %s\n", toAddr)
	fmt.Printf("资产 ID     %s\n", pkg.AssetID)
	fmt.Printf("资料包      %s（现有 %d 个授权账户）\n", path, len(pkg.Recipients))
	fmt.Println("授权无法撤回：对方解密之后就持有了资料。")
	return nil
}

// writeNew 把 data 写进一个新文件，权限是 perm。path 上已经有文件（或者符号链接）
// 时不动它，返回错误。导出明文资料、证明和核验结果都用它：这些命令的 --out
// 指错了地方时，不能把别的文件盖掉。
func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s 已存在，没有覆盖它。请换一个文件名", path)
		}
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path) // 这个文件是刚才新建的，写了一半没有用处。
	}
	return err
}

// sameFile 报告两个路径是不是同一个文件。
func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
