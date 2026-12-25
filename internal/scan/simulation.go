package scan

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// SimulationSummary 是公开的链下示例。资料承诺对应整份仓单，用摘要本身无法验证。
type SimulationSummary struct {
	Source   string `json:"source"`
	Name     string `json:"name"`
	Spec     string `json:"spec"`
	Quantity string `json:"quantity"`
	Unit     string `json:"unit"`
}

type simulationAccounts struct {
	dir, chainID, genesis string
	// 名单内的地址才是模拟账户。值为 true 表示该账户是专用签发人。
	accounts map[types.Address]bool
}

// 每个请求只读一次小名单。只标记返回给前端的副本，更新名单无需重建索引。
func (a *API) simulation() *simulationAccounts {
	if a.SimulationDir == "" {
		return nil
	}
	chainID, genesis, _, ok := a.Index.Chain()
	if !ok || chainID == "" || genesis.IsZero() {
		return nil
	}
	if a.Follower != nil {
		st, _ := a.Follower.Status()
		if st.ChainID != chainID || st.GenesisHash != genesis {
			return nil
		}
	}
	s := &simulationAccounts{dir: a.SimulationDir, accounts: make(map[types.Address]bool)}
	var issuers, traders []string
	if !readSimulationFile(s.dir, "accounts.json", map[string]any{
		"chain_id": &s.chainID, "genesis_hash": &s.genesis, "issuers": &issuers, "traders": &traders,
	}) || s.chainID != chainID || s.genesis != genesis.String() || issuers == nil || traders == nil {
		return nil
	}
	for group, addresses := range [][]string{issuers, traders} {
		for _, raw := range addresses {
			addr, err := types.ParseAddress(raw)
			_, duplicate := s.accounts[addr]
			if err != nil || addr.IsZero() || raw != addr.String() || duplicate {
				return nil
			}
			s.accounts[addr] = group == 0
		}
	}
	return s
}

func (s *simulationAccounts) isAccount(addr types.Address) bool {
	if s == nil {
		return false
	}
	_, ok := s.accounts[addr]
	return ok
}

func (s *simulationAccounts) isIssuer(addr types.Address) bool {
	return s != nil && s.accounts[addr]
}

func (s *simulationAccounts) markTxs(rows []TxRow) {
	for i := range rows {
		rows[i].Simulation = s.isAccount(rows[i].Sender)
	}
}

// 文件名取自解析过的完整资产 ID。摘要不匹配时只保留账户名单给出的标签。
func (s *simulationAccounts) summary(asset rpc.Asset) *SimulationSummary {
	var chainID, genesis, issuer, id, commitment string
	var out SimulationSummary
	if !readSimulationFile(s.dir, "assets/"+asset.ID.String()+".json", map[string]any{
		"chain_id": &chainID, "genesis_hash": &genesis, "issuer": &issuer, "asset_id": &id, "commitment": &commitment,
		"source": &out.Source, "name": &out.Name, "spec": &out.Spec, "quantity": &out.Quantity, "unit": &out.Unit,
	}) || chainID != s.chainID || genesis != s.genesis || issuer != asset.Issuer.String() ||
		id != asset.ID.String() || commitment != asset.Commitment.String() || !out.valid() {
		return nil
	}
	return &out
}

var quantityPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,6})?$`)

func (s SimulationSummary) valid() bool {
	if s.Source != "ai" && s.Source != "local" {
		return false
	}
	switch s.Unit {
	case "t", "kg", "piece", "box", "bag", "drum", "roll", "pallet", "m3", "l":
	default:
		return false
	}
	for _, v := range []string{s.Name, s.Spec} {
		if v == "" || strings.TrimSpace(v) != v || utf8.RuneCountInString(v) > 120 ||
			strings.ContainsAny(v, "<>\u2028\u2029\ufffd") || strings.ContainsFunc(v, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) {
			return false
		}
	}
	return quantityPattern.MatchString(s.Quantity) && strings.Trim(s.Quantity, "0.") != ""
}

// 只允许公开目录内的普通小文件。精确匹配字段名，每个字段必须且只能出现一次。
// 不把原始 JSON 或解析错误传给前端。
func readSimulationFile(dir, name string, fields map[string]any) bool {
	const maxBytes = 16 << 10
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return false
	}
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(b) > maxBytes || !utf8.Valid(b) || !json.Valid(b) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	return len(fields) == 0
}
