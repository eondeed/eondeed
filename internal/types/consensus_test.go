package types

import (
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

const consTestChain = "rwa-cons-test-1"

// testVals 生成 n 个验证者，投票权由 powers 给出（省略时都是 1）。
func testVals(t *testing.T, n int, powers ...uint64) (*ValidatorSet, map[Address]*crypto.Signer) {
	t.Helper()
	keys := map[Address]*crypto.Signer{}
	var vals []Validator
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateSigner(crypto.AlgMLDSA65)
		if err != nil {
			t.Fatal(err)
		}
		addr := Address(codec.Sum("test/val", []byte{byte(i)}, k.Public()))
		power := uint64(1)
		if i < len(powers) {
			power = powers[i]
		}
		vals = append(vals, Validator{Operator: addr, ConsensusPub: k.Public(), Power: power})
		keys[addr] = k
	}
	return NewValidatorSet(vals), keys
}

// 确认一个区块需要严格超过三分之二的投票权，离线的验证者也计入分母。
func TestQuorumThreshold(t *testing.T) {
	cases := []struct{ n, need int }{{1, 1}, {2, 2}, {3, 3}, {4, 3}, {5, 4}, {6, 5}, {7, 5}, {10, 7}}
	for _, c := range cases {
		set, _ := testVals(t, c.n)
		if set.HasQuorum(uint64(c.need - 1)) {
			t.Errorf("%d 个等权验证者，%d 票不应达到三分之二以上", c.n, c.need-1)
		}
		if !set.HasQuorum(uint64(c.need)) {
			t.Errorf("%d 个等权验证者，%d 票应达到三分之二以上", c.n, c.need)
		}
	}
	// 正好三分之二不够。
	set, _ := testVals(t, 3, 10, 10, 10)
	if set.HasQuorum(20) {
		t.Error("30 里的 20 正好是三分之二，不应通过")
	}
	if !set.HasQuorum(21) {
		t.Error("30 里的 21 超过三分之二，应通过")
	}
	if set.HasOneThird(10) || !set.HasOneThird(11) {
		t.Error("三分之一的门槛也必须是严格超过")
	}
	// 投票权很大时乘法不能溢出。
	big, _ := testVals(t, 3, 1<<62, 1<<62, 1<<62)
	if big.HasQuorum(1<<63) || !big.HasQuorum(1<<63+1) {
		t.Error("大投票权下三分之二的判断不对")
	}
}

