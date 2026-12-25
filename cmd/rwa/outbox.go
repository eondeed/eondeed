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
// 留着的记录只在两种情况下删：它的交易已经确认，这个结果报告给了同一个请求的
// 调用者，而且没有别的调用者还在指望这条记录；或者它确定不会上链。别的请求看到它
// 在节点上，不删它：删了的话，当时的命令再执行一次就会另发一笔。用不着的记录用
// rwa tx forget 去掉。
//
// “还在指望”的意思是：同一个请求可能有几个命令同时在跑，其中一个没有拿到结果就
// 结束了，它告诉使用者“重新执行同样的命令，报告的还是这一笔”。另一个这时拿到了
// 确认、把记录删掉，那位使用者照着做就会另付一笔。所以每许一次这样的诺都记进记录
// 里，由许诺之后才启动的命令来兑现，全部兑现了才删，见 promise 和 settle。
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
	"slices"
	"sort"
	"strings"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/filelock"
	"eondeed/internal/material"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
	"eondeed/internal/wallet"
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
	// Promised 是还没有兑现的承诺，每一项是许下的时刻，见 promise。
	Promised []time.Time `json:"promised,omitempty"`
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

// intentMatches 报告一条记录里的请求标识是否说的就是它保存的交易。签发的标识里还有
// 资料的哈希，从交易里得不出来，这里只看它的格式；内容在 checkPackage 里核对。
func intentMatches(intent string, tx *types.Tx) bool {
	switch b := &tx.Body; b.Type {
	case types.TxRegister:
		return intent == intentOf("register")
	case types.TxPay:
		return intent == intentOf("pay", tx.Pay().To, tx.Pay().Amount)
	case types.TxTransfer:
		return intent == intentOf("transfer", tx.Transfer().AssetID, tx.Transfer().To)
	case types.TxRedeem:
		return intent == intentOf("redeem", tx.Redeem().AssetID)
	case types.TxIssue:
		doc, ok := strings.CutPrefix(intent, intentOf("issue", tx.Issue().Holder, tx.Issue().RetentionDays, ""))
		_, err := codec.ParseHash(doc)
		return ok && err == nil
	}
	return false
}

// docDigest 是签发请求的标识里代表资料的那一项。附件的 SHA3-384 在资料里，所以换了
// 附件也算不同的请求。
func docDigest(doc []byte) codec.Hash { return codec.Sum("rwa/wallet/intent", doc) }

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

// checkPackage 在重发一笔签发交易之前确认它的资料包还在、还对得上、还打得开。
//
// 盐只存在于资料包里。资料包丢了、坏了而交易上了链，这张仓单就再也无法证明资料
// 与链上的承诺相符。
//
// issuer 是已经解锁的发行人账户，用它把资料包实际打开：打开时会用解出来的盐和
// 资料重算承诺，附件再逐个解开，对照资料里登记的长度和 SHA3-384。文件格式完好、
// 声明的承诺也没变、只是密文坏了的资料包，只有这样才查得出来。issuer 为空时只核对
// 资料包自己声明的内容。
//
// 签发交易都带着资料包。记录里没有写它在哪里，说明记录缺了内容，同样不能重发。
func (p *pendingTx) checkPackage(tx *types.Tx, issuer *wallet.Account) error {
	issue, path := tx.Issue(), p.fieldString("package")
	if issue == nil {
		return nil
	}
	if path == "" {
		return errors.New("这条记录缺了内容：没有写资料包在哪里，无法核对")
	}
	pkg, err := material.LoadPackage(path)
	switch {
	case err != nil:
	case pkg.Commitment != issue.Commitment:
		err = errors.New("它的承诺与交易里的不一致")
	case pkg.AssetID != types.NewAssetID(tx.Body.ChainID, tx.Body.Sender, tx.Body.Nonce):
		err = errors.New("它是另一张仓单的资料包")
	case issuer != nil:
		content, oerr := pkg.Open(issuer.Address, issuer.KEM())
		if oerr != nil {
			err = fmt.Errorf("用发行人账户打不开它（%w）", oerr)
		} else if _, oerr = pkg.OpenFiles(content, nil); oerr != nil {
			err = oerr
		} else if p.Intent != intentOf("issue", issue.Holder, issue.RetentionDays, docDigest(content.Doc)) {
			err = errors.New("它的资料与记录里的请求不一致")
		}
	}
	if err != nil {
		return fmt.Errorf("资料包 %s 不能用: %w", path, err)
	}
	return nil
}

