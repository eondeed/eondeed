package privval_test

import (
	"errors"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/consensus"
	"eondeed/internal/crypto"
	"eondeed/internal/privval"
	"eondeed/internal/store"
	"eondeed/internal/types"
)

const chainID = "rwa-pv-test-1"

type fixture struct {
	key  *crypto.Signer
	addr types.Address
	vals *types.ValidatorSet
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	key, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
	if err != nil {
		t.Fatal(err)
	}
	addr := types.Address(codec.Sum("test/pv", key.Public()))
	vals := types.NewValidatorSet([]types.Validator{{Operator: addr, ConsensusPub: key.Public(), Power: 1}})
	return &fixture{key: key, addr: addr, vals: vals}
}

func (f *fixture) pv(t *testing.T, j privval.Journal) *privval.PV {
	t.Helper()
	pv, err := privval.New(chainID, f.addr, f.key, j)
	if err != nil {
		t.Fatal(err)
	}
	return pv
}

func (f *fixture) vote(typ types.VoteType, height uint64, round uint32, id codec.Hash) *types.Vote {
	return &types.Vote{Type: typ, Height: height, Round: round, BlockID: id, Validator: f.addr}
}

func testBlock(height uint64, tag string) *types.Block {
	txs := [][]byte{[]byte(tag)}
	return &types.Block{
		Header: types.Header{Version: types.BlockVersion, ChainID: chainID, Height: height, TimeMs: 1, TxRoot: types.TxRoot(txs)},
		Txs:    txs,
	}
}

// 同一位置：内容相同返回原签名，内容不同拒绝。换一个进程（新的 PV、同一份
// 签名记录）结果一样。
func TestNoDoubleSign(t *testing.T) {
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFixture(t)
	x, y := codec.Sum("test/block", []byte("x")), codec.Sum("test/block", []byte("y"))

	pv := f.pv(t, st)
	first := f.vote(types.VotePrevote, 5, 0, x)
	if err := pv.SignVote(first); err != nil {
		t.Fatal(err)
	}
	if err := f.vals.VerifyVote(chainID, first); err != nil {
		t.Fatalf("签出的投票无效: %v", err)
	}

	for name, signer := range map[string]*privval.PV{"同一个进程": pv, "重启之后": f.pv(t, st)} {
		again := f.vote(types.VotePrevote, 5, 0, x)
		if err := signer.SignVote(again); err != nil {
			t.Fatalf("%s：重签同样的内容应当成功: %v", name, err)
		}
		if string(again.Signature) != string(first.Signature) {
			t.Fatalf("%s：重签同样的内容应返回原来的签名", name)
		}
		for what, id := range map[string]codec.Hash{"另一个区块": y, "空票": {}} {
			conflict := f.vote(types.VotePrevote, 5, 0, id)
			if err := signer.SignVote(conflict); !errors.Is(err, consensus.ErrConflict) {
				t.Fatalf("%s：同一位置改投%s应被拒绝，实际 %v", name, what, err)
			}
			if len(conflict.Signature) != 0 {
				t.Fatalf("%s：被拒绝的投票不应带上签名", name)
			}
		}
		// 别的阶段、别的轮、别的高度是不同的位置，可以签。
		for _, v := range []*types.Vote{
			f.vote(types.VotePrecommit, 5, 0, codec.Hash{}),
			f.vote(types.VotePrevote, 5, 1, y),
			f.vote(types.VotePrevote, 6, 0, y),
		} {
			if err := signer.SignVote(v); err != nil {
				t.Fatalf("%s：不同位置的投票应当能签: %v", name, err)
			}
		}
	}

	// 不是本节点的投票不签。
	other := &types.Vote{Type: types.VotePrevote, Height: 9, Validator: types.Address(codec.Sum("test/other"))}
	if err := pv.SignVote(other); err == nil {
		t.Fatal("替别的验证者签了投票")
	}
}

