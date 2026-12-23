package smt

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"sort"
	"testing"

	"eondeed/internal/codec"
)

// memStore 是测试用的节点存储。
type memStore map[codec.Hash][]byte

func (m memStore) GetNode(h codec.Hash) ([]byte, error) { return m[h], nil }

// flush 把树里新产生的节点写进存储，模拟区块提交。
func flush(m memStore, t *Tree) {
	for h, raw := range t.Pending() {
		m[h] = raw
	}
}

func pathOf(i int) codec.Hash {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(i))
	return codec.Sum("test-key", b[:])
}

func valueOf(i, version int) []byte {
	return []byte{byte(i), byte(i >> 8), byte(version), 0xaa}
}

// reference 用最直接的办法从全部键值重新建树，作为对照。
func reference(model map[codec.Hash][]byte) codec.Hash {
	items := make([]Update, 0, len(model))
	for p, v := range model {
		items = append(items, Update{Path: p, Value: v})
	}
	sort.Slice(items, func(i, j int) bool { return bytes.Compare(items[i].Path[:], items[j].Path[:]) < 0 })
	root, err := New(memStore{}).build(0, items)
	if err != nil {
		panic(err)
	}
	return root
}

func TestEmptyTree(t *testing.T) {
	tree := New(memStore{})
	var root codec.Hash
	v, err := tree.Get(root, pathOf(1))
	if err != nil || v != nil {
		t.Fatalf("空树应读不到值: %v %v", v, err)
	}
	p, err := tree.Prove(root, pathOf(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyProof(root, pathOf(1), nil, p); err != nil {
		t.Fatalf("空树的不存在证明应通过: %v", err)
	}
}

func TestSingleLeafIsRoot(t *testing.T) {
	tree := New(memStore{})
	root, err := tree.Update(codec.Hash{}, []Update{{Path: pathOf(1), Value: []byte("v")}})
	if err != nil {
		t.Fatal(err)
	}
	if root != LeafHash(pathOf(1), []byte("v")) {
		t.Fatal("只有一个叶子时，根应当就是这个叶子")
	}
	// 删掉后回到空树。
	root, err = tree.Update(root, []Update{{Path: pathOf(1)}})
	if err != nil {
		t.Fatal(err)
	}
	if !root.IsZero() {
		t.Fatal("删除唯一的叶子后根应为全零")
	}
}

func TestDuplicatePathRejected(t *testing.T) {
	tree := New(memStore{})
	_, err := tree.Update(codec.Hash{}, []Update{
		{Path: pathOf(1), Value: []byte("a")},
		{Path: pathOf(1), Value: []byte("b")},
	})
	if err == nil {
		t.Fatal("同一批里路径重复应报错")
	}
}

// 随机增、改、删，分多批提交。每批之后根必须与从头重建的结果相同，
// 所有键的读取结果必须与模型一致。
func TestRandomOperationsMatchReference(t *testing.T) {
	rng := rand.New(rand.NewSource(20261223))
	store := memStore{}
	model := map[codec.Hash][]byte{}
	var root codec.Hash

	for round := 0; round < 60; round++ {
		tree := New(store)
		batch := map[codec.Hash][]byte{}
		for i := 0; i < 1+rng.Intn(40); i++ {
			k := rng.Intn(300)
			if rng.Intn(4) == 0 {
				batch[pathOf(k)] = nil // 删除，键可能本来就不存在
			} else {
				batch[pathOf(k)] = valueOf(k, round)
			}
		}
		ups := make([]Update, 0, len(batch))
		for p, v := range batch {
			ups = append(ups, Update{Path: p, Value: v})
			if v == nil {
				delete(model, p)
			} else {
				model[p] = v
			}
		}
		// 打乱顺序，结果不应受影响。
		rng.Shuffle(len(ups), func(i, j int) { ups[i], ups[j] = ups[j], ups[i] })

		var err error
		root, err = tree.Update(root, ups)
		if err != nil {
			t.Fatal(err)
		}
		flush(store, tree)

		if want := reference(model); root != want {
			t.Fatalf("第 %d 轮：根与从头重建的结果不同", round)
		}
		check := New(store)
		for k := 0; k < 300; k++ {
			got, err := check.Get(root, pathOf(k))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, model[pathOf(k)]) {
				t.Fatalf("第 %d 轮：键 %d 读到的值与模型不同", round, k)
			}
		}
	}
}

// 一次写完和分多次写完，根必须相同。
func TestBatchSplitDoesNotChangeRoot(t *testing.T) {
	var all []Update
	for i := 0; i < 200; i++ {
		all = append(all, Update{Path: pathOf(i), Value: valueOf(i, 0)})
	}
	one := New(memStore{})
	rootOnce, err := one.Update(codec.Hash{}, all)
	if err != nil {
		t.Fatal(err)
	}

	store := memStore{}
	var root codec.Hash
	for i := 0; i < len(all); i += 7 {
		end := i + 7
		if end > len(all) {
			end = len(all)
		}
		tree := New(store)
		root, err = tree.Update(root, all[i:end])
		if err != nil {
			t.Fatal(err)
		}
		flush(store, tree)
	}
	if root != rootOnce {
		t.Fatal("分批写入得到的根与一次写入不同")
	}
}

// 旧的根在后续写入之后仍然可读。
func TestHistoricalRootsStayReadable(t *testing.T) {
	store := memStore{}
	tree := New(store)
	root1, _ := tree.Update(codec.Hash{}, []Update{
		{Path: pathOf(1), Value: []byte("one")},
		{Path: pathOf(2), Value: []byte("two")},
	})
	flush(store, tree)

	tree = New(store)
	root2, _ := tree.Update(root1, []Update{
		{Path: pathOf(1), Value: []byte("uno")},
		{Path: pathOf(2)},
	})
	flush(store, tree)

	check := New(store)
	if v, _ := check.Get(root1, pathOf(1)); string(v) != "one" {
		t.Fatalf("旧根读到 %q", v)
	}
	if v, _ := check.Get(root1, pathOf(2)); string(v) != "two" {
		t.Fatalf("旧根读到 %q", v)
	}
	if v, _ := check.Get(root2, pathOf(1)); string(v) != "uno" {
		t.Fatalf("新根读到 %q", v)
	}
	if v, _ := check.Get(root2, pathOf(2)); v != nil {
		t.Fatalf("新根里已删除的键读到 %q", v)
	}
}

func buildTree(t *testing.T, n int) (memStore, codec.Hash) {
	t.Helper()
	store := memStore{}
	tree := New(store)
	var ups []Update
	for i := 0; i < n; i++ {
		ups = append(ups, Update{Path: pathOf(i), Value: valueOf(i, 1)})
	}
	root, err := tree.Update(codec.Hash{}, ups)
	if err != nil {
		t.Fatal(err)
	}
	flush(store, tree)
	return store, root
}

func TestProofs(t *testing.T) {
	store, root := buildTree(t, 500)
	tree := New(store)
	kinds := map[uint8]int{}

	// 存在证明。
	for i := 0; i < 500; i++ {
		p, err := tree.Prove(root, pathOf(i))
		if err != nil {
			t.Fatal(err)
		}
		if p.Kind != ProofMatch {
			t.Fatalf("键 %d 应得到存在证明", i)
		}
		if err := VerifyProof(root, pathOf(i), valueOf(i, 1), p); err != nil {
			t.Fatalf("键 %d 的存在证明未通过: %v", i, err)
		}
		// 值不对必须失败。
		if err := VerifyProof(root, pathOf(i), valueOf(i, 2), p); err == nil {
			t.Fatalf("键 %d：错误的值通过了证明", i)
		}
		// 不能拿存在证明去证明不存在。
		if err := VerifyProof(root, pathOf(i), nil, p); err == nil {
			t.Fatalf("键 %d：存在证明被当成不存在证明通过", i)
		}
		// 证明不能用于另一个键。
		if err := VerifyProof(root, pathOf(i+1000), valueOf(i, 1), p); err == nil {
			t.Fatalf("键 %d 的证明被用到了另一个键上", i)
		}
	}

	// 不存在证明。
	for i := 1000; i < 1500; i++ {
		p, err := tree.Prove(root, pathOf(i))
		if err != nil {
			t.Fatal(err)
		}
		kinds[p.Kind]++
		if p.Kind == ProofMatch {
			t.Fatalf("键 %d 不存在，却得到存在证明", i)
		}
		if err := VerifyProof(root, pathOf(i), nil, p); err != nil {
			t.Fatalf("键 %d 的不存在证明未通过: %v", i, err)
		}
		if err := VerifyProof(root, pathOf(i), []byte("x"), p); err == nil {
			t.Fatalf("键 %d：不存在证明被当成存在证明通过", i)
		}
	}
	if kinds[ProofOther] == 0 {
		t.Fatal("测试没有覆盖到“路径上是另一个叶子”的情况")
	}
}

// 证明经过编码再解码后，改动任何一个字节都必须导致验证失败或解码失败。
func TestTamperedProofFails(t *testing.T) {
	store, root := buildTree(t, 64)
	tree := New(store)
	for _, key := range []int{3, 5000} { // 一个存在，一个不存在
		var value []byte
		if key < 64 {
			value = valueOf(key, 1)
		}
		p, err := tree.Prove(root, pathOf(key))
		if err != nil {
			t.Fatal(err)
		}
		raw := codec.MustMarshal(p)
		for i := range raw {
			bad := append([]byte(nil), raw...)
			bad[i] ^= 0x01
			var q Proof
			if err := codec.Unmarshal(bad, &q); err != nil {
				continue // 解码阶段就被拒绝
			}
			if err := VerifyProof(root, pathOf(key), value, &q); err == nil {
				t.Fatalf("键 %d：改动证明第 %d 字节后仍然通过", key, i)
			}
		}
		// 没改动的证明往返后必须通过。
		var q Proof
		if err := codec.Unmarshal(raw, &q); err != nil {
			t.Fatal(err)
		}
		if err := VerifyProof(root, pathOf(key), value, &q); err != nil {
			t.Fatalf("键 %d：证明往返后未通过: %v", key, err)
		}
	}
}

// 证明不能在另一个状态根下通过。
func TestProofBoundToRoot(t *testing.T) {
	store, root := buildTree(t, 32)
	tree := New(store)
	p, _ := tree.Prove(root, pathOf(1))
	other, _ := tree.Update(root, []Update{{Path: pathOf(2), Value: []byte("changed")}})
	if err := VerifyProof(other, pathOf(1), valueOf(1, 1), p); err == nil {
		t.Fatal("旧根的证明在新根下通过了")
	}
}

// 树高应接近 log2(n)，而不是 384。
func TestProofIsCompact(t *testing.T) {
	store, root := buildTree(t, 4096)
	tree := New(store)
	maxDepth, total := 0, 0
	for i := 0; i < 4096; i++ {
		p, _ := tree.Prove(root, pathOf(i))
		if int(p.Depth) > maxDepth {
			maxDepth = int(p.Depth)
		}
		total += len(codec.MustMarshal(p))
	}
	if maxDepth > 40 {
		t.Fatalf("4096 个键的最大深度为 %d，树没有被压缩", maxDepth)
	}
	t.Logf("4096 个键：最大深度 %d，证明平均 %d 字节", maxDepth, total/4096)
}
