package chain

// 交易池的容量、登记规则、移出记录和查询的测试。

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/mempool"
	"eondeed/internal/types"
)

// withPool 把链的交易池换成指定容量的。
func (e *env) withPool(maxTxs int) {
	cfg := mempool.DefaultConfig()
	cfg.MaxTxs = maxTxs
	e.c.pool = mempool.New(cfg, e.c.Executor(), func() mempool.StateReader { return e.c.View() })
}

func (e *env) poolSize() int {
	n, _ := e.c.Pool().Stats()
	return n
}

// 交易池被悬空的交易占满时，能立即打包的交易仍然进得来，悬空的给它让位。
func TestFullPoolAdmitsExecutable(t *testing.T) {
	a, b, c, d := newActor(t), newActor(t), newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{a, b, c, d})
	e.withPool(3)

	// a 的第 0 号空着，1、2、3 号都是悬空的，把池子占满。
	gap1, gap2, gap3 := e.payTx(a, 1, e.proposer, 10), e.payTx(a, 2, e.proposer, 10), e.payTx(a, 3, e.proposer, 10)
	e.mustSubmit(gap1)
	e.mustSubmit(gap2)
	e.mustSubmit(gap3)
	if n, _ := e.c.Pool().GappedStats(); n != 3 {
		t.Fatalf("应当有 3 笔悬空的交易，实际 %d", n)
	}

	// 满了以后，不能立即打包的交易不收。
	if err := e.submit(e.payTx(b, 1, e.proposer, 10)); !errors.Is(err, mempool.ErrPoolFull) {
		t.Fatalf("池满时又来一笔悬空的交易，应当拒绝，实际 %v", err)
	}
	// 签名不对的交易挤不掉任何东西。
	forged := e.payTx(b, 0, e.proposer, 10)
	forged.Sigs[0].Sig[0] ^= 1
	if _, err := e.c.SubmitTx(codec.MustMarshal(forged)); err == nil || errors.Is(err, mempool.ErrPoolFull) {
		t.Fatalf("签名不对的交易应当因为签名被拒绝，实际 %v", err)
	}
	if e.poolSize() != 3 || e.c.Pool().Get(gap3.ID()) == nil {
		t.Fatal("签名不对的交易把池里的交易挤掉了")
	}

	// b 的第 0 号能立即打包：收下，挤掉 a 最靠后的那笔。
	e.mustSubmit(e.payTx(b, 0, e.proposer, 10))
	if e.c.Pool().Get(gap3.ID()) != nil || e.c.Pool().Get(gap1.ID()) == nil {
		t.Fatal("应当挤掉序号最靠后的悬空交易")
	}
	_, err := e.c.Tx(gap3.ID())
	var dropped *DroppedError
	if !errors.As(err, &dropped) || dropped.Final || !errors.Is(err, ErrNotFound) {
		t.Fatalf("被挤掉的交易查询时应当说明原因，实际 %v", err)
	}

	// a 自己补上第 0 号：也收下。这时别人没有悬空的交易，挤掉的是 a 自己最靠后的。
	e.mustSubmit(e.payTx(a, 0, e.proposer, 10))
	if n, _ := e.c.Pool().GappedStats(); n != 0 {
		t.Fatalf("空缺补上之后不该还有悬空的交易，实际 %d", n)
	}
	// 池里现在全是能打包的交易，再来的只能拒绝。
	if err := e.submit(e.payTx(c, 0, e.proposer, 10)); !errors.Is(err, mempool.ErrPoolFull) {
		t.Fatalf("池里没有可以让位的交易时应当拒绝，实际 %v", err)
	}
	if got := len(e.mine().Txs); got != 3 {
		t.Fatalf("池里的 3 笔都应当被打包，实际 %d", got)
	}
	if e.poolSize() != 0 {
		t.Fatalf("打包之后交易池应当空了，还剩 %d", e.poolSize())
	}
	// 被挤掉的交易重新提交之后，移出记录随之清除。
	e.mustSubmit(gap3)
	e.mustSubmit(e.payTx(a, 2, e.proposer, 10))
	if info, err := e.c.Tx(gap3.ID()); err != nil || info.Confirmed {
		t.Fatalf("重新提交的交易应当在池里，实际 %v", err)
	}
	e.mustSubmit(e.payTx(d, 0, e.proposer, 10))
	if got := len(e.mine().Txs); got != 3 {
		t.Fatalf("应当打包 3 笔，实际 %d", got)
	}
}

