package consensus_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/types"
)

// 一张预提交只到了一个节点，投它的验证者随后离线。
//
// 四个等权验证者，按第 1 个高度各轮的提议次序叫作甲（第 0 轮的提议者）和另外
// 三个角色：晚启动的、正常的、离线的。第 0 轮的提议没有到晚启动的和离线的
// 节点，这一轮以三张空的预提交结束；其中离线节点的那张只到了晚启动的节点，
// 然后它就离线了。晚启动的节点凑够了三张，进了第 1 轮并在那里签了消息；
// 甲和正常节点各只有两张，还在第 0 轮。
//
// 这时四个里有三个在线而且互相连通，必须能继续出块。晚启动的节点只重发自己的
// 票是不够的：它在第 0 轮没有票。它得把手里别人的票转发出去。三个节点一起
// 重启之后也得如此，这时它手里的票是从签名记录里读回来的。
func TestVoteReachingOnlyOneNode(t *testing.T) {
	roles := [][3]uint32{{1, 2, 3}, {1, 3, 2}, {2, 1, 3}, {2, 3, 1}, {3, 1, 2}, {3, 2, 1}}
	for _, restart := range []bool{false, true} {
		for _, r := range roles {
			mode := "三个节点一直在线"
			if restart {
				mode = "三个节点一起重启"
			}
			name := fmt.Sprintf("%s/晚启动的是第%d轮提议者/离线的是第%d轮提议者", mode, r[0], r[2])
			t.Run(name, func(t *testing.T) {
				s := newSim(t, 4, 240)
				s.cfg = consensus.DefaultConfig(simChainID, 2*time.Second)
				first := s.proposer(1, 0)
				late, normal, gone := s.proposer(1, r[0]), s.proposer(1, r[1]), s.proposer(1, r[2])
				s.filter = func(from, to int, msg any) bool {
					switch m := msg.(type) {
					case proposalMsg:
						return to != gone.idx && to != late.idx
					case voteMsg:
						if from == gone.idx && m.v.Type == types.VotePrecommit && to != late.idx {
							return false
						}
					}
					return true
				}
				s.start(first.idx)
				s.start(normal.idx)
				s.start(gone.idx)
				s.runFor(2600 * time.Millisecond)
				s.start(late.idx)
				s.runFor(1900 * time.Millisecond)
				if got := late.core.Snapshot().PrecommitPower; got != 3 {
					t.Fatalf("准备阶段：晚启动的节点应当有三张预提交，实际 %d", got)
				}
				for _, n := range []*simNode{first, normal} {
					if got := n.core.Snapshot().PrecommitPower; got != 2 {
						t.Fatalf("准备阶段：节点 %d 应当只有两张预提交，实际 %d", n.idx, got)
					}
				}

				// 离线的节点走了。晚启动的节点先单独待一阵，让它进第 1 轮并在那里签出消息：
				// 之后它不会再回第 0 轮投票，别的节点只能靠它转发的票离开第 0 轮。
				s.crash(gone.idx)
				s.filter = nil
				s.partition([]int{late.idx}, []int{first.idx, normal.idx})
				s.runFor(7 * time.Second)
				if got := late.core.Snapshot().Round; got == 0 {
					t.Fatal("准备阶段：晚启动的节点应当已经离开第 0 轮")
				}
				for _, n := range []*simNode{first, normal} {
					if got := n.core.Snapshot().Round; got != 0 {
						t.Fatalf("准备阶段：节点 %d 应当还在第 0 轮，实际在第 %d 轮", n.idx, got)
					}
				}
				if restart {
					for _, n := range []*simNode{late, first, normal} {
						s.crash(n.idx)
					}
					s.runFor(100 * time.Millisecond)
				}
				s.heal()
				if restart {
					for _, n := range []*simNode{late, first, normal} {
						s.start(n.idx)
					}
				}
				before := s.relayed
				s.mustReach(3, 120*time.Second, late.idx, first.idx, normal.idx)
				s.checkChains()
				if s.relayed == before {
					t.Error("没有节点转发过别人的票")
				}
			})
		}
	}
}

