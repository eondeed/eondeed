package chain

// 不出块的节点上的交易池：区块确认之后把不再成立的交易移出，移出记录跟着已确认的
// 序号更新，重新广播不让一笔发不出去的交易挡住别人，同一账户的按序号先后。

import (
	"errors"
	"strings"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/mempool"
	"eondeed/internal/state"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

// follower 在同一条链上再开一个节点。它不出块，只跟着提交 e 出的区块。
func (e *env) follower() *env {
	e.t.Helper()
	st, err := store.OpenMem()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	c, err := Open(st, e.gen, DefaultConfig())
	if err != nil {
		e.t.Fatal(err)
	}
	f := &env{t: e.t, st: st, c: c, gen: e.gen, proposer: e.proposer, cons: e.cons, now: e.now}
	c.clock = func() int64 { return f.now }
	return f
}

// follow 让 f 提交别的节点出的区块。
func (f *env) follow(b *types.Block) {
	f.t.Helper()
	f.now = b.Header.TimeMs
	if err := f.c.CommitBlock(b, f.commitFor(b)); err != nil {
		f.t.Fatal(err)
	}
}

func (e *env) dropped(tx *types.Tx) *DroppedError {
	e.t.Helper()
	var d *DroppedError
	if _, err := e.c.Tx(tx.ID()); !errors.As(err, &d) {
		e.t.Fatalf("交易 %s 应当有移出记录，实际 %v", tx.ID().Short(), err)
	}
	return d
}

func (e *env) pendingNonce(a *actor) uint64 {
	return e.c.Pool().PendingNonce(a.addr, e.nonce(a))
}

// 持有人接连提交了转移和核销，签署的都是仓单的版本 0。转移上链之后核销永远不会
// 生效。出块的节点在打包时就把它移出了；不出块的节点也要移出，否则它一直占着
// 序号 1：这个节点建议的下一个序号是 2，按 2 发出的交易永远排不上。
func TestFollowerDropsObsoleteAssetTx(t *testing.T) {
	a, b, c := newActor(t), newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b, c})
	f := src.follower()
	id := types.NewAssetID(testChainID, b.addr, 0)
	src.mustSubmit(src.issueTx(b, 0, a.addr, 365))
	f.follow(src.mine())

	transfer := f.transferTx(a, 0, id, b.addr, 0, a.mldsa)
	redeem := f.redeemTx(a, 1, id, 0, a.mldsa)
	later := f.payTx(a, 2, f.proposer, 50)
	// b 等着接手之后再转给 c：签署的是版本 1，转移上链之后正好成立。
	onward := f.transferTx(b, 1, id, c.addr, 1, b.mldsa)
	// c 签署的也是版本 1，但到了版本 1 持有人是 b：它永远不会生效。
	notHolder := f.transferTx(c, 0, id, a.addr, 1, c.mldsa)
	for _, tx := range []*types.Tx{transfer, redeem, later, onward, notHolder} {
		f.mustSubmit(tx)
	}
	src.mustSubmit(transfer)
	f.follow(src.mine())
	if got := f.asset(id); got.Version != 1 || got.Holder != b.addr {
		t.Fatalf("转移应当已经确认: %+v", got)
	}

	for name, tx := range map[string]*types.Tx{"过时的核销": redeem, "不是持有人的转移": notHolder} {
		d := f.dropped(tx)
		if d.Kind != mempool.DropObsolete || !d.Final {
			t.Fatalf("%s应当记为不会再生效，实际 %+v", name, d)
		}
		if err := f.submit(tx); err == nil {
			t.Fatalf("%s不应当还能进交易池", name)
		}
	}
	if !strings.Contains(f.dropped(redeem).Reason, "版本") {
		t.Fatalf("原因应当说明版本已经变了: %s", f.dropped(redeem).Reason)
	}
	if n := f.pendingNonce(a); n != 1 {
		t.Fatalf("序号 1 应当空出来了，建议的下一个序号却是 %d", n)
	}
	// 只移出不会再生效的那一笔。排在它后面的留着，补上序号 1 它就接得上。
	if f.c.Pool().Get(later.ID()) == nil {
		t.Fatal("排在后面的付款不应当被一并移出")
	}
	if f.c.Pool().Get(onward.ID()) == nil {
		t.Fatal("现在正好成立的转移不应当被移出")
	}
	fix := f.payTx(a, 1, f.proposer, 60)
	f.mustSubmit(fix)
	if n := f.pendingNonce(a); n != 3 {
		t.Fatalf("补上序号 1 之后三笔应当连上，建议的下一个序号是 %d", n)
	}
	for _, tx := range []*types.Tx{fix, later, onward} {
		src.mustSubmit(tx)
	}
	// 这张仓单再变一次的时候，池里还有一笔不相干的交易：已经上链的、已经移出的
	// 那几笔不能再被拿出来检查一遍。
	bystander := f.payTx(c, 0, f.proposer, 7)
	f.mustSubmit(bystander)
	f.follow(src.mine())
	for _, tx := range []*types.Tx{fix, later, onward} {
		if info, err := f.c.Tx(tx.ID()); err != nil || !info.Confirmed {
			t.Fatalf("交易 %s 应当已经确认: %v", tx.ID().Short(), err)
		}
	}
	if count, _ := f.c.Pool().Stats(); count != 1 || f.c.Pool().Get(bystander.ID()) == nil {
		t.Fatalf("交易池里应当只剩那笔不相干的交易，实际 %d 笔", count)
	}
	if d := f.dropped(redeem); d.Kind != mempool.DropObsolete {
		t.Fatalf("过时的核销的记录不应当变: %+v", d)
	}
}

