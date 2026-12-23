package crypto

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa44"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

var allAlgs = []AlgID{AlgMLDSA44, AlgSLHDSA128s, AlgMLDSA65}

func TestSizes(t *testing.T) {
	want := map[AlgID][2]int{
		AlgMLDSA44:    {1312, 2420},
		AlgSLHDSA128s: {32, 7856},
		AlgMLDSA65:    {1952, 3309},
	}
	for alg, w := range want {
		if alg.PubKeySize() != w[0] || alg.SigSize() != w[1] {
			t.Errorf("%s: 公钥 %d 签名 %d，期望 %d 和 %d", alg, alg.PubKeySize(), alg.SigSize(), w[0], w[1])
		}
	}
	if MLDSA44SigSize+SLHDSASigSize != 10276 {
		t.Errorf("双签合计应为 10276 字节")
	}
	if KEMPubSize != 1184 || KEMCtSize != 1088 {
		t.Errorf("ML-KEM-768 长度不符")
	}
}

func TestSignVerify(t *testing.T) {
	msg := []byte("仓单转移 #1")
	for _, alg := range allAlgs {
		t.Run(alg.String(), func(t *testing.T) {
			s, err := GenerateSigner(alg)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Public()) != alg.PubKeySize() {
				t.Fatalf("公钥长度 %d", len(s.Public()))
			}
			sig, err := s.Sign(msg, "ctx-a")
			if err != nil {
				t.Fatal(err)
			}
			if len(sig) != alg.SigSize() {
				t.Fatalf("签名长度 %d", len(sig))
			}
			if err := Verify(alg, s.Public(), msg, sig, "ctx-a"); err != nil {
				t.Fatalf("有效签名被拒绝: %v", err)
			}

			// 确定性：再签一次字节相同。
			sig2, _ := s.Sign(msg, "ctx-a")
			if !bytes.Equal(sig, sig2) {
				t.Fatal("两次签名不同，签名不是确定性的")
			}

			// 上下文不同必须失败。
			if err := Verify(alg, s.Public(), msg, sig, "ctx-b"); !errors.Is(err, ErrBadSignature) {
				t.Fatalf("换上下文应失败，得到 %v", err)
			}
			// 消息被改必须失败。
			if err := Verify(alg, s.Public(), append([]byte("x"), msg...), sig, "ctx-a"); !errors.Is(err, ErrBadSignature) {
				t.Fatalf("改消息应失败，得到 %v", err)
			}
			// 签名被改一位必须失败。
			bad := append([]byte(nil), sig...)
			bad[len(bad)/2] ^= 1
			if err := Verify(alg, s.Public(), msg, bad, "ctx-a"); err == nil {
				t.Fatal("改签名应失败")
			}
			// 长度不对必须失败。
			if err := Verify(alg, s.Public(), msg, sig[:len(sig)-1], "ctx-a"); err == nil {
				t.Fatal("截断的签名应失败")
			}
			// 另一把钥匙必须失败。
			other, _ := GenerateSigner(alg)
			if err := Verify(alg, other.Public(), msg, sig, "ctx-a"); !errors.Is(err, ErrBadSignature) {
				t.Fatalf("换公钥应失败，得到 %v", err)
			}

			// 从私钥材料恢复后公钥和签名都不变。
			back, err := NewSigner(alg, s.Secret())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(back.Public(), s.Public()) {
				t.Fatal("恢复后的公钥不同")
			}
			sig3, _ := back.Sign(msg, "ctx-a")
			if !bytes.Equal(sig, sig3) {
				t.Fatal("恢复后的签名不同")
			}
		})
	}
}

func TestUnknownAlgRejected(t *testing.T) {
	if _, err := GenerateSigner(AlgID(9)); !errors.Is(err, ErrUnknownAlg) {
		t.Fatal("未知算法应被拒绝")
	}
	if err := Verify(AlgID(0), nil, nil, nil, ""); !errors.Is(err, ErrUnknownAlg) {
		t.Fatal("未知算法应被拒绝")
	}
}

// 一种算法的签名不能在另一种算法下通过。
func TestAlgorithmsDoNotCrossVerify(t *testing.T) {
	a, _ := GenerateSigner(AlgMLDSA44)
	sig, _ := a.Sign([]byte("m"), "c")
	if err := Verify(AlgMLDSA65, a.Public(), []byte("m"), sig, "c"); err == nil {
		t.Fatal("ML-DSA-44 的签名不应在 ML-DSA-65 下通过")
	}
}