// 提议者按投票权轮流，只取决于集合、高度和轮次。
func TestProposerRotation(t *testing.T) {
	set, _ := testVals(t, 4)
	count := map[Address]int{}
	for h := uint64(1); h <= 40; h++ {
		count[set.Proposer(h, 0)]++
		if set.Proposer(h, 1) != set.Proposer(h+1, 0) {
			t.Fatalf("高度 %d 第 1 轮的提议者应当就是下一个高度第 0 轮的提议者", h)
		}
		if set.Proposer(h, 0) == set.Proposer(h, 1) {
			t.Fatalf("高度 %d 换轮后提议者没有变", h)
		}
	}
	for _, v := range set.Validators() {
		if count[v.Operator] != 10 {
			t.Fatalf("40 个高度里每个等权验证者应提议 10 次，实际 %d 次", count[v.Operator])
		}
	}
	// 投票权 3:1 时提议次数也是 3:1。
	weighted, _ := testVals(t, 2, 3, 1)
	count = map[Address]int{}
	for h := uint64(0); h < 400; h++ {
		count[weighted.Proposer(h, 0)]++
	}
	for _, v := range weighted.Validators() {
		if want := int(v.Power) * 100; count[v.Operator] != want {
			t.Fatalf("投票权 %d 的验证者应提议 %d 次，实际 %d 次", v.Power, want, count[v.Operator])
		}
	}
	// 投票权都是 1 时，就是按 (高度 + 轮次) 逐个轮流。
	sorted := set.Validators()
	for h := uint64(0); h < 50; h++ {
		for r := uint32(0); r < 9; r++ {
			if want := sorted[(h+uint64(r))%4].Operator; set.Proposer(h, r) != want {
				t.Fatalf("等权集合在高度 %d 第 %d 轮的提议者不对", h, r)
			}
		}
	}
	// 投票权相等但不是 1：同样逐个轮流，不会让一个人连着提议 100 个高度。
	hundred, _ := testVals(t, 4, 100, 100, 100, 100)
	for h := uint64(0); h < 50; h++ {
		if hundred.Proposer(h, 0) == hundred.Proposer(h+1, 0) {
			t.Fatalf("投票权同为 100 时，高度 %d 和下一个高度的提议者相同", h)
		}
	}
	// 一个高度里连续的各轮是不同的人，不论投票权怎么分。
	// 掉线的验证者因此只耽误一轮，而不是连着耽误与它投票权一样多的轮次。
	uneven, _ := testVals(t, 4, 100, 99, 7, 1)
	for h := uint64(0); h < 300; h++ {
		seen := map[Address]bool{}
		for r := uint32(0); r < 4; r++ {
			seen[uneven.Proposer(h, r)] = true
		}
		if len(seen) != 4 {
			t.Fatalf("高度 %d 的前 4 轮只轮到了 %d 个验证者", h, len(seen))
		}
		if uneven.Proposer(h, 4) != uneven.Proposer(h, 0) {
			t.Fatalf("高度 %d 第 4 轮应当回到第 0 轮的提议者", h)
		}
	}
	// 投票权不等时，第 0 轮的提议次数仍与投票权成正比。
	count = map[Address]int{}
	for h := uint64(0); h < 207*3; h++ {
		count[uneven.Proposer(h, 0)]++
	}
	for _, v := range uneven.Validators() {
		if want := int(v.Power) * 3; count[v.Operator] != want {
			t.Fatalf("投票权 %d 的验证者应提议 %d 次，实际 %d 次", v.Power, want, count[v.Operator])
		}
	}
	// 集合里的顺序不影响结果。
	vals := set.Validators()
	reversed := make([]Validator, len(vals))
	for i, v := range vals {
		reversed[len(vals)-1-i] = v
	}
	other := NewValidatorSet(reversed)
	if other.Hash() != set.Hash() || other.Proposer(7, 2) != set.Proposer(7, 2) {
		t.Fatal("同一组验证者换个顺序给出，集合哈希和提议者应当不变")
	}
}

func TestVoteSignature(t *testing.T) {
	set, keys := testVals(t, 4)
	val := set.Validators()[0]
	block := codec.Sum("test/block", []byte("x"))
	v := &Vote{Type: VotePrecommit, Height: 7, Round: 2, BlockID: block, Validator: val.Operator}
	if err := v.Sign(consTestChain, keys[val.Operator]); err != nil {
		t.Fatal(err)
	}
	if err := set.VerifyVote(consTestChain, v); err != nil {
		t.Fatalf("有效的投票应通过: %v", err)
	}
	// 签名覆盖链 ID、阶段、高度、轮次和区块 ID：改动任何一项都必须失败。
	mutations := map[string]func(v *Vote){
		"阶段":    func(v *Vote) { v.Type = VotePrevote },
		"高度":    func(v *Vote) { v.Height++ },
		"轮次":    func(v *Vote) { v.Round++ },
		"区块 ID": func(v *Vote) { v.BlockID[0] ^= 1 },
		"改成空票":  func(v *Vote) { v.BlockID = codec.Hash{} },
		"签名":    func(v *Vote) { v.Signature[10] ^= 1 },
		"换验证者":  func(v *Vote) { v.Validator = set.Validators()[1].Operator },
		"未知阶段":  func(v *Vote) { v.Type = 9 },
		"集合外的人": func(v *Vote) { v.Validator = Address(codec.Sum("test/nobody")) },
	}
	for name, mutate := range mutations {
		cp := *v
		cp.Signature = append(codec.HexBytes(nil), v.Signature...)
		mutate(&cp)
		if err := set.VerifyVote(consTestChain, &cp); err == nil {
			t.Errorf("改动%s后投票仍然通过", name)
		}
	}
	if err := set.VerifyVote("another-chain", v); err == nil {
		t.Error("换一条链后投票仍然通过")
	}
	// 交易账户的密钥不能用来投票。
	wrong, _ := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err := (&Vote{Type: VotePrevote, Height: 1, Validator: val.Operator}).Sign(consTestChain, wrong); err == nil {
		t.Error("用 ML-DSA-44 密钥签投票应被拒绝")
	}
}

