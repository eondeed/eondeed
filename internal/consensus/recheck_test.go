package consensus_test

// 本文件测试区块校验没有通过、可是它得到了足够预提交的情形：停下之前再校验一次，
// 通过了照常确认并留下一条警告，仍然不通过才停下，停下的原因里有校验的错误。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"eondeed/internal/consensus"
	"eondeed/internal/privval"
	"eondeed/internal/types"
)

// flakyApp 让区块校验的前几次失败，像读状态时磁盘出了错。区块本身没有问题。
type flakyApp struct {
	*fakeApp
	// failures 是还要失败几次，负数表示一直失败。
	failures int
	// checks 是共识一共校验了几次。
	checks int
}

func (a *flakyApp) CheckBlock(b *types.Block) error {
	a.checks++
	if a.failures != 0 {
		if a.failures > 0 {
			a.failures--
		}
		return fmt.Errorf("磁盘读不出来（第 %d 次校验）", a.checks)
	}
	return a.fakeApp.CheckBlock(b)
}

// quorumScene 是 quorumOnUnvotedBlock 搭出来的场面。
type quorumScene struct {
	node  *simNode
	core  *consensus.State
	block *types.Block
	// onBlock 是节点收到提议和正文时的输出，onQuorum 是三张预提交陆续送到时的输出。
	onBlock, onQuorum []consensus.Output
}