// 标准库与 CIRCL 两套 ML-DSA 实现互相核对：同一种子得到相同公钥和相同的
// 确定性签名，并且能互相验签。
func TestMLDSACrossImplementation(t *testing.T) {
	seed := make([]byte, MLDSASeedSize)
	for i := range seed {
		seed[i] = byte(i * 7)
	}
	msg := []byte("cross-implementation check")
	ctx := "rwa/v1/tx-sig"

	t.Run("ML-DSA-44", func(t *testing.T) {
		std, err := NewSigner(AlgMLDSA44, seed)
		if err != nil {
			t.Fatal(err)
		}
		var s [mldsa44.SeedSize]byte
		copy(s[:], seed)
		cpk, csk := mldsa44.NewKeyFromSeed(&s)
		if !bytes.Equal(cpk.Bytes(), std.Public()) {
			t.Fatal("两套实现从同一种子得到的公钥不同")
		}
		stdSig, _ := std.Sign(msg, ctx)
		circlSig := make([]byte, mldsa44.SignatureSize)
		if err := mldsa44.SignTo(csk, msg, []byte(ctx), false, circlSig); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(stdSig, circlSig) {
			t.Fatal("两套实现的确定性签名不同")
		}
		if !mldsa44.Verify(cpk, msg, []byte(ctx), stdSig) {
			t.Fatal("CIRCL 不接受标准库的签名")
		}
		if err := Verify(AlgMLDSA44, cpk.Bytes(), msg, circlSig, ctx); err != nil {
			t.Fatalf("标准库不接受 CIRCL 的签名: %v", err)
		}
	})

	t.Run("ML-DSA-65", func(t *testing.T) {
		std, err := NewSigner(AlgMLDSA65, seed)
		if err != nil {
			t.Fatal(err)
		}
		var s [mldsa65.SeedSize]byte
		copy(s[:], seed)
		cpk, csk := mldsa65.NewKeyFromSeed(&s)
		if !bytes.Equal(cpk.Bytes(), std.Public()) {
			t.Fatal("两套实现从同一种子得到的公钥不同")
		}
		stdSig, _ := std.Sign(msg, ctx)
		circlSig := make([]byte, mldsa65.SignatureSize)
		if err := mldsa65.SignTo(csk, msg, []byte(ctx), false, circlSig); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(stdSig, circlSig) {
			t.Fatal("两套实现的确定性签名不同")
		}
		if !mldsa65.Verify(cpk, msg, []byte(ctx), stdSig) {
			t.Fatal("CIRCL 不接受标准库的签名")
		}
	})
}

// SLH-DSA-SHA2-128s 的 DER 外壳，由 OpenSSL 3.6 生成的密钥文件确认。
// 公钥：SubjectPublicKeyInfo，算法标识 2.16.840.1.101.3.4.3.20，后接 32 字节。
// 私钥：PKCS#8，后接 64 字节。
var (
	slhSPKIPrefix  = []byte{0x30, 0x30, 0x30, 0x0b, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x03, 0x14, 0x03, 0x21, 0x00}
	slhPKCS8Prefix = []byte{0x30, 0x52, 0x02, 0x01, 0x00, 0x30, 0x0b, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x03, 0x14, 0x04, 0x40}
)

// CIRCL 与 OpenSSL 两套 SLH-DSA 实现互相核对：同一私钥的确定性签名逐字节
// 相同，并且能互相验签。本机没有支持 SLH-DSA 的 OpenSSL 时跳过。
func TestSLHDSACrossImplementationWithOpenSSL(t *testing.T) {
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("未找到 openssl")
	}
	if out, err := exec.Command(openssl, "list", "-signature-algorithms").Output(); err != nil || !bytes.Contains(out, []byte("SLH-DSA-SHA2-128s")) {
		t.Skip("本机 openssl 不支持 SLH-DSA")
	}

	s, err := GenerateSigner(AlgSLHDSA128s)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("warehouse receipt transfer")
	ctx := "rwa/v1/tx-sig"
	ours, err := s.Sign(msg, ctx)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	skPath := write("sk.der", append(append([]byte(nil), slhPKCS8Prefix...), s.Secret()...))
	pkPath := write("pk.der", append(append([]byte(nil), slhSPKIPrefix...), s.Public()...))
	msgPath := write("msg.bin", msg)
	oursPath := write("ours.sig", ours)
	theirsPath := filepath.Join(dir, "theirs.sig")

	// OpenSSL 用同一私钥做确定性签名。
	out, err := exec.Command(openssl, "pkeyutl", "-sign", "-inkey", skPath, "-keyform", "DER",
		"-in", msgPath, "-out", theirsPath,
		"-pkeyopt", "context-string:"+ctx, "-pkeyopt", "deterministic:1").CombinedOutput()
	if err != nil {
		t.Fatalf("openssl 签名失败: %v\n%s", err, out)
	}
	theirs, err := os.ReadFile(theirsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ours, theirs) {
		t.Fatal("CIRCL 与 OpenSSL 的确定性签名不同")
	}
	if err := Verify(AlgSLHDSA128s, s.Public(), msg, theirs, ctx); err != nil {
		t.Fatalf("CIRCL 不接受 OpenSSL 的签名: %v", err)
	}

	// OpenSSL 验证我们的签名。
	out, err = exec.Command(openssl, "pkeyutl", "-verify", "-pubin", "-inkey", pkPath, "-keyform", "DER",
		"-in", msgPath, "-sigfile", oursPath, "-pkeyopt", "context-string:"+ctx).CombinedOutput()
	if err != nil {
		t.Fatalf("OpenSSL 不接受 CIRCL 的签名: %v\n%s", err, out)
	}

	// 换一个上下文，OpenSSL 必须拒绝。
	if _, err := exec.Command(openssl, "pkeyutl", "-verify", "-pubin", "-inkey", pkPath, "-keyform", "DER",
		"-in", msgPath, "-sigfile", oursPath, "-pkeyopt", "context-string:other").CombinedOutput(); err == nil {
		t.Fatal("OpenSSL 在错误上下文下仍然通过")
	}
}

func TestKEMRoundTrip(t *testing.T) {
	k, err := GenerateKEM()
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Public()) != KEMPubSize {
		t.Fatalf("公钥长度 %d", len(k.Public()))
	}
	shared, ct, err := Encapsulate(k.Public())
	if err != nil {
		t.Fatal(err)
	}
	if len(ct) != KEMCtSize || len(shared) != KEMSharedSize {
		t.Fatalf("密文 %d 字节，共享秘密 %d 字节", len(ct), len(shared))
	}
	got, err := k.Decapsulate(ct)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, shared) {
		t.Fatal("解封得到的共享秘密不同")
	}

	back, err := NewKEM(k.Secret())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back.Public(), k.Public()) {
		t.Fatal("从种子恢复后的公钥不同")
	}

	if err := ValidateKEMPublicKey(k.Public()[:100]); err == nil {
		t.Fatal("截断的公钥应被拒绝")
	}
}
