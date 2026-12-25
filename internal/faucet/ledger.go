package faucet

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/filelock"
	"eondeed/internal/types"
)

// Window 是各种限额的计算周期：往前数 24 小时，不按自然日。
const Window = 24 * time.Hour

// Limits 是一个周期内的限额。每个地址固定只能领一次。
type Limits struct {
	// PerIP 是同一来源可以领的次数。
	PerIP int
	// Total 是全部人加起来可以领的数量，最小单位。
	Total uint64
}

// record 是一次领取，在文件里占一行。同一笔转账先后可以有几行，以后面的为准：交给
// 节点之前先写一行 stateSending，弄清结果之后再写一行。
type record struct {
	TimeMs  int64         `json:"time_ms"`
	Address types.Address `json:"address"`
	Source  string        `json:"source"`
	Amount  uint64        `json:"amount"`
	TxID    codec.Hash    `json:"txid"`
	State   string        `json:"state,omitempty"`
	// From、Nonce 和 Fee 是这笔转账的付款账户、序号和手续费，用来算它在交易池里排着
	// 的时候占用多少余额。以前写的记录里没有，From 为空。
	From  *types.Address `json:"from,omitempty"`
	Nonce uint64         `json:"nonce,omitempty"`
	Fee   uint64         `json:"fee,omitempty"`
	// Raw 是完整的签名交易，只有 stateSending 的才有，重启后要靠它原样重交。
	Raw codec.HexBytes `json:"raw,omitempty"`
}

// 一次领取的状态。
const (
	// stateSent：已经发出，占着限额。以前写的记录都是这一种，所以是空的。
	stateSent = ""
	// stateSending：就要交给节点，或者交了还不知道结果。
	stateSending = "sending"
	// stateVoid：没有发出，而且不会再发出。
	stateVoid = "void"
)

func (r record) expires() time.Time { return time.UnixMilli(r.TimeMs).Add(Window) }

// ledger 记着一个周期内的领取，并写进文件，重启后限额仍然有效。
// 全站限额决定了一个周期内只有几百条，每次从头数一遍就够快。不能并发使用。
type ledger struct {
	limits Limits
	path   string
	file   *os.File
	recs   []record // 已经发出的，从旧到新
	// open 是还不知道结果的转账，按收款地址。前一笔有了结果才会给同一个地址发下一笔，
	// 所以每个地址至多一笔，后面一行出现时前面那一笔就算有了结果。
	open map[types.Address]record
	// lines 是文件现在的行数，torn 表示上一次写文件没有写完整，末尾可能是半行。
	lines int
	torn  bool
	// unlock 释放这份文件的锁，关闭之后为 nil。
	unlock func()
}

// lockSuffix 接在领取记录的文件名后面，就是它的锁文件。锁文件从不删除。
const lockSuffix = ".lock"

// staleLines 是文件里最多留多少行没有用的，多了就重写一遍。
const staleLines = 512

// openLedger 打开领取记录，从打开到关闭一直独占它。已经有别的进程（或者本进程里
// 另一个 ledger）在用时立即报错，不等。
//
// 必须先拿到锁再碰文件：打开时会把文件整个换成新的，而先打开的那一方手里还是
// 旧文件，它之后记下的领取都写进一个已经没有名字的文件，重启后就读不到了。
func openLedger(path string, limits Limits, now time.Time) (l *ledger, skipped int, err error) {
	unlock, err := filelock.Lock(path+lockSuffix, 0, nil)
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, 0, fmt.Errorf("领取记录 %s 正被另一个发放服务使用，同一份记录不能两个服务一起用", path)
	}
	if err != nil {
		return nil, 0, err
	}
	if l, skipped, err = loadLedger(path, limits, now); err != nil {
		unlock()
		return nil, 0, err
	}
	l.unlock = unlock
	return l, skipped, nil
}