// quorumOnUnvotedBlock 搭出这样一个场面：四个验证者里的一个（不是第 0 轮的提议者）
// 收到第 1 块的提议和正文，校验后预投票；随后另外三个验证者给这个区块的预提交
// 陆续送到。wrap 不为空时，节点的状态机用它包过的链。
func quorumOnUnvotedBlock(t *testing.T, seed int64, wrap func(*fakeApp) consensus.App) *quorumScene {
	t.Helper()
	s := newSim(t, 4, seed)
	p0, n := s.proposer(1, 0), s.proposer(1, 1)
	var app consensus.App = n.app
	if wrap != nil {
		app = wrap(n.app)
	}
	pv, err := privval.New(simChainID, n.addr, n.key, n.journal)
	if err != nil {
		t.Fatal(err)
	}
	core, _, err := consensus.New(s.cfg, s.vals, app, pv, s.now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p0.app.BuildBlock(p0.addr, s.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	sc := &quorumScene{node: n, core: core, block: b}
	p := &types.Proposal{Height: 1, Round: 0, ValidRound: types.NoValidRound, Proposer: p0.addr, BlockID: b.Header.ID()}
	if err := p.Sign(simChainID, p0.key); err != nil {
		t.Fatal(err)
	}
	outs, err := core.HandleProposal(p, nil, s.now)
	if err != nil {
		t.Fatal(err)
	}
	sc.onBlock = append(sc.onBlock, outs...)
	if outs, err = core.HandleBlock(b, s.now); err != nil {
		t.Fatal(err)
	}
	sc.onBlock = append(sc.onBlock, outs...)

	for _, other := range s.nodes {
		if other == n {
			continue
		}
		v := &types.Vote{Type: types.VotePrecommit, Height: 1, Round: 0, Validator: other.addr, BlockID: b.Header.ID()}
		if err := v.Sign(simChainID, other.key); err != nil {
			t.Fatal(err)
		}
		// 状态机停下之后，处理消息会返回停下的原因。这里不管，由各个测试去看 core.Err()。
		outs, _ := core.HandleVote(v, s.now)
		sc.onQuorum = append(sc.onQuorum, outs...)
	}
	return sc
}

// flaky 返回一个 wrap：校验的前 failures 次失败，app 里留下包好的链。
func flaky(failures int, app **flakyApp) func(*fakeApp) consensus.App {
	return func(inner *fakeApp) consensus.App {
		*app = &flakyApp{fakeApp: inner, failures: failures}
		return *app
	}
}

// ownPrevote 从输出里找出节点自己在第 1 块第 0 轮的预投票。
func (sc *quorumScene) ownPrevote(t *testing.T) *types.Vote {
	t.Helper()
	for _, out := range sc.onBlock {
		if sv, ok := out.(consensus.SendVote); ok && sv.Vote.Validator == sc.node.addr && sv.Vote.Type == types.VotePrevote {
			return sv.Vote
		}
	}
	t.Fatal("节点收到提议和正文之后没有预投票")
	return nil
}

// height 返回节点的链头高度。
func (sc *quorumScene) height() uint64 {
	h, _ := sc.node.app.Head()
	return h
}

// 区块第一次校验时本机读状态出了错，节点投了空的预投票。随后这个区块得到了足够的
// 预提交：重新校验通过，照常确认，并报告先前那一次的原因。以前校验的结论只记一次，
// 这时节点凭那一次的结论停下，而别的节点都确认了这个区块，它再也跟不上。
func TestCommitRechecksBlockThatFailedOnce(t *testing.T) {
	var app *flakyApp
	sc := quorumOnUnvotedBlock(t, 31, flaky(1, &app))
	id, onQuorum := sc.block.Header.ID(), sc.onQuorum

	// 预投票照第一次校验的结论办：投空票。这一点没有变。
	if v := sc.ownPrevote(t); !v.BlockID.IsZero() {
		t.Fatalf("第一次校验没有通过，预投票应当是空票，实际投给了 %s", v.BlockID.Short())
	}
	if app.checks != 2 {
		t.Fatalf("区块应当正好校验两次（预投票之前一次，确认之前再一次），实际 %d 次", app.checks)
	}
	if err := sc.core.Err(); err != nil {
		t.Fatalf("区块得到了足够的预提交，重新校验也通过了，状态机不应停下: %v", err)
	}
	if h, head := sc.node.app.Head(); h != 1 || head != id {
		t.Fatalf("区块应当已经确认，链头却在高度 %d", h)
	}

	// 输出里先是重新校验的报告，后是确认。报告里带着先前那一次的原因。
	reported, decided := -1, -1
	for i, out := range onQuorum {
		switch o := out.(type) {
		case consensus.Rechecked:
			if reported >= 0 {
				t.Fatal("同一个区块报告了两次重新校验")
			}
			reported = i
			if o.Height != 1 || o.Round != 0 || o.BlockID != id {
				t.Fatalf("报告的位置应为高度 1 第 0 轮的区块 %s，实际 %+v", id.Short(), o)
			}
			if o.Err == nil || !strings.Contains(o.Err.Error(), "磁盘读不出来（第 1 次校验）") {
				t.Fatalf("报告里应当带着先前没有通过的原因，实际 %v", o.Err)
			}
		case consensus.Decided:
			decided = i
			if o.Block.Header.ID() != id {
				t.Fatalf("确认的应当是区块 %s，实际 %s", id.Short(), o.Block.Header.ID().Short())
			}
		}
	}
	if reported < 0 || decided < 0 || reported > decided {
		t.Fatalf("输出里应当先报告重新校验、再确认区块，实际位置 %d 和 %d", reported, decided)
	}
}

// 校验一次就通过的区块，确认时不再校验，也没有什么可报告的。
func TestCommitDoesNotRecheckValidBlock(t *testing.T) {
	var app *flakyApp
	sc := quorumOnUnvotedBlock(t, 31, flaky(0, &app))
	if v := sc.ownPrevote(t); v.BlockID != sc.block.Header.ID() {
		t.Fatal("区块有效，预投票应当投给它")
	}
	if app.checks != 1 {
		t.Fatalf("有效的区块只校验一次，实际 %d 次", app.checks)
	}
	if sc.height() != 1 || sc.core.Err() != nil {
		t.Fatalf("区块应当已经确认：高度 %d，%v", sc.height(), sc.core.Err())
	}
	for _, out := range sc.onQuorum {
		if _, ok := out.(consensus.Rechecked); ok {
			t.Fatal("区块一次就校验通过了，不应报告重新校验")
		}
	}
}

// 重新校验仍然不通过才停下，只多校验这一次，停下的原因里有校验的错误。
// 以前只说“校验不通过”，不说为什么。
func TestCommitHaltsWhenBlockStillInvalid(t *testing.T) {
	var app *flakyApp
	sc := quorumOnUnvotedBlock(t, 31, flaky(-1, &app))
	err := sc.core.Err()
	if err == nil {
		t.Fatal("区块得到了足够的预提交而本节点两次校验都不通过，状态机应当停下")
	}
	for _, want := range []string{
		"高度 1 的区块 " + sc.block.Header.ID().Short(),
		"得到了足够的预提交，但本节点校验不通过",
		"磁盘读不出来（第 2 次校验）", // 停下之前那一次的错误
		"磁盘读不出来（第 1 次校验）", // 先前那一次的也留着：两次不一样时都要看得到
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("停下的原因里应当有“%s”，实际：%v", want, err)
		}
	}
	if app.checks != 2 {
		t.Fatalf("停下之前只多校验一次，一共两次，实际 %d 次", app.checks)
	}
	if sc.height() != 0 {
		t.Fatalf("校验不通过的区块不应确认，链头却到了高度 %d", sc.height())
	}
	for _, out := range sc.onQuorum {
		switch out.(type) {
		case consensus.Decided, consensus.Rechecked:
			t.Fatalf("状态机停下了，不应有 %T 这样的输出", out)
		}
	}
}

// 两次校验的错误相同时，停下的原因里只写一遍。
func TestCommitHaltReasonNamesRejection(t *testing.T) {
	sc := quorumOnUnvotedBlock(t, 32, func(app *fakeApp) consensus.App {
		app.reject = func(*types.Block) bool { return true }
		return app
	})
	err := sc.core.Err()
	if err == nil || !strings.Contains(err.Error(), "校验不通过: 测试指定为无效") {
		t.Fatalf("停下的原因里应当有校验的错误，实际 %v", err)
	}
	if strings.Count(err.Error(), "测试指定为无效") != 1 || strings.Contains(err.Error(), "先前一次") {
		t.Fatalf("两次校验的错误相同，原因里只应写一遍，实际 %v", err)
	}
}

// 放在整个网络里看：一个节点第一次校验某个区块时出了错，别的节点照常确认了它。
// 这个节点跟着确认，之后的高度也不掉队，整个过程只报告一次。
func TestNodeKeepsUpAfterOneFailedCheck(t *testing.T) {
	s := newSim(t, 4, 33)
	n := s.proposer(1, 1)
	failed := false
	n.app.reject = func(*types.Block) bool {
		if failed {
			return false
		}
		failed = true
		return true
	}
	s.startAll()
	s.mustReach(5, 30*time.Second)
	s.checkChains()
	if !failed {
		t.Fatal("场景没有搭起来：节点的第一次校验应当失败")
	}
	if s.rechecked != 1 {
		t.Fatalf("应当正好报告一次重新校验，实际 %d 次", s.rechecked)
	}
}
