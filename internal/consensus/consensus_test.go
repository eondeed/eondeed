package consensus_test

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/types"
)

// 网络正常时每个高度都在第 0 轮确认，出块节奏等于目标间隔，提议者轮流。
func TestHappyPath(t *testing.T) {
	s := newSim(t, 4, 1)
	s.startAll()
	start := s.now
	const target = 20
	s.mustReach(target, 60*time.Second)
	for h := uint64(1); h <= target; h++ {
		if r := s.commitRound[h]; r != 0 {
			t.Fatalf("高度 %d 在第 %d 轮才确认，网络正常时应在第 0 轮", h, r)
		}
	}
	// 第 1 块立刻开始，之后每秒一块：确认第 20 块时大约过了 19 秒。
	if elapsed := s.now.Sub(start); elapsed < 18*time.Second || elapsed > 21*time.Second {
		t.Fatalf("确认 %d 个区块用了 %s，目标间隔 1 秒时应约为 19 秒", target, elapsed)
	}
	s.checkChains()
	count := map[types.Address]int{}
	for _, b := range s.nodes[0].app.blocks[:target] {
		count[b.Header.Proposer]++
	}
	for _, n := range s.nodes {
		if count[n.addr] != target/4 {
			t.Fatalf("节点 %d 提议了 %d 个区块，四个等权验证者应各提议 %d 个", n.idx, count[n.addr], target/4)
		}
	}
	if s.misbehaviors != 0 {
		t.Fatalf("没有节点作恶，却报告了 %d 次", s.misbehaviors)
	}
}

// 只有一个验证者时共识照常运行，它自己的票就超过三分之二。
func TestSingleValidator(t *testing.T) {
	s := newSim(t, 1, 1)
	s.startAll()
	s.mustReach(5, 30*time.Second)
}

// 只有一个验证者时，在签名之后、提交之前的任何一步崩溃，重启后都能接着走完，
// 靠的是签名记录里自己的提议、区块和投票。
func TestSingleValidatorCrashRecovery(t *testing.T) {
	for _, kind := range []string{"proposal", "prevote", "precommit"} {
		t.Run(kind, func(t *testing.T) {
			s := newSim(t, 1, 1)
			crashed := false
			s.onSigned = func(n *simNode, k signKey, id codec.Hash) {
				if !crashed && k.height == 3 && k.kind == kind {
					crashed = true
					s.crash(0)
					s.at(200*time.Millisecond, func() { s.start(0) })
				}
			}
			s.startAll()
			s.mustReach(6, 60*time.Second)
			if !crashed {
				t.Fatal("没有触发崩溃")
			}
			if r := s.commitRound[3]; r != 0 {
				t.Fatalf("崩溃的那个高度在第 %d 轮确认，应当接着原来的第 0 轮走完", r)
			}
		})
	}
}

// M3 通过条件：停掉当轮提议者可换轮继续。
func TestProposerDown(t *testing.T) {
	s := newSim(t, 4, 2)
	s.startAll()
	s.mustReach(3, 30*time.Second)

	// 停掉稍后某个高度第 0 轮的提议者。它不在的时候，凡是轮到它提议的高度
	// 都要等到超时、换到第 1 轮，由下一个验证者提议。
	from := s.maxHeight() + 2
	victim := s.proposer(from, 0)
	s.crash(victim.idx)
	var rest []int
	for i := range s.nodes {
		if i != victim.idx {
			rest = append(rest, i)
		}
	}
	const span = 9
	s.mustReach(from+span, 120*time.Second, rest...)
	missed := 0
	for h := from; h <= from+span; h++ {
		wantVictim := s.vals.Proposer(h, 0) == victim.addr
		switch r := s.commitRound[h]; {
		case wantVictim && r == 0:
			t.Fatalf("高度 %d 的第 0 轮提议者已停止，却在第 0 轮确认了", h)
		case !wantVictim && r != 0:
			t.Fatalf("高度 %d 的提议者在线，却拖到第 %d 轮", h, r)
		case wantVictim:
			missed++
		}
	}
	if missed < 2 {
		t.Fatalf("这段高度里应有至少 2 个轮到已停止的节点提议，实际 %d 个", missed)
	}
	if h := s.height(victim.idx); h >= from {
		t.Fatalf("已停止的节点高度不应增长，实际 %d", h)
	}

	// 重新启动后它从别的节点取回缺的区块，追上来。
	s.start(victim.idx)
	s.mustReach(s.maxHeight()+3, 60*time.Second)
	s.checkChains()
}