// 提议和它的区块一起记下来；同一轮不能提议两个不同的区块。
func TestProposalJournal(t *testing.T) {
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFixture(t)
	pv := f.pv(t, st)
	bx, by := testBlock(3, "x"), testBlock(3, "y")

	p := &types.Proposal{Height: 3, Round: 0, ValidRound: types.NoValidRound, BlockID: bx.Header.ID(), Proposer: f.addr}
	if err := pv.SignProposal(p, bx); err != nil {
		t.Fatal(err)
	}
	if err := f.vals.VerifyProposal(chainID, p); err != nil {
		t.Fatalf("签出的提议无效: %v", err)
	}
	// 提议和区块对不上时不签。
	bad := &types.Proposal{Height: 3, Round: 1, ValidRound: types.NoValidRound, BlockID: bx.Header.ID(), Proposer: f.addr}
	if err := pv.SignProposal(bad, by); err == nil {
		t.Fatal("提议的区块 ID 与区块不符却签了")
	}

	restarted := f.pv(t, st)
	q := &types.Proposal{Height: 3, Round: 0, ValidRound: types.NoValidRound, BlockID: by.Header.ID(), Proposer: f.addr}
	if err := restarted.SignProposal(q, by); !errors.Is(err, consensus.ErrConflict) {
		t.Fatalf("同一轮提议另一个区块应被拒绝，实际 %v", err)
	}
	same := &types.Proposal{Height: 3, Round: 0, ValidRound: types.NoValidRound, BlockID: bx.Header.ID(), Proposer: f.addr}
	if err := restarted.SignProposal(same, bx); err != nil || string(same.Signature) != string(p.Signature) {
		t.Fatalf("重签同一份提议应返回原签名: %v", err)
	}

	if err := restarted.SignVote(f.vote(types.VotePrevote, 3, 0, bx.Header.ID())); err != nil {
		t.Fatal(err)
	}
	if err := restarted.SignPrecommit(f.vote(types.VotePrecommit, 3, 0, bx.Header.ID()), &consensus.Lock{Block: bx}); err != nil {
		t.Fatal(err)
	}

	// 重启后能取回这个高度签过的全部内容，包括提议的区块正文。
	rec, err := f.pv(t, st).Recover(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Votes) != 2 || len(rec.Proposals) != 1 {
		t.Fatalf("应取回 2 张投票和 1 份提议，实际 %d 和 %d", len(rec.Votes), len(rec.Proposals))
	}
	// 自己提议的区块，预提交的依据里不必再存一遍正文，但取回时要带上。
	if len(rec.Locks) != 1 || rec.Locks[0].Block == nil || rec.Locks[0].Block.Header.ID() != bx.Header.ID() {
		t.Fatal("取回的预提交依据没有带上区块正文")
	}
	names, values, err := st.Journal(3)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		if name == "l/00000000" && len(values[i]) >= len(bx.Encode()) {
			t.Fatalf("提议者的预提交依据里重复保存了正文（%d 字节）", len(values[i]))
		}
	}
	got := rec.Proposals[0]
	if got.Block == nil || got.Block.Header.ID() != bx.Header.ID() || string(got.Block.Txs[0]) != "x" {
		t.Fatal("取回的提议没有带上原来的区块")
	}
	for _, v := range rec.Votes {
		if err := f.vals.VerifyVote(chainID, v); err != nil {
			t.Fatalf("取回的投票签名无效: %v", err)
		}
	}
	if other, err := f.pv(t, st).Recover(4); err != nil || len(other.Votes)+len(other.Proposals) != 0 {
		t.Fatalf("别的高度不应取回任何内容: %v", err)
	}
}

// 区块提交时，同一个写入批次清掉这个高度及以前的签名记录，更高的保留。
func TestJournalPrunedOnCommit(t *testing.T) {
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFixture(t)
	pv := f.pv(t, st)
	id := codec.Sum("test/block", []byte("x"))
	for h := uint64(1); h <= 3; h++ {
		if err := pv.SignVote(f.vote(types.VotePrevote, h, 0, id)); err != nil {
			t.Fatal(err)
		}
	}
	b := st.NewBatch()
	b.DeleteJournalThrough(2)
	if err := b.Commit(); err != nil {
		t.Fatal(err)
	}
	for h, want := range map[uint64]int{1: 0, 2: 0, 3: 1} {
		names, _, err := st.Journal(h)
		if err != nil {
			t.Fatal(err)
		}
		if len(names) != want {
			t.Fatalf("高度 %d 应剩 %d 条签名记录，实际 %d 条", h, want, len(names))
		}
	}
}

// failingJournal 在 fail 为 true 时拒绝写入。
type failingJournal struct {
	*privval.MemJournal
	fail bool
}

