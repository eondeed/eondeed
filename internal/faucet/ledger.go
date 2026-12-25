package faucet

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

// record 是一次成功的领取，在文件里占一行。
type record struct {
	TimeMs  int64         `json:"time_ms"`
	Address types.Address `json:"address"`
	Source  string        `json:"source"`
	Amount  uint64        `json:"amount"`
	TxID    codec.Hash    `json:"txid"`
}

func (r record) expires() time.Time { return time.UnixMilli(r.TimeMs).Add(Window) }

// ledger 记着一个周期内的领取，并写进文件，重启后限额仍然有效。
// 全站限额决定了一个周期内只有几百条，每次从头数一遍就够快。不能并发使用。
type ledger struct {
	limits Limits
	file   *os.File
	recs   []record // 从旧到新
	// unlock 释放这份文件的锁，关闭之后为 nil。
	unlock func()
}

// lockSuffix 接在领取记录的文件名后面，就是它的锁文件。锁文件从不删除。
const lockSuffix = ".lock"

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

// loadLedger 读出文件里还没过期的记录。过期的在这时从文件里去掉。
// skipped 是读不懂的行数：写到一半断电会留下半行，丢掉它就好。
func loadLedger(path string, limits Limits, now time.Time) (l *ledger, skipped int, err error) {
	l = &ledger{limits: limits}
	old, err := os.Open(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, err
	}
	if err == nil {
		sc := bufio.NewScanner(old)
		for sc.Scan() {
			var r record
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				skipped++
			} else if r.expires().After(now) {
				l.recs = append(l.recs, r)
			}
		}
		err = sc.Err()
		old.Close()
		if err != nil {
			return nil, 0, err
		}
	}
	// 先写好新文件再替换，中途断电也不会丢记录。
	tmp := path + ".tmp"
	if l.file, err = os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return nil, 0, err
	}
	for _, r := range l.recs {
		if err := l.write(r); err != nil {
			l.file.Close()
			return nil, 0, err
		}
	}
	if err := errors.Join(l.file.Sync(), os.Rename(tmp, path)); err != nil {
		l.file.Close()
		return nil, 0, err
	}
	return l, skipped, nil
}

func (l *ledger) write(r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = l.file.Write(append(data, '\n'))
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

// add 记下一次领取。写文件失败时内存里仍然有效。
func (l *ledger) add(r record) error {
	l.recs = append(l.recs, r)
	if err := l.write(r); err != nil {
		return err
	}
	return l.file.Sync()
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