// 登记只能是账户当前序号上的那一笔。第二笔登记在进池时就拒绝，
// 不会等到打包时失败、把后面的交易一起带走。
func TestRegisterOnlyAtCurrentNonce(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, []*actor{a}, nil)
	reg := e.registerTx(a)
	e.mustSubmit(reg)
	dup := reg.Body
	dup.Nonce = 1
	if err := e.submit(build(t, e.c.Executor(), dup, a.mldsa, a.slh)); !errors.Is(err, mempool.ErrRegisterNonce) {
		t.Fatalf("排在后面的第二笔登记应当被拒绝，实际 %v", err)
	}
	pay := e.payTx(a, 1, e.proposer, 10)
	e.mustSubmit(pay)
	if got := len(e.mine().Txs); got != 2 {
		t.Fatalf("登记和付款应当一起打包，实际 %d 笔", got)
	}
	if info, err := e.c.Tx(pay.ID()); err != nil || !info.Confirmed {
		t.Fatalf("付款应当已确认，实际 %v", err)
	}
}

// 进了交易池又没上链的交易，查询时要说得出原因。
func TestDroppedTxIsReported(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, nil, []*actor{a})
	// 三笔单独看都付得起，合起来不够：第二笔在打包时失败，第三笔跟着被移出。
	big := uint64(600 * types.UnitsPerRWC)
	first, second, third := e.payTx(a, 0, e.proposer, big), e.payTx(a, 1, e.proposer, big), e.payTx(a, 2, e.proposer, 1)
	e.mustSubmit(first)
	e.mustSubmit(second)
	e.mustSubmit(third)
	if got := len(e.mine().Txs); got != 1 {
		t.Fatalf("只有第一笔付得起，实际打包了 %d 笔", got)
	}
	var dropped *DroppedError
	_, err := e.c.Tx(second.ID())
	// 试执行失败只是这个节点不再打包它，不能说它在哪里都不会上链。
	if !errors.As(err, &dropped) || dropped.Kind != mempool.DropFailed || dropped.Final || !strings.Contains(dropped.Reason, "余额") {
		t.Fatalf("执行失败的交易应当报告原因，实际 %v", err)
	}
	_, err = e.c.Tx(third.ID())
	if !errors.As(err, &dropped) || !strings.Contains(dropped.Reason, second.ID().Short()) {
		t.Fatalf("被连带移出的交易应当指出是哪一笔失败，实际 %v", err)
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatal("被移出的交易对旧的调用方仍然应当是未找到")
	}
	if _, err := e.c.Tx(codec.Sum("test", []byte("never"))); err != ErrNotFound {
		t.Fatalf("从没见过的交易应当是未找到，实际 %v", err)
	}

	// 序号被另一笔上链的交易用掉。
	mine, other := e.payTx(a, 1, e.proposer, 5), e.payTx(a, 1, e.proposer, 6)
	e.mustSubmit(mine)
	e.c.Pool().Committed([]*types.Tx{other})
	if d, ok := e.c.Pool().Dropped(mine.ID()); !ok || d.Kind != mempool.DropReplaced || !d.Final() {
		t.Fatalf("序号被占用的交易应当记为被取代，实际 %+v", d)
	}
}

