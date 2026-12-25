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
	"strings"
	"time"

	"golang.org/x/term"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/state"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
	"eondeed/internal/walletapp"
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
	fs.StringVar(&a.rpcURL, "rpc", envOr("RWA_RPC", walletapp.DefaultRPC), "节点 JSON-RPC 地址")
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
  --rpc URL     节点地址，默认 `+walletapp.DefaultRPC+`，也可用 RWA_RPC
  --json        查询结果以 JSON 输出

密钥:
  keys new <名字>            生成新账户并加密保存
  keys list                  列出本机账户
  keys show <名字>           显示账户地址和公钥

交易:
  register --from <名字> [--tip N] [--wait]
  pay --from <名字> --to <名字或地址> --amount <金额> [--tip N] [--wait]
      金额可写最小单位（如 1500000）或带 rwc 后缀（如 1.5rwc）
  tx pending                 提交后结果未知、还保存在钱包里的交易
  tx resend <交易 ID>        把其中一笔原样重发

  提交时连接中断的话，节点可能已经收到交易。这样的交易会留在钱包里：重新执行
  同样的命令时，钱包先向节点查它，已收到就不再发新的，没收到就原样重发，
  同一个请求不会变成两笔。各交易命令加 --new 可以不管上一笔，另发一笔新的。

仓单:
  asset issue --from <发行人> --holder <名字或地址> --days <存证天数>
              --doc <资料.json> [--file 附件]... [--out 资料包] [--tip N] [--wait]
      签发仓单。资料只留在链下：链上写入承诺，资料加密成资料包，
      授权给发行人和持有人。存证天数达到链的阈值时自动双签。
      --file 可以给多次：文件的 SHA3-384 写进资料，随承诺签名上链，
      文件本身加密后放在资料包里
  asset transfer --from <持有人> --id <资产 ID> --to <名字或地址> [--tip N] [--wait]
  asset redeem --from <持有人> --id <资产 ID> [--tip N] [--wait]
  asset show <资产 ID> [--height H]
  asset list <名字或地址>    账户名下的仓单
  asset history <资产 ID>    仓单从签发到现在的每一步
  asset audit <资产 ID> [--height H] [--out 证据包]
  asset audit --file <证据包> [--root <状态根>]
      取出全部历史交易，逐笔验签并重建仓单，确认没有一步缺签或降级

资料:
  doc verify --package <资料包> --as <名字> [--height H] [--root <状态根>]
             [--proof 证明文件] [--show] [--out 明文文件] [--files-dir 目录]
  doc verify --plain <明文文件> [--height H] [--root <状态根>] [--proof 证明文件] [--show]
      解密资料并对照指定高度的链上承诺，改动一个字段即失败。
      附件逐个核对，--files-dir 把它们存出来
  doc grant --package <资料包> --as <名字> --to <名字或地址> [--out 新资料包]
      把资料包追加授权给另一个账户，例如受让人或审计方

查询:
  status                     链头高度、状态根和交易池
  account <名字或地址>       余额、Nonce 和登记状态
  tx <交易 ID>               交易状态和回执
  block [高度]               区块头、交易列表和提交证书，省略高度时取链头
  consensus                  节点正在进行的那个高度的共识状态
  peers                      节点连着哪些节点，各自到了什么高度

状态证明:
  proof get <名字或地址> [--height H] [--out 文件]
  proof get --asset <资产 ID> [--height H] [--out 文件]
  proof verify --file <文件> [--root <状态根>]
      不给 --root 时向节点查询该高度的区块头并比对状态根

图形钱包:
  serve --stdio              在标准输入输出上提供服务，由图形钱包启动，不需要手工执行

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
	case "consensus":
		return a.consensus()
	case "peers":
		return a.peers()
	case "proof":
		return a.proof(args)
	case "asset":
		return a.asset(args)
	case "doc":
		return a.doc(args)
	case "serve":
		return a.serve(args)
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
	params  types.Params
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
		params:  params.Params,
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