// 签名记录里换轮的依据在用之前要逐张验签：坏了的票不能计入，更不能转发。
func TestRestartDiscardsForgedRoundEnd(t *testing.T) {
	s := newSim(t, 4, 241)
	n := s.nodes[0]
	type savedRoundEnd struct {
		_          struct{} `cbor:",toarray"`
		Round      uint32
		Precommits []types.Vote
	}
	end := savedRoundEnd{Round: 0}
	for _, other := range s.nodes[1:] {
		v := types.Vote{Type: types.VotePrecommit, Height: 1, Round: 0, Validator: other.addr}
		if err := v.Sign(simChainID, other.key); err != nil {
			t.Fatal(err)
		}
		// 签名改掉一个字节。
		v.Signature[10] ^= 0xff
		end.Precommits = append(end.Precommits, v)
	}
	if err := n.journal.PutJournal(1, "e/00000000", codec.MustMarshal(&end)); err != nil {
		t.Fatal(err)
	}
	s.start(0)
	if got := n.core.Snapshot().PrecommitPower; got != 0 {
		t.Fatalf("签名对不上的预提交被计入了，投票权 %d", got)
	}

	// 对照：签名完好的三张读回来之后都计入。
	s2 := newSim(t, 4, 241)
	n2 := s2.nodes[0]
	good := savedRoundEnd{Round: 0}
	for _, other := range s2.nodes[1:] {
		v := types.Vote{Type: types.VotePrecommit, Height: 1, Round: 0, Validator: other.addr}
		if err := v.Sign(simChainID, other.key); err != nil {
			t.Fatal(err)
		}
		good.Precommits = append(good.Precommits, v)
	}
	if err := n2.journal.PutJournal(1, "e/00000000", codec.MustMarshal(&good)); err != nil {
		t.Fatal(err)
	}
	s2.start(0)
	if got := n2.core.Snapshot().PrecommitPower; got != 3 {
		t.Fatalf("签名完好的预提交应当都计入，实际投票权 %d", got)
	}
}

// 落后的验证者追上来之后，下一个高度从追完的时刻起算，不把追过的每个区块各算
// 一个出块间隔。追上来的节点正好是下一个高度的提议者时，别的节点只能等它。
func TestCatchUpDoesNotDelayNextHeight(t *testing.T) {
	var delays []time.Duration
	for _, backlog := range []uint64{16, 64} {
		s := newSim(t, 4, 242)
		s.cfg = consensus.DefaultConfig(simChainID, 2*time.Second)
		late := s.proposer(backlog+1, 0).idx
		var others []int
		for i := range s.nodes {
			if i != late {
				s.start(i)
				others = append(others, i)
			}
		}
		s.mustReach(backlog, 12*time.Minute, others...)
		// 再停掉一个：剩下两个凑不够数，链停在这个高度，等落后的那个回来。
		s.crash(others[0])
		s.runFor(4 * time.Second)
		if got := s.maxHeight(); got != backlog {
			t.Fatalf("准备阶段：链应当停在高度 %d，实际 %d", backlog, got)
		}
		s.start(late)
		s.mustReach(backlog, 90*time.Second, late)
		caught := s.now
		s.mustReach(backlog+1, 3*time.Minute, late, others[1], others[2])
		s.checkChains()
		delay := s.now.Sub(caught)
		t.Logf("落后 %d 个区块：追完之后 %v 确认了下一个区块", backlog, delay)
		// 两个出块间隔加上一轮的三个等待时间，留一倍余量。
		if limit := 12 * time.Second; delay > limit {
			t.Errorf("落后 %d 个区块：追完之后等了 %v 才确认下一个区块，超过 %v", backlog, delay, limit)
		}
		delays = append(delays, delay)
	}
	if diff := delays[1] - delays[0]; diff > 2*time.Second {
		t.Errorf("追完之后的等待随落后的区块数增长：落后 16 个时 %v，落后 64 个时 %v", delays[0], delays[1])
	}
}

