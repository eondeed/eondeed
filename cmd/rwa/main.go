// rwa 是命令行钱包。私钥保存在本机密钥库，交易在本地签名后提交给节点。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"eondeed/internal/codec"
	"eondeed/internal/filelock"
	"eondeed/internal/rpc"
	"eondeed/internal/state"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
)

const defaultRPC = "http://127.0.0.1:8545"

// app 保存全局选项。
type app struct {
	home    string
	rpcURL  string
	jsonOut bool
	// stdout 是回执（JSON 或文本）的去处，为空时是标准输出。测试里几个命令同时执行时各用各的。
	stdout io.Writer
	// chain 是已经向 chainURL 这个节点问到的链身份和链参数，见 chainIdentity。
	chain       *chainIdentity
	chainParams *rpc.ChainParams
	chainURL    string
	// opened 是这次命令里已经解锁的账户。重发签发交易之前要用发行人账户把资料包
	// 打开核对，见 checkPackage。
	opened map[types.Address]*wallet.Account
	// claim 是正在执行的交易命令对它的请求的占位，见 claimIntent。
	claim *claim
	// started 是这次命令开始执行的时刻，promised 是它已经为哪条记录许过诺，见 promise。
	started  time.Time
	promised string
	// onLockWait 在本进程开始等别的钱包进程放开一把锁时调用，可以为空。测试用它
	// 确认“这个进程确实等在锁上了”，不靠估计时间。
	onLockWait func()
}

func main() {
	a := &app{}
	fs := flag.NewFlagSet("rwa", flag.ExitOnError)
	fs.Usage = usage
	fs.StringVar(&a.home, "home", envOr("RWA_HOME", defaultHome()), "钱包目录")
	fs.StringVar(&a.rpcURL, "rpc", envOr("RWA_RPC", defaultRPC), "节点 JSON-RPC 地址")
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
  --rpc URL     节点地址，默认 `+defaultRPC+`，也可用 RWA_RPC
  --json        查询结果以 JSON 输出

密钥:
  keys new <名字>            生成新账户并加密保存
  keys list                  列出本机账户
  keys show <名字>           显示账户地址和公钥

交易:
  register --from <名字> [--tip N] [--wait]
  pay --from <名字> --to <名字或地址> --amount <金额> [--tip N] [--wait]
      金额可写最小单位（如 1500000）或带 rwc 后缀（如 1.5rwc）
  tx pending                 还留在钱包里的交易：提交后结果未知，或者当时的命令没有等到结果
  tx resend <交易 ID>        向节点查其中一笔，节点没有就原样重发
  tx forget <交易 ID>        把其中一笔的记录从钱包里去掉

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
	a.started, a.promised = time.Now(), ""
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
	_, err = fmt.Fprintln(a.out(), string(data))
	return err
}

// out 是回执的去处。
func (a *app) out() io.Writer {
	if a.stdout != nil {
		return a.stdout
	}
	return os.Stdout
}

// noExtra 在解析完选项之后确认没有剩下的参数。
//
// 选项解析遇到第一个不是选项的参数就停下，后面的全部不看。--amount 1 RWC --wait
// 这样少了引号的写法，金额成了 1 个最小单位，--wait 也丢了，而交易照样发出去。
// 不接受位置参数的命令因此一律先查这一项。
func noExtra(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}
	return fmt.Errorf("多出了参数 %q，它和它后面的选项都没有生效，命令没有执行。\n"+
		"带空格的值要加引号，例如 --amount \"1 RWC\"", strings.Join(fs.Args(), " "))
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

// chainIdentity 确定一条链：链 ID 加创世哈希。只看链 ID 不够，两条链可以取同一个。
type chainIdentity struct {
	chainID string
	genesis codec.Hash
}

