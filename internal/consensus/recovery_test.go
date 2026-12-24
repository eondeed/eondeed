package consensus_test

// 本文件测试进程重启前后的共识行为：预提交过的区块能从磁盘上找回来，
// 重启后的节点不退回更早的轮次，签名记录写不进去时不会无声地停住。

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/privval"
	"eondeed/internal/types"
)

// 四个节点都锁在同一个区块上，预提交还没互相送到就全部停机。之后只回来三个。
//
// 三张预提交足够确认这个区块，但确认需要正文。缺席的是提议者时，正文只在
// 另外三个节点预提交时写下的签名记录里。轮流让每个节点缺席，剩下的三个都要
// 把这个区块确认下来并继续出块。
func TestRestartAllLockedOneGone(t *testing.T) {
	for gone := 0; gone < 4; gone++ {
		t.Run(fmt.Sprintf("节点%d不再回来", gone), func(t *testing.T) {
			s := newSim(t, 4, 251)
			leader := s.proposer(1, 0).idx
			s.filter = func(from, to int, msg any) bool {
				m, ok := msg.(voteMsg)
				return !ok || m.v.Type != types.VotePrecommit
			}
			s.startAll()
			s.runFor(500 * time.Millisecond)
			var locked codec.Hash
			for i, n := range s.nodes {
				snap := n.core.Snapshot()
				if snap.LockedRound != 0 || s.height(i) != 0 {
					t.Fatal("节点没有都锁在第 0 轮的区块上，场景没有搭起来")
				}
				if i > 0 && snap.LockedBlock != locked {
					t.Fatal("各节点锁的不是同一个区块，场景没有搭起来")
				}
				locked = snap.LockedBlock
			}
			for i := range s.nodes {
				s.crash(i)
			}
			s.runFor(time.Second)
			s.filter = nil
			var online []int
			for i := range s.nodes {
				if i != gone {
					s.start(i)
					online = append(online, i)
				}
			}
			s.mustReach(3, 60*time.Second, online...)
			s.checkChains()
			for _, i := range online {
				if got := s.nodes[i].app.blocks[0].Header.ID(); got != locked {
					t.Fatalf("节点 %d 在高度 1 确认的不是重启前锁定的区块（提议者是节点 %d）", i, leader)
				}
			}
		})
	}
}

// 只有一个节点锁定了区块 X，然后全部停机，X 的提议者不再回来。
//
// 节点 A 看到了三张给 X 的预投票（提议者 P、B 和它自己），锁定并预提交 X。
// B 没看到 A 的那张，按超时预提交了空票；D 没收到提议，投的都是空票。
// 重启后在线的是 A、B、D。A 锁在 X 上，不会给别的区块投票，所以这个高度只能
// 确认 X。B 和 D 要给 X 投票，得先相信 X 在第 0 轮得到过足够的预投票，而当时
// 投票的 P 已经不在了：证明只能来自 A 预提交时存下的那三张票，正文也一样。
func TestRestartLoneLockerProposerGone(t *testing.T) {
	s := newSim(t, 4, 97)
	p := s.proposer(1, 0).idx
	var rest []int
	for i := range s.nodes {
		if i != p {
			rest = append(rest, i)
		}
	}
	a, b, d := rest[0], rest[1], rest[2]
	var blockX codec.Hash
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
			for i := range s.nodes {
				s.crash(i)
			}
		}
	}
	s.startAll()
	s.runFor(5 * time.Second)
	if !crashed {
		t.Fatal("A 没有锁定并预提交 X，场景没有搭起来")
	}
	if s.maxHeight() != 0 {
		t.Fatal("停机前就确认了区块，场景没有搭起来")
	}
	for _, k := range []signKey{{s.nodes[b].addr, 1, 0, "precommit"}, {s.nodes[d].addr, 1, 0, "precommit"}} {
		if id, ok := s.signed[k]; ok && !id.IsZero() {
			t.Fatal("B 或 D 也预提交了 X，场景没有搭起来")
		}
	}
	s.filter, s.onSigned = nil, nil
	for _, i := range []int{a, b, d} {
		s.start(i)
	}
	s.mustReach(3, 120*time.Second, a, b, d)
	s.checkChains()
	if got := s.nodes[a].app.blocks[0].Header.ID(); got != blockX {
		t.Fatal("高度 1 确认的不是 A 锁定的区块")
	}
}