// 仓单还没签发就提交了对它的转移。签发上链之后才知道签名等级对不上：这笔转移
// 同样不会再生效。
func TestFollowerDropsTxWithWrongTierAfterIssue(t *testing.T) {
	a, b := newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b})
	f := src.follower()
	id := types.NewAssetID(testChainID, b.addr, 0)
	issue := src.issueTx(b, 0, a.addr, 365) // 单签的仓单
	dual := f.transferTx(a, 0, id, b.addr, 0, a.mldsa, a.slh)
	single := f.transferTx(b, 1, id, a.addr, 1, b.mldsa)
	f.mustSubmit(dual)
	f.mustSubmit(issue)
	f.mustSubmit(single)
	src.mustSubmit(issue)
	f.follow(src.mine())
	if d := f.dropped(dual); d.Kind != mempool.DropObsolete || !d.Final {
		t.Fatalf("签名等级对不上的转移应当记为不会再生效，实际 %+v", d)
	}
	if f.c.Pool().Get(single.ID()) == nil {
		t.Fatal("签名等级对得上的转移不应当被移出")
	}
}

// 两笔付款单独看都付得起，合起来不够。第一笔上链之后第二笔付不起了。出块的节点
// 打包时会把它和排在后面的一起移出，不出块的节点照样处理，并说明原因。
func TestFollowerDropsUnaffordableHead(t *testing.T) {
	a, b := newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b})
	f := src.follower()
	big := uint64(600 * types.UnitsPerRWC)
	first, second, third := f.payTx(a, 0, f.proposer, big), f.payTx(a, 1, f.proposer, big), f.payTx(a, 2, f.proposer, 1)
	// b 的两笔都付得起：第一笔上链之后，第二笔留着。
	b0, b1 := f.payTx(b, 0, f.proposer, 10), f.payTx(b, 1, f.proposer, 10)
	for _, tx := range []*types.Tx{first, second, third, b0, b1} {
		f.mustSubmit(tx)
	}
	src.mustSubmit(first)
	src.mustSubmit(b0)
	f.follow(src.mine())

	d := f.dropped(second)
	// 账户以后可能收到钱，别的节点可能还留着它：不是定论。
	if d.Kind != mempool.DropFailed || d.Final || !strings.Contains(d.Reason, "余额") {
		t.Fatalf("付不起的交易应当报告余额不足、且不是定论，实际 %+v", d)
	}
	if d := f.dropped(third); d.Kind != mempool.DropFailed || !strings.Contains(d.Reason, second.ID().Short()) {
		t.Fatalf("排在后面的交易应当指出是哪一笔被移出，实际 %+v", d)
	}
	if n := f.pendingNonce(a); n != 1 {
		t.Fatalf("建议的下一个序号应当是 1，实际 %d", n)
	}
	if f.c.Pool().Get(b1.ID()) == nil {
		t.Fatal("付得起的交易不应当被移出")
	}
	if count, _ := f.c.Pool().Stats(); count != 1 {
		t.Fatalf("交易池里应当只剩 b 的那一笔，实际 %d 笔", count)
	}
}

