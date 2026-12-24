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
			f.vote(types.VotePrecommit, 5, 0, y),
			f.vote(types.VotePrevote, 5, 1, y),
			f.vote(types.VotePrevote, 6, 0, y),
		} {
			if err := signer.SignVote(v); err != nil && !errors.Is(err, consensus.ErrConflict) {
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
	if err := restarted.SignVote(f.vote(types.VotePrecommit, 3, 0, bx.Header.ID())); err != nil {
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

func TestRejectsWrongKeyType(t *testing.T) {
	key, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := privval.New(chainID, types.Address{}, key, privval.NewMemJournal()); err == nil {
		t.Fatal("用 ML-DSA-44 密钥建立了共识签名器")
	}
}
