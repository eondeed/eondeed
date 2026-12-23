// rwa 是命令行钱包。私钥保存在本机密钥库，交易在本地签名后提交给节点。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/term"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/smt"
	"eondeed/internal/state"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

// app 保存全局选项。
type app struct {
	home    string
	rpcURL  string
	jsonOut bool
}

func main() {
	a := &app{}
	fs := flag.NewFlagSet("rwa", flag.ExitOnError)
	fs.Usage = usage
	fs.StringVar(&a.home, "home", envOr("RWA_HOME", defaultHome()), "钱包目录")
	fs.StringVar(&a.rpcURL, "rpc", envOr("RWA_RPC", "http://127.0.0.1:8545"), "节点 JSON-RPC 地址")
	fs.BoolVar(&a.jsonOut, "json", false, "查询结果以 JSON 输出")
	_ = fs.Parse(os.Args[1:])
	args := fs.Args()
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	if err := a.run(args[0], args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: rwa [全局选项] <命令> [参数]

全局选项:
  --home DIR    钱包目录，默认 ~/.rwa，也可用环境变量 RWA_HOME
  --rpc URL     节点地址，默认 http://127.0.0.1:8545，也可用 RWA_RPC
  --json        查询结果以 JSON 输出

密钥:
  keys new <名字>            生成新账户并加密保存
  keys list                  列出本机账户
  keys show <名字>           显示账户地址和公钥

交易:
  register --from <名字> [--tip N] [--wait]
  pay --from <名字> --to <名字或地址> --amount <金额> [--tip N] [--wait]
      金额可写最小单位（如 1500000）或带 rwc 后缀（如 1.5rwc）

查询:
  status                     链头高度、状态根和交易池
  account <名字或地址>       余额、Nonce 和登记状态
  tx <交易 ID>               交易状态和回执
  block [高度]               区块头和交易列表，省略高度时取链头

状态证明:
  proof get <名字或地址> [--height H] [--out 文件]
  proof verify --file <文件> [--root <状态根>]
      不给 --root 时向节点查询该高度的区块头并比对状态根

口令从环境变量 RWA_PASSWORD 读取，未设置时在终端提示输入。
`)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func defaultHome() string {
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".rwa")
	}
	return ".rwa"
}

func (a *app) run(cmd string, args []string) error {
	switch cmd {
	case "keys":
		return a.keys(args)
	case "register":
		return a.register(args)
	case "pay":
		return a.pay(args)
	case "status":
		return a.status()
	case "account":
		return a.account(args)
	case "tx":
		return a.tx(args)
	case "block":
		return a.block(args)
	case "proof":
		return a.proof(args)
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("未知命令 %q", cmd)
	}
}

func (a *app) keystore() (*wallet.Keystore, error) {
	return wallet.OpenKeystore(filepath.Join(a.home, "keys"))
}

func (a *app) client() *rpc.Client { return rpc.NewClient(a.rpcURL) }

func (a *app) printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

// readPassword 从环境变量或终端取口令。confirm 为 true 时要求输入两次。
func readPassword(confirm bool) ([]byte, error) {
	if v := os.Getenv("RWA_PASSWORD"); v != "" {
		return []byte(v), nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("没有设置 RWA_PASSWORD，且标准输入不是终端")
	}
	fmt.Fprint(os.Stderr, "口令: ")
	pw, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, err
	}
	if confirm {
		fmt.Fprint(os.Stderr, "再输入一次: ")
		again, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return nil, err
		}
		if string(pw) != string(again) {
			return nil, errors.New("两次输入的口令不同")
		}
	}
	if len(pw) == 0 {
		return nil, errors.New("口令不能为空")
	}
	return pw, nil
}

func (a *app) keys(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: rwa keys new|list|show")
	}
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	switch args[0] {
	case "new":
		if len(args) != 2 {
			return errors.New("用法: rwa keys new <名字>")
		}
		pw, err := readPassword(true)
		if err != nil {
			return err
		}
		acc, err := wallet.NewAccount(args[1])
		if err != nil {
			return err
		}
		if err := ks.Save(acc, pw); err != nil {
			return err
		}
		if a.jsonOut {
			return a.printJSON(map[string]any{"name": acc.Name, "address": acc.Address})
		}
		fmt.Printf("账户  %s\n地址  %s\n", acc.Name, acc.Address)
		fmt.Println("私钥已加密保存在本机。口令丢失后无法恢复。")
		return nil
	case "list":
		list, err := ks.List()
		if err != nil {
			return err
		}
		if a.jsonOut {
			out := make([]map[string]any, 0, len(list))
			for _, e := range list {
				out = append(out, map[string]any{"name": e.Name, "address": e.Address})
			}
			return a.printJSON(out)
		}
		if len(list) == 0 {
			fmt.Println("密钥库为空。用 rwa keys new <名字> 创建账户。")
			return nil
		}
		for _, e := range list {
			fmt.Printf("%-16s %s\n", e.Name, e.Address)
		}
		return nil
	case "show":
		if len(args) != 2 {
			return errors.New("用法: rwa keys show <名字>")
		}
		list, err := ks.List()
		if err != nil {
			return err
		}
		for _, e := range list {
			if e.Name == args[1] {
				if a.jsonOut {
					return a.printJSON(map[string]any{"name": e.Name, "address": e.Address, "public_keys": e.Keys})
				}
				fmt.Printf("账户                %s\n", e.Name)
				fmt.Printf("地址                %s\n", e.Address)
				fmt.Printf("ML-DSA-44 公钥      %d 字节\n", len(e.Keys.MLDSAPub))
				fmt.Printf("SLH-DSA-128s 公钥   %d 字节\n", len(e.Keys.SLHDSAPub))
				fmt.Printf("ML-KEM-768 公钥     %d 字节\n", len(e.Keys.KEMPub))
				return nil
			}
		}
		return fmt.Errorf("密钥库里没有账户 %q", args[1])
	default:
		return fmt.Errorf("未知的 keys 子命令 %q", args[0])
	}
}

// txContext 是构造交易前从节点取的信息。
type txContext struct {
	chainID string
	fees    wallet.FeeInputs
	account rpc.Account
}

func (a *app) txContext(addr types.Address, tip uint64) (*txContext, error) {
	c := a.client()
	var params rpc.ChainParams
	if err := c.Call(rpc.MethodParams, nil, &params); err != nil {
		return nil, err
	}
	var acc rpc.Account
	if err := c.Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		return nil, err
	}
	return &txContext{
		chainID: params.ChainID,
		fees:    wallet.FeeInputs{BaseFee: params.Params.BaseFee, RegisterFee: params.Params.RegisterFee, Tip: tip},
		account: acc,
	}, nil
}

func (a *app) loadAccount(name string) (*wallet.Account, error) {
	if name == "" {
		return nil, errors.New("--from 必填")
	}
	ks, err := a.keystore()
	if err != nil {
		return nil, err
	}
	pw, err := readPassword(false)
	if err != nil {
		return nil, err
	}
	return ks.Load(name, pw)
}

// submit 提交交易并按需等待确认。
func (a *app) submit(tx *types.Tx, wait bool) error {
	c := a.client()
	var res rpc.SubmitResult
	if err := c.Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res); err != nil {
		return fmt.Errorf("节点拒绝了交易: %w", err)
	}
	out := map[string]any{
		"txid":     res.TxID,
		"type":     tx.Body.Type.String(),
		"size":     tx.Size(),
		"fee":      tx.Body.Fee,
		"sig_algs": algNames(tx),
		"status":   rpc.TxPending,
	}
	if !a.jsonOut {
		fmt.Printf("交易 ID   %s\n", res.TxID)
		fmt.Printf("类型      %s\n", tx.Body.Type)
		fmt.Printf("签名      %v\n", algNames(tx))
		fmt.Printf("长度      %d 字节\n", tx.Size())
		fmt.Printf("手续费    %d（%s）\n", tx.Body.Fee, types.FormatAmount(tx.Body.Fee))
	}
	if wait {
		info, err := a.waitConfirmed(res.TxID, 60*time.Second)
		if err != nil {
			return err
		}
		out["status"] = info.Status
		out["height"] = info.Height
		if !a.jsonOut {
			fmt.Printf("状态      已确认，高度 %d\n", info.Height)
		}
	} else if !a.jsonOut {
		fmt.Println("状态      已进入交易池")
	}
	if a.jsonOut {
		return a.printJSON(out)
	}
	return nil
}

func algNames(tx *types.Tx) []string {
	var out []string
	for _, alg := range tx.SigAlgs() {
		out = append(out, alg.String())
	}
	return out
}

func (a *app) waitConfirmed(id codec.Hash, timeout time.Duration) (*rpc.Tx, error) {
	c := a.client()
	deadline := time.Now().Add(timeout)
	for {
		var info rpc.Tx
		err := c.Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info)
		if err == nil && info.Status == rpc.TxConfirmed {
			return &info, nil
		}
		var rpcErr *rpc.Error
		if err != nil && !(errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 %s 后交易仍未确认", timeout)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (a *app) register(args []string) error {
	fs := flag.NewFlagSet("register", flag.ExitOnError)
	from := fs.String("from", "", "账户名")
	tip := fs.Uint64("tip", 0, "在最低手续费之上多付的数额（最小单位）")
	wait := fs.Bool("wait", false, "等待交易确认")
	_ = fs.Parse(args)
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	ctx, err := a.txContext(acc.Address, *tip)
	if err != nil {
		return err
	}
	if ctx.account.Registered {
		return errors.New("该账户已登记")
	}
	tx, err := acc.Register(ctx.chainID, ctx.account.PendingNonce, ctx.fees)
	if err != nil {
		return err
	}
	return a.submit(tx, *wait)
}

func (a *app) pay(args []string) error {
	fs := flag.NewFlagSet("pay", flag.ExitOnError)
	from := fs.String("from", "", "付款账户名")
	to := fs.String("to", "", "收款账户名或地址")
	amountStr := fs.String("amount", "", "金额")
	tip := fs.Uint64("tip", 0, "在最低手续费之上多付的数额（最小单位）")
	wait := fs.Bool("wait", false, "等待交易确认")
	_ = fs.Parse(args)
	if *to == "" || *amountStr == "" {
		return errors.New("--to 和 --amount 必填")
	}
	amount, err := types.ParseAmount(*amountStr)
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
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	ctx, err := a.txContext(acc.Address, *tip)
	if err != nil {
		return err
	}
	tx, err := acc.Pay(ctx.chainID, ctx.account.PendingNonce, toAddr, amount, ctx.fees)
	if err != nil {
		return err
	}
	return a.submit(tx, *wait)
}

func (a *app) status() error {
	var s rpc.Status
	if err := a.client().Call(rpc.MethodStatus, nil, &s); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(s)
	}
	fmt.Printf("链 ID       %s\n", s.ChainID)
	fmt.Printf("创世哈希    %s\n", s.GenesisHash)
	fmt.Printf("高度        %d\n", s.Height)
	fmt.Printf("链头区块    %s\n", s.BlockID)
	fmt.Printf("状态根      %s\n", s.StateRoot)
	fmt.Printf("链头时间    %s\n", time.UnixMilli(s.TimeMs).Format(time.RFC3339))
	fmt.Printf("交易池      %d 笔，%d 字节\n", s.MempoolTxs, s.MempoolBytes)
	return nil
}

func (a *app) account(args []string) error {
	if len(args) != 1 {
		return errors.New("用法: rwa account <名字或地址>")
	}
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	addr, err := ks.Resolve(args[0])
	if err != nil {
		return err
	}
	var acc rpc.Account
	if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(acc)
	}
	reg := "未登记"
	if acc.Registered {
		reg = "已登记"
	}
	fmt.Printf("地址        %s\n", acc.Address)
	fmt.Printf("余额        %s（%d）\n", types.FormatAmount(acc.Balance), acc.Balance)
	fmt.Printf("Nonce       %d\n", acc.Nonce)
	if acc.PendingNonce != acc.Nonce {
		fmt.Printf("排队中      %d 笔\n", acc.PendingNonce-acc.Nonce)
	}
	fmt.Printf("公钥        %s\n", reg)
	fmt.Printf("读取高度    %d\n", acc.Height)
	return nil
}

func (a *app) tx(args []string) error {
	if len(args) != 1 {
		return errors.New("用法: rwa tx <交易 ID>")
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	var info rpc.Tx
	if err := a.client().Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(info)
	}
	fmt.Printf("交易 ID     %s\n", info.TxID)
	fmt.Printf("类型        %s\n", info.Type)
	fmt.Printf("发送者      %s\n", info.Sender)
	fmt.Printf("Nonce       %d\n", info.Nonce)
	fmt.Printf("签名        %v\n", info.SigAlgs)
	fmt.Printf("长度        %d 字节\n", info.Size)
	fmt.Printf("手续费      %d（%s）\n", info.Fee, types.FormatAmount(info.Fee))
	if info.Status == rpc.TxConfirmed {
		fmt.Printf("状态        已确认\n")
		fmt.Printf("位置        高度 %d，第 %d 笔（该块共 %d 笔）\n", info.Height, info.Index, info.TxCount)
		fmt.Printf("所在区块    %s\n", info.BlockID)
	} else {
		fmt.Printf("状态        在交易池中，尚未确认\n")
	}
	return nil
}

func (a *app) block(args []string) error {
	var p rpc.BlockParam
	if len(args) == 1 {
		h, err := strconv.ParseUint(args[0], 10, 64)
		if err != nil {
			return errors.New("高度必须是非负整数")
		}
		p.Height = &h
	} else if len(args) > 1 {
		return errors.New("用法: rwa block [高度]")
	}
	var b rpc.Block
	if err := a.client().Call(rpc.MethodBlock, p, &b); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(b)
	}
	h := b.Header
	fmt.Printf("高度        %d\n", h.Height)
	fmt.Printf("区块 ID     %s\n", b.ID)
	fmt.Printf("前块        %s\n", h.PrevHash)
	fmt.Printf("时间        %s\n", time.UnixMilli(h.TimeMs).Format(time.RFC3339))
	fmt.Printf("提议者      %s\n", h.Proposer)
	fmt.Printf("交易根      %s\n", h.TxRoot)
	fmt.Printf("状态根      %s\n", h.StateRoot)
	fmt.Printf("交易        %d 笔，%d 字节\n", b.TxCount, b.TxBytes)
	for i, id := range b.TxIDs {
		fmt.Printf("  %-4d %s\n", i, id)
	}
	return nil
}

func (a *app) proof(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: rwa proof get|verify")
	}
	switch args[0] {
	case "get":
		return a.proofGet(args[1:])
	case "verify":
		return a.proofVerify(args[1:])
	default:
		return fmt.Errorf("未知的 proof 子命令 %q", args[0])
	}
}

func (a *app) proofGet(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: rwa proof get <名字或地址> [--height H] [--out 文件]")
	}
	fs := flag.NewFlagSet("proof get", flag.ExitOnError)
	height := fs.Int64("height", -1, "高度，默认取链头")
	out := fs.String("out", "", "把证明写入文件")
	_ = fs.Parse(args[1:])
	ks, err := a.keystore()
	if err != nil {
		return err
	}
	addr, err := ks.Resolve(args[0])
	if err != nil {
		return err
	}
	p := rpc.StateProofParam{Address: addr}
	if *height >= 0 {
		h := uint64(*height)
		p.Height = &h
	}
	var proof rpc.StateProof
	if err := a.client().Call(rpc.MethodStateProof, p, &proof); err != nil {
		return err
	}
	// 拿到证明先自己验一遍，再交给用户。
	if _, err := verifyStateProof(&proof); err != nil {
		return fmt.Errorf("节点返回的证明未通过校验: %w", err)
	}
	data, err := json.MarshalIndent(proof, "", "  ")
	if err != nil {
		return err
	}
	if *out == "" {
		fmt.Println(string(data))
		return nil
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("证明已写入 %s（高度 %d，%d 字节）\n", *out, proof.Height, len(codec.MustMarshal(&proof.Proof)))
	return nil
}

// verifyStateProof 检查证明把账户记录连到了它声明的状态根，返回解码后的账户。
// 它不检查状态根本身是否可信，那一步由调用方完成。
func verifyStateProof(p *rpc.StateProof) (*state.Account, error) {
	if err := smt.VerifyProof(p.StateRoot, state.AccountPath(p.Address), p.Value, &p.Proof); err != nil {
		return nil, err
	}
	if len(p.Value) == 0 {
		return nil, nil
	}
	acc, err := state.DecodeAccount(p.Value)
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

func (a *app) proofVerify(args []string) error {
	fs := flag.NewFlagSet("proof verify", flag.ExitOnError)
	file := fs.String("file", "", "证明文件")
	rootHex := fs.String("root", "", "从可信渠道取得的状态根（十六进制）")
	_ = fs.Parse(args)
	if *file == "" {
		return errors.New("--file 必填")
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	var proof rpc.StateProof
	dec := json.NewDecoder(bytesReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&proof); err != nil {
		return fmt.Errorf("证明文件格式错误: %w", err)
	}

	// 第一步：状态根必须可信。
	var anchor string
	if *rootHex != "" {
		root, err := codec.ParseHash(*rootHex)
		if err != nil {
			return fmt.Errorf("--root 无效: %w", err)
		}
		if root != proof.StateRoot {
			return errors.New("校验失败：证明里的状态根与 --root 不同")
		}
		anchor = "命令行给出的状态根"
	} else {
		if proof.Height == 0 {
			return errors.New("高度 0 没有区块头可比对，请用 --root 给出创世状态根")
		}
		var b rpc.Block
		if err := a.client().Call(rpc.MethodBlock, rpc.BlockParam{Height: &proof.Height}, &b); err != nil {
			return fmt.Errorf("无法取得高度 %d 的区块头: %w", proof.Height, err)
		}
		if b.Header.StateRoot != proof.StateRoot {
			return fmt.Errorf("校验失败：证明里的状态根与节点上高度 %d 的区块头不同", proof.Height)
		}
		anchor = fmt.Sprintf("节点 %s 上高度 %d 的区块头", a.rpcURL, proof.Height)
	}

	// 第二步：证明必须把账户记录连到这个状态根。
	acc, err := verifyStateProof(&proof)
	if err != nil {
		return fmt.Errorf("校验失败：%w", err)
	}

	if a.jsonOut {
		out := map[string]any{"valid": true, "address": proof.Address, "height": proof.Height, "state_root": proof.StateRoot, "exists": acc != nil}
		if acc != nil {
			out["nonce"], out["balance"], out["registered"] = acc.Nonce, acc.Balance, acc.Registered
		}
		return a.printJSON(out)
	}
	fmt.Println("校验通过")
	fmt.Printf("地址        %s\n", proof.Address)
	fmt.Printf("高度        %d\n", proof.Height)
	fmt.Printf("状态根      %s\n", proof.StateRoot)
	fmt.Printf("状态根来源  %s\n", anchor)
	if acc == nil {
		fmt.Println("结论        该高度下这个地址在状态树里不存在")
		return nil
	}
	reg := "未登记"
	if acc.Registered {
		reg = "已登记"
	}
	fmt.Printf("结论        余额 %s（%d），Nonce %d，%s\n", types.FormatAmount(acc.Balance), acc.Balance, acc.Nonce, reg)
	return nil
}