func (j *failingJournal) PutJournal(h uint64, name string, value []byte) error {
	if j.fail {
		return errors.New("磁盘写不进去")
	}
	return j.MemJournal.PutJournal(h, name, value)
}

func (j *failingJournal) PutJournalBatch(h uint64, names []string, values [][]byte) error {
	if j.fail {
		return errors.New("磁盘写不进去")
	}
	return j.MemJournal.PutJournalBatch(h, names, values)
}

// 对一个区块的预提交和它的依据一起落盘：区块正文和当时的预投票。
// 不是提议者的节点重启后也能取回正文。
func TestPrecommitKeepsBlockAndPrevotes(t *testing.T) {
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFixture(t)
	pv := f.pv(t, st)
	bx, by := testBlock(7, "x"), testBlock(7, "y")
	id := bx.Header.ID()

	prevote := f.vote(types.VotePrevote, 7, 2, id)
	if err := pv.SignVote(prevote); err != nil {
		t.Fatal(err)
	}
	// 不带依据的预提交不签，依据对不上的也不签。
	if err := pv.SignVote(f.vote(types.VotePrecommit, 7, 2, id)); err == nil {
		t.Fatal("没有依据却签了支持区块的预提交")
	}
	for what, lock := range map[string]*consensus.Lock{
		"没有依据":   nil,
		"没有正文":   {Round: 2},
		"另一个区块":  {Round: 2, Block: by},
		"另一轮的依据": {Round: 1, Block: bx},
	} {
		v := f.vote(types.VotePrecommit, 7, 2, id)
		if err := pv.SignPrecommit(v, lock); err == nil || len(v.Signature) != 0 {
			t.Fatalf("%s：不该签出预提交", what)
		}
	}
	if err := pv.SignPrecommit(f.vote(types.VotePrecommit, 7, 2, codec.Hash{}), &consensus.Lock{Round: 2, Block: bx}); err == nil {
		t.Fatal("空的预提交不该走 SignPrecommit")
	}

	lock := &consensus.Lock{Round: 2, Block: bx, Prevotes: []*types.Vote{prevote}}
	precommit := f.vote(types.VotePrecommit, 7, 2, id)
	if err := pv.SignPrecommit(precommit, lock); err != nil {
		t.Fatal(err)
	}
	if err := f.vals.VerifyVote(chainID, precommit); err != nil {
		t.Fatalf("签出的预提交无效: %v", err)
	}

	restarted := f.pv(t, st)
	rec, err := restarted.Recover(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Locks) != 1 {
		t.Fatalf("应取回 1 份预提交的依据，实际 %d 份", len(rec.Locks))
	}
	got := rec.Locks[0]
	if got.Round != 2 || got.Block == nil || got.Block.Header.ID() != id || string(got.Block.Txs[0]) != "x" {
		t.Fatal("取回的依据里区块正文不对")
	}
	if len(got.Prevotes) != 1 || f.vals.VerifyVote(chainID, got.Prevotes[0]) != nil {
		t.Fatal("取回的依据里预投票不对")
	}
	// 同一位置：相同内容返回原签名，另一个区块拒绝。
	again := f.vote(types.VotePrecommit, 7, 2, id)
	if err := restarted.SignPrecommit(again, lock); err != nil || string(again.Signature) != string(precommit.Signature) {
		t.Fatalf("重签同一张预提交应返回原签名: %v", err)
	}
	other := f.vote(types.VotePrecommit, 7, 2, by.Header.ID())
	if err := restarted.SignPrecommit(other, &consensus.Lock{Round: 2, Block: by}); !errors.Is(err, consensus.ErrConflict) {
		t.Fatalf("同一位置预提交另一个区块应被拒绝，实际 %v", err)
	}
}