// chainIdentity 向节点问它在哪条链上，连同链参数一起返回。两者都是创世时定下的，
// 一个节点不会变，所以同一个节点只问一次。
func (a *app) chainIdentity() (*chainIdentity, *rpc.ChainParams, error) {
	if a.chain != nil && a.chainURL == a.rpcURL {
		return a.chain, a.chainParams, nil
	}
	c := a.client()
	var params rpc.ChainParams
	if err := c.Call(rpc.MethodParams, nil, &params); err != nil {
		return nil, nil, err
	}
	id := &chainIdentity{chainID: params.ChainID, genesis: params.GenesisHash}
	if id.genesis.IsZero() {
		// 旧版节点的 chain_params 不带创世哈希，从 status 里取。
		var st rpc.Status
		if err := c.Call(rpc.MethodStatus, nil, &st); err != nil {
			return nil, nil, err
		}
		if st.ChainID != params.ChainID {
			return nil, nil, fmt.Errorf("节点先后报告了两个链 ID：%s 和 %s", params.ChainID, st.ChainID)
		}
		id.genesis = st.GenesisHash
	}
	if id.genesis.IsZero() {
		return nil, nil, errors.New("节点没有报告创世哈希，无法确认它在哪条链上")
	}
	a.chain, a.chainParams, a.chainURL = id, &params, a.rpcURL
	return id, &params, nil
}

// txContext 是构造交易前从节点取的信息。
type txContext struct {
	chainID string
	genesis codec.Hash
	params  types.Params
	fees    wallet.FeeInputs
	account rpc.Account
}

func (a *app) txContext(addr types.Address, tip uint64) (*txContext, error) {
	chain, params, err := a.chainIdentity()
	if err != nil {
		return nil, err
	}
	var acc rpc.Account
	if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		return nil, err
	}
	return &txContext{
		chainID: chain.chainID,
		genesis: chain.genesis,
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
	acc, err := ks.Load(name, pw)
	if err != nil {
		return nil, err
	}
	if a.opened == nil {
		a.opened = map[types.Address]*wallet.Account{}
	}
	a.opened[acc.Address] = acc
	return acc, nil
}

// field 是提交交易后要一并显示的一项附加信息。
type field struct {
	key   string // JSON 输出里的键
	label string // 文本输出里的标签，已含对齐用的空格
	value any
}

// 提交后没有得到答复时，向节点查几次这笔交易到了没有；等待确认时，连着几次问不成
// 就放弃。
const probeTries = 3

// probeGap 是两次查询的间隔。测试里会调小。
var probeGap = 500 * time.Millisecond

// 同一个账户的交易命令互相等待的期限。持有锁的进程最多做一次提交（请求超时
// 15 秒）和随后的几次查询。测试里会调小。
var lockWait = 60 * time.Second

// waitTimeout 是 --wait 等待交易确认的期限。测试里会调小。
var waitTimeout = 60 * time.Second

// lockAccount 取得一个账户在这个钱包目录里的提交锁，见 transact。
func (a *app) lockAccount(addr types.Address) (unlock func(), err error) {
	path := filepath.Join(a.outboxDir(), addr.String()+".lock")
	unlock, err = filelock.Lock(path, lockWait, func() {
		fmt.Fprintln(os.Stderr, "另一个钱包进程正在用这个账户提交交易，等它结束……")
		if a.onLockWait != nil {
			a.onLockWait()
		}
	})
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("等了 %s，另一个钱包进程仍在用账户 %s 提交交易。本次没有发出交易，稍后再试", lockWait, addr.Short())
	}
	return unlock, err
}

// draft 是一笔签好了、还没有发出的交易。
type draft struct {
	tx *types.Tx
	// extra 在交易被节点接受之后一并显示。
	extra []field
	// discard 在这笔交易确定没有进过任何节点时调用：没有发出，或者第一次提交就被
	// 明确拒绝。它清掉为这笔交易准备的文件。可以为空。
	discard func()
}

func (d *draft) drop() {
	if d.discard != nil {
		d.discard()
	}
}