// M3 通过条件：2 对 2 分区停止确认，恢复后各节点收敛。
func TestPartitionTwoTwo(t *testing.T) {
	s := newSim(t, 4, 3)
	s.startAll()
	s.mustReach(5, 30*time.Second)

	s.partition([]int{0, 1}, []int{2, 3})
	s.runFor(3 * time.Second) // 分区那一刻已经凑够票的高度可以确认完
	var before []uint64
	for i := range s.nodes {
		before = append(before, s.height(i))
	}
	s.runFor(60 * time.Second)
	for i := range s.nodes {
		if h := s.height(i); h != before[i] {
			t.Fatalf("分区期间节点 %d 从高度 %d 涨到了 %d：两边各只有一半投票权，都不应确认区块", i, before[i], h)
		}
	}

	s.heal()
	healed := s.now
	target := s.maxHeight() + 5
	s.mustReach(target, 60*time.Second)
	s.checkChains()
	t.Logf("分区 63 秒期间没有新区块；恢复后 %s 内又确认了 5 个", s.now.Sub(healed).Round(100*time.Millisecond))
}

// 3 对 1 分区：多数一侧继续出块，少数一侧停住，恢复后追上。
func TestPartitionThreeOne(t *testing.T) {
	s := newSim(t, 4, 4)
	s.startAll()
	s.mustReach(3, 30*time.Second)

	s.partition([]int{0, 1, 2}, []int{3})
	s.runFor(2 * time.Second)
	stuck := s.height(3)
	s.mustReach(stuck+8, 120*time.Second, 0, 1, 2)
	if h := s.height(3); h != stuck {
		t.Fatalf("被隔开的节点从高度 %d 涨到了 %d", stuck, h)
	}

	s.heal()
	s.mustReach(s.maxHeight()+3, 60*time.Second)
	s.checkChains()
}

// 丢包三成时仍能前进：靠的是没有进展时重发，以及给落后节点补票。
func TestMessageLoss(t *testing.T) {
	s := newSim(t, 4, 5)
	s.dropRate = 0.3
	s.startAll()
	s.mustReach(15, 600*time.Second)
	s.checkChains()
}

// M3 通过条件：重启不双投。
//
// 节点在第 0 轮给区块预投票之后崩溃。重启后它收不到这一轮的提议，等到超时，
// 按算法应当投空票，这与它崩溃前投的票冲突。签名记录在的时候这张票签不出来；
// 把签名记录弄丢，同样的场景就真的双投了，仿真的检查能发现。
func TestRestartNoDoubleSign(t *testing.T) {
	run := func(t *testing.T, loseJournal bool) (equivocations int) {
		s := newSim(t, 4, 7)
		s.tolerateEquivocation = loseJournal
		// 挑一个不是第 0 轮提议者的节点。
		victim := s.proposer(1, 1).idx
		s.nodes[victim].volatile = loseJournal
		crashed := false
		s.filter = func(from, to int, msg any) bool {
			switch m := msg.(type) {
			case voteMsg:
				// 第 0 轮的预提交全部丢掉，这一轮确认不了，各节点停在原地。
				if m.v.Height == 1 && m.v.Round == 0 && m.v.Type == types.VotePrecommit {
					return false
				}
			case proposalMsg:
				// 重启之后它再也收不到第 0 轮的提议。
				if crashed && to == victim && m.p.Height == 1 && m.p.Round == 0 {
					return false
				}
			}
			return true
		}
		s.onSigned = func(n *simNode, k signKey, id codec.Hash) {
			if !crashed && n.idx == victim && k.height == 1 && k.round == 0 && k.kind == "prevote" && !id.IsZero() {
				crashed = true
				s.crash(victim)
				s.at(50*time.Millisecond, func() { s.start(victim) })
			}
		}
		s.startAll()
		s.runFor(10 * time.Second)
		if !crashed {
			t.Fatal("没有触发崩溃")
		}
		if h := s.maxHeight(); h != 0 {
			t.Fatalf("预提交都被丢掉了，却确认到了高度 %d", h)
		}
		// 放开网络，链应当继续。
		s.filter = nil
		s.mustReach(3, 60*time.Second)
		s.checkChains()
		return s.equivocations
	}

	t.Run("签名记录完好", func(t *testing.T) {
		if n := run(t, false); n != 0 {
			t.Fatalf("出现了 %d 次双投", n)
		}
	})
	t.Run("签名记录丢失时确实会双投", func(t *testing.T) {
		if n := run(t, true); n == 0 {
			t.Fatal("弄丢签名记录后没有出现双投：这个场景没有真正考到签名记录")
		}
	})
}

