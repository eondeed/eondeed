package bench

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

func smallSpec(dualDays uint64, share float64) Spec {
	s := DefaultSpec()
	s.ChainID = "rwa-bench-test"
	s.DualSigMinDays = dualDays
	s.Lanes = 8
	s.Txs = 8 * stepsPerCycle * 2 // 每条序列两张仓单
	s.LongShare = share
	return s
}

func mustGenerate(t *testing.T, spec Spec) *Workload {
	t.Helper()
	w, err := Generate(spec, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// 三组策略下，同一份参数生成的负载都能被对应的链从头到尾接受，
// 双签的笔数正好是策略规定的那些。
func TestGenerateThreeGroups(t *testing.T) {
	cases := []struct {
		name     string
		dualDays uint64
		share    float64
		wantDual int // 48 笔里双签的笔数
	}{
		{"A 组从不双签", 0, 0.25, 0},
		{"B 组总是双签", 1, 0.25, 48},
		{"C 组按期限分级", 3650, 0.25, 12},
		{"C 组没有长期仓单", 3650, 0, 0},
		{"C 组全是长期仓单", 3650, 1, 48},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := mustGenerate(t, smallSpec(tc.dualDays, tc.share))
			m := &w.Manifest
			if m.Txs != 48 || len(w.Entries) != 48 || m.Accounts != 16 {
				t.Fatalf("笔数或账户数不对: %d 笔，%d 个账户", m.Txs, m.Accounts)
			}
			if m.Dual.Txs != tc.wantDual || m.Single.Txs != 48-tc.wantDual {
				t.Fatalf("双签 %d 笔、单签 %d 笔，应为 %d 和 %d", m.Dual.Txs, m.Single.Txs, tc.wantDual, 48-tc.wantDual)
			}
			if want := int(tc.share * 48); m.LongTxs != want {
				t.Fatalf("长期仓单的交易 %d 笔，应为 %d", m.LongTxs, want)
			}
			// 签名字节数就是固定长度乘以笔数。
			perDual := uint64(crypto.MLDSA44SigSize + crypto.SLHDSASigSize)
			if m.Dual.SigBytes != perDual*uint64(m.Dual.Txs) || m.Single.SigBytes != uint64(crypto.MLDSA44SigSize*m.Single.Txs) {
				t.Fatalf("签名字节数不对: 单签 %d，双签 %d", m.Single.SigBytes, m.Dual.SigBytes)
			}
			for g, e := range w.Entries {
				tx, err := types.DecodeTx(e.Raw)
				if err != nil {
					t.Fatalf("第 %d 笔无法解码: %v", g, err)
				}
				if got := len(tx.SigAlgs()) == 2; got != e.Dual {
					t.Fatalf("第 %d 笔的签名个数与记录的等级不符", g)
				}
				// 手续费是最低值：固定部分加字节数。
				if want := w.Manifest.Spec.BaseFee + uint64(tx.Size()); tx.Body.Fee != want {
					t.Fatalf("第 %d 笔手续费 %d，最低应为 %d", g, tx.Body.Fee, want)
				}
			}
			if err := w.Check(); err != nil {
				t.Fatalf("负载没有通过重放检查: %v", err)
			}
			if !m.Checked {
				t.Fatal("检查通过后清单里应记下来")
			}
		})
	}
}

// 参数相同，输出逐字节相同；换一个种子就不同。三组的账户相同。
func TestGenerateDeterministic(t *testing.T) {
	a := mustGenerate(t, smallSpec(3650, 0.5))
	b := mustGenerate(t, smallSpec(3650, 0.5))
	for g := range a.Entries {
		if !bytes.Equal(a.Entries[g].Raw, b.Entries[g].Raw) {
			t.Fatalf("同样的参数，第 %d 笔交易的字节不同", g)
		}
	}
	other := smallSpec(3650, 0.5)
	other.Seed = 2
	c := mustGenerate(t, other)
	if c.Accounts[0].Address == a.Accounts[0].Address {
		t.Fatal("换了种子，账户应当不同")
	}
	groupA := mustGenerate(t, smallSpec(0, 0.5))
	for i := range a.Accounts {
		if a.Accounts[i].Address != groupA.Accounts[i].Address {
			t.Fatal("同一个种子下各组的账户应当相同")
		}
	}
	// 同一张仓单在各组里存证天数相同，只是签名集合不同。
	for g := range a.Entries {
		if a.Entries[g].Long != groupA.Entries[g].Long || a.Entries[g].Lane != groupA.Entries[g].Lane || a.Entries[g].Step != groupA.Entries[g].Step {
			t.Fatalf("第 %d 笔在两组里对应的不是同一个操作", g)
		}
	}
}

// 长期仓单在每一轮里的张数相同，落在哪些序列上每轮不同。
func TestLongShareEachCycle(t *testing.T) {
	spec := DefaultSpec()
	spec.Lanes, spec.LongShare = 200, 0.25
	seen := map[string]bool{}
	for cycle := 0; cycle < 5; cycle++ {
		long := longLanes(&spec, cycle)
		n := 0
		var sb strings.Builder
		for _, l := range long {
			if l {
				n++
				sb.WriteByte('1')
			} else {
				sb.WriteByte('0')
			}
		}
		if n != 50 {
			t.Fatalf("第 %d 轮有 %d 张长期仓单，应为 50", cycle, n)
		}
		seen[sb.String()] = true
	}
	if len(seen) != 5 {
		t.Fatal("各轮的长期仓单应落在不同的序列上")
	}
}

func TestSaveLoad(t *testing.T) {
	w := mustGenerate(t, smallSpec(3650, 0.25))
	dir := filepath.Join(t.TempDir(), "wl")
	if err := w.Save(dir); err != nil {
		t.Fatal(err)
	}
	if err := w.Save(dir); err == nil {
		t.Fatal("目录已有内容时不应覆盖")
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.TxsSHA256 != w.Manifest.TxsSHA256 || len(got.Entries) != len(w.Entries) || len(got.Accounts) != len(w.Accounts) {
		t.Fatal("读回来的负载与写入的不同")
	}
	for g := range w.Entries {
		a, b := w.Entries[g], got.Entries[g]
		if a.Lane != b.Lane || a.Step != b.Step || a.Dual != b.Dual || a.Long != b.Long || !bytes.Equal(a.Raw, b.Raw) {
			t.Fatalf("第 %d 笔读回来不同", g)
		}
	}
	// 文件被改动后拒绝装入。
	path := filepath.Join(dir, TxsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("交易文件被改动后仍然装入了")
	}
}

// 负载与链的策略不符时，重放检查要报出来。
func TestCheckCatchesPolicyMismatch(t *testing.T) {
	w := mustGenerate(t, smallSpec(0, 0.5)) // 按 A 组签的：全部单签
	w.Manifest.Spec.DualSigMinDays = 3650   // 却拿到 C 组的链上去跑
	err := w.Check()
	if err == nil {
		t.Fatal("单签的长期仓单在分级的链上通过了检查")
	}
	if !strings.Contains(err.Error(), "ISSUE") {
		t.Fatalf("应当在签发长期仓单时被拒绝，实际: %v", err)
	}
}