// 一笔交易因为余额不足被移出，记录上写的是“不是定论”。之后同一个序号被另一笔
// 交易用掉了：它不会再上链，查询要改口。它自己后来上了链的话，查到的是已确认。
func TestDroppedBecomesFinalWhenNonceUsed(t *testing.T) {
	a, b := newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b})
	f := src.follower()
	big := uint64(600 * types.UnitsPerRWC)
	first, second := src.payTx(a, 0, src.proposer, big), src.payTx(a, 1, src.proposer, big)
	for _, e := range []*env{src, f} {
		e.mustSubmit(first)
		e.mustSubmit(second)
	}
	f.follow(src.mine())
	for name, e := range map[string]*env{"出块的节点": src, "不出块的节点": f} {
		if d := e.dropped(second); d.Kind != mempool.DropFailed || d.Final {
			t.Fatalf("%s：序号还没被用掉时不是定论，实际 %+v", name, d)
		}
	}

	t.Run("序号被另一笔用掉", func(t *testing.T) {
		other := src.payTx(a, 1, src.proposer, 5)
		src.mustSubmit(other)
		f.follow(src.mine())
		for name, e := range map[string]*env{"出块的节点": src, "不出块的节点": f} {
			d := e.dropped(second)
			if d.Kind != mempool.DropReplaced || !d.Final || !strings.Contains(d.Reason, "Nonce") {
				t.Fatalf("%s：序号被用掉之后应当是定论，实际 %+v", name, d)
			}
		}
	})

	t.Run("它自己后来上了链", func(t *testing.T) {
		// b 那边同样的两笔。b 收到钱之后，第二笔在出块的节点上重新提交并上链。
		// 不出块的节点上它的移出记录还在，序号也已经用掉，但查到的应当是已确认。
		b0, b1 := src.payTx(b, 0, src.proposer, big), src.payTx(b, 1, src.proposer, big)
		for _, e := range []*env{src, f} {
			e.mustSubmit(b0)
			e.mustSubmit(b1)
		}
		f.follow(src.mine())
		if d := f.dropped(b1); d.Final {
			t.Fatalf("前提不成立: %+v", d)
		}
		src.mustSubmit(src.payTx(a, 2, b.addr, 300*types.UnitsPerRWC))
		f.follow(src.mine())
		src.mustSubmit(b1)
		f.follow(src.mine())
		if _, was := f.c.Pool().Dropped(b1.ID()); !was {
			t.Fatal("前提不成立：不出块的节点上应当还留着移出记录")
		}
		if info, err := f.c.Tx(b1.ID()); err != nil || !info.Confirmed {
			t.Fatalf("已经上链的交易应当查到已确认，实际 %v", err)
		}
	})
}

// 一笔出块的节点不认、本节点却看不出来的交易，不能一直占着重新广播的名额。
// a 的转移签署的是一个还没到的版本，b 的付款没有问题，区块的空位只够算一笔。
func TestOverdueDoesNotStarveLaterTx(t *testing.T) {
	a, b := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{a, b})
	id := e.issue(a, a.addr, 365)
	pool := e.c.Pool()
	stuck := e.transferTx(a, e.nonce(a), id, b.addr, 5, a.mldsa)
	good := e.payTx(b, 0, e.proposer, 10)
	e.mustSubmit(stuck)
	e.mustSubmit(good)
	if err := e.applyErr(stuck); err == nil {
		t.Fatal("前提不成立：签署了未来版本的转移不应当能执行")
	}
	room := uint64(max(stuck.Size(), good.Size())) + 1
	if room >= uint64(stuck.Size()+good.Size()) {
		t.Fatal("前提不成立：空位应当放不下两笔")
	}

	const blocks = 40
	sent := map[bool]int{}
	var bytes uint64
	goodAt := 0
	for i := 1; i <= blocks; i++ {
		pool.Committed(nil, room)
		for _, raw := range pool.Overdue(256) {
			tx, err := types.DecodeTx(raw)
			if err != nil {
				t.Fatal(err)
			}
			isGood := tx.ID() == good.ID()
			if sent[isGood]++; isGood && goodAt == 0 {
				goodAt = i
			}
			bytes += uint64(len(raw))
		}
	}
	if goodAt == 0 || goodAt > 8 {
		t.Fatalf("没有问题的付款应当在 8 个区块之内得到重新广播，实际是第 %d 个（0 表示一直没有）", goodAt)
	}
	// 总量仍然受限：每个区块至多记一笔，而每笔要连着错过几个区块才发一次。
	if total := sent[true] + sent[false]; total > blocks/2 || bytes > blocks*room {
		t.Fatalf("%d 个区块里重新广播了 %d 笔、%d 字节，超出了空位能装下的量", blocks, total, bytes)
	}
	if sent[false] == 0 {
		t.Fatal("发不出去的那一笔本节点看不出来，它也应当试过")
	}
}