// issuerFor 取得核对一笔签发交易的资料包要用的发行人账户，见 checkPackage。
// 不是签发交易，或者记录里没有写资料包在哪里（checkPackage 会报错）时返回空。
// 账户这次命令里还没有解锁的话，在这里解锁。
func (a *app) issuerFor(p *pendingTx, tx *types.Tx) (*wallet.Account, error) {
	if tx.Issue() == nil || p.fieldString("package") == "" {
		return nil, nil
	}
	if acc := a.opened[p.Sender]; acc != nil {
		return acc, nil
	}
	ks, err := a.keystore()
	if err != nil {
		return nil, err
	}
	entries, err := ks.List()
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Address == p.Sender {
			fmt.Fprintf(os.Stderr, "这是一笔签发交易：重发之前要用发行人账户 %s 把资料包打开核对。\n", e.Name)
			return a.loadAccount(e.Name)
		}
	}
	return nil, fmt.Errorf("这是一笔签发交易，重发之前要用发行人账户把资料包打开核对，而这个钱包目录里没有账户 %s。没有重发", p.Sender.Short())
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
func (a *app) writePending(p *pendingTx) error { return writeRecord(a.pendingPath(p), p) }

// writeRecord 把一条记录写到 path，已有的文件被替换。
func writeRecord(path string, p *pendingTx) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// 先写临时文件并同步，再改名：断电不会留下半个文件。
	f, err := os.CreateTemp(dir, ".tx-*.tmp")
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
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (a *app) dropPending(p *pendingTx) { _ = os.Remove(a.pendingPath(p)) }

// promise 在一个命令没有拿到结果就要结束、而它要告诉使用者“重新执行同样的命令，
// 报告的还是这一笔”时调用：把这个承诺记进这笔交易的记录。locked 表示调用者已经持有
// 这个账户的提交锁。返回错误时不能对使用者这样说。
//
// 记录这时可能已经不在：同一个请求的另一个命令拿到了确认，把它删了。这里把它存回
// 去。一次命令至多许一次诺；它自己要是来兑现以前的承诺的，就换成新的一项，总数不变。
func (a *app) promise(rec *pendingTx, locked bool) error {
	if a.promised == rec.name() {
		return nil
	}
	if !locked {
		unlock, err := a.lockAccount(rec.Sender)
		if err != nil {
			return err
		}
		defer unlock()
	}
	cur, err := a.readPending(rec.name())
	if os.IsNotExist(err) {
		again := *rec
		again.Promised = nil // 以前的承诺都已经兑现，记录才会被删掉。
		cur, err = &again, nil
	}
	if err != nil {
		return err
	}
	cur.Promised = append(redeemed(cur.Promised, a.started), time.Now())
	if err := a.writePending(cur); err != nil {
		return err
	}
	a.promised = rec.name()
	return nil
}

// leave 许下承诺，返回要写进错误信息里的话：接下来该怎么办。
func (a *app) leave(rec *pendingTx, locked bool) string {
	if err := a.promise(rec, locked); err != nil {
		return fmt.Sprintf("没能把它留在钱包里（%v）。先用 rwa tx %s 查询它的结果，不要直接重新执行：那样可能另发一笔。", err, rec.TxID)
	}
	return fmt.Sprintf("它仍留在钱包里。先用 rwa tx %s 查询。重新执行同样的命令时，钱包会先向节点查这一笔："+
		"节点已收到就报告它，没有收到就把它原样重发，不会另发一笔。", rec.TxID)
}

