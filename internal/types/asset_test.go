package types

import (
	"bytes"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

func fill(b byte) (h codec.Hash) {
	for i := range h {
		h[i] = b
	}
	return h
}

// 仓单记录的编码是状态根的一部分，这里把它逐字节定死。
func TestAssetEncodingIsFixed(t *testing.T) {
	a := Asset{
		Issuer: Address(fill(0x11)), Holder: Address(fill(0x22)), Commitment: fill(0x33),
		RetentionDays: 3650, PolicyVersion: 1, Tier: TierDual, Status: AssetActive, Version: 0,
	}
	var want []byte
	want = append(want, 0x88) // 8 个元素的数组
	for _, b := range []byte{0x11, 0x22, 0x33} {
		want = append(want, 0x58, 0x30) // 48 字节的字节串
		want = append(want, bytes.Repeat([]byte{b}, 48)...)
	}
	want = append(want,
		0x19, 0x0e, 0x42, // 3650
		0x01, // 策略版本
		0x02, // 双签
		0x01, // 有效
		0x00, // 版本 0
	)
	got := codec.MustMarshal(a)
	if !bytes.Equal(got, want) {
		t.Fatalf("仓单记录的编码变了:\n得到 %x\n期望 %x", got, want)
	}
	back, err := DecodeAsset(got)
	if err != nil || *back != a {
		t.Fatalf("解码往返失败: %+v %v", back, err)
	}

	// 枚举字段取了未定义的值时拒绝解码。
	for name, mutate := range map[string]func(a *Asset){
		"等级为 0": func(a *Asset) { a.Tier = 0 },
		"等级为 3": func(a *Asset) { a.Tier = 3 },
		"状态为 0": func(a *Asset) { a.Status = 0 },
		"状态为 3": func(a *Asset) { a.Status = 3 },
	} {
		bad := a
		mutate(&bad)
		if _, err := DecodeAsset(codec.MustMarshal(bad)); err == nil {
			t.Fatalf("%s：应拒绝解码", name)
		}
	}
	if _, err := DecodeAsset(append(got, 0x00)); err == nil {
		t.Fatal("带尾随字节的记录应拒绝解码")
	}
}

func TestTierFor(t *testing.T) {
	cases := []struct {
		days    uint32
		minDays uint64
		want    SigTier
	}{
		{1, 0, TierSingle}, {MaxRetentionDays, 0, TierSingle}, // 阈值为 0：从不双签
		{1, 1, TierDual}, {MaxRetentionDays, 1, TierDual}, // 阈值为 1：一律双签
		{3649, 3650, TierSingle}, {3650, 3650, TierDual}, {3651, 3650, TierDual},
		{365, 3650, TierSingle}, {MaxRetentionDays, 3650, TierDual},
		{MaxRetentionDays, 1 << 40, TierSingle}, // 阈值高过上限：等同于关闭
	}
	for _, c := range cases {
		if got := TierFor(c.days, c.minDays); got != c.want {
			t.Fatalf("存证 %d 天、阈值 %d：得到 %s，期望 %s", c.days, c.minDays, got, c.want)
		}
	}
	if algs := TierSingle.Algs(); len(algs) != 1 || algs[0] != crypto.AlgMLDSA44 {
		t.Fatal("单签等级应只要求 ML-DSA-44")
	}
	if algs := TierDual.Algs(); len(algs) != 2 || algs[0] != crypto.AlgMLDSA44 || algs[1] != crypto.AlgSLHDSA128s {
		t.Fatal("双签等级应要求 ML-DSA-44 和 SLH-DSA-SHA2-128s，按算法标识升序")
	}
}

// 资产 ID 由链 ID、发行人和 Nonce 共同决定，三者任一不同，ID 就不同。
func TestAssetID(t *testing.T) {
	issuer := Address(fill(0x11))
	base := NewAssetID("rwa-lab-1", issuer, 7)
	if base != NewAssetID("rwa-lab-1", issuer, 7) {
		t.Fatal("同样的输入应得到同样的资产 ID")
	}
	if base == NewAssetID("rwa-lab-2", issuer, 7) {
		t.Fatal("换一条链，资产 ID 应不同")
	}
	if base == NewAssetID("rwa-lab-1", Address(fill(0x12)), 7) {
		t.Fatal("换一个发行人，资产 ID 应不同")
	}
	if base == NewAssetID("rwa-lab-1", issuer, 8) {
		t.Fatal("换一个 Nonce，资产 ID 应不同")
	}
	// 资产 ID 与同样输入算出的其他哈希不相干。
	if base == codec.Sum(codec.TagTxID, []byte("rwa-lab-1"), issuer[:], []byte{0, 0, 0, 0, 0, 0, 0, 7}) {
		t.Fatal("资产 ID 应带自己的用途标识")
	}
}