// 同一个账户到期的交易按序号从小到大取出，分几次取也是这样。
func TestOverdueKeepsNonceOrderAcrossBatches(t *testing.T) {
	a, b := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{a, b})
	pool := e.c.Pool()
	room := e.c.Genesis().Params.MaxBlockBytes
	miss := func(n int) {
		for i := 0; i < n; i++ {
			pool.Committed(nil, room)
		}
	}
	nonces := func(limit int) (out []uint64) {
		t.Helper()
		for _, raw := range pool.Overdue(limit) {
			tx, err := types.DecodeTx(raw)
			if err != nil {
				t.Fatal(err)
			}
			if tx.Body.Sender != a.addr {
				t.Fatalf("取出了别的账户的交易")
			}
			out = append(out, tx.Body.Nonce)
		}
		return out
	}
	// 序号 0 先到期、被取走一次，之后要等 4 个区块。序号 1 这时才进来，只要等 2 个：
	// 它先到期，排在序号 0 前面。
	e.mustSubmit(e.payTx(a, 0, e.proposer, 5))
	miss(3)
	if got := nonces(256); len(got) != 1 || got[0] != 0 {
		t.Fatalf("前提不成立: %v", got)
	}
	e.mustSubmit(e.payTx(a, 1, e.proposer, 5))
	miss(4)
	if got := nonces(1); len(got) != 1 || got[0] != 0 {
		t.Fatalf("一次只取一笔时应当先取序号 0，实际 %v", got)
	}
	if got := nonces(1); len(got) != 1 || got[0] != 1 {
		t.Fatalf("第二次应当取到序号 1，实际 %v", got)
	}
	if got := nonces(1); len(got) != 0 {
		t.Fatalf("两笔都取走了，不应当还有: %v", got)
	}

	// 一次取完时同样是先 0 后 1。
	miss(8)
	if got := nonces(256); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("一次取完时应当是 [0 1]，实际 %v", got)
	}
	// limit 不是正数时什么也不取，到期的留着。
	miss(16)
	if got := nonces(0); len(got) != 0 {
		t.Fatalf("limit 为 0 时不应当取出交易: %v", got)
	}
	if got := nonces(256); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("留着的两笔应当还能取出，实际 %v", got)
	}
}

// 不同账户之间保持到期的先后，同一账户的仍然按序号：到期的次序是 a 的序号 1、
// b 的一笔、a 的序号 0，取出来是 a 的 0、a 的 1、b 的那一笔。
func TestOverdueKeepsOrderBetweenSenders(t *testing.T) {
	a, b := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{a, b})
	pool := e.c.Pool()
	room := e.c.Genesis().Params.MaxBlockBytes
	miss := func(n int) {
		for i := 0; i < n; i++ {
			pool.Committed(nil, room)
		}
	}
	a0, a1, b0 := e.payTx(a, 0, e.proposer, 5), e.payTx(a, 1, e.proposer, 5), e.payTx(b, 0, e.proposer, 5)
	e.mustSubmit(a0)
	miss(3)
	if ids := overdueIDs(t, pool, 256); len(ids) != 1 || ids[0] != a0.ID() {
		t.Fatal("前提不成立：a 的序号 0 应当先被取走一次")
	}
	// a 的序号 0 之后要等 4 个区块。序号 1 现在进来，b 的那一笔晚一个区块进来。
	e.mustSubmit(a1)
	miss(1)
	e.mustSubmit(b0)
	miss(3)
	ids := overdueIDs(t, pool, 256)
	if len(ids) != 3 || ids[0] != a0.ID() || ids[1] != a1.ID() || ids[2] != b0.ID() {
		t.Fatalf("应当是 a 的两笔按序号在前、b 的那一笔在后，实际 %d 笔", len(ids))
	}
}

