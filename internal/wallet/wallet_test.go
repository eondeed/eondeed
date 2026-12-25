package wallet

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"eondeed/internal/crypto"
	"eondeed/internal/types"
)

func lightKeystore(t *testing.T) *Keystore {
	t.Helper()
	ks, err := OpenKeystore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ks.SetKDF(KDFParams{Name: "argon2id", Time: 1, MemoryKiB: 64, Threads: 1})
	return ks
}

func TestKeystoreRoundTrip(t *testing.T) {
	ks := lightKeystore(t)
	a, err := NewAccount("alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(a, []byte("pw-for-test")); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(a, []byte("pw-for-test")); err == nil {
		t.Fatal("同名账户不应被覆盖")
	}

	back, err := ks.Load("alice", []byte("pw-for-test"))
	if err != nil {
		t.Fatal(err)
	}
	if back.Address != a.Address {
		t.Fatal("解密后的地址不同")
	}
	// 解密出来的私钥能签出同样的字节。
	for _, alg := range []crypto.AlgID{crypto.AlgMLDSA44, crypto.AlgSLHDSA128s} {
		s1, _ := a.Signer(alg)
		s2, _ := back.Signer(alg)
		sig1, _ := s1.Sign([]byte("m"), "c")
		sig2, _ := s2.Sign([]byte("m"), "c")
		if !bytes.Equal(sig1, sig2) {
			t.Fatalf("%s：解密后的私钥不同", alg)
		}
	}

	if _, err := ks.Load("alice", []byte("wrong")); err == nil {
		t.Fatal("错误口令应失败")
	}
	if _, err := ks.Load("nobody", []byte("x")); err == nil {
		t.Fatal("不存在的账户应失败")
	}

	list, err := ks.List()
	if err != nil || len(list) != 1 || list[0].Address != a.Address {
		t.Fatalf("列表不对: %+v %v", list, err)
	}
	if got, err := ks.Resolve("alice"); err != nil || got != a.Address {
		t.Fatal("按名字解析失败")
	}
	if got, err := ks.Resolve(a.Address.String()); err != nil || got != a.Address {
		t.Fatal("按地址解析失败")
	}
}

// 密钥文件里不出现明文私钥，文件权限只允许本人读写。
func TestKeyFileHidesSecrets(t *testing.T) {
	ks := lightKeystore(t)
	a, _ := NewAccount("bob")
	if err := ks.Save(a, []byte("pw-for-test")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ks.dir, "bob"+keyFileSuffix)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{a.mldsa.Secret(), a.slh.Secret()[:32], a.kem.Secret()} {
		if strings.Contains(string(data), hexOf(secret)) {
			t.Fatal("密钥文件里出现了明文私钥")
		}
	}
	// Windows 没有这种权限位，靠用户目录自己的访问控制。
	info, _ := os.Stat(path)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("密钥文件权限为 %o，应为 600", info.Mode().Perm())
	}
}

// 改动密钥文件里的地址或密文，解密必须失败。
func TestTamperedKeyFileFails(t *testing.T) {
	ks := lightKeystore(t)
	a, _ := NewAccount("carol")
	_ = ks.Save(a, []byte("pw-for-test"))
	path := filepath.Join(ks.dir, "carol"+keyFileSuffix)
	orig, _ := os.ReadFile(path)

	other, _ := NewAccount("x")
	swapped := strings.Replace(string(orig), a.Address.String(), other.Address.String(), 1)
	_ = os.WriteFile(path, []byte(swapped), 0o600)
	if _, err := ks.Load("carol", []byte("pw-for-test")); err == nil {
		t.Fatal("地址被替换后仍能解密")
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0xf])
	}
	return string(out)
}

