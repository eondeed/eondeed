package p2p

import (
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// 验证者达到人数上限时，附带了每个验证者一张预投票的提议仍然放得进一条广播消息。
// 人数上限或投票的编码改了之后，这个测试提醒重新核对。
func TestLargestProposalFitsGossip(t *testing.T) {
	seed := codec.Sum("test/p2p-wire", []byte("key"))
	key, err := crypto.NewSigner(crypto.AlgMLDSA65, seed[:crypto.MLDSASeedSize])
	if err != nil {
		t.Fatal(err)
	}
	const chainID = "wire-test"
	var id codec.Hash
	for i := range id {
		id[i] = 0xff
	}
	p := types.Proposal{Height: 1 << 40, Round: 1 << 20, ValidRound: 1<<20 - 1, BlockID: id, Proposer: types.Address(id)}
	if err := p.Sign(chainID, key); err != nil {
		t.Fatal(err)
	}
	// 每张票的长度只取决于字段的取值范围，与是谁签的无关，用同一把密钥签就够了。
	v := types.Vote{Type: types.VotePrevote, Height: 1 << 40, Round: 1<<20 - 1, BlockID: id, Validator: types.Address(id)}
	if err := v.Sign(chainID, key); err != nil {
		t.Fatal(err)
	}
	w := &wireProposal{Proposal: p, POL: make([]types.Vote, types.MaxValidators)}
	for i := range w.POL {
		w.POL[i] = v
	}
	size := len(encodeConsensus(kindProposal, w))
	t.Logf("%d 个验证者时最大的提议 %d 字节，上限 %d 字节", types.MaxValidators, size, maxGossipBytes)
	if size > maxGossipBytes {
		t.Fatalf("最大的提议有 %d 字节，超过广播消息的上限 %d 字节", size, maxGossipBytes)
	}
	// 留出的余量不到一成时也提醒一下。
	if size > maxGossipBytes*9/10 {
		t.Errorf("最大的提议有 %d 字节，离上限 %d 字节不到一成", size, maxGossipBytes)
	}
}