// 一笔到期的交易还没被取走就被移出了交易池，之后又重新提交进来、再次到期：
// 它只取出一次。
func TestOverdueReturnsReadmittedTxOnce(t *testing.T) {
	a, b := newActor(t), newActor(t)
	e := newEnv(t, nil, []*actor{a, b})
	pool := e.c.Pool()
	room := e.c.Genesis().Params.MaxBlockBytes
	miss := func(n int) {
		for i := 0; i < n; i++ {
			pool.Committed(nil, room)
		}
	}
	big := uint64(600 * types.UnitsPerRWC)
	first, second := e.payTx(a, 0, e.proposer, big), e.payTx(a, 1, e.proposer, big)
	e.mustSubmit(first)
	e.mustSubmit(second)
	miss(3) // 两笔都到期了，没有人来取
	e.mine()
	if d := e.dropped(second); d.Kind != mempool.DropFailed {
		t.Fatalf("前提不成立：第二笔应当在打包时因为付不起被移出，实际 %+v", d)
	}
	e.mustSubmit(e.payTx(b, 0, a.addr, 300*types.UnitsPerRWC))
	e.mine()
	e.mustSubmit(second)
	miss(3)
	if ids := overdueIDs(t, pool, 256); len(ids) != 1 || ids[0] != second.ID() {
		t.Fatalf("重新进来的那一笔应当正好取出一次，实际 %d 笔", len(ids))
	}
	if ids := overdueIDs(t, pool, 256); len(ids) != 0 {
		t.Fatalf("取走之后不应当还有: %d 笔", len(ids))
	}
}

// flakyView 是读不稳的已确认状态：fail 为 true 时仓单和账户都读不出来，onAsset 在
// 每次读过仓单之后调用。
type flakyView struct {
	*state.View
	fail    *bool
	onAsset func()
}

var errFlaky = errors.New("磁盘暂时读不出来")

func (v flakyView) Asset(id codec.Hash) (*types.Asset, error) {
	if *v.fail {
		return nil, errFlaky
	}
	a, err := v.View.Asset(id)
	if v.onAsset != nil {
		v.onAsset()
	}
	return a, err
}

func (v flakyView) Account(addr types.Address) (state.Account, error) {
	if *v.fail {
		return state.Account{}, errFlaky
	}
	return v.View.Account(addr)
}

// flaky 换上一个从 flakyView 读状态的交易池。
func (e *env) flaky(fail *bool, onAsset func()) {
	e.c.pool = mempool.New(mempool.DefaultConfig(), e.c.Executor(), func() mempool.StateReader {
		return flakyView{View: e.c.View(), fail: fail, onAsset: onAsset}
	})
}

// 重新检查时状态没读出来，不说明交易不成立：还成立的不能移出，更不能记成“在哪个
// 节点上都不会再上链”。已经不成立的也不能就此放过，下一个区块确认之后要再查一遍，
// 哪怕那个区块与它无关。
func TestRecheckRetriesAfterReadError(t *testing.T) {
	a, b, poor, other := newActor(t), newActor(t), newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b, poor, other})
	f := src.follower()
	fail := false
	f.flaky(&fail, nil)
	id := types.NewAssetID(testChainID, a.addr, 0)
	src.mustSubmit(src.issueTx(a, 0, a.addr, 365))
	f.follow(src.mine())

	transfer := f.transferTx(a, 1, id, b.addr, 0, a.mldsa)
	stale := f.redeemTx(a, 2, id, 0, a.mldsa)
	onward := f.redeemTx(b, 0, id, 1, b.mldsa)
	// poor 的头一笔几乎付光余额，第二笔单独看付得起，头一笔上链之后就付不起了。
	big := f.payTx(poor, 0, other.addr, 900*types.UnitsPerRWC)
	unpaid := f.payTx(poor, 1, other.addr, 500*types.UnitsPerRWC)
	for _, tx := range []*types.Tx{transfer, stale, onward, big, unpaid} {
		f.mustSubmit(tx)
	}
	src.mustSubmit(transfer)
	src.mustSubmit(big)
	fail = true
	f.follow(src.mine())
	fail = false
	for name, tx := range map[string]*types.Tx{"过时的核销": stale, "正好成立的核销": onward, "付不起的付款": unpaid} {
		if f.c.Pool().Get(tx.ID()) == nil {
			t.Fatalf("状态没读出来，还不能对%s下结论，它却被移出了: %+v", name, f.dropped(tx))
		}
	}

	// 下一个区块是空的，与这几笔都无关。
	f.follow(src.mine())
	if d := f.dropped(stale); d.Kind != mempool.DropObsolete || !d.Final {
		t.Fatalf("读得出来之后，过时的核销应当记为不会再生效，实际 %+v", d)
	}
	if d := f.dropped(unpaid); d.Kind != mempool.DropFailed || d.Final {
		t.Fatalf("读得出来之后，付不起的付款应当移出，但不是定论，实际 %+v", d)
	}
	if f.c.Pool().Get(onward.ID()) == nil {
		t.Fatalf("正好成立的核销不应当被移出: %+v", f.dropped(onward))
	}
	src.mustSubmit(onward)
	f.follow(src.mine())
	if info, err := f.c.Tx(onward.ID()); err != nil || !info.Confirmed {
		t.Fatalf("正好成立的核销应当能上链: %v", err)
	}
}

