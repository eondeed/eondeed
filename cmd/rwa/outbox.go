package main

// 本文件处理“提交了但不知道结果”的交易。
//
// 提交交易时连接可能在节点答复之前断掉。这时节点可能已经收到了交易，也可能
// 没有。如果用户直接重新执行命令，钱包会按节点报告的下一个序号再造一笔新交易，
// 上一笔其实已经在交易池里的话，两笔都会生效：付了两次款，或者签发了两张仓单。
//
// 所以每笔交易在发出之前先存进钱包目录的 outbox 里。命令正常结束时删掉：节点
// 明确拒绝了它；不要求等待的，节点收下了；要求等待的，等到了确认。命令没有正常
// 结束（提交时没有得到答复，等确认时出了错）的，记录留着。之后再执行交易命令时
// 先处理留着的记录：
//
//   - 同一个请求（同一账户、同样的操作和参数）：先问节点。节点已经收到，
//     就报告那一笔的状态，不再发新的；节点没有收到，就把原来那笔的字节
//     原样重发。同一个请求因此至多生效一次。
//   - 别的请求：说明那一笔的状态，然后照常执行。记录不动。
//
// 留着的记录只在两种情况下删：它的交易有了最终结果（已确认，或者序号被别的交易
// 用掉、不会再上链），并且这个结果已经报告给了同一个请求的调用者；或者它确定
// 不会上链。别的请求、别的钱包进程看到它在节点上，不删它：删了的话，当时的命令
// 再执行一次就会另发一笔。用不着的记录用 rwa tx forget 去掉。
//
// 确实要再发一笔相同的交易时：上一笔已经确认并且报告过了，再执行一次命令；
// 否则加 --new。
//
// 每条记录记着它属于哪条链：链 ID 加创世哈希。当前节点不在那条链上时，
// 这条记录既不查也不发。只看链 ID 不够：两条链取了同一个链 ID 的话，
// 同一笔交易在两边都有效，发错了链就是在另一条链上多付一次。
//
// 几个钱包进程同时用一个账户时怎样互相排斥，见 main.go 里的 transact。

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// pendingTx 是 outbox 里的一笔交易。
type pendingTx struct {
	TxID   codec.Hash    `json:"txid"`
	Type   string        `json:"type"`
	Sender types.Address `json:"sender"`
	Nonce  uint64        `json:"nonce"`
	// Intent 标识用户的请求：同样的操作和参数得到同样的值，与序号、手续费无关。
	Intent  string         `json:"intent"`
	Raw     codec.HexBytes `json:"raw"`
	Created string         `json:"created"`
	RPC     string         `json:"rpc"`
	// Genesis 是这笔交易要发给的那条链的创世哈希。旧版钱包存的记录没有这一项。
	Genesis codec.Hash `json:"genesis_hash"`
	// Fields 是提交成功后要显示的附加信息，重发时照原样显示。
	Fields []savedField `json:"fields,omitempty"`
}

type savedField struct {
	Key   string          `json:"key"`
	Label string          `json:"label"`
	Value json.RawMessage `json:"value"`
}

func (p *pendingTx) fields() []field {
	out := make([]field, 0, len(p.Fields))
	for _, f := range p.Fields {
		dec := json.NewDecoder(bytes.NewReader(f.Value))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			v = string(f.Value)
		}
		out = append(out, field{f.Key, f.Label, v})
	}
	return out
}

// intentOf 把一个请求的要素拼成标识。
func intentOf(parts ...any) string {
	strs := make([]string, len(parts))
	for i, p := range parts {
		strs[i] = fmt.Sprint(p)
	}
	return strings.Join(strs, "|")
}

func (a *app) outboxDir() string { return filepath.Join(a.home, "outbox") }

// name 是一条记录在 outbox 里的文件名，也是它的标识。
//
// 文件名里带着创世哈希的开头：链 ID 相同的两条链上，同样的请求造出来的交易
// 字节完全相同、交易 ID 也相同，它们的记录不能互相覆盖。旧版钱包存的记录没有
// 创世哈希，文件名只有交易 ID。
func (p *pendingTx) name() string {
	if p.Genesis.IsZero() {
		return p.TxID.String() + ".json"
	}
	return p.TxID.String() + "." + p.Genesis.String()[:16] + ".json"
}