// 重启后的节点回到它签过消息的最靠后的一轮，迟到的旧轮次消息不能让它
// 在旧轮次里再签出新的票，也不能把锁退回去。
//
// 节点在第 0 轮给 X 预投票，没等到结果就跟着别人进了第 1 轮，在那里锁定并
// 预提交了 Y，然后重启。这时第 0 轮的提议、正文和另外两张给 X 的预投票才到。
// 如果它从第 0 轮重新走，三张预投票凑齐，它会把锁改成 X 并在第 0 轮预提交 X：
// 同一个节点先后预提交了 Y 和 X，两个区块都可能凑够票数。
func TestRestartStaysInLatestRound(t *testing.T) {
	for _, tc := range []struct {
		name string
		// nilPrecommit 为 true 时，节点在第 0 轮预提交过空票。
		nilPrecommit bool
	}{
		{"第0轮没有预提交过", false},
		{"第0轮预提交过空票", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSim(t, 4, 7)
			p0, p1, n := s.proposer(1, 0), s.proposer(1, 1), s.proposer(1, 2)
			x, err := p0.app.BuildBlock(p0.addr, s.now.UnixMilli())
			if err != nil {
				t.Fatal(err)
			}
			y, err := p1.app.BuildBlock(p1.addr, s.now.Add(time.Second).UnixMilli())
			if err != nil {
				t.Fatal(err)
			}
			xid, yid := x.Header.ID(), y.Header.ID()

			// 用签名器写出重启前的历史。
			pv, err := privval.New(simChainID, n.addr, n.key, n.journal)
			if err != nil {
				t.Fatal(err)
			}
			sign := func(v *types.Vote, lock *consensus.Lock) {
				t.Helper()
				var err error
				if lock != nil {
					err = pv.SignPrecommit(v, lock)
				} else {
					err = pv.SignVote(v)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			sign(&types.Vote{Type: types.VotePrevote, Height: 1, Round: 0, Validator: n.addr, BlockID: xid}, nil)
			if tc.nilPrecommit {
				sign(&types.Vote{Type: types.VotePrecommit, Height: 1, Round: 0, Validator: n.addr}, nil)
			}
			sign(&types.Vote{Type: types.VotePrevote, Height: 1, Round: 1, Validator: n.addr, BlockID: yid}, nil)
			sign(&types.Vote{Type: types.VotePrecommit, Height: 1, Round: 1, Validator: n.addr, BlockID: yid},
				&consensus.Lock{Round: 1, Block: y})

			s.start(n.idx)
			before := n.core.Snapshot()
			if before.Round != 1 || before.Step != "precommit" {
				t.Fatalf("重启后应回到第 1 轮的预提交阶段，实际第 %d 轮 %s", before.Round, before.Step)
			}
			if before.LockedRound != 1 || before.LockedBlock != yid {
				t.Fatal("重启后没有恢复第 1 轮的锁")
			}
			if n.core.Block(yid) == nil {
				t.Fatal("重启后没有取回预提交过的区块的正文")
			}

			// 迟到的第 0 轮消息：提议、正文，和另外两个节点给 X 的预投票。
			prop := &types.Proposal{Height: 1, Round: 0, ValidRound: types.NoValidRound, Proposer: p0.addr, BlockID: xid}
			if err := prop.Sign(simChainID, p0.key); err != nil {
				t.Fatal(err)
			}
			s.deliver(n, proposalMsg{prop, nil})
			s.deliver(n, blockMsg{x})
			for _, other := range []*simNode{p0, p1} {
				v := &types.Vote{Type: types.VotePrevote, Height: 1, Round: 0, Validator: other.addr, BlockID: xid}
				if err := v.Sign(simChainID, other.key); err != nil {
					t.Fatal(err)
				}
				s.deliver(n, voteMsg{v})
			}
			s.runFor(10 * time.Second)

			after := n.core.Snapshot()
			if after.LockedRound != 1 || after.LockedBlock != yid {
				t.Fatalf("锁从第 1 轮的 Y 变成了第 %d 轮的 %s", after.LockedRound, after.LockedBlock.Short())
			}
			if after.Round < 1 {
				t.Fatalf("轮次退回了第 %d 轮", after.Round)
			}
			if err := n.core.Err(); err != nil {
				t.Fatal(err)
			}
			id, signed := s.signed[signKey{n.addr, 1, 0, "precommit"}]
			switch {
			case tc.nilPrecommit && signed && !id.IsZero():
				t.Fatal("第 0 轮预提交过空票，重启后又发出了给 X 的预提交")
			case !tc.nilPrecommit && signed:
				t.Fatalf("已经在第 1 轮预提交过 Y，重启后又在第 0 轮预提交了 %s", id.Short())
			}
		})
	}
}

// 重启后回到的那一轮里只签过提议时，从那一轮的开头接着走：提议原样重发，
// 不会换一个区块重新提议。
func TestRestartResendsProposal(t *testing.T) {
	s := newSim(t, 4, 31)
	leader := s.proposer(1, 0)
	var proposed codec.Hash
	crashed := false
	s.onSigned = func(n *simNode, k signKey, id codec.Hash) {
		if !crashed && n.idx == leader.idx && k.height == 1 && k.kind == "proposal" {
			crashed = true
			proposed = id
			s.crash(n.idx)
			s.at(50*time.Millisecond, func() { s.start(n.idx) })
		}
	}
	s.startAll()
	s.mustReach(3, 60*time.Second)
	s.checkChains()
	if !crashed {
		t.Fatal("没有触发崩溃")
	}
	if got := s.signed[signKey{leader.addr, 1, 0, "proposal"}]; got != proposed {
		t.Fatal("重启后在同一轮提议了另一个区块")
	}
}

// flakyJournal 让名称带某个前缀的写入失败若干次。
type flakyJournal struct {
	*privval.MemJournal
	prefix string
	// failures 是还要失败几次，负数表示一直失败。
	failures int
	failed   int
}

func (j *flakyJournal) hit(names ...string) bool {
	for _, name := range names {
		if strings.HasPrefix(name, j.prefix) && j.failures != 0 {
			if j.failures > 0 {
				j.failures--
			}
			j.failed++
			return true
		}
	}
	return false
}

func (j *flakyJournal) PutJournal(h uint64, name string, value []byte) error {
	if j.hit(name) {
		return errors.New("磁盘写不进去")
	}
	return j.MemJournal.PutJournal(h, name, value)
}

func (j *flakyJournal) PutJournalBatch(h uint64, names []string, values [][]byte) error {
	if j.hit(names...) {
		return errors.New("磁盘写不进去")
	}
	return j.MemJournal.PutJournalBatch(h, names, values)
}

// startWith 用指定的签名记录启动单验证者仿真里的那个节点。
func (s *sim) startWith(j privval.Journal) (*simNode, error) {
	n := s.nodes[0]
	pv, err := privval.New(simChainID, n.addr, n.key, j)
	if err != nil {
		s.t.Fatal(err)
	}
	core, outs, err := consensus.New(s.cfg, s.vals, n.app, pv, s.now)
	if err != nil {
		return n, err
	}
	n.epoch++
	n.alive = true
	n.held = map[codec.Hash]*types.Block{}
	n.core = core
	s.exec(n, outs)
	return n, nil
}

// 签名记录偶尔写不进去一次：同样的内容再写一遍，链照常出块。
func TestJournalTransientError(t *testing.T) {
	for _, prefix := range []string{"p/", "v/", "l/"} {
		t.Run(prefix, func(t *testing.T) {
			s := newSim(t, 1, 11)
			j := &flakyJournal{MemJournal: s.nodes[0].journal, prefix: prefix, failures: 1}
			if _, err := s.startWith(j); err != nil {
				t.Fatal(err)
			}
			s.mustReach(3, 30*time.Second)
			if j.failed != 1 {
				t.Fatalf("应当正好失败 1 次，实际 %d 次：这个场景没有真正考到写入失败", j.failed)
			}
		})
	}
}

// 签名记录一直写不进去：状态机停下并说明原因，而不是占着阶段却没有票。
func TestJournalPersistentError(t *testing.T) {
	for _, prefix := range []string{"p/", "v/"} {
		t.Run(prefix, func(t *testing.T) {
			s := newSim(t, 1, 11)
			j := &flakyJournal{MemJournal: s.nodes[0].journal, prefix: prefix, failures: -1}
			_, err := s.startWith(j)
			if err == nil {
				t.Fatal("签名记录写不进去，状态机却没有报错")
			}
			if !strings.Contains(err.Error(), "签名记录") {
				t.Fatalf("错误没有说明原因: %v", err)
			}
			if j.failed < 2 {
				t.Fatalf("只试了 %d 次就放弃了", j.failed)
			}
			if s.maxHeight() != 0 {
				t.Fatal("签名记录写不进去却确认了区块")
			}
		})
	}
}

// 签名记录里预提交时存下的区块正文坏了（和区块头对不上）：不拿它当正文用，
// 向别的节点要一份。留着它会占住这个区块的位置，正确的正文就收不进来，
// 这个节点会把一个有效的区块判成无效。
func TestRestartDiscardsCorruptSavedBody(t *testing.T) {
	s := newSim(t, 4, 251)
	leader := s.proposer(1, 0).idx
	s.filter = func(from, to int, msg any) bool {
		m, ok := msg.(voteMsg)
		return !ok || m.v.Type != types.VotePrecommit
	}
	s.startAll()
	s.runFor(500 * time.Millisecond)
	victim := (leader + 1) % 4
	snap := s.nodes[victim].core.Snapshot()
	if snap.LockedRound != 0 || s.height(victim) != 0 {
		t.Fatal("节点没有锁在第 0 轮的区块上，场景没有搭起来")
	}
	locked := snap.LockedBlock
	for i := range s.nodes {
		s.crash(i)
	}

	// 把这个节点存下的正文换成多了一笔交易的：区块头没变，区块 ID 还是原来的。
	type lockRecord struct {
		_        struct{} `cbor:",toarray"`
		Round    uint32
		BlockID  codec.Hash
		Block    []byte
		Prevotes []types.Vote
	}
	j := s.nodes[victim].journal
	names, values, err := j.Journal(1)
	if err != nil {
		t.Fatal(err)
	}
	spoiled := false
	for i, name := range names {
		if !strings.HasPrefix(name, "l/") {
			continue
		}
		var rec lockRecord
		if err := codec.Unmarshal(values[i], &rec); err != nil {
			t.Fatal(err)
		}
		b, err := types.DecodeBlock(rec.Block)
		if err != nil {
			t.Fatalf("不是提议者的节点应当存有正文: %v", err)
		}
		b.Txs = append(b.Txs, []byte("多出来的一笔"))
		rec.Block = b.Encode()
		if b.Header.ID() != locked {
			t.Fatal("改正文不应改变区块 ID")
		}
		if err := j.PutJournal(1, name, codec.MustMarshal(&rec)); err != nil {
			t.Fatal(err)
		}
		spoiled = true
	}
	if !spoiled {
		t.Fatal("没有找到预提交时存下的正文，场景没有搭起来")
	}

	s.filter = nil
	s.startAll()
	s.mustReach(3, 60*time.Second, 0, 1, 2, 3)
	s.checkChains()
	if got := s.nodes[victim].app.blocks[0]; got.Header.ID() != locked || types.TxRoot(got.Txs) != got.Header.TxRoot {
		t.Fatal("正文坏掉的那个节点在高度 1 确认的不是原来的区块")
	}
}