// transact 完成一个交易命令：先处理这个账户结果未知的交易，再造一笔新的发出去。
// intent 标识用户的这个请求，见 outbox.go。build 用刚取到的链上信息造出交易并
// 签名，可能被调用不止一次。
//
// 几个钱包进程可能同时用同一个账户（两个终端、脚本里并行的命令）。它们靠这个
// 账户的提交锁互相排斥，规则是两条：
//
//   - 一笔交易从存进 outbox 到节点答复、记录相应更新，全程在锁里。别的进程
//     因此不会把一笔正在提交的交易当成“结果未知”去重发，也不会在它被拒绝、
//     清理的同时把它发到别的节点。
//   - 取链上信息和签名不在锁里（它们可能很慢，不该让别的命令等）。所以存之前
//     在锁里再看一遍 outbox：从上一次检查到现在，这个账户多出了别的交易，
//     就放弃手里这一笔，从头再来。多出来的如果是同一个请求，接着处理它，
//     不另发新的。
//
// 锁在等待确认（--wait）之前放开。
//
// 同样的请求还要多一层：从头到尾一个一个来，见 claimIntent。上面两条防不住两个
// 同样的命令同时启动、谁也没看见对方的记录。
func (a *app) transact(sender types.Address, intent string, wait, forceNew bool, tip uint64, build func(*txContext) (*draft, error)) error {
	c, err := a.claimIntent(sender, intent)
	if err != nil {
		return err
	}
	a.claim = c
	defer a.settleClaim(nil)
	const tries = 3
	for i := 1; ; i++ {
		seen, done, err := a.resumePending(sender, intent, wait, forceNew)
		if done {
			return err
		}
		ctx, err := a.txContext(sender, tip)
		if err != nil {
			return err
		}
		d, err := build(ctx)
		if err != nil {
			return err
		}
		unlock, err := a.lockAccount(sender)
		if err != nil {
			d.drop()
			return err
		}
		now, err := a.pendingOf(sender)
		if err != nil {
			unlock()
			d.drop()
			return err
		}
		raced := false
		// prior 是 outbox 里与手里这一笔同名的记录：交易 ID 只覆盖正文，--new 造出来
		// 的交易序号和手续费都没变的话，它就是留着的那一笔。
		var prior *pendingTx
		name := (&pendingTx{TxID: d.tx.ID(), Genesis: ctx.genesis}).name()
		for _, p := range now {
			raced = raced || !seen[p.name()]
			if p.name() == name {
				prior = p
			}
		}
		if !raced {
			// 别的进程的记录可能来过又走了：它在这期间发出了一笔交易并且正常结束。
			// outbox 里看不出来，节点报告的下一个序号看得出来。
			var acc rpc.Account
			if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: sender}, &acc); err != nil {
				unlock()
				d.drop()
				return fmt.Errorf("提交之前没能向节点核对序号，本次没有发出交易: %w", err)
			}
			raced = acc.PendingNonce != ctx.account.PendingNonce
		}
		if raced {
			unlock()
			d.drop()
			if i == tries {
				return errors.New("这个账户同时有别的钱包进程在提交交易，试了几次都没有排上。本次没有发出交易，稍后再试")
			}
			continue
		}
		if prior != nil {
			// 它以前发出过，可能已经到了别的节点：按原样重发处理，被拒绝也不删记录。
			fmt.Fprintf(os.Stderr, "这一笔与钱包里留着的交易 %s 完全相同（同样的序号和手续费），现在把它原样重发。\n", prior.TxID)
			info, err := a.send(prior, d.tx, true)
			unlock()
			if err != nil {
				return err
			}
			_, err = a.finish(prior, d.tx, wait, false, info)
			return err
		}
		// 先存下来再发：答复丢了的话，这是之后查询和重发的依据。
		rec, err := a.savePending(d.tx, intent, ctx.genesis, d.extra)
		if err != nil {
			unlock()
			d.drop()
			return fmt.Errorf("提交之前没能把交易存进钱包目录: %w", err)
		}
		info, err := a.send(rec, d.tx, false)
		if isRejected(err) {
			d.drop()
		}
		unlock()
		if err != nil {
			return err
		}
		_, err = a.finish(rec, d.tx, wait, true, info)
		return err
	}
}