// settle 在一笔交易已经确认、并且结果交给了调用者之后处理它的记录：兑现一项承诺，
// 没有剩下的就把记录删掉。owed 为 true 表示还有承诺没有兑现，记录留着。
func (a *app) settle(rec *pendingTx, locked bool) (owed bool) {
	stay := func(err error) bool {
		// 多留一条记录只会让同样的命令再报告一次这一笔，删错了会多付一笔。
		fmt.Fprintf(os.Stderr, "注意：没能去掉交易 %s 的记录（%v）。\n", rec.TxID, err)
		return true
	}
	if !locked {
		unlock, err := a.lockAccount(rec.Sender)
		if err != nil {
			return stay(err)
		}
		defer unlock()
	}
	cur, err := a.readPending(rec.name())
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return stay(err)
	}
	if cur.Promised = redeemed(cur.Promised, a.started); len(cur.Promised) == 0 {
		a.dropPending(cur)
		return false
	}
	if err := a.writePending(cur); err != nil {
		return stay(err)
	}
	fmt.Fprintf(os.Stderr, "交易 %s 的记录还留在钱包里：另有一个同样的命令没有拿到结果就结束了，它的使用者会重新执行，到时报告的应当还是这一笔。\n"+
		"确实要再发一笔相同的，加 --new；用不着这条记录了，执行 rwa tx forget %s。\n", rec.TxID, rec.TxID)
	return true
}

// redeemed 返回 started 时刻启动的命令兑现一项承诺之后还剩下的。
//
// 承诺说的是“重新执行”，所以只有许诺之后才启动的命令算数：许诺之前就在跑的那些，
// 它们的使用者不是听了这句话才执行的。有几项时兑现最早的一项。
func redeemed(promised []time.Time, started time.Time) []time.Time {
	first := -1
	for i, at := range promised {
		if at.Before(started) && (first < 0 || at.Before(promised[first])) {
			first = i
		}
	}
	if first < 0 {
		return promised
	}
	return slices.Delete(slices.Clone(promised), first, first+1)
}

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
	// 发送者、序号、类型和请求都能从交易本身得出，记录里另存的一份只是为了查找方便。
	// 两边对不上时不猜哪一边对，也不当它不存在：按发送者或者按请求找记录时漏掉它，
	// 同一个请求就会另造一笔。
	if tx.Body.Sender != p.Sender || tx.Body.Nonce != p.Nonce || tx.Body.Type.String() != p.Type || !intentMatches(p.Intent, tx) {
		return nil, fmt.Errorf("outbox 里的 %s 已损坏：记录里的发送者、序号、类型或请求与它保存的交易不一致。\n"+
			"这条记录原本用来拦住重复提交，所以没有继续。它保存的交易 ID 是 %s，先用 rwa tx %s 查它的结果；\n"+
			"确认用不着之后，把文件 %s 移走", name, p.TxID, p.TxID, filepath.Join(a.outboxDir(), name))
	}
	return &p, nil
}

// claim 是一个钱包进程对一个请求的占位，见 claimIntent。
type claim struct {
	// note 是记下“这个请求报告的是哪一笔交易”的文件。
	note string
	// left 是本进程等的那个进程留下的交易，没有时为 nil。
	left    *pendingTx
	release func()
}

// claimNoteKept 是占位留下的记录保留多久。它只对此刻正在等同一个请求的进程有用，
// 等的期限是 lockWait。
const claimNoteKept = 10 * time.Minute

// claimIntent 让同一个钱包目录里处理同一个请求的进程一个一个来。
//
// 提交锁只管“存进 outbox、提交、更新记录”这一段。两个同样的命令同时启动时，
// 谁也看不见对方的记录：各自取了序号、签了名，先拿到提交锁的那个发出去、正常
// 结束、删掉记录；后一个拿到锁，看到的只是序号变了，于是换一个序号再发一笔。
// 同一个请求就付了两次。
//
// 所以交易命令从头到尾（等待确认除外）占着这个请求。后来的进程等着；等到之后，
// 前一个进程如果为这个请求报告过一笔交易，那一笔记在 left 里，后来的进程接着
// 处理它（见 resumePending），不另造新的。没有等过的进程不看这份记录：两个同样
// 的命令先后执行仍然是两笔交易。
//
// 占位是一把文件锁，进程退出或崩溃时自动放开。锁文件按请求分，留在
// outbox/claims 里不删（见 filelock）；记录过了 claimNoteKept 就清掉。
func (a *app) claimIntent(sender types.Address, intent string) (*claim, error) {
	dir := filepath.Join(a.outboxDir(), "claims")
	base := filepath.Join(dir, sender.String()+"."+codec.Sum("rwa/wallet/claim", []byte(intent)).String()[:32])
	c := &claim{note: base + ".note"}
	waited := false
	unlock, err := filelock.Lock(base+".lock", lockWait, func() {
		waited = true
		fmt.Fprintln(os.Stderr, "另一个钱包进程正在处理同样的请求，等它结束……")
		if a.onLockWait != nil {
			a.onLockWait()
		}
	})
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("等了 %s，另一个钱包进程仍在处理同样的请求。本次没有发出交易，稍后再试", lockWait)
	}
	if err != nil {
		return nil, err
	}
	c.release = unlock
	if waited {
		data, err := os.ReadFile(c.note)
		switch {
		case err == nil:
			var p pendingTx
			var tx *types.Tx
			derr := json.Unmarshal(data, &p)
			if derr == nil {
				tx, derr = types.DecodeTx(p.Raw)
			}
			if derr != nil || tx.ID() != p.TxID || tx.Body.Sender != sender || p.Sender != sender || p.Intent != intent || !intentMatches(intent, tx) {
				unlock()
				return nil, fmt.Errorf("另一个钱包进程刚刚处理了同样的请求，但它留下的记录 %s 读不出来。\n"+
					"不知道它有没有发出交易，所以本次没有发出交易。用 rwa account 和 rwa tx pending 核对之后再执行", c.note)
			}
			c.left = &p
		case !os.IsNotExist(err):
			unlock()
			return nil, fmt.Errorf("另一个钱包进程刚刚处理了同样的请求，但没能读出它留下的记录，本次没有发出交易: %w", err)
		}
	}
	// 留着的记录从这里起就过时了：之后等到这个请求的进程，要看的是本进程留下的。
	_ = os.Remove(c.note)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".note") && time.Since(info.ModTime()) > claimNoteKept {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	return c, nil
}

