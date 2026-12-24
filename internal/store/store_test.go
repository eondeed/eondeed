package store

import (
	"bytes"
	"testing"

	"eondeed/internal/codec"
)

// 同步写入要计数：每条签名记录一次，每个批次一次。
func TestIOStatsCountsSyncWrites(t *testing.T) {
	s, err := OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.IOStats(); got.Syncs != 0 || got.Stalls != 0 {
		t.Fatalf("刚打开的数据库不应有写入记录: %+v", got)
	}
	if err := s.PutJournal(1, "prevote/0", []byte("x")); err != nil {
		t.Fatal(err)
	}
	b := s.NewBatch()
	b.PutBlock(1, codec.Hash{1}, []byte("block"))
	if err := b.Commit(); err != nil {
		t.Fatal(err)
	}
	got := s.IOStats()
	if got.Syncs != 2 {
		t.Fatalf("一条签名记录加一个批次应记 2 次同步写入，实际 %d", got.Syncs)
	}
	if got.SyncMax <= 0 || got.SyncTime < got.SyncMax {
		t.Fatalf("耗时统计不合理: %+v", got)
	}
}

// 调过的数据库参数不改变读写的结果：写进去的节点能按哈希读回来，
// 没写过的读到的是空。
func TestNodesRoundTrip(t *testing.T) {
	s, err := OpenMem()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := s.NewBatch()
	want := map[codec.Hash][]byte{}
	for i := 0; i < 2000; i++ {
		h := codec.Hash{byte(i), byte(i >> 8), 7}
		v := bytes.Repeat([]byte{byte(i)}, 100)
		want[h] = v
		b.PutNode(h, v)
	}
	if err := b.Commit(); err != nil {
		t.Fatal(err)
	}
	for h, v := range want {
		got, err := s.GetNode(h)
		if err != nil || !bytes.Equal(got, v) {
			t.Fatalf("节点 %x 读回来的内容不对: %v", h[:3], err)
		}
	}
	if got, err := s.GetNode(codec.Hash{0xff, 0xff, 0xff}); err != nil || got != nil {
		t.Fatalf("没写过的节点应读到空: %v %v", got, err)
	}
}
