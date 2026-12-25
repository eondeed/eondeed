package scan

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

func writeSimulationJSON(t *testing.T, name string, data any) {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSimulationEndpoints(t *testing.T) {
	issuer, trader, other := account(t, "warehouse"), account(t, "trader"), account(t, "other")
	e := newTestChain(t, "scan-simulation", issuer, trader, other)
	id := e.issue(issuer, trader.Address, 365)
	outside := e.issue(other, trader.Address, 365)
	incoming := e.pay(other, issuer.Address, 100)
	e.mine()
	transfer := e.transfer(trader, id, other.Address)
	e.mine()
	e.redeem(other, id)
	e.mine()

	x := NewIndex()
	f := &Follower{Src: e.client, Index: x}
	syncAll(t, f)
	chainID, genesis, _, _ := x.Chain()
	dir := t.TempDir()
	api := &API{Index: x, Follower: f, Src: e.client, SimulationDir: dir}
	web := httptest.NewServer(api.Handler())
	defer web.Close()
	base := web.URL + "/api/v1"
	assetPath := "/assets/" + id.String()
	fetch := func(path string) map[string]any {
		t.Helper()
		var result map[string]any
		if code := get(t, base, path, &result); code != http.StatusOK {
			t.Fatalf("%s: HTTP %d", path, code)
		}
		return result
	}
	// 未部署模拟器时，普通链的响应结构不变。写入新名单无需重启。
	if _, present := fetch(assetPath)["simulation"]; present {
		t.Fatal("没有名单时不应添加标签")
	}
	writeSimulationJSON(t, filepath.Join(dir, "accounts.json"), map[string]any{
		"chain_id": chainID, "genesis_hash": genesis,
		"issuers": []types.Address{issuer.Address}, "traders": []types.Address{trader.Address},
	})
	for path, want := range map[string]bool{
		"/accounts/" + issuer.Address.String(): true, "/accounts/" + trader.Address.String(): true,
		"/accounts/" + other.Address.String(): false,
		"/txs/" + transfer.String():           true, "/txs/" + incoming.String(): false,
		assetPath: true, "/assets/" + outside.String(): false,
	} {
		mark, present := fetch(path)["simulation"]
		if present != want || (present && mark != true) {
			t.Errorf("%s 模拟标记为 %v，应为 %t", path, mark, want)
		}
	}
	for _, path := range []string{"/txs", "/blocks/1"} {
		key := "items"
		if path == "/blocks/1" {
			key = "txs"
		}
		rows := fetch(path)[key].([]any)
		if len(rows) < 3 {
			t.Fatalf("%s 的交易不完整", path)
		}
		for _, v := range rows {
			row := v.(map[string]any)
			if (row["simulation"] == true) != (row["sender"] != other.Address.String()) {
				t.Errorf("%s 应只按发送方标记交易: %v", path, row)
			}
		}
	}
	for _, v := range fetch("/assets")["items"].([]any) {
		row := v.(map[string]any)
		if (row["simulation"] == true) != (row["id"] == id.String()) || row["simulation_summary"] != nil {
			t.Errorf("仓单列表应只按签发人标记，不带摘要: %v", row)
		}
	}
	a := fetch(assetPath)
	if a["simulation_summary"] != nil {
		t.Fatal("未导出摘要时应只保留模拟标签")
	}
	for i, v := range a["steps"].([]any) {
		if (v.(map[string]any)["simulation"] == true) != (i < 2) {
			t.Errorf("第 %d 步交易的模拟标记不对", i)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	summaryPath := filepath.Join(dir, "assets", id.String()+".json")
	writeSimulationJSON(t, summaryPath, map[string]any{
		"chain_id": chainID, "genesis_hash": genesis, "asset_id": id,
		"issuer": issuer.Address, "commitment": e.asset(id).Commitment,
		"source": "ai", "name": "模拟电解铜", "spec": "Cu-CATH-1", "quantity": "25.000", "unit": "t",
	})
	for _, path := range []string{assetPath, assetPath + "?height=1"} {
		summary, ok := fetch(path)["simulation_summary"].(map[string]any)
		if !ok || !maps.Equal(summary, map[string]any{
			"source": "ai", "name": "模拟电解铜", "spec": "Cu-CATH-1", "quantity": "25.000", "unit": "t",
		}) {
			t.Errorf("公开摘要内容不对: %v", summary)
		}
	}
	if total := fetch("/summary")["totals"].(map[string]any)["txs"]; total != float64(5) {
		t.Errorf("累计交易笔数被改动: %v", total)
	}
	if row, _ := x.Tx(transfer); row.Simulation {
		t.Fatal("模拟标签不应写入索引")
	}
	// 换链后地址可能相同，旧名单不能继续使用。
	x.Reset(chainID, codec.Sum("new-genesis"), types.DefaultParams(), nil)
	if _, present := fetch(assetPath)["simulation"]; present {
		t.Fatal("创世哈希改变后不应标记")
	}
}

func TestSimulationFileChecks(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	x := NewIndex()
	chainID, genesis := "sim-checks", codec.Sum("genesis")
	x.Reset(chainID, genesis, types.DefaultParams(), nil)
	api := &API{Index: x, SimulationDir: dir}
	a := rpc.Asset{Issuer: types.Address{0xab}, ID: codec.Sum("asset"), Commitment: codec.Sum("commitment")}
	accounts := filepath.Join(dir, "accounts.json")
	manifest := map[string]any{
		"chain_id": chainID, "genesis_hash": genesis, "issuers": []types.Address{a.Issuer}, "traders": []string{},
	}
	for key, value := range map[string]any{
		"chain_id": "wrong", "genesis_hash": codec.Sum("different"), "traders": []types.Address{a.Issuer},
		"issuers": []string{strings.ToUpper(a.Issuer.String())}, "unknown": true,
	} {
		m := maps.Clone(manifest)
		m[key] = value
		writeSimulationJSON(t, accounts, m)
		if api.simulation() != nil {
			t.Errorf("账户名单的 %s 无效，应忽略", key)
		}
	}
	writeSimulationJSON(t, accounts, manifest)
	s := api.simulation()
	if !s.isIssuer(a.Issuer) {
		t.Fatal("有效名单应当生效")
	}
	name := filepath.Join(dir, "assets", a.ID.String()+".json")
	record := map[string]any{
		"chain_id": chainID, "genesis_hash": genesis, "asset_id": a.ID, "issuer": a.Issuer, "commitment": a.Commitment,
		"source": "local", "name": strings.Repeat("铝", 120), "spec": "Al99.70", "quantity": "0.000001", "unit": "kg",
	}
	writeSimulationJSON(t, name, record)
	if got := s.summary(a); got == nil || got.Source != "local" {
		t.Fatal("本地模板摘要应当可以显示")
	}
	for key, values := range map[string][]any{
		"chain_id": {"wrong"}, "genesis_hash": {a.ID}, "asset_id": {genesis}, "commitment": {genesis},
		"issuer": {types.Address{2}}, "source": {"unknown"}, "unit": {"foo"}, "private": {"禁止回显"},
		"name": {strings.Repeat("铝", 121), "<script>", "换\n行", "\u202e隐藏"},
		"spec": {"", " 空白", nil}, "quantity": {1, "0", "-1", "0.0", "1e9", "0.0000001", "001", "1234567890123456"},
	} {
		for _, value := range values {
			m := maps.Clone(record)
			m[key] = value
			writeSimulationJSON(t, name, m)
			if s.summary(a) != nil {
				t.Errorf("摘要的 %s 为 %v 时应忽略", key, value)
			}
		}
	}
	b, _ := json.Marshal(record)
	for _, malformed := range []string{string(b) + "{}", `{"name":"重复",` + string(b[1:]), strings.Repeat(" ", 1<<15) + string(b)} {
		if err := os.WriteFile(name, []byte(malformed), 0o600); err != nil {
			t.Fatal(err)
		}
		if s.summary(a) != nil {
			t.Fatal("不接受重复、超长或格式有误的摘要")
		}
	}
	t.Run("不能读取目录外的文件", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "elsewhere.json")
		writeSimulationJSON(t, target, record)
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Skip(err)
		}
		if s.summary(a) != nil {
			t.Fatal("摘要文件不可是符号链接")
		}
	})
}