func TestProposalSignature(t *testing.T) {
	set, keys := testVals(t, 4)
	const height, round = 9, 3
	proposer := set.Proposer(height, round)
	block := codec.Sum("test/block", []byte("y"))
	p := &Proposal{Height: height, Round: round, ValidRound: 1, BlockID: block, Proposer: proposer}
	if err := p.Sign(consTestChain, keys[proposer]); err != nil {
		t.Fatal(err)
	}
	if err := set.VerifyProposal(consTestChain, p); err != nil {
		t.Fatalf("有效的提议应通过: %v", err)
	}
	mutations := map[string]func(p *Proposal){
		"高度":         func(p *Proposal) { p.Height++ },
		"轮次":         func(p *Proposal) { p.Round++ },
		"ValidRound": func(p *Proposal) { p.ValidRound = 0 },
		"区块 ID":      func(p *Proposal) { p.BlockID[5] ^= 1 },
		"签名":         func(p *Proposal) { p.Signature[0] ^= 1 },
	}
	for name, mutate := range mutations {
		cp := *p
		cp.Signature = append(codec.HexBytes(nil), p.Signature...)
		mutate(&cp)
		if err := set.VerifyProposal(consTestChain, &cp); err == nil {
			t.Errorf("改动%s后提议仍然通过", name)
		}
	}
	// 不是这一轮的提议者，即使签名本身有效也不行。
	other := set.Proposer(height, round+1)
	q := &Proposal{Height: height, Round: round, ValidRound: NoValidRound, BlockID: block, Proposer: other}
	if err := q.Sign(consTestChain, keys[other]); err != nil {
		t.Fatal(err)
	}
	if err := set.VerifyProposal(consTestChain, q); err == nil {
		t.Error("不是当轮提议者的提议通过了")
	}
	// ValidRound 必须早于当前轮；没有区块 ID 的提议无效。
	for _, bad := range []*Proposal{
		{Height: height, Round: round, ValidRound: round, BlockID: block, Proposer: proposer},
		{Height: height, Round: round, ValidRound: -2, BlockID: block, Proposer: proposer},
		{Height: height, Round: round, ValidRound: NoValidRound, Proposer: proposer},
	} {
		if err := bad.Sign(consTestChain, keys[proposer]); err != nil {
			t.Fatal(err)
		}
		if err := set.VerifyProposal(consTestChain, bad); err == nil {
			t.Errorf("无效的提议通过了: ValidRound=%d 区块=%s", bad.ValidRound, bad.BlockID.Short())
		}
	}
	// 提议的签名不能冒充投票，反过来也不行：两者的签名上下文不同。
	asVote := &Vote{Type: VotePrevote, Height: height, Round: round, BlockID: block, Validator: proposer, Signature: p.Signature}
	if err := set.VerifyVote(consTestChain, asVote); err == nil {
		t.Error("提议的签名被当作投票接受了")
	}
}