// field 是提交交易后要一并显示的一项附加信息。
type field struct {
	key   string // JSON 输出里的键
	label string // 文本输出里的标签，已含对齐用的空格
	value any
}

// 提交后没有得到答复时，向节点查几次这笔交易到了没有。
const probeTries = 3

// probeGap 是两次查询的间隔。测试里会调小。
var probeGap = 500 * time.Millisecond

// submit 提交一笔新交易并按需等待确认。extra 在交易被节点接受之后才显示。
// intent 标识用户的这个请求，见 outbox.go。
func (a *app) submit(tx *types.Tx, intent string, wait bool, extra ...field) error {
	// 先存下来再发：答复丢了的话，这是之后查询和重发的依据。
	if _, err := a.savePending(tx, intent, extra); err != nil {
		return fmt.Errorf("提交之前没能把交易存进钱包目录: %w", err)
	}
	return a.send(tx, wait, extra, false)
}

// send 把交易发给节点。交易这时已经在 outbox 里，节点明确答复之后才从那里删掉。
// resend 表示这笔交易以前发出过、结果未知，现在是原样重发。
func (a *app) send(tx *types.Tx, wait bool, extra []field, resend bool) error {
	id := tx.ID()
	var res rpc.SubmitResult
	var info *rpc.Tx
	err := a.client().Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res)
	switch {
	case err == nil:
	case isRejected(err) && resend:
		// 上一次它可能已经进了别的节点的交易池。这个节点现在不收（池满、限流、
		// 余额不够），不说明它在别处也没了，所以记录留着。
		return fmt.Errorf("节点没有接受重发的交易: %w\n"+
			"交易 ID   %s\n"+
			"这笔交易仍留在钱包里。它上一次发出后可能已经到了别的节点，在它的序号被别的交易用掉之前仍有可能生效。\n"+
			"稍后重新执行同样的命令会再试一次；确实要放弃它另发一笔，加 --new。", err, id)
	case isRejected(err):
		// 第一次提交就被拒绝：这笔交易没有进过任何节点的交易池。
		a.dropPending(id)
		return fmt.Errorf("节点拒绝了交易: %w", err)
	default:
		// 没有得到答复：节点可能已经收到，也可能没有。问一下。
		found := false
		for i := 0; i < probeTries && !found; i++ {
			if i > 0 {
				time.Sleep(probeGap)
			}
			info, found, _ = a.lookupTx(id)
		}
		if !found {
			return &unknownResult{id, err}
		}
		fmt.Fprintln(os.Stderr, "提交时没有收到节点的答复，查询后确认节点已经收到这笔交易。")
	}
	a.dropPending(id)
	return a.report(tx, wait, extra, info)
}