// 签名记录写不进去时不交出签名，磁盘上也不留下半份记录；之后能写了，
// 同样的内容可以再签。
func TestJournalWriteFailure(t *testing.T) {
	f := newFixture(t)
	j := &failingJournal{MemJournal: privval.NewMemJournal(), fail: true}
	pv := f.pv(t, j)
	bx := testBlock(4, "x")
	lock := &consensus.Lock{Block: bx}

	prevote := f.vote(types.VotePrevote, 4, 0, bx.Header.ID())
	if err := pv.SignVote(prevote); err == nil || errors.Is(err, consensus.ErrConflict) || len(prevote.Signature) != 0 {
		t.Fatalf("写不进签名记录时不该交出签名: %v", err)
	}
	precommit := f.vote(types.VotePrecommit, 4, 0, bx.Header.ID())
	if err := pv.SignPrecommit(precommit, lock); err == nil || len(precommit.Signature) != 0 {
		t.Fatalf("写不进签名记录时不该交出签名: %v", err)
	}
	if names, _, _ := j.Journal(4); len(names) != 0 {
		t.Fatalf("写入失败后签名记录里留下了 %v", names)
	}
	rec, err := pv.Recover(4)
	if err != nil || len(rec.Votes)+len(rec.Locks) != 0 {
		t.Fatalf("写入失败的内容不该出现在恢复结果里: %v", err)
	}

	j.fail = false
	if err := pv.SignVote(prevote); err != nil {
		t.Fatal(err)
	}
	if err := pv.SignPrecommit(precommit, lock); err != nil {
		t.Fatal(err)
	}
	if names, _, _ := j.Journal(4); len(names) != 3 {
		t.Fatalf("应有预投票、预提交和依据三条记录，实际 %v", names)
	}
}

func TestRejectsWrongKeyType(t *testing.T) {
	key, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := privval.New(chainID, types.Address{}, key, privval.NewMemJournal()); err == nil {
		t.Fatal("用 ML-DSA-44 密钥建立了共识签名器")
	}
}

// 已经在靠后的轮次签过消息，就不再为更早的轮次签新的内容：那样的两张票位置不同，
// 只比位置发现不了它们相互矛盾。更早轮次里已经签过的内容照旧返回原签名。重启后一样。
func TestRefusesEarlierRound(t *testing.T) {
	st, err := store.OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFixture(t)
	x, y := testBlock(5, "x"), testBlock(5, "y")

	pv := f.pv(t, st)
	early := f.vote(types.VotePrevote, 5, 0, x.Header.ID())
	if err := pv.SignVote(early); err != nil {
		t.Fatal(err)
	}
	// 第 2 轮锁定并预提交 Y。
	lock := &consensus.Lock{Round: 2, Block: y}
	if err := pv.SignPrecommit(f.vote(types.VotePrecommit, 5, 2, y.Header.ID()), lock); err != nil {
		t.Fatal(err)
	}

	for name, signer := range map[string]*privval.PV{"同一个进程": pv, "重启之后": f.pv(t, st)} {
		// 回到第 0 轮预提交 X、在第 1 轮投票或提议，都不行。
		back := f.vote(types.VotePrecommit, 5, 0, x.Header.ID())
		if err := signer.SignPrecommit(back, &consensus.Lock{Round: 0, Block: x}); !errors.Is(err, consensus.ErrRegress) {
			t.Fatalf("%s：回到更早的轮次预提交另一个区块应被拒绝，实际 %v", name, err)
		}
		if len(back.Signature) != 0 {
			t.Fatalf("%s：被拒绝的投票不应带上签名", name)
		}
		if err := signer.SignVote(f.vote(types.VotePrevote, 5, 1, codec.Hash{})); !errors.Is(err, consensus.ErrRegress) {
			t.Fatalf("%s：更早轮次的新投票应被拒绝，实际 %v", name, err)
		}
		p := &types.Proposal{Height: 5, Round: 1, ValidRound: -1, BlockID: x.Header.ID(), Proposer: f.addr}
		if err := signer.SignProposal(p, x); !errors.Is(err, consensus.ErrRegress) {
			t.Fatalf("%s：更早轮次的新提议应被拒绝，实际 %v", name, err)
		}
		// 以前签过的内容照旧给出原签名。
		again := f.vote(types.VotePrevote, 5, 0, x.Header.ID())
		if err := signer.SignVote(again); err != nil || string(again.Signature) != string(early.Signature) {
			t.Fatalf("%s：更早轮次里签过的内容应返回原签名: %v", name, err)
		}
		// 同一轮和更靠后的轮次、下一个高度照常签。
		for _, v := range []*types.Vote{
			f.vote(types.VotePrevote, 5, 2, y.Header.ID()),
			f.vote(types.VotePrevote, 5, 3, codec.Hash{}),
			f.vote(types.VotePrevote, 6, 0, codec.Hash{}),
		} {
			if err := signer.SignVote(v); err != nil {
				t.Fatalf("%s：不早于已签轮次的投票应当能签: %v", name, err)
			}
		}
	}
}