// 重启之后锁仍然有效。
//
// 节点 A 在第 0 轮看到区块 X 得到足够的预投票，锁定并预提交 X，然后崩溃。
// 其他节点没看到，第 0 轮没有确认。第 1 轮的提议者提议了另一个区块 Y。
// A 重启后必须记得自己锁在 X 上，对 Y 投空的预投票。忘了锁就会给 Y 投票，
// 而它已经对 X 预提交过，这正是会导致分叉的行为。
func TestRestartKeepsLock(t *testing.T) {
	run := func(t *testing.T, loseJournal bool) (prevoteRound1 codec.Hash, blockX codec.Hash) {
		s := newSim(t, 4, 11)
		s.tolerateEquivocation = loseJournal
		p0, p1 := s.proposer(1, 0).idx, s.proposer(1, 1).idx
		var a, d int = -1, -1
		for i := range s.nodes {
			if i != p0 && i != p1 {
				if a == -1 {
					a = i
				} else {
					d = i
				}
			}
		}
		s.nodes[a].volatile = loseJournal
		crashed := false
		s.filter = func(from, to int, msg any) bool {
			switch m := msg.(type) {
			case proposalMsg:
				// D 收不到第 0 轮的提议，超时后投空票。
				if to == d && m.p.Height == 1 && m.p.Round == 0 {
					return false
				}
			case voteMsg:
				// A 的第 0 轮预投票到不了别人那里：只有 A 自己凑够了三张 X。
				if from == a && m.v.Height == 1 && m.v.Round == 0 && m.v.Type == types.VotePrevote {
					return false
				}
			}
			return true
		}
		s.onSigned = func(n *simNode, k signKey, id codec.Hash) {
			if !crashed && n.idx == a && k.height == 1 && k.round == 0 && k.kind == "precommit" && !id.IsZero() {
				crashed = true
				blockX = id
				s.crash(a)
				s.at(50*time.Millisecond, func() { s.start(a) })
			}
		}
		s.startAll()
		s.mustReach(2, 60*time.Second)
		if !crashed {
			t.Fatal("A 没有锁定并预提交 X，场景没有搭起来")
		}
		if s.commitRound[1] == 0 {
			t.Fatal("高度 1 在第 0 轮就确认了，场景没有搭起来")
		}
		vote, ok := s.signed[signKey{s.nodes[a].addr, 1, 1, "prevote"}]
		if !ok {
			t.Fatal("A 在第 1 轮没有预投票")
		}
		s.checkChains()
		return vote, blockX
	}

	t.Run("签名记录完好", func(t *testing.T) {
		vote, _ := run(t, false)
		if !vote.IsZero() {
			t.Fatalf("A 锁在 X 上，第 1 轮却给 %s 投了预投票", vote.Short())
		}
	})
	t.Run("签名记录丢失时确实会忘掉锁", func(t *testing.T) {
		vote, x := run(t, true)
		if vote.IsZero() || vote == x {
			t.Fatal("弄丢签名记录后 A 仍然投了空票：这个场景没有真正考到锁的恢复")
		}
	})
}