// 一笔交易通过了检查、正在验签的时候，另一个区块确认了，它要操作的仓单变了。那个
// 区块的重新检查看不到它。它不能就这样进池：没有别的事会再查它，它会一直占着序号。
func TestAddRechecksAfterConcurrentCommit(t *testing.T) {
	a, b, x := newActor(t), newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b, x})
	f := src.follower()
	id := types.NewAssetID(testChainID, a.addr, 0)
	src.mustSubmit(src.issueTx(a, 0, a.addr, 365))
	f.follow(src.mine())
	src.mustSubmit(src.transferTx(a, 1, id, b.addr, 0, a.mldsa))
	next := src.mine()

	// 头一次读仓单时，下一个区块已经写进状态，只等交易池放开锁去做它的那一半。
	done := make(chan error, 1)
	fail, once := false, false
	commit := f.commitFor(next)
	f.now = next.Header.TimeMs
	f.flaky(&fail, func() {
		if once {
			return
		}
		once = true
		go func() { done <- f.c.CommitBlock(next, commit) }()
		for f.c.Head().Height != next.Header.Height {
			time.Sleep(time.Millisecond)
		}
	})
	tx := f.redeemTx(x, 0, id, 1, x.mldsa) // 到了版本 1，持有人是 b，不是 x
	err := f.submit(tx)
	if cerr := <-done; cerr != nil {
		t.Fatal(cerr)
	}
	// 交易池的那一半若在验签之后才做，它看得到这一笔，会把它移出；在那之前做，进池
	// 时就要自己查出来。两种次序下它都不能留在池里。
	if f.c.Pool().Get(tx.ID()) != nil {
		t.Fatalf("永远不会生效的核销留在了交易池里（提交的结果：%v）", err)
	}
	if n := f.pendingNonce(x); n != 0 {
		t.Fatalf("序号 0 应当空着，建议的下一个序号却是 %d", n)
	}
}

// 已经记下要重新广播的交易，在取走之前变成悬空的了：别的节点拿到它也打包不了，
// 不取。前面的序号补上之后，它重新算错过了几个区块，到时照样会取到。
func TestOverdueSkipsGapped(t *testing.T) {
	a, b, x := newActor(t), newActor(t), newActor(t)
	src := newEnv(t, nil, []*actor{a, b, x})
	f := src.follower()
	id := types.NewAssetID(testChainID, a.addr, 0)
	src.mustSubmit(src.issueTx(a, 0, a.addr, 365))
	f.follow(src.mine())
	first := f.redeemTx(x, 0, id, 1, x.mldsa) // 到了版本 1，持有人是 b，不是 x
	second := f.payTx(x, 1, f.proposer, 10)
	f.mustSubmit(first)
	f.mustSubmit(second)
	taken := func() bool {
		found := false
		for _, raw := range f.c.Pool().Overdue(256) {
			tx, err := types.DecodeTx(raw)
			if err != nil {
				t.Fatal(err)
			}
			found = found || tx.ID() == second.ID()
		}
		return found
	}
	for range 3 {
		f.follow(src.mine()) // 出块的节点没有这两笔，它们一直错过
	}
	src.mustSubmit(src.transferTx(a, 1, id, b.addr, 0, a.mldsa))
	f.follow(src.mine())
	f.dropped(first)
	for i := range 6 {
		if taken() {
			t.Fatalf("序号 0 空着，第 %d 次取到了序号 1 的付款", i+1)
		}
		f.follow(src.mine())
	}

	f.mustSubmit(f.payTx(x, 0, f.proposer, 20))
	if taken() {
		t.Fatal("序号 0 刚补上，应当重新算错过了几个区块，不该马上取到")
	}
	for range 8 {
		f.follow(src.mine())
		if taken() {
			return
		}
	}
	t.Fatal("序号 0 补上之后又错过了 8 个区块，序号 1 的付款仍没有重新广播")
}