// settleClaim 放开本进程对请求的占位。rec 不为空时先记下：本进程为这个请求报告
// 的是这一笔交易。
func (a *app) settleClaim(rec *pendingTx) {
	c := a.claim
	if c == nil {
		return
	}
	a.claim = nil
	if rec != nil {
		note := *rec
		note.Promised = nil // 承诺只记在 outbox 的记录里。
		if err := writeRecord(c.note, &note); err != nil {
			fmt.Fprintf(os.Stderr, "注意：没能记下这个请求发出的交易（%v）。此刻正在执行的同样的命令可能另发一笔。\n", err)
		}
	}
	c.release()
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

// getTx 向节点查一笔交易，并核对答复说的确实是这一笔、状态是约定的两种之一。
// 对不上的答复不能用来下结论（“已确认”“节点已收到”），按没有问清楚处理。
func (a *app) getTx(id codec.Hash) (*rpc.Tx, error) {
	var out rpc.Tx
	if err := a.client().Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &out); err != nil {
		return nil, err
	}
	if out.TxID != id {
		return nil, fmt.Errorf("节点答复的是另一笔交易（%s），不是所查的 %s", out.TxID.Short(), id.Short())
	}
	if out.Status != rpc.TxPending && out.Status != rpc.TxConfirmed {
		return nil, fmt.Errorf("节点答复的交易状态 %q 不在约定之内", out.Status)
	}
	return &out, nil
}

