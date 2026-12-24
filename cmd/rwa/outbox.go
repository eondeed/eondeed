package main

// 本文件处理“提交了但不知道结果”的交易。
//
// 提交交易时连接可能在节点答复之前断掉。这时节点可能已经收到了交易，也可能
// 没有。如果用户直接重新执行命令，钱包会按节点报告的下一个序号再造一笔新交易，
// 上一笔其实已经在交易池里的话，两笔都会生效：付了两次款，或者签发了两张仓单。
//
// 所以每笔交易在发出之前先存进钱包目录的 outbox 里，得到节点的明确答复
// （接受或拒绝）之后才删掉。留在 outbox 里的就是结果未知的交易。之后再执行
// 交易命令时先处理它们：
//
//   - 同一个请求（同一账户、同样的操作和参数）：先问节点。节点已经收到，
//     就报告那一笔的状态，不再发新的；节点没有收到，就把原来那笔的字节
//     原样重发。同一个请求因此至多生效一次。
//   - 别的请求：说明那一笔的状态，然后照常执行。
//
// 确实要再发一笔相同的交易时，再执行一次命令（上一笔的结果此时已经清楚），
// 或者加 --new。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"eondeed/internal/codec"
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

func (a *app) pendingPath(id codec.Hash) string {
	return filepath.Join(a.outboxDir(), id.String()+".json")
}