// send 把 outbox 里的一笔交易发给节点，并按节点的答复更新它的记录 rec。调用者持有
// 这个账户的提交锁。resend 表示这笔交易以前发出过、结果未知，现在是原样重发。
//
// 节点收下了就返回它的状态。记录这时还在，由 finish 在结果明确之后删。
func (a *app) send(rec *pendingTx, tx *types.Tx, resend bool) (*rpc.Tx, error) {
	id := tx.ID()
	var res rpc.SubmitResult
	err := a.client().Call(rpc.MethodSubmit, rpc.SubmitParam{Tx: tx.Raw()}, &res)
	if err == nil {
		// 答复得是这一笔的，状态得是约定的三种之一。对不上就不算得到了答复，
		// 走下面“向节点查”的那条路。
		switch {
		case res.TxID != id:
			err = fmt.Errorf("节点答复的交易 ID 是 %s，不是提交的这一笔", res.TxID.Short())
		case res.Status != "" && res.Status != rpc.TxPending && res.Status != rpc.TxConfirmed:
			err = fmt.Errorf("节点答复的交易状态 %q 不在约定之内", res.Status)
		}
	}
	switch {
	case err == nil:
		if res.Status != rpc.TxConfirmed {
			return &rpc.Tx{TxID: id, Status: rpc.TxPending}, nil
		}
		// 节点说这笔交易早已确认。查一下在哪个高度；查不到也照实报告已确认。
		if info, found, _ := a.lookupTx(id); found && info.Status == rpc.TxConfirmed {
			return info, nil
		}
		return &rpc.Tx{TxID: id, Status: rpc.TxConfirmed}, nil
	case isRejected(err) && resend:
		// 上一次它可能已经进了别的节点的交易池。这个节点现在不收（池满、限流、
		// 余额不够），不说明它在别处也没了，所以记录留着。
		return nil, fmt.Errorf("节点没有接受重发的交易: %w\n"+
			"交易 ID   %s\n"+
			"它上一次发出后可能已经到了别的节点，在它的序号被别的交易用掉之前仍有可能生效。\n%s\n"+
			"确实要放弃它另发一笔，加 --new。", err, id, a.leave(rec, true))
	case isRejected(err):
		// 第一次提交就被拒绝：这笔交易没有进过任何节点的交易池。从存下它到现在
		// 锁一直在自己手里，别的进程也没有机会把它发到别处。
		a.dropPending(rec)
		return nil, fmt.Errorf("节点拒绝了交易: %w", err)
	}
	// 没有得到答复：节点可能已经收到，也可能没有。问一下。
	for i := 0; i < probeTries; i++ {
		if i > 0 {
			time.Sleep(probeGap)
		}
		if info, found, _ := a.lookupTx(id); found {
			fmt.Fprintln(os.Stderr, "提交时没有收到节点的答复，查询后确认节点已经收到这笔交易。")
			return info, nil
		}
	}
	return nil, &unknownResult{id, err, a.leave(rec, true)}
}

// leftover 说明一个命令结束时它那笔交易的记录怎样了。
type leftover int

const (
	// recordGone：记录已经去掉。
	recordGone leftover = iota
	// recordWaiting：交易还没有最终结果，记录留着。
	recordWaiting
	// recordOwed：交易已经确认，但还有别的命令许过的诺没有兑现，记录留着，见 settle。
	recordOwed
)