// 作恶的提议者把区块的时间戳填成 64 位整数的最大值。这个区块一旦确认，之后再也
// 组不出时间戳更大的区块，链就永久停了。诚实节点对时间戳超前本机时钟太多的提议
// 预投空票，它得不到足够的票。
func TestFarFutureTimestampIsNotVotedFor(t *testing.T) {
	s := newSim(t, 4, 243)
	s.cfg.MaxClockDrift = 30 * time.Second
	bad := s.proposer(1, 0)
	bad.byzantine = true
	proposed := 0
	s.byzProposal = func(n *simNode, o consensus.SendProposal) {
		// 每次轮到它提议都换成一个时间戳在极远将来的区块，其余照常。
		b, err := n.app.BuildBlock(n.addr, math.MaxInt64)
		if err != nil {
			t.Fatal(err)
		}
		p := &types.Proposal{
			Height: o.Proposal.Height, Round: o.Proposal.Round, ValidRound: types.NoValidRound,
			BlockID: b.Header.ID(), Proposer: n.addr,
		}
		if err := p.Sign(simChainID, n.key); err != nil {
			t.Fatal(err)
		}
		n.held[b.Header.ID()] = b
		proposed++
		s.broadcast(n.idx, proposalMsg{p, nil})
	}
	s.byzVote = func(n *simNode, v *types.Vote) { s.broadcast(n.idx, voteMsg{v}) }
	var honest []int
	for _, n := range s.nodes {
		if n != bad {
			honest = append(honest, n.idx)
		}
	}
	s.startAll()
	s.mustReach(8, 300*time.Second, honest...)
	s.checkChains()
	if proposed == 0 {
		t.Fatal("作恶节点一次都没有提议，场景没有搭起来")
	}
	if s.futureBlocks == 0 {
		t.Error("没有节点报告过“提议的时间戳超前太多”：运维的人看不到链为什么一直换轮")
	}
	limit := s.now.Add(s.cfg.MaxClockDrift).UnixMilli()
	for _, i := range honest {
		for _, b := range s.nodes[i].app.blocks {
			if b.Header.TimeMs > limit {
				t.Fatalf("节点 %d 确认了时间戳为 %d 的区块（高度 %d），远远超前于时钟", i, b.Header.TimeMs, b.Header.Height)
			}
		}
	}
}