func TestVerifyCommit(t *testing.T) {
	set, keys := testVals(t, 4)
	block := codec.Sum("test/block", []byte("z"))
	const height, round = 5, 1
	subset := func(n int) map[Address]*crypto.Signer {
		out := map[Address]*crypto.Signer{}
		for _, v := range set.Validators()[:n] {
			out[v.Operator] = keys[v.Operator]
		}
		return out
	}
	full, err := SignCommit(consTestChain, height, round, block, subset(3))
	if err != nil {
		t.Fatal(err)
	}
	if err := set.VerifyCommit(consTestChain, full, height, block); err != nil {
		t.Fatalf("三个签名的证书应通过: %v", err)
	}
	// 编码再解码后仍然有效，且字节不变。
	decoded, err := DecodeCommit(full.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if err := set.VerifyCommit(consTestChain, decoded, height, block); err != nil {
		t.Fatalf("解码后的证书应通过: %v", err)
	}
	if string(decoded.Encode()) != string(full.Encode()) {
		t.Fatal("证书重新编码后字节变了")
	}
	if full.Power(set) != 3 {
		t.Fatalf("证书的投票权应为 3，实际 %d", full.Power(set))
	}

	clone := func() *Commit {
		c, err := DecodeCommit(full.Encode())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	two, _ := SignCommit(consTestChain, height, round, block, subset(2))
	if err := set.VerifyCommit(consTestChain, two, height, block); err == nil {
		t.Error("四个验证者里只有两个签名的证书通过了")
	}
	if err := set.VerifyCommit(consTestChain, full, height+1, block); err == nil {
		t.Error("证书被用在了另一个高度")
	}
	if err := set.VerifyCommit(consTestChain, full, height, codec.Sum("test/block", []byte("other"))); err == nil {
		t.Error("证书被用在了另一个区块")
	}
	if err := set.VerifyCommit("another-chain", full, height, block); err == nil {
		t.Error("证书被用在了另一条链")
	}
	// 同一个签名重复出现不能多算投票权。
	dup := clone()
	dup.Sigs = []CommitSig{dup.Sigs[0], dup.Sigs[0], dup.Sigs[1]}
	if err := set.VerifyCommit(consTestChain, dup, height, block); err == nil {
		t.Error("带重复签名的证书通过了")
	}
	unsorted := clone()
	unsorted.Sigs[0], unsorted.Sigs[1] = unsorted.Sigs[1], unsorted.Sigs[0]
	if err := set.VerifyCommit(consTestChain, unsorted, height, block); err == nil {
		t.Error("签名没有按地址排序的证书通过了")
	}
	// 一个无效签名让整份证书无效，即使剩下的签名已经够数。
	all, _ := SignCommit(consTestChain, height, round, block, keys)
	all.Sigs[3].Signature[7] ^= 1
	if err := set.VerifyCommit(consTestChain, all, height, block); err == nil {
		t.Error("带一个无效签名的证书通过了")
	}
	// 改了轮次，签名就对不上了。
	wrongRound := clone()
	wrongRound.Round++
	if err := set.VerifyCommit(consTestChain, wrongRound, height, block); err == nil {
		t.Error("改了轮次的证书通过了")
	}
	// 预投票的签名不能充当预提交。
	prevotes := clone()
	for i, sig := range prevotes.Sigs {
		v := &Vote{Type: VotePrevote, Height: height, Round: round, BlockID: block, Validator: sig.Validator}
		if err := v.Sign(consTestChain, keys[sig.Validator]); err != nil {
			t.Fatal(err)
		}
		prevotes.Sigs[i].Signature = v.Signature
	}
	if err := set.VerifyCommit(consTestChain, prevotes, height, block); err == nil {
		t.Error("用预投票签名拼出的证书通过了")
	}
	// 集合外的人签的不算。
	outsider, _ := crypto.GenerateSigner(crypto.AlgMLDSA65)
	stranger := subset(2)
	stranger[Address(codec.Sum("test/stranger"))] = outsider
	withStranger, _ := SignCommit(consTestChain, height, round, block, stranger)
	if err := set.VerifyCommit(consTestChain, withStranger, height, block); err == nil {
		t.Error("带集合外签名者的证书通过了")
	}
	// 空票凑不成证书。
	if _, err := NewCommit([]*Vote{{Type: VotePrecommit, Height: height, Round: round}}); err == nil {
		t.Error("用空票组成了证书")
	}
}