// finish 显示一笔节点已经收下的交易，要求等待时等到它确认，并决定它在 outbox 里的
// 记录 rec 的去留。info 是已经知道的状态。fresh 表示这笔交易是本次命令新造的；
// 否则它是以前的命令留下的，本次命令是接着处理它。left 报告记录的去留。
//
// 记录只在交易有了最终结果、而且这个结果已经交给调用者之后才删：确定不会上链，
// 或者已确认、并且同一个请求的别的命令也没有指望着它（见 settle）。例外只有一个：
// 本次命令新造、又不要求等待的交易，节点收下就是调用者要的结果，命令正常结束，
// 记录随之删掉。
//
// 其余情况记录都留着：等待途中出错（连接断了、超时），交易 ID 写在错误里；
// 接着处理以前留下的交易，而它还没有确认。留着的记录保证之后同样的命令报告的
// 还是这一笔，不会另发一笔，不论中间执行过别的什么命令，也不论同一个请求的别的
// 命令这时候有没有拿到结果（见 promise）。
//
// 先输出，后删记录。文本回执和 JSON 回执一样，写不出去（标准输出被关掉了、
// 磁盘满了）就返回错误，记录留着：调用者没有拿到结果，再执行同样的命令
// 得到的还是这一笔。
//
// 旧版钱包存的、没有记下创世哈希的记录不在这里删：当前节点上查得到这笔交易，
// 不说明这个节点就在它当初要去的那条链上（链 ID 相同的另一条链上，同一笔交易
// 同样查得到）。这样的记录要用户确认之后才去掉，见 resumePending。
func (a *app) finish(rec *pendingTx, tx *types.Tx, wait, fresh bool, info *rpc.Tx) (left leftover, err error) {
	id, extra := tx.ID(), rec.fields()
	out := map[string]any{
		"txid":     id,
		"type":     tx.Body.Type.String(),
		"size":     tx.Size(),
		"fee":      tx.Body.Fee,
		"sig_algs": algNames(tx),
		"status":   rpc.TxPending,
	}
	confirmed := info != nil && info.Status == rpc.TxConfirmed
	// 文本回执分两段写：交易的几项内容在等待确认之前就给出来，状态等到了再给。
	var text strings.Builder
	unwritten := func(err error) error {
		return &submitted{fmt.Errorf("节点已经收下这笔交易，但回执没能写到标准输出: %w\n交易 ID   %s\n%s", err, id, a.leave(rec, false))}
	}
	flush := func() error {
		if a.jsonOut || text.Len() == 0 {
			return nil
		}
		_, err := io.WriteString(a.out(), text.String())
		text.Reset()
		if err != nil {
			return unwritten(err)
		}
		return nil
	}
	for _, f := range extra {
		out[f.key] = f.value
		fmt.Fprintf(&text, "%s%v\n", f.label, f.value)
	}
	fmt.Fprintf(&text, "交易 ID   %s\n", id)
	fmt.Fprintf(&text, "类型      %s\n", tx.Body.Type)
	fmt.Fprintf(&text, "签名      %v\n", algNames(tx))
	fmt.Fprintf(&text, "长度      %d 字节\n", tx.Size())
	fmt.Fprintf(&text, "手续费    %d（%s）\n", tx.Body.Fee, types.FormatAmount(tx.Body.Fee))
	var waitErr error
	gone := false
	if wait && !confirmed {
		if err := flush(); err != nil {
			return recordWaiting, err
		}
		// 等待确认不占着这个请求：记录还在 outbox 里，同样的命令看得见它。
		a.settleClaim(rec)
		got, err := a.waitConfirmed(id, waitTimeout)
		var dead *deadTx
		switch {
		case err == nil:
			info, confirmed = got, true
		case errors.As(err, &dead):
			// 它的序号已经被别的交易用掉，不会再生效，不必再记着。
			gone = true
			waitErr = fmt.Errorf("%w\n交易 ID   %s", err, id)
		default:
			waitErr = fmt.Errorf("节点已经收下这笔交易，但没能等到它确认: %w\n交易 ID   %s\n%s", err, id, a.leave(rec, false))
		}
	}
	switch {
	case confirmed && info.Height > 0:
		out["status"], out["height"] = rpc.TxConfirmed, info.Height
		fmt.Fprintf(&text, "状态      已确认，高度 %d\n", info.Height)
	case confirmed:
		out["status"] = rpc.TxConfirmed
		fmt.Fprintln(&text, "状态      已确认")
	case gone:
		out["status"] = statusDead
		fmt.Fprintln(&text, "状态      没有上链，也不会再上链")
	default:
		fmt.Fprintln(&text, "状态      已进入交易池")
	}
	// 等待出了错也照样给出回执：交易已经被节点收下，脚本需要它的 ID。
	if a.jsonOut {
		if err := a.printJSON(out); err != nil {
			return recordWaiting, unwritten(err)
		}
	} else if err := flush(); err != nil {
		return recordWaiting, err
	}
	left = recordWaiting
	switch {
	case rec.unbound():
	case gone || (fresh && !wait):
		a.dropPending(rec)
		left = recordGone
	case confirmed:
		left = recordGone
		if a.settle(rec, false) {
			left = recordOwed
		}
	}
	// 记录删掉之后才放开对请求的占位：等着同一个请求的进程靠占位留下的记录找到
	// 这一笔，它不必赶在删除之前读 outbox。
	if !gone {
		a.settleClaim(rec)
	}
	if waitErr != nil {
		return left, &submitted{waitErr}
	}
	return left, nil
}