// report 显示一笔已被节点接受的交易，并按需等待确认。info 是已经查到的状态，可以为空。
func (a *app) report(tx *types.Tx, wait bool, extra []field, info *rpc.Tx) error {
	id := tx.ID()
	out := map[string]any{
		"txid":     id,
		"type":     tx.Body.Type.String(),
		"size":     tx.Size(),
		"fee":      tx.Body.Fee,
		"sig_algs": algNames(tx),
		"status":   rpc.TxPending,
	}
	for _, f := range extra {
		out[f.key] = f.value
		if !a.jsonOut {
			fmt.Printf("%s%v\n", f.label, f.value)
		}
	}
	if !a.jsonOut {
		fmt.Printf("交易 ID   %s\n", id)
		fmt.Printf("类型      %s\n", tx.Body.Type)
		fmt.Printf("签名      %v\n", algNames(tx))
		fmt.Printf("长度      %d 字节\n", tx.Size())
		fmt.Printf("手续费    %d（%s）\n", tx.Body.Fee, types.FormatAmount(tx.Body.Fee))
	}
	confirmed := info != nil && info.Status == rpc.TxConfirmed
	if wait && !confirmed {
		got, err := a.waitConfirmed(id, 60*time.Second)
		if err != nil {
			return &submitted{err}
		}
		info, confirmed = got, true
	}
	if confirmed {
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
	evicted := ""
	for {
		var info rpc.Tx
		err := c.Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info)
		if err == nil && info.Status == rpc.TxConfirmed {
			return &info, nil
		}
		var rpcErr *rpc.Error
		if err != nil {
			if !(errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound) {
				return nil, err
			}
			// 节点说它把这笔交易移出了交易池。序号被别的交易用掉的，不会再上链；
			// 试执行失败的，这个节点不会再打包它，不必再等，但别的节点可能还留着；
			// 只是池满被挤掉的，接着等。
			if d := rpcErr.Data; d != nil && d.Dropped != "" {
				switch {
				case d.Final:
					return nil, fmt.Errorf("交易没有上链，也不会再上链：%s", d.Dropped)
				case d.Kind == rpc.DroppedFailed:
					return nil, fmt.Errorf("节点试执行这笔交易没有通过，把它移出了交易池：%s\n"+
						"别的节点上可能还留着它：在它的序号被别的交易用掉之前，不能排除它以后上链。"+
						"再提交之前先用 rwa tx %s 查询", d.Dropped, id)
				}
				evicted = d.Dropped
			}
		}
		if time.Now().After(deadline) {
			if evicted != "" {
				return nil, fmt.Errorf("等待 %s 后交易仍未确认。节点报告它被移出了交易池：%s", timeout, evicted)
			}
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
	fresh := fs.Bool("new", false, newFlagUsage)
	_ = fs.Parse(args)
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	intent := intentOf("register")
	if done, err := a.resumePending(acc.Address, intent, *wait, *fresh); done {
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
	return a.submit(tx, intent, *wait)
}

const newFlagUsage = "不管上一次结果未知的同一请求，另发一笔新交易"

func (a *app) pay(args []string) error {
	fs := flag.NewFlagSet("pay", flag.ExitOnError)
	from := fs.String("from", "", "付款账户名")
	to := fs.String("to", "", "收款账户名或地址")
	amountStr := fs.String("amount", "", "金额")
	tip := fs.Uint64("tip", 0, "在最低手续费之上多付的数额（最小单位）")
	wait := fs.Bool("wait", false, "等待交易确认")
	fresh := fs.Bool("new", false, newFlagUsage)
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
	intent := intentOf("pay", toAddr, amount)
	if done, err := a.resumePending(acc.Address, intent, *wait, *fresh); done {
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
	return a.submit(tx, intent, *wait)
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
	fmt.Printf("验证者      %d 个\n", s.Validators)
	fmt.Printf("已连接节点  %d 个\n", s.Peers)
	return nil
}

func (a *app) consensus() error {
	var s rpc.ConsensusState
	if err := a.client().Call(rpc.MethodConsensus, nil, &s); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(s)
	}
	role := "只跟随，不投票"
	if s.Validator != nil {
		role = "验证者 " + s.Validator.String()
	}
	fmt.Printf("本节点      %s\n", role)
	fmt.Printf("高度        %d\n", s.Height)
	fmt.Printf("轮次        %d\n", s.Round)
	fmt.Printf("阶段        %s\n", s.Step)
	fmt.Printf("本轮提议者  %s\n", s.Proposer)
	fmt.Printf("预投票      %d / %d\n", s.PrevotePower, s.TotalPower)
	fmt.Printf("预提交      %d / %d\n", s.PrecommitPower, s.TotalPower)
	if s.LockedRound >= 0 {
		fmt.Printf("锁定        第 %d 轮的区块 %s\n", s.LockedRound, s.LockedBlock)
	} else {
		fmt.Printf("锁定        无\n")
	}
	return nil
}

func (a *app) peers() error {
	var info rpc.NetInfo
	if err := a.client().Call(rpc.MethodNetInfo, nil, &info); err != nil {
		return err
	}
	if a.jsonOut {
		return a.printJSON(info)
	}
	if info.NodeID == "" {
		fmt.Println("节点没有联网（单节点运行）")
		return nil
	}
	fmt.Printf("本节点      %s\n", info.NodeID)
	for _, l := range info.Listen {
		fmt.Printf("监听        %s\n", l)
	}
	fmt.Printf("对端节点    %d 个\n", len(info.Peers))
	for _, p := range info.Peers {
		state := "未连接"
		if p.Connected {
			state = "已连接"
		}
		fmt.Printf("  %s  %s  高度 %-6d %s\n", p.ID, state, p.Height, p.Addr)
	}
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
	const usageLine = "用法: rwa tx <交易 ID> | pending | resend <交易 ID>"
	if len(args) == 0 {
		return errors.New(usageLine)
	}
	switch args[0] {
	case "pending":
		if len(args) != 1 {
			return errors.New(usageLine)
		}
		return a.txPending()
	case "resend":
		return a.txResend(args[1:])
	}
	if len(args) != 1 {
		return errors.New(usageLine)
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	var info rpc.Tx
	if err := a.client().Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &info); err != nil {
		if isNotFound(err) {
			if _, perr := a.loadPending(id); perr == nil {
				return fmt.Errorf("节点没有这笔交易。它提交后结果未知，还保存在钱包里，可以用 rwa tx resend %s 原样重发", id)
			}
		}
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
	fmt.Printf("上块证书    %s\n", h.LastCommitHash)
	if c := b.Commit; c != nil {
		fmt.Printf("确认        第 %d 轮，%d 个验证者签名，投票权 %d / %d\n", c.Round, len(c.Signers), c.Power, c.TotalPower)
		for _, v := range c.Signers {
			fmt.Printf("  签名者    %s\n", v)
		}
	}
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
	const usageLine = "用法: rwa proof get <名字或地址> | --asset <资产 ID> [--height H] [--out 文件]"
	fs := flag.NewFlagSet("proof get", flag.ExitOnError)
	assetHex := fs.String("asset", "", "资产 ID；给出时取仓单记录的证明")
	height := fs.Int64("height", -1, "高度，默认取链头")
	out := fs.String("out", "", "把证明写入文件")
	var who string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		who, args = args[0], args[1:]
	}
	_ = fs.Parse(args)
	if (who == "") == (*assetHex == "") || fs.NArg() != 0 {
		return errors.New(usageLine)
	}
	var p rpc.StateProofParam
	if who != "" {
		ks, err := a.keystore()
		if err != nil {
			return err
		}
		addr, err := ks.Resolve(who)
		if err != nil {
			return err
		}
		p.Address = &addr
	} else {
		id, err := codec.ParseHash(*assetHex)
		if err != nil {
			return fmt.Errorf("资产 ID 无效: %w", err)
		}
		p.AssetID = &id
	}
	if *height >= 0 {
		h := uint64(*height)
		p.Height = &h
	}
	var proof rpc.StateProof
	if err := a.client().Call(rpc.MethodStateProof, p, &proof); err != nil {
		return err
	}
	// 拿到证明先自己验一遍，再交给用户。节点返回的证明必须正是所问的那条记录、
	// 所问的那个高度。
	if !sameTarget(&proof, &p) {
		return errors.New("节点返回的证明不是所问的那条记录")
	}
	if p.Height != nil && proof.Height != *p.Height {
		return fmt.Errorf("节点返回的证明是高度 %d 的，不是所问的高度 %d", proof.Height, *p.Height)
	}
	if err := proof.Verify(); err != nil {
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

func sameTarget(proof *rpc.StateProof, p *rpc.StateProofParam) bool {
	switch {
	case p.Address != nil:
		return proof.Address != nil && proof.AssetID == nil && *proof.Address == *p.Address
	case p.AssetID != nil:
		return proof.AssetID != nil && proof.Address == nil && *proof.AssetID == *p.AssetID
	}
	return false
}

// loadProofFile 读取 proof get 保存的证明文件。
func loadProofFile(path string) (*rpc.StateProof, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var proof rpc.StateProof
	dec := json.NewDecoder(bytesReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&proof); err != nil {
		return nil, fmt.Errorf("证明文件格式错误: %w", err)
	}
	return &proof, nil
}

// trustRoot 确认 height 高度的状态根 root 可信，返回可信来源的说明。
// 给了 rootHex 就与它比对；否则向节点取该高度的区块头比对。
func (a *app) trustRoot(height uint64, root codec.Hash, rootHex string) (string, error) {
	if rootHex != "" {
		want, err := codec.ParseHash(rootHex)
		if err != nil {
			return "", fmt.Errorf("--root 无效: %w", err)
		}
		if want != root {
			return "", errors.New("校验失败：证明里的状态根与 --root 不同")
		}
		return "命令行给出的状态根", nil
	}
	if height == 0 {
		return "", errors.New("高度 0 没有区块头可比对，请用 --root 给出创世状态根")
	}
	var b rpc.Block
	if err := a.client().Call(rpc.MethodBlock, rpc.BlockParam{Height: &height}, &b); err != nil {
		return "", fmt.Errorf("无法取得高度 %d 的区块头: %w", height, err)
	}
	if b.Header.StateRoot != root {
		return "", fmt.Errorf("校验失败：证明里的状态根与节点上高度 %d 的区块头不同", height)
	}
	return fmt.Sprintf("节点 %s 上高度 %d 的区块头", a.rpcURL, height), nil
}

func (a *app) proofVerify(args []string) error {
	fs := flag.NewFlagSet("proof verify", flag.ExitOnError)
	file := fs.String("file", "", "证明文件")
	rootHex := fs.String("root", "", "从可信渠道取得的状态根（十六进制）")
	_ = fs.Parse(args)
	if *file == "" {
		return errors.New("--file 必填")
	}
	proof, err := loadProofFile(*file)
	if err != nil {
		return err
	}

	// 第一步：状态根必须可信。
	anchor, err := a.trustRoot(proof.Height, proof.StateRoot, *rootHex)
	if err != nil {
		return err
	}
	// 第二步：证明必须把记录连到这个状态根。
	if err := proof.Verify(); err != nil {
		return fmt.Errorf("校验失败：%w", err)
	}

	out := map[string]any{"valid": true, "height": proof.Height, "state_root": proof.StateRoot, "exists": len(proof.Value) > 0}
	var conclusion string
	if proof.Address != nil {
		out["address"] = proof.Address
		if len(proof.Value) == 0 {
			conclusion = "该高度下这个地址在状态树里不存在"
		} else {
			acc, err := state.DecodeAccount(proof.Value)
			if err != nil {
				return fmt.Errorf("校验失败：%w", err)
			}
			out["nonce"], out["balance"], out["registered"] = acc.Nonce, acc.Balance, acc.Registered
			reg := "未登记"
			if acc.Registered {
				reg = "已登记"
			}
			conclusion = fmt.Sprintf("余额 %s（%d），Nonce %d，%s", types.FormatAmount(acc.Balance), acc.Balance, acc.Nonce, reg)
		}
	} else {
		out["asset_id"] = proof.AssetID
		if len(proof.Value) == 0 {
			conclusion = "该高度下这张仓单在状态树里不存在"
		} else {
			rec, err := types.DecodeAsset(proof.Value)
			if err != nil {
				return fmt.Errorf("校验失败：%w", err)
			}
			view := rpc.NewAsset(*proof.AssetID, proof.Height, rec)
			out["asset"] = view
			conclusion = fmt.Sprintf("持有人 %s，%s，版本 %d，%s，存证 %d 天",
				rec.Holder.Short(), statusName(view.Status), rec.Version, tierName(view.Tier, view.RequiredSigs), rec.RetentionDays)
		}
	}
	if a.jsonOut {
		return a.printJSON(out)
	}
	fmt.Println("校验通过")
	if proof.Address != nil {
		fmt.Printf("地址        %s\n", proof.Address)
	} else {
		fmt.Printf("资产 ID     %s\n", proof.AssetID)
	}
	fmt.Printf("高度        %d\n", proof.Height)
	fmt.Printf("状态根      %s\n", proof.StateRoot)
	fmt.Printf("状态根来源  %s\n", anchor)
	fmt.Printf("结论        %s\n", conclusion)
	return nil
}
