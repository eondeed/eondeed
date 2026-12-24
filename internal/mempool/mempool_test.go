package mempool

import (
	"fmt"
	"testing"

	"eondeed/internal/codec"
)

// 移出记录只留最近的 droppedKept 条：新的一条进来，最老的一条让位。
func TestDroppedKeepsOnlyRecent(t *testing.T) {
	p := &Pool{dropped: map[codec.Hash]Dropped{}}
	id := func(i int) codec.Hash { return codec.Sum("test/dropped", []byte(fmt.Sprint(i))) }
	const extra = 10
	for i := 0; i < droppedKept+extra; i++ {
		p.noteDropped(id(i), DropEvicted, "测试")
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
	p.noteDropped(id(extra), DropReplaced, "又一次")
	p.noteDropped(id(-1), DropEvicted, "测试")
	if d, ok := p.dropped[id(extra)]; !ok || d.Kind != DropReplaced {
		t.Fatal("交易再次被移出后，新的记录被老位置的让位带走了")
	}
	if len(p.dropped) > droppedKept {
		t.Fatalf("记录超出了上限：%d 条", len(p.dropped))
	}
}