// savePending 在交易发出之前把它存进 outbox。
func (a *app) savePending(tx *types.Tx, intent string, extra []field) (*pendingTx, error) {
	p := &pendingTx{
		TxID: tx.ID(), Type: tx.Body.Type.String(), Sender: tx.Body.Sender, Nonce: tx.Body.Nonce,
		Intent: intent, Raw: tx.Raw(), Created: time.Now().Format(time.RFC3339), RPC: a.rpcURL,
	}
	for _, f := range extra {
		v, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		p.Fields = append(p.Fields, savedField{f.key, f.label, v})
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.outboxDir(), 0o700); err != nil {
		return nil, err
	}
	// 先写临时文件并同步，再改名：断电不会留下半个文件。
	f, err := os.CreateTemp(a.outboxDir(), ".tx-*.tmp")
	if err != nil {
		return nil, err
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
		err = os.Rename(tmp, a.pendingPath(p.TxID))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return p, nil
}

func (a *app) dropPending(id codec.Hash) { _ = os.Remove(a.pendingPath(id)) }

func (a *app) loadPending(id codec.Hash) (*pendingTx, error) {
	data, err := os.ReadFile(a.pendingPath(id))
	if err != nil {
		return nil, err
	}
	var p pendingTx
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("outbox 里的 %s 无法解析: %w", id.Short(), err)
	}
	tx, err := types.DecodeTx(p.Raw)
	if err != nil || tx.ID() != id || p.TxID != id {
		return nil, fmt.Errorf("outbox 里的 %s 已损坏", id.Short())
	}
	return &p, nil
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
		id, err := codec.ParseHash(strings.TrimSuffix(name, ".json"))
		if err != nil {
			continue
		}
		p, err := a.loadPending(id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created < out[j].Created })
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
// done 为 true 时这次命令到此为止，err 是它的结果。
func (a *app) resumePending(sender types.Address, intent string, wait, forceNew bool) (done bool, err error) {
	all, err := a.listPending()
	if err != nil {
		return true, err
	}
	chainID := ""
	for _, p := range all {
		if p.Sender != sender {
			continue
		}
		tx, err := types.DecodeTx(p.Raw)
		if err != nil {
			return true, err
		}
		// 那笔交易是发给另一条链的：这个节点答不了它的状态，留着不动。
		if chainID == "" {
			var params rpc.ChainParams
			if err := a.client().Call(rpc.MethodParams, nil, &params); err != nil {
				return true, fmt.Errorf("钱包里有一笔结果未知的交易 %s（%s），现在连不上节点，无法问清楚: %w", p.TxID, p.Type, err)
			}
			chainID = params.ChainID
		}
		if tx.Body.ChainID != chainID {
			fmt.Fprintf(os.Stderr, "提示：钱包里还有一笔发给链 %s 的交易 %s 结果未知，当前节点是链 %s，没有处理它。\n",
				tx.Body.ChainID, p.TxID, chainID)
			continue
		}
		unreachable := func(err error) error {
			return fmt.Errorf("钱包里有一笔结果未知的交易 %s（%s），现在仍无法向节点问清楚: %w", p.TxID, p.Type, err)
		}
		info, found, err := a.lookupTx(p.TxID)
		if err != nil {
			return true, unreachable(err)
		}
		var acc rpc.Account
		if !found {
			if err := a.client().Call(rpc.MethodAccount, rpc.AddressParam{Address: sender}, &acc); err != nil {
				return true, unreachable(err)
			}
			if acc.Nonce > p.Nonce {
				// 序号已经用掉了。用掉它的可能正是这一笔：上面查的时候它还没确认，
				// 查账户之前随区块上了链。再查一次才能下结论。
				if info, found, err = a.lookupTx(p.TxID); err != nil {
					return true, unreachable(err)
				}
			}
		}
		same := p.Intent == intent && !forceNew
		switch {
		case found:
			a.dropPending(p.TxID)
			if same {
				fmt.Fprintf(os.Stderr, "这个请求上一次已经发出，节点收到了。下面是那一笔交易，这次没有另发新的。\n"+
					"确实要再发一笔相同的，请再执行一次本命令。\n")
				return true, a.report(tx, wait, p.fields(), info)
			}
			fmt.Fprintf(os.Stderr, "提示：之前结果未知的交易 %s（%s）节点已经收到，%s。\n", p.TxID, p.Type, txStatusText(info))
		case acc.Nonce > p.Nonce:
			// 它的序号已经被别的交易用掉，这一笔不可能再生效。只有这时才能把它忘掉。
			a.dropPending(p.TxID)
			fmt.Fprintf(os.Stderr, "提示：之前结果未知的交易 %s（%s）没有生效，它的序号已被别的交易使用。\n", p.TxID, p.Type)
		case same:
			fmt.Fprintf(os.Stderr, "这个请求上一次发出后结果未知，这个节点没有它。现在把那一笔交易原样重发，不另造新的。\n")
			return true, a.send(tx, wait, p.fields(), true)
		default:
			// 这个节点没有它，不等于别的节点也没有：记录留着，直到它的序号被用掉。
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
	return false, nil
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
		fmt.Println("没有结果未知的交易。")
		return nil
	}
	for _, p := range all {
		fmt.Printf("%s  %-8s 发送者 %s  序号 %d  %s\n", p.TxID, p.Type, p.Sender.Short(), p.Nonce, p.Created)
	}
	fmt.Println("用 rwa tx <交易 ID> 查询，用 rwa tx resend <交易 ID> 原样重发。")
	return nil
}

// txResend 把 outbox 里的一笔交易原样重发。
func (a *app) txResend(args []string) error {
	if len(args) != 1 {
		return errors.New("用法: rwa tx resend <交易 ID>")
	}
	id, err := codec.ParseHash(args[0])
	if err != nil {
		return fmt.Errorf("交易 ID 无效: %w", err)
	}
	p, err := a.loadPending(id)
	if err != nil {
		if os.IsNotExist(err) {
			return errors.New("钱包里没有保存这笔交易。只有提交后结果未知的交易才会留在钱包里")
		}
		return err
	}
	tx, err := types.DecodeTx(p.Raw)
	if err != nil {
		return err
	}
	if info, found, err := a.lookupTx(id); err != nil {
		return err
	} else if found {
		a.dropPending(id)
		fmt.Fprintln(os.Stderr, "节点已经有这笔交易，不需要重发。")
		return a.report(tx, false, p.fields(), info)
	}
	return a.send(tx, false, p.fields(), true)
}