func (a *app) pendingPath(p *pendingTx) string { return filepath.Join(a.outboxDir(), p.name()) }

// fieldString 返回一项字符串类型的附加信息，没有时返回空串。
func (p *pendingTx) fieldString(key string) string {
	for _, f := range p.Fields {
		var v string
		if f.Key == key && json.Unmarshal(f.Value, &v) == nil {
			return v
		}
	}
	return ""
}

// elsewhere 说明一条记录为什么不属于当前节点所在的链，属于时返回空串。
// 没有记下创世哈希的旧记录只能比链 ID，见 unbound。
func (p *pendingTx) elsewhere(tx *types.Tx, c *chainIdentity) string {
	switch {
	case tx.Body.ChainID != c.chainID:
		return fmt.Sprintf("发给链 %s 的，当前节点是链 %s", tx.Body.ChainID, c.chainID)
	case !p.Genesis.IsZero() && p.Genesis != c.genesis:
		return fmt.Sprintf("发给另一条链的：链 ID 同样是 %s，创世哈希是 %s，当前节点的是 %s",
			c.chainID, p.Genesis.Short(), c.genesis.Short())
	}
	return ""
}

// unbound 报告一条记录是不是没有记下创世哈希。这样的记录不自动重发。
func (p *pendingTx) unbound() bool { return p.Genesis.IsZero() }

// checkPackage 在重发一笔签发交易之前确认它的资料包还在、还对得上。
//
// 盐只存在于资料包里。资料包丢了而交易上了链，这张仓单就再也无法证明资料
// 与链上的承诺相符。
func (p *pendingTx) checkPackage(tx *types.Tx) error {
	issue, path := tx.Issue(), p.fieldString("package")
	if issue == nil || path == "" {
		return nil
	}
	pkg, err := material.LoadPackage(path)
	switch {
	case err != nil:
	case pkg.Commitment != issue.Commitment:
		err = errors.New("它的承诺与交易里的不一致")
	case pkg.AssetID != types.NewAssetID(tx.Body.ChainID, tx.Body.Sender, tx.Body.Nonce):
		err = errors.New("它是另一张仓单的资料包")
	}
	if err != nil {
		return fmt.Errorf("资料包 %s 不能用: %w", path, err)
	}
	return nil
}

// savePending 在交易发出之前把它存进 outbox。genesis 是它要发给的那条链的创世哈希。
func (a *app) savePending(tx *types.Tx, intent string, genesis codec.Hash, extra []field) (*pendingTx, error) {
	p := &pendingTx{
		TxID: tx.ID(), Type: tx.Body.Type.String(), Sender: tx.Body.Sender, Nonce: tx.Body.Nonce,
		Intent: intent, Raw: tx.Raw(), Created: time.Now().Format(time.RFC3339), RPC: a.rpcURL,
		Genesis: genesis,
	}
	for _, f := range extra {
		v, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		p.Fields = append(p.Fields, savedField{f.key, f.label, v})
	}
	return p, a.writePending(p)
}

// writePending 把一条记录写进 outbox，已有的同一条被替换。
func (a *app) writePending(p *pendingTx) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.outboxDir(), 0o700); err != nil {
		return err
	}
	// 先写临时文件并同步，再改名：断电不会留下半个文件。
	f, err := os.CreateTemp(a.outboxDir(), ".tx-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, a.pendingPath(p))
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (a *app) dropPending(p *pendingTx) { _ = os.Remove(a.pendingPath(p)) }

// readPending 读 outbox 里的一个文件。
func (a *app) readPending(name string) (*pendingTx, error) {
	data, err := os.ReadFile(filepath.Join(a.outboxDir(), name))
	if err != nil {
		return nil, err
	}
	var p pendingTx
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("outbox 里的 %s 无法解析: %w", name, err)
	}
	tx, err := types.DecodeTx(p.Raw)
	if err != nil || tx.ID() != p.TxID || p.name() != name {
		return nil, fmt.Errorf("outbox 里的 %s 已损坏", name)
	}
	return &p, nil
}