// 估算出的手续费必须正好等于节点的最低要求，一个单位都不差。
func TestFeeEstimateIsExact(t *testing.T) {
	a, _ := NewAccount("dave")
	in := FeeInputs{BaseFee: 1_000, RegisterFee: 10_000}

	reg, err := a.Register("rwa-lab-1", 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if want := in.BaseFee + in.RegisterFee + uint64(reg.Size()); reg.Body.Fee != want {
		t.Fatalf("REGISTER 手续费 %d，应为 %d", reg.Body.Fee, want)
	}
	if got := len(reg.Sigs); got != 2 {
		t.Fatalf("REGISTER 应有 2 个签名，实际 %d", got)
	}

	var to types.Address
	// 金额和 Nonce 取不同量级，覆盖整数编码长度变化的情况。
	for _, c := range []struct{ nonce, amount uint64 }{
		{0, 1}, {23, 24}, {255, 256}, {65_535, 65_536}, {1 << 32, 1 << 40},
	} {
		pay, err := a.Pay("rwa-lab-1", c.nonce, to, c.amount, in)
		if err != nil {
			t.Fatal(err)
		}
		if want := in.BaseFee + uint64(pay.Size()); pay.Body.Fee != want {
			t.Fatalf("PAY 手续费 %d，应为 %d", pay.Body.Fee, want)
		}
	}

	tipped, _ := a.Pay("rwa-lab-1", 0, to, 1, FeeInputs{BaseFee: 1_000, Tip: 70_000})
	if want := uint64(1_000+70_000) + uint64(tipped.Size()); tipped.Body.Fee != want {
		t.Fatalf("带小费的手续费 %d，应为 %d", tipped.Body.Fee, want)
	}
	t.Logf("REGISTER %d 字节，PAY %d 字节", reg.Size(), tipped.Size())
}

// 仓单交易的手续费同样要正好等于最低要求，单签和双签都是。
func TestAssetTxFeesAreExact(t *testing.T) {
	a, _ := NewAccount("erin")
	b, _ := NewAccount("frank")
	in := FeeInputs{BaseFee: 1_000, RegisterFee: 10_000}
	const chain = "rwa-lab-1"
	id := types.NewAssetID(chain, a.Address, 7)

	for _, tier := range []types.SigTier{types.TierSingle, types.TierDual} {
		algs := tier.Algs()
		issue, err := a.Issue(chain, 7, types.IssuePayload{Holder: b.Address, RetentionDays: 3650}, algs, in)
		if err != nil {
			t.Fatal(err)
		}
		transfer, err := a.Transfer(chain, 8, types.TransferPayload{AssetID: id, To: b.Address, ExpectedVersion: 300}, algs, in)
		if err != nil {
			t.Fatal(err)
		}
		redeem, err := a.Redeem(chain, 9, types.RedeemPayload{AssetID: id, ExpectedVersion: 70_000}, algs, in)
		if err != nil {
			t.Fatal(err)
		}
		for _, tx := range []*types.Tx{issue, transfer, redeem} {
			if want := in.BaseFee + uint64(tx.Size()); tx.Body.Fee != want {
				t.Fatalf("%s 手续费 %d，应为 %d", tx.Body.Type, tx.Body.Fee, want)
			}
			if len(tx.Sigs) != len(algs) {
				t.Fatalf("%s 应有 %d 个签名，实际 %d", tx.Body.Type, len(algs), len(tx.Sigs))
			}
			// 签出来的交易能被严格解码回同一笔。
			back, err := types.DecodeTx(tx.Raw())
			if err != nil || back.ID() != tx.ID() {
				t.Fatalf("%s 解码往返失败: %v", tx.Body.Type, err)
			}
		}
		if got, _ := issue.AssetID(); got != id {
			t.Fatal("ISSUE 的资产 ID 应由发行人和 Nonce 得出")
		}
		t.Logf("%s：ISSUE %d 字节，TRANSFER %d 字节，REDEEM %d 字节", tier, issue.Size(), transfer.Size(), redeem.Size())
	}

	if _, err := a.Issue(chain, 0, types.IssuePayload{Holder: b.Address, RetentionDays: 0}, types.TierSingle.Algs(), in); err == nil {
		t.Fatal("存证 0 天应被钱包拒绝")
	}
	if _, err := a.Transfer(chain, 0, types.TransferPayload{AssetID: id, To: a.Address}, types.TierSingle.Algs(), in); err == nil {
		t.Fatal("转给自己应被钱包拒绝")
	}
}

// 小费大到让手续费超出 64 位时，估算报错，而不是回绕成一个小数。
func TestFeeEstimateOverflow(t *testing.T) {
	body := types.TxBody{Version: types.TxVersion, ChainID: "c", Type: types.TxRegister}
	for name, in := range map[string]FeeInputs{
		"小费取最大值":   {BaseFee: 1000, Tip: ^uint64(0)},
		"加上登记费溢出":  {BaseFee: 1, RegisterFee: ^uint64(0)},
		"加上交易长度溢出": {BaseFee: 1000, Tip: ^uint64(0) - 1000},
	} {
		if fee, err := EstimateFee(body, in, crypto.AlgMLDSA44, crypto.AlgSLHDSA128s); err == nil {
			t.Errorf("%s：应当报错，实际算出 %d", name, fee)
		}
	}
}