// statusDead 是回执里“没有上链、以后也不会上链”的状态。节点的接口只有“在交易池里”
// 和“已确认”两种；这一种是钱包根据节点的答复下的结论。
const statusDead = "dead"

// deadTx 表示节点明确答复这笔交易没有上链、以后也不会上链。
type deadTx struct{ reason string }

func (d *deadTx) Error() string { return "交易没有上链，也不会再上链：" + d.reason }

func algNames(tx *types.Tx) []string {
	var out []string
	for _, alg := range tx.SigAlgs() {
		out = append(out, alg.String())
	}
	return out
}

// waitConfirmed 等到一笔交易确认。偶尔问不成（限流、连接断了一下）不算失败，
// 连着 probeTries 次都问不成才放弃。
func (a *app) waitConfirmed(id codec.Hash, timeout time.Duration) (*rpc.Tx, error) {
	deadline := time.Now().Add(timeout)
	evicted := ""
	failures := 0
	for {
		info, err := a.getTx(id)
		if err == nil && info.Status == rpc.TxConfirmed {
			return info, nil
		}
		var rpcErr *rpc.Error
		if err != nil {
			if !(errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeNotFound) {
				if failures++; failures >= probeTries || time.Now().After(deadline) {
					return nil, err
				}
				time.Sleep(probeGap)
				continue
			}
			// 节点说它把这笔交易移出了交易池。序号被别的交易用掉的，不会再上链；
			// 试执行失败的，这个节点不会再打包它，不必再等，但别的节点可能还留着；
			// 只是池满被挤掉的，接着等。
			if d := rpcErr.Data; d != nil && d.Dropped != "" {
				switch {
				case d.Final:
					return nil, &deadTx{d.Dropped}
				case d.Kind == rpc.DroppedFailed:
					return nil, fmt.Errorf("节点试执行这笔交易没有通过，把它移出了交易池：%s\n"+
						"别的节点上可能还留着它：在它的序号被别的交易用掉之前，不能排除它以后上链。"+
						"再提交之前先用 rwa tx %s 查询", d.Dropped, id)
				}
				evicted = d.Dropped
			}
		}
		failures = 0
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
	if err := noExtra(fs); err != nil {
		return err
	}
	acc, err := a.loadAccount(*from)
	if err != nil {
		return err
	}
	return a.transact(acc.Address, intentOf("register"), *wait, *fresh, *tip, func(ctx *txContext) (*draft, error) {
		if ctx.account.Registered {
			return nil, errors.New("该账户已登记")
		}
		tx, err := acc.Register(ctx.chainID, ctx.account.PendingNonce, ctx.fees)
		if err != nil {
			return nil, err
		}
		return &draft{tx: tx}, nil
	})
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
	if err := noExtra(fs); err != nil {
		return err
	}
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
	return a.transact(acc.Address, intentOf("pay", toAddr, amount), *wait, *fresh, *tip, func(ctx *txContext) (*draft, error) {
		tx, err := acc.Pay(ctx.chainID, ctx.account.PendingNonce, toAddr, amount, ctx.fees)
		if err != nil {
			return nil, err
		}
		return &draft{tx: tx}, nil
	})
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
	const usageLine = "用法: rwa tx <交易 ID> | pending | resend <交易 ID> | forget <交易 ID>"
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
	case "forget":
		return a.txForget(args[1:])
	}
	if len(args) != 1 {
		return errors.New(usageLine)
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	info, err := a.getTx(id)
	if err != nil {
		if isNotFound(err) {
			if recs, _ := a.pendingByID(id); len(recs) > 0 {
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
	out := fs.String("out", "", "把证明写入一个新文件（不覆盖已有的文件）")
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
	if err := writeNew(*out, append(data, '\n'), 0o644); err != nil {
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
	if err := noExtra(fs); err != nil {
		return err
	}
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