// pendingByID 返回 outbox 里交易 ID 是 id 的记录：每条链至多一条。
func (a *app) pendingByID(id codec.Hash) ([]*pendingTx, error) {
	all, err := a.listPending()
	if err != nil {
		return nil, err
	}
	var out []*pendingTx
	for _, p := range all {
		if p.TxID == id {
			out = append(out, p)
		}
	}
	return out, nil
}

// listPending 返回 outbox 里的全部交易，按保存时间排序。
func (a *app) listPending() ([]*pendingTx, error) {
	entries, err := os.ReadDir(a.outboxDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*pendingTx
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		p, err := a.readPending(name)
		if err != nil {
			// 正好被另一个钱包进程处理完删掉了。
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out, nil
}

// pendingOf 返回 outbox 里一个账户的交易。
func (a *app) pendingOf(sender types.Address) ([]*pendingTx, error) {
	all, err := a.listPending()
	if err != nil {
		return nil, err
	}
	var out []*pendingTx
	for _, p := range all {
		if p.Sender == sender {
			out = append(out, p)
		}
	}
	return out, nil
}

// lookupTx 向节点查一笔交易。found 为 false 表示节点明确答复没有这笔交易。
func (a *app) lookupTx(id codec.Hash) (info *rpc.Tx, found bool, err error) {
	var out rpc.Tx
	if err := a.client().Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &out); err != nil {
		if isNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &out, true, nil
}

// unknownResult 表示交易发出后没有得到节点的答复，之后也没能向节点问清楚。
type unknownResult struct {
	id  codec.Hash
	err error
}

func (u *unknownResult) Error() string {
	return fmt.Sprintf("提交交易时出错，无法确定节点是否已收到: %v\n"+
		"交易 ID   %s\n"+
		"这笔交易已保存在钱包里。先执行 rwa tx %s 查询。重新执行同样的命令时，钱包会先向节点查这一笔："+
		"节点已收到就不再发新的，没有收到就把这一笔原样重发，不会变成两笔。",
		u.err, u.id, u.id)
}

func (u *unknownResult) Unwrap() error { return u.err }

// resumePending 在构造新交易之前处理这个账户结果未知的交易。
// done 为 true 时这次命令到此为止，err 是它的结果。否则 seen 是处理之后仍然留在
// outbox 里的这个账户的交易，transact 靠它发现别的进程在这之后新存进来的。
func (a *app) resumePending(sender types.Address, intent string, wait, forceNew bool) (seen map[string]bool, done bool, err error) {
	seen = map[string]bool{}
	mine, err := a.pendingOf(sender)
	if err != nil {
		return nil, true, err
	}
	if len(mine) == 0 {
		return seen, false, nil
	}
	// 这些记录里可能有另一个钱包进程此刻正在提交的：拿到锁再处理。
	unlock, err := a.lockAccount(sender)
	if err != nil {
		return nil, true, err
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	release := func() { unlock(); unlock = nil }
	if mine, err = a.pendingOf(sender); err != nil {
		return nil, true, err
	}
	var chain *chainIdentity
	for _, p := range mine {
		tx, err := types.DecodeTx(p.Raw)
		if err != nil {
			return nil, true, err
		}
		unreachable := func(err error) error {
			return fmt.Errorf("钱包里有一笔结果未知的交易 %s（%s），现在仍无法向节点问清楚: %w", p.TxID, p.Type, err)
		}
		if chain == nil {
			if chain, _, err = a.chainIdentity(); err != nil {
				return nil, true, unreachable(err)
			}
		}
		// 那笔交易是发给另一条链的：这个节点答不了它的状态，留着不动。
		if why := p.elsewhere(tx, chain); why != "" {
			fmt.Fprintf(os.Stderr, "提示：钱包里还有一笔结果未知的交易 %s，它是%s，没有处理它。\n", p.TxID, why)
			seen[p.name()] = true
			continue
		}
		info, found, err := a.lookupTx(p.TxID)
		if err != nil {
			return nil, true, unreachable(err)
		}
		var acc rpc.Account
		if !found {
			if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: sender}, &acc); err != nil {
				return nil, true, unreachable(err)
			}
			if acc.Nonce > p.Nonce {
				// 序号已经用掉了。用掉它的可能正是这一笔：上面查的时候它还没确认，
				// 查账户之前随区块上了链。再查一次才能下结论。
				if info, found, err = a.lookupTx(p.TxID); err != nil {
					return nil, true, unreachable(err)
				}
			}
		}
		same := p.Intent == intent && !forceNew
		switch {
		case found && same:
			fmt.Fprintf(os.Stderr, "这个请求上一次已经发出，节点收到了。下面是那一笔交易，这次没有另发新的。\n")
			if err := p.checkPackage(tx); err != nil {
				fmt.Fprintf(os.Stderr, "注意：%v。交易已经在节点上，撤不回来；请尽快把资料包找回来。\n", err)
			}
			release()
			kept, err := a.finish(p, tx, wait, false, info)
			resumedHint(kept, err)
			return nil, true, err
		case found && p.Intent == intent && info.Status == rpc.TxConfirmed:
			// 加了 --new：用户明说不管上一笔，而它已经有了结果，不必再留着。
			a.dropPending(p)
			fmt.Fprintf(os.Stderr, "提示：上一次同样的请求（交易 %s）%s。按 --new 另发一笔。\n", p.TxID, txStatusText(info))
		case found:
			// 节点有这一笔，但这次执行的是别的请求。记录留着：删了的话，当时的命令
			// 再执行一次就会另发一笔。
			seen[p.name()] = true
			if info.Status == rpc.TxConfirmed {
				fmt.Fprintf(os.Stderr, "提示：之前的交易 %s（%s）%s。当时的命令没有等到这个结果，它的记录还留在钱包里：\n"+
					"重新执行当时的命令会报告它并去掉记录；用不着了，执行 rwa tx forget %s。\n", p.TxID, p.Type, txStatusText(info), p.TxID)
			} else {
				fmt.Fprintf(os.Stderr, "提示：之前的交易 %s（%s）节点已经收到，%s。\n", p.TxID, p.Type, txStatusText(info))
			}
		case p.unbound():
			// 旧版钱包存的记录，只知道链 ID。这个节点没有它，但不能断定这个节点
			// 就在它当初要去的那条链上，所以不重发，也不凭这个节点的序号把它忘掉。
			if same {
				return nil, true, fmt.Errorf("这个请求上一次发出后结果未知（交易 %s）。那条记录是旧版钱包存的，没有记下它属于哪条链，所以没有自动重发。\n"+
					"确认当前节点就在当时那条链上之后，执行 rwa tx resend --same-chain %s；确实要另发一笔，加 --new", p.TxID, p.TxID)
			}
			seen[p.name()] = true
			fmt.Fprintf(os.Stderr, "提示：钱包里还有一笔结果未知的交易 %s（%s），是旧版钱包存的，没有记下它属于哪条链，没有处理它。\n"+
				"确认当前节点就在当时那条链上之后，用 rwa tx resend --same-chain %s 处理。\n", p.TxID, p.Type, p.TxID)
		case acc.Nonce > p.Nonce:
			// 它的序号已经被别的交易用掉，这一笔不可能再生效。只有这时才能把它忘掉。
			a.dropPending(p)
			fmt.Fprintf(os.Stderr, "提示：之前结果未知的交易 %s（%s）没有生效，它的序号已被别的交易使用。\n", p.TxID, p.Type)
		case same:
			if err := p.checkPackage(tx); err != nil {
				return nil, true, fmt.Errorf("这个请求上一次发出后结果未知（交易 %s），本来应当把那一笔原样重发，但是%w。\n"+
					"盐只存在于资料包里，丢了就再也无法证明资料与链上的承诺相符，所以没有重发。\n"+
					"把资料包放回原处再执行本命令；确实不要那一笔了，加 --new 重新签发", p.TxID, err)
			}
			fmt.Fprintf(os.Stderr, "这个请求上一次发出后结果未知，这个节点没有它。现在把那一笔交易原样重发，不另造新的。\n")
			info, err := a.send(p, tx, true)
			release()
			if err != nil {
				return nil, true, err
			}
			kept, err := a.finish(p, tx, wait, false, info)
			resumedHint(kept, err)
			return nil, true, err
		default:
			// 这个节点没有它，不等于别的节点也没有：记录留着，直到它的序号被用掉。
			seen[p.name()] = true
			if acc.PendingNonce == p.Nonce {
				fmt.Fprintf(os.Stderr, "提示：之前结果未知的交易 %s（%s）这个节点没有收到。本次交易使用同一个序号 %d，两笔之中至多一笔生效。\n",
					p.TxID, p.Type, p.Nonce)
			} else {
				fmt.Fprintf(os.Stderr, "注意：之前结果未知的交易 %s（%s）这个节点没有收到，它的序号是 %d，本次交易的序号是 %d。\n"+
					"在序号 %d 被别的交易用掉之前，那一笔仍有可能生效；它留在钱包里，用 rwa tx pending 查看。\n",
					p.TxID, p.Type, p.Nonce, acc.PendingNonce, p.Nonce)
			}
		}
	}
	return seen, false, nil
}

// resumedHint 在接着处理完以前留下的交易之后，告诉用户怎样才能再发一笔相同的。
func resumedHint(kept bool, err error) {
	switch {
	case err != nil:
	case kept:
		fmt.Fprintln(os.Stderr, "它还没有确认，记录留在钱包里：确认之前，同样的命令报告的都是这一笔。确实要再发一笔相同的，加 --new。")
	default:
		fmt.Fprintln(os.Stderr, "确实要再发一笔相同的，请再执行一次本命令。")
	}
}

func txStatusText(info *rpc.Tx) string {
	if info.Status == rpc.TxConfirmed {
		return fmt.Sprintf("已在高度 %d 确认", info.Height)
	}
	return "正在交易池里等待确认"
}

// txPending 列出 outbox 里结果未知的交易。
func (a *app) txPending() error {
	all, err := a.listPending()
	if err != nil {
		return err
	}
	if a.jsonOut {
		if all == nil {
			all = []*pendingTx{}
		}
		return a.printJSON(all)
	}
	if len(all) == 0 {
		fmt.Println("钱包里没有留着的交易。")
		return nil
	}
	for _, p := range all {
		fmt.Printf("%s  %-8s 发送者 %s  序号 %d  %s\n", p.TxID, p.Type, p.Sender.Short(), p.Nonce, p.Created)
	}
	fmt.Println("这些交易提交后结果未知，或者当时的命令没有等到结果。重新执行当时的命令会接着处理。")
	fmt.Println("rwa tx <交易 ID> 查询；rwa tx resend <交易 ID> 向节点查，节点没有就原样重发；rwa tx forget <交易 ID> 去掉记录。")
	return nil
}

// txForget 把 outbox 里的一条记录去掉，不问节点。
//
// 记录平时由钱包自己清理。清不掉的有这几种：它属于另一条链（测试链用同一个
// 链 ID 重新创世之后，旧链的记录）；它是旧版钱包存的，当初那条链已经不在了；
// 交易早已确认，而用户不打算再执行当时的命令。
func (a *app) txForget(args []string) error {
	fs := flag.NewFlagSet("tx forget", flag.ExitOnError)
	genesis := fs.String("genesis", "", "同一个交易 ID 在几条链上各有一条记录时：要去掉的那一条的创世哈希（开头几位即可）")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("用法: rwa tx forget [--genesis <创世哈希>] <交易 ID>")
	}
	id, err := codec.ParseHash(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	recs, err := a.pendingByID(id)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return errors.New("钱包里没有这笔交易的记录")
	}
	// 这笔交易可能正由另一个钱包进程处理：拿到锁之后重新读一遍再动它。
	unlock, err := a.lockAccount(recs[0].Sender)
	if err != nil {
		return err
	}
	defer unlock()
	if recs, err = a.pendingByID(id); err != nil {
		return err
	}
	var picked []*pendingTx
	for _, r := range recs {
		if *genesis == "" || (!r.Genesis.IsZero() && strings.HasPrefix(r.Genesis.String(), strings.ToLower(*genesis))) {
			picked = append(picked, r)
		}
	}
	switch {
	case len(picked) == 0:
		return errors.New("钱包里没有符合条件的记录（可能刚刚由另一个钱包进程处理完了）")
	case len(picked) > 1:
		msg := "这个交易 ID 在几条链上各有一条记录，用 --genesis 指明要去掉哪一条："
		for _, r := range picked {
			if r.Genesis.IsZero() {
				msg += "\n  旧版钱包存的，没有记下创世哈希（去掉它要先去掉别的几条）"
			} else {
				msg += "\n  创世哈希 " + r.Genesis.String()
			}
		}
		return errors.New(msg)
	}
	p := picked[0]
	a.dropPending(p)
	fmt.Fprintf(os.Stderr, "已经去掉交易 %s（%s，序号 %d）的记录。\n"+
		"钱包不再记得它。它如果还没有上链，在序号 %d 被别的交易用掉之前仍有可能上链；"+
		"再执行当时的命令会另发一笔。\n", p.TxID, p.Type, p.Nonce, p.Nonce)
	if path := p.fieldString("package"); path != "" {
		fmt.Fprintf(os.Stderr, "它的资料包没有动：%s\n", path)
	}
	return nil
}

