package mempool

import (
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

// 移出记录只留最近的 droppedKept 条：新的一条进来，最老的一条让位。
func TestDroppedKeepsOnlyRecent(t *testing.T) {
	p := &Pool{dropped: map[codec.Hash]Dropped{}}
	// 每笔交易的 Nonce 不同，交易 ID 也就不同。
	key, err := crypto.GenerateSigner(crypto.AlgMLDSA44)
	if err != nil {
		t.Fatal(err)
	}
	txs := map[int]*types.Tx{}
	note := func(i int, kind DropKind, reason string) {
		if txs[i] == nil {
			txs[i] = mustTx(t, key, uint64(i+1))
		}
		p.noteDropped(txs[i], kind, reason)
	}
	id := func(i int) codec.Hash { return txs[i].ID() }
	const extra = 10
	for i := 0; i < droppedKept+extra; i++ {
		note(i, DropEvicted, "测试")
	}
	if len(p.dropped) != droppedKept {
		t.Fatalf("应当正好留 %d 条，实际 %d 条", droppedKept, len(p.dropped))
	}
	for i := 0; i < extra; i++ {
		if _, ok := p.dropped[id(i)]; ok {
			t.Fatalf("第 %d 条早该让位了", i)
		}
	}
	for _, i := range []int{extra, droppedKept, droppedKept + extra - 1} {
		if _, ok := p.dropped[id(i)]; !ok {
			t.Fatalf("第 %d 条还在保留范围内，却不见了", i)
		}
	}

	// 同一笔交易后来又被移出一次：老位置轮到让位时，不能把新的记录带走。
	note(extra, DropReplaced, "又一次")
	note(-1, DropEvicted, "测试")
	if d, ok := p.dropped[id(extra)]; !ok || d.Kind != DropReplaced {
		t.Fatal("交易再次被移出后，新的记录被老位置的让位带走了")
	}
	if len(p.dropped) > droppedKept {
		t.Fatalf("记录超出了上限：%d 条", len(p.dropped))
	}
}

// mustTx 造一笔只用来取交易 ID 的付款。
func mustTx(t *testing.T, key *crypto.Signer, nonce uint64) *types.Tx {
	t.Helper()
	tx, err := types.SignTx(types.TxBody{
		Version: types.TxVersion, ChainID: "test", Type: types.TxPay, Nonce: nonce, Fee: 1,
		Payload: codec.MustMarshal(types.PayPayload{To: types.Address{1}, Amount: 1}),
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}