// 一个验证者作恶：对不同的节点提议不同的区块、投互相矛盾的票。
// 它只有四分之一的投票权，诚实节点之间不会分叉，链也不会停。
func TestByzantineEquivocator(t *testing.T) {
	observed := 0
	for seed := int64(1); seed <= 4; seed++ {
		s := newSim(t, 4, 100+seed)
		s.nodes[3].byzantine = true
		s.startAll()
		s.mustReach(12, 600*time.Second, 0, 1, 2)
		s.checkChains()
		observed += s.misbehaviors
	}
	if observed == 0 {
		t.Fatal("诚实节点一次作恶都没有观察到")
	}
	t.Logf("诚实节点共观察到 %d 次同一位置的矛盾消息", observed)
}

// 作恶节点让一个诚实节点单独锁定，其他节点必须能凭提议附带的证明跟上。
//
// 第 0 轮：作恶节点 Z 对节点 L 给区块 X 投预投票，对其他人投空票。节点 O 没收到
// 提议，也投空票。于是只有 L 看到 X 凑够三票（提议者、L、Z），锁定 X 并预提交；
// 其他人凑不够，这一轮没有确认。
// 第 1 轮：轮到 L 提议，它重新提议 X，附上第 0 轮那三张预投票。其他节点手里
// Z 的第一张票是空票，必须把附带的这张也计入，才能确认 X 在第 0 轮确实得到过
// 足够的预投票，从而给 X 投票。Z 此后不再发任何消息，所以第 1 轮能确认，
// 靠的只能是三个诚实节点都投了 X。
func TestLockedByEquivocation(t *testing.T) {
	s := newSim(t, 4, 21)
	p0, l, z, o := s.proposer(1, 0).idx, s.proposer(1, 1).idx, s.proposer(1, 2).idx, s.proposer(1, 3).idx
	s.nodes[z].byzantine = true
	s.filter = func(from, to int, msg any) bool {
		if m, ok := msg.(proposalMsg); ok && to == o && m.p.Height == 1 && m.p.Round == 0 {
			return false
		}
		return true
	}
	s.byzProposal = func(n *simNode, out consensus.SendProposal) {
		if out.Proposal.Height > 1 {
			s.broadcast(n.idx, proposalMsg{out.Proposal, out.POL})
		}
	}
	split := false
	s.byzVote = func(n *simNode, v *types.Vote) {
		if v.Height > 1 {
			s.broadcast(n.idx, voteMsg{v})
			return
		}
		if v.Round != 0 || v.Type != types.VotePrevote || v.IsNil() || split {
			return
		}
		split = true
		empty := &types.Vote{Type: types.VotePrevote, Height: 1, Round: 0, Validator: n.addr}
		if err := empty.Sign(simChainID, n.key); err != nil {
			t.Fatal(err)
		}
		s.sendTo(n.idx, l, voteMsg{v})
		s.sendTo(n.idx, p0, voteMsg{empty})
		s.sendTo(n.idx, o, voteMsg{empty})
	}
	var lockedOn codec.Hash
	s.onSigned = func(n *simNode, k signKey, id codec.Hash) {
		if n.idx == l && k.height == 1 && k.round == 0 && k.kind == "precommit" {
			lockedOn = id
		}
	}
	s.startAll()
	s.mustReach(1, 30*time.Second, p0, l, o)
	if !split {
		t.Fatal("作恶节点没有发出矛盾的预投票，场景没有搭起来")
	}
	if lockedOn.IsZero() {
		t.Fatal("节点 L 在第 0 轮没有锁定区块，场景没有搭起来")
	}
	for _, i := range []int{p0, o} {
		if id := s.signed[signKey{s.nodes[i].addr, 1, 0, "precommit"}]; !id.IsZero() {
			t.Fatalf("节点 %d 在第 0 轮也预提交了区块，场景没有搭起来", i)
		}
	}
	if r := s.commitRound[1]; r != 1 {
		t.Fatalf("高度 1 在第 %d 轮确认；L 在第 1 轮带着证明重新提议时就应当确认", r)
	}
	if got := s.nodes[p0].app.blocks[0].Header.ID(); got != lockedOn {
		t.Fatalf("确认的区块 %s 不是 L 锁定的 %s", got.Short(), lockedOn.Short())
	}
	if s.misbehaviors == 0 {
		t.Fatal("其他节点先后收到了 Z 的两张矛盾的预投票，却没有报告")
	}
	s.mustReach(4, 60*time.Second)
	s.checkChains()
}