// lookupTx 向节点查一笔交易。found 为 false 表示节点明确答复没有这笔交易。
func (a *app) lookupTx(id codec.Hash) (info *rpc.Tx, found bool, err error) {
	out, err := a.getTx(id)
	if err != nil {
		if isNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return out, true, nil
}

// unknownResult 表示交易发出后没有得到节点的答复，之后也没能向节点问清楚。
type unknownResult struct {
	id  codec.Hash
	err error
	// next 告诉使用者接下来该怎么办，见 leave。
	next string
}

func (u *unknownResult) Error() string {
	return fmt.Sprintf("提交交易时出错，无法确定节点是否已收到: %v\n交易 ID   %s\n%s", u.err, u.id, u.next)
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
	// left：本进程等过另一个处理同样请求的进程，这是它报告的那一笔，见 claimIntent。
	// 只用一次。
	var left *pendingTx
	if a.claim != nil && !forceNew {
		left, a.claim.left = a.claim.left, nil
	}
	if len(mine) == 0 && left == nil {
		return seen, false, nil
	}
	// 等锁之前看到的、属于这个请求的记录。等锁的时候，另一个钱包进程可能正拿着锁
	// 处理它们，处理完就删了：拿到锁再读已经不在。见下面的 handled。
	var before []*pendingTx
	if !forceNew {
		for _, p := range mine {
			if p.Intent == intent {
				before = append(before, p)
			}
		}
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
	if left != nil {
		in := false
		for _, p := range mine {
			in = in || p.name() == left.name()
		}
		if !in {
			// 那个进程已经把记录删了（节点收下了，它不要求等待）。这里把它存回来、
			// 接着处理：和留着的记录一样，节点有它就报告它，没有就原样重发。
			if err := a.writePending(left); err != nil {
				return nil, true, fmt.Errorf("另一个钱包进程刚刚为同样的请求发出了交易 %s，没能把它的记录存回钱包目录，本次没有发出交易: %w", left.TxID, err)
			}
			mine = append(mine, left)
		}
		fmt.Fprintf(os.Stderr, "另一个钱包进程刚刚处理了同样的请求（交易 %s）。接着处理那一笔，不另造新的。\n", left.TxID)
	}
	var chain *chainIdentity
	for _, p := range mine {
		tx, err := types.DecodeTx(p.Raw)
		if err != nil {
			return nil, true, err
		}
		same := p.Intent == intent && !forceNew
		unreachable := func(err error) error {
			err = fmt.Errorf("钱包里有一笔结果未知的交易 %s（%s），现在仍无法向节点问清楚: %w", p.TxID, p.Type, err)
			if same {
				err = fmt.Errorf("%w\n%s", err, a.leave(p, true))
			}
			return err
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
		switch {
		case found && same:
			fmt.Fprintf(os.Stderr, "这个请求上一次已经发出，节点收到了。下面是那一笔交易，这次没有另发新的。\n")
			if err := p.checkPackage(tx, a.opened[sender]); err != nil {
				fmt.Fprintf(os.Stderr, "注意：%v。交易已经在节点上，撤不回来；请尽快把资料包找回来。\n", err)
			}
			release()
			left, err := a.finish(p, tx, wait, false, info)
			if p.unbound() && err == nil {
				// 旧版钱包存的记录，finish 不删它：这个节点上查得到这笔交易，不说明这个
				// 节点就在它当初要去的那条链上。删了的话，回到当初那条链上再执行同样的
				// 命令就会另发一笔。
				fmt.Fprintf(os.Stderr, "这条记录是旧版钱包存的，没有记下它属于哪条链，所以没有去掉。\n"+
					"确认当前节点就在当时那条链上之后，执行 rwa tx resend --same-chain %s 去掉它；用不着了，执行 rwa tx forget %s。\n", p.TxID, p.TxID)
			} else {
				resumedHint(left, err)
			}
			return nil, true, err
		case found && p.Intent == intent && info.Status == rpc.TxConfirmed && !p.unbound():
			// 加了 --new：用户明说不管上一笔，而它已经有了结果，不必再为他留着。
			if a.settle(p, true) {
				seen[p.name()] = true
			}
			fmt.Fprintf(os.Stderr, "提示：上一次同样的请求（交易 %s）%s。按 --new 另发一笔。\n", p.TxID, txStatusText(info))
		case found:
			// 节点有这一笔，但这次执行的是别的请求。记录留着：删了的话，当时的命令
			// 再执行一次就会另发一笔。
			seen[p.name()] = true
			switch {
			case info.Status == rpc.TxConfirmed && p.unbound():
				fmt.Fprintf(os.Stderr, "提示：之前的交易 %s（%s）在这个节点上%s。它的记录是旧版钱包存的，没有记下它属于哪条链，还留在钱包里：\n"+
					"确认当前节点就在当时那条链上之后，执行 rwa tx resend --same-chain %s 去掉它；用不着了，执行 rwa tx forget %s。\n",
					p.TxID, p.Type, txStatusText(info), p.TxID, p.TxID)
			case info.Status == rpc.TxConfirmed:
				fmt.Fprintf(os.Stderr, "提示：之前的交易 %s（%s）%s。当时的命令没有等到这个结果，它的记录还留在钱包里：\n"+
					"重新执行当时的命令会报告它并去掉记录；用不着了，执行 rwa tx forget %s。\n", p.TxID, p.Type, txStatusText(info), p.TxID)
			default:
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
			if err := p.checkPackage(tx, a.opened[sender]); err != nil {
				_ = a.promise(p, true)
				return nil, true, fmt.Errorf("这个请求上一次发出后结果未知（交易 %s），本来应当把那一笔原样重发，但是%w。\n"+
					"盐只存在于资料包里，丢了、坏了就再也无法证明资料与链上的承诺相符，所以没有重发。\n"+
					"把资料包放回原处再执行本命令；确实不要那一笔了，加 --new 重新签发", p.TxID, err)
			}
			fmt.Fprintf(os.Stderr, "这个请求上一次发出后结果未知，这个节点没有它。现在把那一笔交易原样重发，不另造新的。\n")
			info, err := a.send(p, tx, true)
			release()
			if err != nil {
				return nil, true, err
			}
			left, err := a.finish(p, tx, wait, false, info)
			resumedHint(left, err)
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

	// handled：等锁之前看到过、属于这个请求、现在已经不在的记录。持有锁的那个进程把
	// 它处理完了。那一笔交易节点上还有的话，这个请求已经发出去了：报告那一笔，
	// 不另造新的。只看现在的 outbox 的话，这里会当成“没有要处理的”，按新序号再发
	// 一笔，同一个请求就付了两次。
	//
	// 节点上没有它，说明它没有进这个节点的交易池或者已经确定不会上链（被拒绝了，
	// 序号被别的交易用掉了，或者用户把它忘掉了），照常造新的。
	still := map[string]bool{}
	for _, p := range mine {
		still[p.name()] = true
	}
	for _, p := range before {
		if still[p.name()] || p.unbound() {
			continue
		}
		tx, err := types.DecodeTx(p.Raw)
		if err != nil {
			return nil, true, err
		}
		unreachable := func(err error) error {
			return fmt.Errorf("这个请求的上一笔交易 %s（%s）刚刚由另一个钱包进程处理完，现在没能向节点问清楚它的结果: %w\n"+
				"本次没有发出交易。用 rwa tx %s 查询之后再决定", p.TxID, p.Type, err, p.TxID)
		}
		if chain == nil {
			if chain, _, err = a.chainIdentity(); err != nil {
				return nil, true, unreachable(err)
			}
		}
		if p.elsewhere(tx, chain) != "" {
			continue
		}
		info, found, err := a.lookupTx(p.TxID)
		if err != nil {
			return nil, true, unreachable(err)
		}
		if !found {
			continue
		}
		fmt.Fprintf(os.Stderr, "这个请求的上一笔交易刚刚由另一个钱包进程处理完，节点上有它。下面是那一笔交易，这次没有另发新的。\n")
		restored := true
		if info.Status != rpc.TxConfirmed {
			// 还没有确认：把记录存回去。和接着处理留着的记录一样，确认之前同样的命令
			// 报告的都是这一笔。
			p.Promised = nil // 以前的承诺都已经兑现，记录才会被删掉。
			if err := a.writePending(p); err != nil {
				restored = false
				fmt.Fprintf(os.Stderr, "注意：没能把它的记录存回钱包目录（%v）。它确认之前，再执行同样的命令可能另发一笔。\n", err)
			}
		}
		release()
		left, err := a.finish(p, tx, wait, false, info)
		if restored {
			resumedHint(left, err)
		}
		return nil, true, err
	}
	return seen, false, nil
}

// resumedHint 在接着处理完以前留下的交易之后，告诉用户怎样才能再发一笔相同的。
func resumedHint(left leftover, err error) {
	switch {
	case err != nil || left == recordOwed: // 后一种 settle 已经说明过了。
	case left == recordWaiting:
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
	tx, err := types.DecodeTx(recs[0].Raw)
	if err != nil {
		return err
	}
	// 签发交易重发之前要把资料包打开核对。口令在拿锁之前问：等用户输入的时候
	// 不该让别的命令等着。
	issuer, err := a.issuerFor(recs[0], tx)
	if err != nil {
		return err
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
		if err := p.checkPackage(tx, issuer); err != nil {
			return fmt.Errorf("没有重发：%w。盐只存在于资料包里，丢了、坏了就再也无法证明资料与链上的承诺相符。把完好的资料包放回原处再试", err)
		}
		if info, err = a.send(p, tx, true); err != nil {
			return err
		}
	}
	unlock()
	unlock = nil
	left, err := a.finish(p, tx, false, false, info)
	if left == recordWaiting && err == nil {
		fmt.Fprintln(os.Stderr, "它还没有确认，记录留在钱包里。确认之后再执行一次本命令（或者当时的命令）会报告结果并去掉记录。")
	}
	return err
}