// txResend 把 outbox 里的一笔交易原样重发。
func (a *app) txResend(args []string) error {
	fs := flag.NewFlagSet("tx resend", flag.ExitOnError)
	sameChain := fs.Bool("same-chain", false, "这条记录是旧版钱包存的、没有记下创世哈希时：确认当前节点就在它当初要去的那条链上")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("用法: rwa tx resend [--same-chain] <交易 ID>")
	}
	id, err := codec.ParseHash(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	recs, err := a.pendingByID(id)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return errors.New("钱包里没有保存这笔交易。只有提交后结果未知的交易才会留在钱包里")
	}
	// 这笔交易可能正由另一个钱包进程提交：拿到锁之后重新读一遍再动它。
	unlock, err := a.lockAccount(recs[0].Sender)
	if err != nil {
		return err
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	if recs, err = a.pendingByID(id); err != nil {
		return err
	}
	if len(recs) == 0 {
		return errors.New("这笔交易刚刚由另一个钱包进程处理完了，用 rwa tx " + id.String() + " 查询")
	}
	tx, err := types.DecodeTx(recs[0].Raw)
	if err != nil {
		return err
	}
	chain, _, err := a.chainIdentity()
	if err != nil {
		return err
	}
	// 同一个交易 ID 可能各条链有一条记录：找属于当前这条链的。
	var p, legacy *pendingTx
	why := ""
	for _, r := range recs {
		switch w := r.elsewhere(tx, chain); {
		case w != "":
			why = w
		case r.unbound():
			legacy = r
		default:
			p = r
		}
	}
	switch {
	case p != nil:
	case legacy != nil && !*sameChain:
		return fmt.Errorf("这条记录是旧版钱包存的，没有记下它属于哪条链，只知道链 ID 是 %s。\n"+
			"当前节点的创世哈希是 %s。确认它就是当时那条链之后，加 --same-chain 再执行", chain.chainID, chain.genesis)
	case legacy != nil:
		// 用户确认了：把这条记录认定为当前这条链的，之后和别的记录一样处理。
		bound := *legacy
		bound.Genesis = chain.genesis
		if err := a.writePending(&bound); err != nil {
			return err
		}
		a.dropPending(legacy)
		p = &bound
	default:
		return fmt.Errorf("这笔交易是%s。没有重发：同一笔交易在链 ID 相同的另一条链上同样有效，发过去就是在那条链上再做一次", why)
	}
	info, found, err := a.lookupTx(id)
	if err != nil {
		return err
	}
	if found {
		fmt.Fprintln(os.Stderr, "节点已经有这笔交易，不需要重发。")
	} else {
		if err := p.checkPackage(tx); err != nil {
			return fmt.Errorf("没有重发：%w。盐只存在于资料包里，丢了就再也无法证明资料与链上的承诺相符。把资料包放回原处再试", err)
		}
		if info, err = a.send(p, tx, true); err != nil {
			return err
		}
	}
	unlock()
	unlock = nil
	kept, err := a.finish(p, tx, false, false, info)
	if kept && err == nil {
		fmt.Fprintln(os.Stderr, "它还没有确认，记录留在钱包里。确认之后再执行一次本命令（或者当时的命令）会报告结果并去掉记录。")
	}
	return err
}