// 转发别人的票要有限度。十个验证者时分成三组轮流：停在更早一轮的节点每催一次，
// 本节点补发一次自己的票，每三次里只有一次把别人的票也转发出去。催得再勤，
// 一个重发间隔里也只动作一次。见过对方在更靠后的轮次里发过消息的，它的旧票
// 只是迟到的或者别人转发来的，不算信号。
func TestRelayOfOthersVotesIsBounded(t *testing.T) {
	s := newSim(t, 10, 244)
	s.cfg = consensus.DefaultConfig(simChainID, 2*time.Second)
	n := s.nodes[0]
	s.start(n.idx)

	// feed 把一张票直接交给节点 0，返回它因此转发了几张别人的票。
	feed := func(v *types.Vote) (others int) {
		t.Helper()
		outs, err := n.core.HandleVote(v, s.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range outs {
			if sv, ok := o.(consensus.SendVote); ok && sv.Vote.Validator != n.addr {
				others++
			}
		}
		s.exec(n, outs)
		return others
	}
	sign := func(from *simNode, typ types.VoteType, round uint32) *types.Vote {
		t.Helper()
		v := &types.Vote{Type: typ, Height: 1, Round: round, Validator: from.addr}
		if err := v.Sign(simChainID, from.key); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// 七个验证者在第 0 轮预提交空票：超过三分之二，节点 0 等一个超时后进第 1 轮。
	voters := s.nodes[1:8]
	for _, from := range voters {
		if got := feed(sign(from, types.VotePrecommit, 0)); got != 0 {
			t.Fatalf("还在同一轮，不该转发，却转发了 %d 张", got)
		}
	}
	s.runFor(10 * time.Second)
	if got := n.core.Snapshot().Round; got != 1 {
		t.Fatalf("准备阶段：节点 0 应当在第 1 轮，实际在第 %d 轮", got)
	}

	// 验证者 1 一直停在第 0 轮，每个重发间隔重发一次它的票。
	stuck := sign(voters[0], types.VotePrecommit, 0)
	var full, quiet int
	for i := 0; i < 6; i++ {
		switch got := feed(stuck); {
		case got == 0:
			quiet++
		case got >= len(voters)-1:
			full++
		default:
			t.Fatalf("第 %d 次：转发了 %d 张，既不是不转发，也不是把那一轮别人的票都转发", i+1, got)
		}
		// 同一个间隔里再催，不再动作。
		if got := feed(stuck); got != 0 {
			t.Fatalf("第 %d 次：同一个重发间隔里又转发了 %d 张", i+1, got)
		}
		s.runFor(s.cfg.Rebroadcast)
	}
	// 十个验证者分三组：六次里轮到两次。
	if full != 2 || quiet != 4 {
		t.Fatalf("六次里应当有两次转发别人的票、四次只补发自己的，实际 %d 次和 %d 次", full, quiet)
	}

	// 验证者 2 已经在第 1 轮发过消息：它那张第 0 轮的旧票不是求助的信号。
	moved := voters[1]
	feed(sign(moved, types.VotePrevote, 1))
	for i := 0; i < 3; i++ {
		s.runFor(s.cfg.Rebroadcast)
		if got := feed(sign(moved, types.VotePrecommit, 0)); got != 0 {
			t.Fatalf("对方已经到了第 1 轮，它的旧票却让本节点转发了 %d 张", got)
		}
	}
}

// 一轮结束的依据写不进签名记录。偶尔一次：重试之后照常换轮，依据也确实存下了。
// 一直写不进去：状态机停下并说明原因，不带着一份没有存下的依据进下一轮。
func TestRoundEndWriteFailure(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		name, failures := "偶尔一次", 1
		if persistent {
			name, failures = "一直写不进去", -1
		}
		t.Run(name, func(t *testing.T) {
			s := newSim(t, 4, 245)
			j := &flakyJournal{MemJournal: s.nodes[0].journal, prefix: "e/", failures: failures}
			n, err := s.startWith(j)
			if err != nil {
				t.Fatal(err)
			}
			// 另外三个验证者在第 0 轮预提交空票：过了三分之二，再等一个超时就换轮。
			var timer *consensus.Timer
			for _, from := range s.nodes[1:] {
				v := &types.Vote{Type: types.VotePrecommit, Height: 1, Round: 0, Validator: from.addr}
				if err := v.Sign(simChainID, from.key); err != nil {
					t.Fatal(err)
				}
				outs, err := n.core.HandleVote(v, s.now)
				if err != nil {
					t.Fatal(err)
				}
				for _, o := range outs {
					if st, ok := o.(consensus.StartTimer); ok && st.Timer.Kind == consensus.TimerPrecommit {
						timer = &st.Timer
					}
				}
			}
			if timer == nil {
				t.Fatal("场景没有搭起来：预提交过了三分之二，却没有启动换轮的定时器")
			}
			n.core.HandleTimeout(*timer, s.now.Add(time.Minute))
			err = n.core.Err()
			if persistent {
				if err == nil {
					t.Fatal("换轮的依据写不进去，状态机却没有停下")
				}
				if !strings.Contains(err.Error(), "签名记录") {
					t.Fatalf("错误没有说明原因: %v", err)
				}
				if got := n.core.Snapshot().Round; got != 0 {
					t.Fatalf("依据没有存下，却进了第 %d 轮", got)
				}
				if j.failed < 2 {
					t.Fatalf("只试了 %d 次就放弃了", j.failed)
				}
				return
			}
			if err != nil {
				t.Fatalf("写入只失败一次，状态机却停下了: %v", err)
			}
			if j.failed != 1 {
				t.Fatalf("应当正好失败 1 次，实际 %d 次：这个场景没有真正考到写入失败", j.failed)
			}
			if got := n.core.Snapshot().Round; got != 1 {
				t.Fatalf("应当进了第 1 轮，实际在第 %d 轮", got)
			}
			names, _, err := j.Journal(1)
			if err != nil {
				t.Fatal(err)
			}
			saved := false
			for _, name := range names {
				saved = saved || strings.HasPrefix(name, "e/")
			}
			if !saved {
				t.Fatal("换了轮，签名记录里却没有这一轮结束的依据")
			}
		})
	}
}
