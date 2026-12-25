package types

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/crypto"
)

func testValidators(t *testing.T, n int) []Validator {
	t.Helper()
	vals := make([]Validator, n)
	for i := range vals {
		seed := codec.Sum("test/genesis-validator", fmt.Appendf(nil, "%d", i))
		key, err := crypto.NewSigner(crypto.AlgMLDSA65, seed[:crypto.MLDSASeedSize])
		if err != nil {
			t.Fatal(err)
		}
		vals[i] = Validator{Operator: Address(codec.Sum("test/genesis-operator", key.Public())), ConsensusPub: key.Public(), Power: 1}
	}
	return vals
}

func testGenesis(t *testing.T, validators int) *Genesis {
	return &Genesis{ChainID: "genesis-test", TimeMs: 1_700_000_000_000, Params: DefaultParams(), Validators: testValidators(t, validators)}
}

func TestGenesisValidatorLimit(t *testing.T) {
	g := testGenesis(t, MaxValidators+1)
	if err := g.Validate(); err == nil || !strings.Contains(err.Error(), "验证者不能超过") {
		t.Fatalf("%d 个验证者应当被拒绝，实际 %v", MaxValidators+1, err)
	}
	g.Validators = g.Validators[:MaxValidators]
	if err := g.Validate(); err != nil {
		t.Fatalf("%d 个验证者应当通过，实际 %v", MaxValidators, err)
	}
}

// 创世总量要给出块奖励留足余量：前 RewardHorizon 个区块之内总量不会超过 64 位整数。
func TestGenesisSupplyLeavesRoomForRewards(t *testing.T) {
	g := testGenesis(t, 1)
	minted := g.Params.BlockReward * RewardHorizon
	room := math.MaxUint64 - minted
	g.Alloc = []GenesisAccount{{Address: Address{1}, Balance: room}}
	if err := g.Validate(); err != nil {
		t.Fatalf("总量正好留够余量时应当通过，实际 %v", err)
	}
	g.Alloc[0].Balance = room + 1
	if err := g.Validate(); err == nil || !strings.Contains(err.Error(), "出块奖励") {
		t.Fatalf("余量差一个最小单位时应当被拒绝，实际 %v", err)
	}
	// 评审里的例子：余额加一份出块奖励正好溢出。以前能通过校验，第 1 块就组不出来。
	g.Alloc[0].Balance = math.MaxUint64 - g.Params.BlockReward + 1
	if err := g.Validate(); err == nil {
		t.Fatal("余额加一份出块奖励就溢出的创世配置应当被拒绝")
	}
	// 分在两个账户里也一样，按总量算。
	g.Alloc = []GenesisAccount{{Address: Address{1}, Balance: room}, {Address: Address{2}, Balance: 1}}
	if err := g.Validate(); err == nil {
		t.Fatal("两个账户合计超出余量时应当被拒绝")
	}
	// 出块奖励本身大到乘以区块数就溢出。
	g.Alloc = nil
	g.Params.BlockReward = math.MaxUint64 / RewardHorizon * 2
	if err := g.Validate(); err == nil {
		t.Fatal("出块奖励乘以区块数溢出时应当被拒绝")
	}
}

func TestGenesisTimeRange(t *testing.T) {
	for _, tc := range []struct {
		timeMs int64
		ok     bool
	}{
		{0, true}, {1_700_000_000_000, true}, {MaxGenesisTimeMs, true},
		{-1, false}, {MaxGenesisTimeMs + 1, false}, {math.MaxInt64, false},
	} {
		g := testGenesis(t, 1)
		g.TimeMs = tc.timeMs
		if err := g.Validate(); (err == nil) != tc.ok {
			t.Errorf("创世时间 %d：应当通过=%t，实际 %v", tc.timeMs, tc.ok, err)
		}
	}
}

func TestParseAmount(t *testing.T) {
	good := map[string]uint64{
		"0": 0, "1500000": 1_500_000, "1.5rwc": 1_500_000, "1.5 RWC": 1_500_000, " 2rwc ": 2_000_000,
		".5rwc": 500_000, "1.rwc": 1_000_000, "0.000001rwc": 1, "18446744073709551615": math.MaxUint64,
		"18446744073709.551615rwc": math.MaxUint64,
	}
	for in, want := range good {
		if got, err := ParseAmount(in); err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v，应当是 %d", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "rwc", ".rwc", " rwc", ". rwc", "-1", "+1", "1.5", "1e3", "1_000", "0x10", "abc", "1.0000001rwc", "1.-5rwc", "+1rwc", "1 2rwc",
		"18446744073709551616", "18446744073709.551616rwc", "18446744073710rwc", "99999999999999999999rwc",
	} {
		if got, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) 应当出错，实际得到 %d", in, got)
		}
	}
	// 写得出来的都读得回来。
	for _, v := range []uint64{0, 1, 999_999, 1_000_000, 1_500_000, 123_456_789_012, math.MaxUint64 - 1, math.MaxUint64} {
		s := FormatAmount(v)
		if got, err := ParseAmount(s); err != nil || got != v {
			t.Errorf("FormatAmount(%d) = %q，读回来是 %d, %v", v, s, got, err)
		}
	}
}
