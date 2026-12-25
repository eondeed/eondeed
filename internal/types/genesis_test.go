package types

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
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

// writeGenesisJSON 把创世配置存成文件，存之前让 edit 改动这份 JSON 的各个字段。
func writeGenesisJSON(t *testing.T, g *Genesis, edit func(doc map[string]json.RawMessage)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "genesis.json")
	if err := g.Save(path); err != nil {
		t.Fatal(err)
	}
	if edit == nil {
		return path
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// editParams 返回一个只改动 params 里各个键的 edit。
func editParams(t *testing.T, edit func(params map[string]json.RawMessage)) func(doc map[string]json.RawMessage) {
	return func(doc map[string]json.RawMessage) {
		t.Helper()
		var params map[string]json.RawMessage
		if err := json.Unmarshal(doc["params"], &params); err != nil {
			t.Fatal(err)
		}
		edit(params)
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		doc["params"] = raw
	}
}

// 创世文件里的协议参数要全部写明。漏掉的字段解码后是 0，而 0 是合法的取值
// （dual_sig_min_days 为 0 就是从不双签），所以漏写一项会让整条链悄悄按另一套
// 参数运行。读文件时就拒绝，并说出漏了哪几项；不替它补默认值。
func TestLoadGenesisRequiresEveryParam(t *testing.T) {
	g := testGenesis(t, 1)
	names := []string{"base_fee", "register_fee", "block_reward", "max_block_bytes", "max_tx_bytes", "block_interval_ms", "dual_sig_min_days"}
	if got := paramNames(); !reflect.DeepEqual(got, names) {
		t.Fatalf("协议参数的键名应为 %v，实际 %v", names, got)
	}

	// 写全的文件照常读回来，哈希不变。
	loaded, err := LoadGenesis(writeGenesisJSON(t, g, nil))
	if err != nil {
		t.Fatalf("写全的创世文件应当读得回来: %v", err)
	}
	if loaded.Params != g.Params || loaded.Hash() != g.Hash() {
		t.Fatal("创世文件存了再读，内容变了")
	}

	// 七个参数各漏一次：都被拒绝，报错里点出漏的那一个，不点别的。
	for _, name := range names {
		_, err := LoadGenesis(writeGenesisJSON(t, g, editParams(t, func(params map[string]json.RawMessage) { delete(params, name) })))
		if err == nil || !strings.Contains(err.Error(), "缺少 "+name+"：") {
			t.Errorf("漏掉 %s 应当被拒绝并点出它，实际 %v", name, err)
		}
	}
	// 漏了几项就列几项，按规定的顺序。这四项都漏掉时解出来全是 0，以前能通过校验：
	// 手续费和奖励没了，3650 天的仓单也从双签变成了单签。
	_, err = LoadGenesis(writeGenesisJSON(t, g, editParams(t, func(params map[string]json.RawMessage) {
		for _, name := range []string{"dual_sig_min_days", "base_fee", "block_reward", "register_fee"} {
			delete(params, name)
		}
	})))
	if err == nil || !strings.Contains(err.Error(), "缺少 base_fee、register_fee、block_reward、dual_sig_min_days：") {
		t.Errorf("漏掉四项应当全部列出，实际 %v", err)
	}
	// 整个 params 都没写或者写成 null，七项全算漏；某一项写成 null、键名大小写不对，那一项算漏。
	all := "缺少 " + strings.Join(names, "、") + "："
	for _, tc := range []struct {
		what string
		edit func(doc map[string]json.RawMessage)
		want string
	}{
		{"没有 params", func(doc map[string]json.RawMessage) { delete(doc, "params") }, all},
		{"params 是 null", func(doc map[string]json.RawMessage) { doc["params"] = json.RawMessage("null") }, all},
		{"params 是空的", func(doc map[string]json.RawMessage) { doc["params"] = json.RawMessage("{}") }, all},
		{"base_fee 是 null", editParams(t, func(params map[string]json.RawMessage) { params["base_fee"] = json.RawMessage("null") }), "缺少 base_fee："},
		{"键名大小写不对", editParams(t, func(params map[string]json.RawMessage) {
			params["Base_Fee"] = params["base_fee"]
			delete(params, "base_fee")
		}), "缺少 base_fee："},
	} {
		if _, err := LoadGenesis(writeGenesisJSON(t, g, tc.edit)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：报错里应当有“%s”，实际 %v", tc.what, tc.want, err)
		}
	}

	// 明明白白写 0 的照常接受：不双签的链，创世文件里 dual_sig_min_days 就是 0。
	loaded, err = LoadGenesis(writeGenesisJSON(t, g, editParams(t, func(params map[string]json.RawMessage) {
		for _, name := range []string{"base_fee", "register_fee", "block_reward", "dual_sig_min_days"} {
			params[name] = json.RawMessage("0")
		}
	})))
	if err != nil {
		t.Fatalf("写明为 0 的参数应当接受: %v", err)
	}
	if p := loaded.Params; p.BaseFee != 0 || p.RegisterFee != 0 || p.BlockReward != 0 || p.DualSigMinDays != 0 {
		t.Fatalf("写明为 0 的参数读回来不是 0: %+v", p)
	}
	if p := loaded.Params; p.MaxBlockBytes != g.Params.MaxBlockBytes || p.MaxTxBytes != g.Params.MaxTxBytes || p.BlockIntervalMs != g.Params.BlockIntervalMs {
		t.Fatalf("没有动的参数变了: %+v", p)
	}

	// 多余的键照旧拒绝，写全了也一样。
	_, err = LoadGenesis(writeGenesisJSON(t, g, editParams(t, func(params map[string]json.RawMessage) { params["block_gas_limit"] = json.RawMessage("1") })))
	if err == nil || !strings.Contains(err.Error(), "格式错误") {
		t.Errorf("params 里多余的键应当被拒绝，实际 %v", err)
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