// loadLedger 读出文件里还没过期的记录，和还不知道结果的转账。过期的、已经有了结果的
// 在这时从文件里去掉。还不知道结果的不论多久都留着：它可能还在节点里，由 Faucet
// 弄清楚，见 Faucet.resume。
//
// skipped 是读不懂的行数：写到一半断电会留下半行，丢掉它就好。那一行要是
// stateSending，转账还没有交给节点，见 Faucet.send。
func loadLedger(path string, limits Limits, now time.Time) (l *ledger, skipped int, err error) {
	l = &ledger{limits: limits, path: path, open: map[types.Address]record{}}
	old, err := os.Open(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, err
	}
	if err == nil {
		sc := bufio.NewScanner(old)
		for sc.Scan() {
			var r record
			if len(sc.Bytes()) == 0 {
				continue
			}
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				skipped++
				continue
			}
			l.track(r)
			if r.State == stateSent && r.expires().After(now) {
				l.recs = append(l.recs, r)
			}
		}
		err = sc.Err()
		old.Close()
		if err != nil {
			return nil, 0, err
		}
	}
	if err := l.rewrite(); err != nil {
		return nil, 0, err
	}
	return l, skipped, nil
}

// track 按一行记录更新 open。
func (l *ledger) track(r record) {
	delete(l.open, r.Address)
	if r.State == stateSending {
		l.open[r.Address] = r
	}
}

// rewrite 把文件换成只有现在这些记录的一份。先写好新文件再替换，中途断电也不会丢
// 记录。出错时仍用原来的文件。
func (l *ledger) rewrite() error {
	tmp := l.path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// 已经发出的在前：同一个地址又有一笔不知道结果的，那是后来的事。
	next := ledger{file: file}
	for _, r := range l.recs {
		err = errors.Join(err, next.write(r))
	}
	for _, r := range l.open {
		err = errors.Join(err, next.write(r))
	}
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		err = os.Rename(tmp, l.path)
	}
	if err != nil {
		file.Close()
		return err
	}
	if l.file != nil {
		l.file.Close()
	}
	l.file, l.lines, l.torn = file, next.lines, false
	return syncDir(filepath.Dir(l.path))
}

// syncDir 把目录落盘。不做的话，断电之后这个文件名可能又指回改名之前的旧文件，
// 改名之后记下的就都没有了。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (l *ledger) write(r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if l.torn {
		// 上一次可能只写进去半行。另起一行，否则这一行接在它后面，两行都读不懂。
		data = append([]byte{'\n'}, data...)
	}
	_, err = l.file.Write(data)
	l.torn = err != nil
	l.lines++
	return err
}

// note 写一行并落盘。stateSending 的写不进去时当作没有这一笔，调用方不能把它发出去；
// 别的写不进去时内存里仍然有效。
func (l *ledger) note(r record) error {
	err := l.write(r)
	if err == nil {
		err = l.file.Sync()
	}
	if err != nil && r.State == stateSending {
		return err
	}
	l.track(r)
	if r.State == stateSent {
		l.recs = append(l.recs, r)
	}
	if l.lines > len(l.recs)+len(l.open)+staleLines {
		err = l.rewrite() // 写得成的话，刚才没写进去的也都在里面了。
	}
	return err
}

// check 在再发 amount 会超出限额时返回原因和何时可以再领。
func (l *ledger) check(addr types.Address, source string, amount uint64, now time.Time) *Error {
	for len(l.recs) > 0 && !l.recs[0].expires().After(now) {
		l.recs = l.recs[1:]
	}
	var total uint64
	var fromSource []record
	for _, r := range l.recs {
		if r.Address == addr {
			return limited("address_limited", "这个地址 24 小时内领过了", r.expires())
		}
		if r.Source == source {
			fromSource = append(fromSource, r)
		}
		total += r.Amount
	}
	if over := len(fromSource) - l.limits.PerIP; over >= 0 {
		return limited("ip_limited", "这个网络 24 小时内领取的次数已用完", fromSource[over].expires())
	}
	for _, r := range l.recs {
		if total+amount <= l.limits.Total {
			break
		}
		// 最早的一笔过期后让出它的数量，看等到哪一笔过期才够。
		if total -= r.Amount; total+amount <= l.limits.Total {
			return limited("daily_limited", "24 小时内的测试币已经发完", r.expires())
		}
	}
	return nil
}

// close 关闭文件并放开锁。可以重复调用。
func (l *ledger) close() error {
	err := l.file.Close()
	if l.unlock != nil {
		l.unlock()
		l.unlock = nil
	}
	return err
}