// 随机故障：随机的延迟、丢包、分区、崩溃和重启持续一段时间，然后全部恢复。
// 故障期间一致性和不双投始终成立；恢复之后链必须重新前进。
func TestRandomFaults(t *testing.T) {
	seeds := 12
	if v, err := strconv.Atoi(os.Getenv("RWA_SIM_SEEDS")); err == nil && v > 0 {
		seeds = v
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		n := 4
		if seed%3 == 0 {
			n = 7
		}
		s := newSim(t, n, 1000+seed)
		s.maxDelay = time.Duration(20+s.rng.Intn(300)) * time.Millisecond
		s.startAll()

		chaosEnd := s.now.Add(40 * time.Second)
		for s.now.Before(chaosEnd) {
			s.runFor(time.Duration(300+s.rng.Intn(2500)) * time.Millisecond)
			switch s.rng.Intn(6) {
			case 0: // 随机分成两组
				for i := range s.group {
					s.group[i] = s.rng.Intn(2)
				}
			case 1:
				s.heal()
			case 2: // 崩溃一个节点
				if i := s.rng.Intn(n); s.nodes[i].alive {
					s.crash(i)
				}
			case 3: // 重启一个节点
				if i := s.rng.Intn(n); !s.nodes[i].alive {
					s.start(i)
				}
			case 4:
				s.dropRate = s.rng.Float64() * 0.3
			case 5:
				s.dropRate = 0
			}
		}
		chaosHeight := s.maxHeight()

		s.heal()
		s.dropRate = 0
		for i, nd := range s.nodes {
			if !nd.alive {
				s.start(i)
			}
		}
		s.mustReach(chaosHeight+4, 180*time.Second)
		s.checkChains()
		var maxRound uint32
		for _, r := range s.commitRound {
			if r > maxRound {
				maxRound = r
			}
		}
		t.Logf("种子 %d：%d 个节点，故障期间确认到高度 %d，最多用到第 %d 轮，恢复后又确认 4 个", 1000+seed, n, chaosHeight, maxRound)
	}
}

// 同一个种子给出同一次运行：故障的次序、每个高度确认的区块和轮次、
// 仿真时钟走到哪里，逐项相同。某个种子上出了问题，才能拿它重跑来查。
func TestSimSameSeedSameRun(t *testing.T) {
	run := func(seed int64) string {
		s := newSim(t, 4, seed)
		s.maxDelay = time.Duration(20+s.rng.Intn(300)) * time.Millisecond
		s.startAll()
		end := s.now.Add(20 * time.Second)
		for s.now.Before(end) {
			s.runFor(time.Duration(300+s.rng.Intn(2500)) * time.Millisecond)
			switch s.rng.Intn(4) {
			case 0:
				for i := range s.group {
					s.group[i] = s.rng.Intn(2)
				}
			case 1:
				s.heal()
			case 2:
				if i := s.rng.Intn(4); s.nodes[i].alive {
					s.crash(i)
				} else {
					s.start(i)
				}
			case 3:
				s.dropRate = s.rng.Float64() * 0.3
			}
		}
		s.heal()
		s.dropRate = 0
		for i, nd := range s.nodes {
			if !nd.alive {
				s.start(i)
			}
		}
		s.mustReach(s.maxHeight()+2, 180*time.Second)
		s.checkChains()
		trace := fmt.Sprintf("时钟 %d；", s.now.UnixMilli())
		for h := uint64(1); h <= s.maxHeight(); h++ {
			var id codec.Hash
			for i := range s.nodes {
				if got, ok := s.decided[h][i]; ok {
					id = got
					break
				}
			}
			trace += fmt.Sprintf("%d:%s@%d ", h, id.Short(), s.commitRound[h])
		}
		return trace
	}
	first, again := run(4242), run(4242)
	if first != again {
		t.Fatalf("同一个种子两次运行不一样：\n%s\n%s", first, again)
	}
	if other := run(4243); other == first {
		t.Fatal("换了种子，运行却完全一样：种子没有起作用")
	}
}