// 调用方读到的已确认序号比交易池知道的旧时，下一个序号不能跟着变旧。
func TestPendingNonceNotStale(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, nil, []*actor{a})
	e.mustSubmit(e.payTx(a, 0, e.proposer, 10))
	e.mustSubmit(e.payTx(a, 1, e.proposer, 10))
	e.mine()
	// 池里已经没有 a 的队列，调用方手里还是提交前读到的 0。
	if got := e.c.Pool().PendingNonce(a.addr, 0); got != 2 {
		t.Fatalf("下一个序号应当是 2，实际 %d", got)
	}
	e.mustSubmit(e.payTx(a, 2, e.proposer, 10))
	e.mustSubmit(e.payTx(a, 3, e.proposer, 10))
	if got := e.c.Pool().PendingNonce(a.addr, 0); got != 4 {
		t.Fatalf("下一个序号应当是 4，实际 %d", got)
	}
	e.mustSubmit(e.payTx(a, 5, e.proposer, 10)) // 悬空的不算
	if got := e.c.Pool().PendingNonce(a.addr, 2); got != 4 {
		t.Fatalf("下一个序号应当是 4，实际 %d", got)
	}
}

// 已被节点接受的交易，在它被打包确认的那一刻去查，也不能查不到。
func TestTxLookupDuringCommit(t *testing.T) {
	a := newActor(t)
	e := newEnv(t, nil, []*actor{a})
	var mu sync.Mutex
	var accepted []codec.Hash
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			mu.Lock()
			ids := append([]codec.Hash(nil), accepted...)
			mu.Unlock()
			for _, id := range ids {
				if _, err := e.c.Tx(id); err != nil {
					t.Errorf("已被接受的交易 %s 查不到: %v", id.Short(), err)
					return
				}
			}
		}
	}()
	for round := uint64(0); round < 60; round++ {
		for i := uint64(0); i < 3; i++ {
			tx := e.payTx(a, round*3+i, e.proposer, 1)
			e.mustSubmit(tx)
			mu.Lock()
			accepted = append(accepted, tx.ID())
			mu.Unlock()
		}
		e.mine()
	}
	close(stop)
	wg.Wait()
}

// 持有的仓单可以一页一页取完，不重不漏。
func TestHoldingsPaging(t *testing.T) {
	warehouse, holder := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{warehouse, holder})
	want := map[codec.Hash]bool{}
	for i := 0; i < 7; i++ {
		want[e.issue(warehouse, holder.addr, 30)] = true
	}
	var got []codec.Hash
	var after *codec.Hash
	for page := 0; ; page++ {
		ids, _, err := e.c.Holdings(holder.addr, after, 3)
		if err != nil {
			t.Fatal(err)
		}
		if page < 2 && len(ids) != 3 || page == 2 && len(ids) != 1 {
			t.Fatalf("第 %d 页有 %d 张", page+1, len(ids))
		}
		got = append(got, ids...)
		if len(ids) < 3 {
			break
		}
		after = &ids[len(ids)-1]
	}
	if len(got) != len(want) {
		t.Fatalf("翻页共取到 %d 张，应为 %d 张", len(got), len(want))
	}
	for i, id := range got {
		if !want[id] {
			t.Fatalf("取到了不属于这个账户的仓单 %s", id.Short())
		}
		if i > 0 && string(got[i-1][:]) >= string(id[:]) {
			t.Fatal("仓单没有按资产 ID 升序排列，或者有重复")
		}
	}
	// 游标之后没有了：空页。游标不必是真实存在的资产 ID。
	last := got[len(got)-1]
	if ids, _, err := e.c.Holdings(holder.addr, &last, 3); err != nil || len(ids) != 0 {
		t.Fatalf("最后一张之后应当是空页，实际 %d 张（%v）", len(ids), err)
	}
	var zero codec.Hash
	if ids, _, err := e.c.Holdings(holder.addr, &zero, 100); err != nil || len(ids) != 7 {
		t.Fatalf("从全零的游标开始应当取到全部 7 张，实际 %d 张（%v）", len(ids), err)
	}
	// 别人的仓单不会混进来。
	if ids, _, _ := e.c.Holdings(warehouse.addr, nil, 100); len(ids) != 0 {
		t.Fatalf("仓储机构名下不该有仓单，实际 %d 张", len(ids))
	}
}
