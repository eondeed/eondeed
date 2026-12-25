package scan

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/cors"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// Node 是“节点”页上展示的一个节点。
type Node struct {
	// Name 是展示用的名字，URL 是它的 JSON-RPC 地址。
	Name string
	URL  string
	Src  Source
}

// API 是浏览器的 HTTP 接口。索引里有的从索引取；账户余额、仓单当前记录、
// 状态证明这类实时数据转去问节点。
type API struct {
	Index    *Index
	Follower *Follower
	Hub      *Hub
	// Src 是建索引用的那个节点。
	Src Source
	// Nodes 是“节点”页要查看的全部节点。
	Nodes []Node
	// CORSOrigins 是允许跨域访问接口的来源，见 cors.Parse。
	CORSOrigins []string
	// StaticDir 不为空时，接口之外的路径从这个目录取前端页面。
	StaticDir string
	// SimulationDir 是模拟器导出的公开目录。为空时不读取任何模拟数据。
	SimulationDir string
}

// Handler 返回完整的 HTTP 处理器。
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/summary", a.summary)
	mux.HandleFunc("GET /api/v1/blocks", a.blocks)
	mux.HandleFunc("GET /api/v1/blocks/{ref}", a.block)
	mux.HandleFunc("GET /api/v1/txs", a.txs)
	mux.HandleFunc("GET /api/v1/txs/{id}", a.tx)
	mux.HandleFunc("GET /api/v1/accounts/{addr}", a.account)
	mux.HandleFunc("GET /api/v1/accounts/{addr}/proof", a.accountProof)
	mux.HandleFunc("GET /api/v1/assets", a.assets)
	mux.HandleFunc("GET /api/v1/assets/{id}", a.asset)
	mux.HandleFunc("GET /api/v1/assets/{id}/proof", a.assetProof)
	mux.HandleFunc("GET /api/v1/validators", a.validators)
	mux.HandleFunc("GET /api/v1/nodes", a.nodes)
	mux.HandleFunc("GET /api/v1/params", a.params)
	mux.HandleFunc("GET /api/v1/search", a.search)
	mux.HandleFunc("GET /api/v1/stats/series", a.series)
	mux.HandleFunc("GET /api/v1/stream", a.stream)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "没有这个接口")
	})
	if a.StaticDir != "" {
		mux.Handle("/", spa(a.StaticDir))
	}
	return cors.Allow(a.CORSOrigins, "GET", mux)
}

// spa 提供前端的静态文件。找不到的路径一律返回 index.html，由前端路由处理。
func spa(dir string) http.Handler {
	root := http.Dir(dir)
	files := http.FileServer(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, err := root.Open(path.Clean(r.URL.Path)); err == nil {
			st, err := f.Stat()
			f.Close()
			if err == nil && !st.IsDir() {
				files.ServeHTTP(w, r)
				return
			}
		}
		index := filepath.Join(dir, "index.html")
		if _, err := os.Stat(index); err != nil {
			http.Error(w, "前端页面还没有构建", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, index)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]apiError{"error": {code, msg}})
}

// nodeErr 把问节点时出的错转成 HTTP 响应。
func nodeErr(w http.ResponseWriter, err error) {
	var re *rpc.Error
	switch {
	case errors.As(err, &re) && re.Code == rpc.CodeNotFound:
		writeErr(w, http.StatusNotFound, "not_found", "未找到")
	case errors.As(err, &re):
		writeErr(w, http.StatusBadGateway, "node_error", re.Message)
	default:
		writeErr(w, http.StatusBadGateway, "node_unreachable", "无法连接节点")
	}
}

func isNotFound(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == rpc.CodeNotFound
}

func pageOf(r *http.Request) (Page, error) {
	p := Page{Before: -1}
	q := r.URL.Query()
	if s := q.Get("before"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return p, errors.New("before 必须是非负整数")
		}
		p.Before = n
	}
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return p, errors.New("limit 必须是正整数")
		}
		p.Limit = n
	}
	return p, nil
}

func heightOf(r *http.Request) (*uint64, error) {
	s := r.URL.Query().Get("height")
	if s == "" {
		return nil, nil
	}
	h, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil, errors.New("height 必须是非负整数")
	}
	return &h, nil
}

func addrParam(s string) (*types.Address, error) {
	if s == "" {
		return nil, nil
	}
	a, err := types.ParseAddress(s)
	if err != nil {
		return nil, errors.New("地址无效")
	}
	return &a, nil
}

func badRequest(w http.ResponseWriter, err error) {
	writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
}

// ---------------------------------------------------------------------------

// Summary 是首页需要的全部数字。
type Summary struct {
	ChainID     string     `json:"chain_id"`
	GenesisHash codec.Hash `json:"genesis_hash"`
	// Epoch 每次索引被清空加一。
	Epoch uint64 `json:"epoch"`
	// Height 是节点的链头高度，Indexed 是索引到的高度。
	Height    uint64 `json:"height"`
	Indexed   uint64 `json:"indexed"`
	SyncError string `json:"sync_error,omitempty"`

	BlockID      codec.Hash `json:"block_id"`
	StateRoot    codec.Hash `json:"state_root"`
	TimeMs       int64      `json:"time_ms"`
	MempoolTxs   int        `json:"mempool_txs"`
	MempoolBytes int        `json:"mempool_bytes"`
	Validators   int        `json:"validators"`
	Peers        int        `json:"peers"`

	// AvgIntervalMs 和 TPS 按最近 30 个区块计算。
	AvgIntervalMs float64      `json:"avg_interval_ms"`
	TPS           float64      `json:"tps"`
	Params        types.Params `json:"params"`
	Totals        Totals       `json:"totals"`
}

func (a *API) summary(w http.ResponseWriter, r *http.Request) {
	st, syncErr := a.Follower.Status()
	chainID, genesis, epoch, _ := a.Index.Chain()
	params, _ := a.Index.Params()
	out := Summary{
		ChainID: chainID, GenesisHash: genesis, Epoch: epoch,
		Height: st.Height, Indexed: a.Index.Height(),
		BlockID: st.BlockID, StateRoot: st.StateRoot, TimeMs: st.TimeMs,
		MempoolTxs: st.MempoolTxs, MempoolBytes: st.MempoolBytes,
		Validators: st.Validators, Peers: st.Peers,
		Params: params, Totals: a.Index.Totals(),
	}
	if syncErr != nil {
		out.SyncError = syncErr.Error()
	}
	if recent := a.Index.Recent(31); len(recent) >= 2 {
		span := recent[len(recent)-1].TimeMs - recent[0].TimeMs
		txs := 0
		for _, b := range recent[1:] {
			txs += b.TxCount
		}
		if span > 0 {
			out.AvgIntervalMs = float64(span) / float64(len(recent)-1)
			out.TPS = float64(txs) * 1000 / float64(span)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) blocks(w http.ResponseWriter, r *http.Request) {
	p, err := pageOf(r)
	if err != nil {
		badRequest(w, err)
		return
	}
	rows, next := a.Index.Blocks(p)
	out := map[string]any{"items": rows, "indexed": a.Index.Height()}
	if next > 0 {
		out["next_before"] = next
	}
	writeJSON(w, http.StatusOK, out)
}

// BlockDetail 是区块详情：节点给出的区块，加上索引里的统计和交易摘要。
type BlockDetail struct {
	rpc.Block
	// Indexed 为 false 表示索引还没有同步到这个高度，下面几项为空。
	Indexed    bool              `json:"indexed"`
	IntervalMs int64             `json:"interval_ms"`
	SingleTxs  int               `json:"single_txs"`
	DualTxs    int               `json:"dual_txs"`
	SigBytes   map[string]uint64 `json:"sig_bytes"`
	Txs        []TxRow           `json:"txs"`
}

func (a *API) block(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	var p rpc.BlockParam
	if h, err := strconv.ParseUint(ref, 10, 64); err == nil {
		p.Height = &h
	} else if id, err := codec.ParseHash(ref); err == nil {
		p.ID = &id
	} else {
		badRequest(w, errors.New("要么给高度，要么给区块 ID"))
		return
	}
	var out BlockDetail
	if err := a.Src.Call(rpc.MethodBlock, p, &out.Block); err != nil {
		nodeErr(w, err)
		return
	}
	// 索引里的行必须是同一个区块：链被重置后同一高度可能是另一块。
	if row, ok := a.Index.Block(out.Header.Height); ok && row.ID == out.ID {
		out.Indexed = true
		out.IntervalMs, out.SingleTxs, out.DualTxs, out.SigBytes = row.IntervalMs, row.SingleTxs, row.DualTxs, row.SigBytes
		out.Txs = a.Index.BlockTxs(row.Height)
		a.simulation().markTxs(out.Txs)
	}
	if out.Txs == nil {
		out.Txs = []TxRow{}
	}
	if out.SigBytes == nil {
		out.SigBytes = map[string]uint64{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) txs(w http.ResponseWriter, r *http.Request) {
	p, err := pageOf(r)
	if err != nil {
		badRequest(w, err)
		return
	}
	q := r.URL.Query()
	f := TxFilter{Type: strings.ToUpper(q.Get("type"))}
	if f.Addr, err = addrParam(q.Get("addr")); err != nil {
		badRequest(w, err)
		return
	}
	rows, next := a.Index.Txs(f, p)
	a.simulation().markTxs(rows)
	out := map[string]any{"items": rows}
	if next >= 0 {
		out["next_before"] = next
	}
	writeJSON(w, http.StatusOK, out)
}

// TxDetail 是交易详情。它就是节点 tx_get 的结果，只是金额换成了字符串，
// 并补上所在区块的时间。
type TxDetail struct {
	rpc.Tx
	Simulation bool            `json:"simulation,omitempty"`
	Fee        U64             `json:"fee"`
	Payload    json.RawMessage `json:"payload"`
	// TimeMs 是所在区块的时间，交易还没确认或索引还没同步到时为 0。
	TimeMs int64 `json:"time_ms"`
}

func (a *API) tx(w http.ResponseWriter, r *http.Request) {
	id, err := codec.ParseHash(r.PathValue("id"))
	if err != nil {
		badRequest(w, errors.New("交易 ID 无效"))
		return
	}
	var out TxDetail
	if err := a.Src.Call(rpc.MethodTx, rpc.TxParam{TxID: id, Raw: r.URL.Query().Get("raw") == "1"}, &out); err != nil {
		nodeErr(w, err)
		return
	}
	if out.Type == types.TxPay.String() {
		var pay rpc.PayView
		if err := json.Unmarshal(out.Payload, &pay); err != nil {
			writeErr(w, http.StatusBadGateway, "node_error", "节点返回的载荷无法解析")
			return
		}
		out.Payload, _ = json.Marshal(struct {
			To     types.Address `json:"to"`
			Amount U64           `json:"amount"`
		}{pay.To, U64(pay.Amount)})
	}
	if row, ok := a.Index.Tx(id); ok {
		out.TimeMs = row.TimeMs
	}
	out.Simulation = a.simulation().isAccount(out.Sender)
	writeJSON(w, http.StatusOK, out)
}

// KeySizes 是账户三把公钥的字节数。
type KeySizes struct {
	MLDSA  int `json:"mldsa44"`
	SLHDSA int `json:"slhdsa_sha2_128s"`
	KEM    int `json:"mlkem768"`
}

// AccountDetail 是地址页需要的全部信息。
type AccountDetail struct {
	Simulation   bool          `json:"simulation,omitempty"`
	Address      types.Address `json:"address"`
	Height       uint64        `json:"height"`
	Nonce        uint64        `json:"nonce"`
	PendingNonce uint64        `json:"pending_nonce"`
	Balance      U64           `json:"balance"`
	Registered   bool          `json:"registered"`
	// Keys 在账户未登记时为 null。
	Keys *KeySizes `json:"keys"`
	// 以下来自索引。Indexed 为 false 表示索引还没有同步到 Height，或者节点已经换了一条
	// 链：这时后面三个数与 Height、余额不是同一个时刻的，只能当作“至少有这么多”，
	// 甚至是旧链上的，前端应当说明还在同步。
	Indexed bool `json:"indexed"`
	TxCount int  `json:"tx_count"`
	Held    int  `json:"held"`
	Issued  int  `json:"issued"`
	// ValidatorPower 在这个地址是验证者的操作账户时给出。
	ValidatorPower *uint64 `json:"validator_power,omitempty"`
}

// sameBlock 报告索引在 height 上的区块 id 是不是节点现在那条链上的。
//
// 两边只比高度是不够的：同一份创世上的链被从头重放之后，同一个高度上可以是另一个
// 区块，前面的内容也可以全不一样。区块里有前一块的哈希，这一块相同，它和它之前的
// 就全都相同。问不到节点时按不是处理。
func (a *API) sameBlock(height uint64, id codec.Hash) bool {
	if height == 0 {
		return true // 还没有区块，两边都是空的。
	}
	if id.IsZero() {
		return false
	}
	var b rpc.Block
	err := a.Src.Call(rpc.MethodBlock, rpc.BlockParam{Height: &height}, &b)
	return err == nil && b.ID == id
}

func (a *API) account(w http.ResponseWriter, r *http.Request) {
	addr, err := types.ParseAddress(r.PathValue("addr"))
	if err != nil {
		badRequest(w, errors.New("地址无效"))
		return
	}
	var acc rpc.Account
	if err := a.Src.Call(rpc.MethodAccount, rpc.AddressParam{Address: addr}, &acc); err != nil {
		nodeErr(w, err)
		return
	}
	out := AccountDetail{
		Simulation: a.simulation().isAccount(addr),
		Address:    addr, Height: acc.Height, Nonce: acc.Nonce, PendingNonce: acc.PendingNonce,
		Balance: U64(acc.Balance), Registered: acc.Registered,
	}
	// 余额和序号是节点在 acc.Height 上读到的，索引里的三个数也算到这个高度：
	// 索引慢了就先补上，快了就只算到这里。否则同一个高度会先后给出两种答案。
	// 补不上的，和节点在这个高度上不是同一个区块的，用 Indexed 说明。
	a.Follower.CatchUp(acc.Height)
	var block codec.Hash
	out.TxCount, out.Held, out.Issued, block = a.Index.AccountAt(addr, acc.Height)
	out.Indexed = a.sameBlock(acc.Height, block)
	if acc.Registered {
		var keys types.AccountKeys
		err := a.Src.Call(rpc.MethodAccountKeys, rpc.AddressParam{Address: addr}, &keys)
		switch {
		case err == nil:
			out.Keys = &KeySizes{len(keys.MLDSAPub), len(keys.SLHDSAPub), len(keys.KEMPub)}
		case !isNotFound(err):
			nodeErr(w, err)
			return
		}
	}
	_, vals := a.Index.Params()
	for _, v := range vals {
		if v.Operator == addr {
			p := v.Power
			out.ValidatorPower = &p
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) proof(w http.ResponseWriter, r *http.Request, p rpc.StateProofParam) {
	var err error
	if p.Height, err = heightOf(r); err != nil {
		badRequest(w, err)
		return
	}
	var out rpc.StateProof
	if err := a.Src.Call(rpc.MethodStateProof, p, &out); err != nil {
		nodeErr(w, err)
		return
	}
	// 证明先自己验一遍再交出去，前端只负责展示。
	res := map[string]any{"proof": out, "exists": len(out.Value) > 0, "verified": out.Verify() == nil}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) accountProof(w http.ResponseWriter, r *http.Request) {
	addr, err := types.ParseAddress(r.PathValue("addr"))
	if err != nil {
		badRequest(w, errors.New("地址无效"))
		return
	}
	a.proof(w, r, rpc.StateProofParam{Address: &addr})
}

func (a *API) assetProof(w http.ResponseWriter, r *http.Request) {
	id, err := codec.ParseHash(r.PathValue("id"))
	if err != nil {
		badRequest(w, errors.New("资产 ID 无效"))
		return
	}
	a.proof(w, r, rpc.StateProofParam{AssetID: &id})
}

func (a *API) assets(w http.ResponseWriter, r *http.Request) {
	p, err := pageOf(r)
	if err != nil {
		badRequest(w, err)
		return
	}
	q := r.URL.Query()
	f := AssetFilter{Status: q.Get("status"), Tier: q.Get("tier")}
	if f.Issuer, err = addrParam(q.Get("issuer")); err != nil {
		badRequest(w, err)
		return
	}
	if f.Holder, err = addrParam(q.Get("holder")); err != nil {
		badRequest(w, err)
		return
	}
	rows, next, total := a.Index.Assets(f, p)
	sim := a.simulation()
	for i := range rows {
		rows[i].Simulation = sim.isIssuer(rows[i].Issuer)
	}
	out := map[string]any{"items": rows, "total": total}
	if next >= 0 {
		out["next_before"] = next
	}
	writeJSON(w, http.StatusOK, out)
}

// AssetDetail 是仓单详情：节点给出的链上记录，加上索引里的流转路线。
// 路线和 Updated 两项只算到节点读这份记录的高度（Height）为止。
type AssetDetail struct {
	rpc.Asset
	Simulation        bool               `json:"simulation,omitempty"`
	SimulationSummary *SimulationSummary `json:"simulation_summary,omitempty"`
	// Indexed 为 false 表示索引还没有同步到这张仓单的这个版本，Steps 为空。
	Indexed       bool        `json:"indexed"`
	IssuedHeight  uint64      `json:"issued_height"`
	IssuedTimeMs  int64       `json:"issued_time_ms"`
	UpdatedHeight uint64      `json:"updated_height"`
	UpdatedTimeMs int64       `json:"updated_time_ms"`
	Steps         []AssetStep `json:"steps"`
}

func (a *API) asset(w http.ResponseWriter, r *http.Request) {
	id, err := codec.ParseHash(r.PathValue("id"))
	if err != nil {
		badRequest(w, errors.New("资产 ID 无效"))
		return
	}
	p := rpc.AssetParam{ID: id}
	if p.Height, err = heightOf(r); err != nil {
		badRequest(w, err)
		return
	}
	var out AssetDetail
	if err := a.Src.Call(rpc.MethodAsset, p, &out.Asset); err != nil {
		nodeErr(w, err)
		return
	}
	out.Steps = []AssetStep{}
	// 节点的记录是 out.Height 上的，路线也只取到这个高度：回看历史高度时不会带出之后
	// 的转让和核销。
	//
	// 路线走到头必须正好是节点给的这个样子，而且最后一步所在的区块就是节点那条链上的，
	// 才是同一张仓单在同一时刻的两面。对不上有两种情况：索引还没跟到这个版本；或者
	// 节点已经换了一条链，索引里是旧链上同一个 ID 的仓单，它可以有同样的发行人、资料
	// 和版本，经手的人却不同。两种都不能拼在一起给出去，按索引里还没有处理。
	if row, block, ok := a.Index.AssetAt(id, out.Height); ok && row.Version == out.Version &&
		row.Holder == out.Holder && row.Status == out.Status &&
		row.Issuer == out.Issuer && row.Commitment == out.Commitment &&
		a.sameBlock(row.UpdatedHeight, block) {
		out.Indexed = true
		out.IssuedHeight, out.IssuedTimeMs = row.IssuedHeight, row.IssuedTimeMs
		out.UpdatedHeight, out.UpdatedTimeMs = row.UpdatedHeight, row.UpdatedTimeMs
		out.Steps = row.Steps
	}
	sim := a.simulation()
	for i := range out.Steps {
		out.Steps[i].Simulation = sim.isAccount(out.Steps[i].From)
	}
	if out.ID == id && sim.isIssuer(out.Issuer) {
		out.Simulation = true
		out.SimulationSummary = sim.summary(out.Asset)
	}
	writeJSON(w, http.StatusOK, out)
}

// ValidatorRow 是验证者页的一行。
type ValidatorRow struct {
	Operator types.Address `json:"operator"`
	// ConsensusKeyBytes 是共识公钥的字节数。
	ConsensusKeyBytes int    `json:"consensus_key_bytes"`
	Power             uint64 `json:"power"`
	Proposed          uint64 `json:"proposed"`
	Signed            uint64 `json:"signed"`
}

func (a *API) validators(w http.ResponseWriter, r *http.Request) {
	_, vals := a.Index.Params()
	stats, blocks := a.Index.ValidatorStats()
	rows := make([]ValidatorRow, 0, len(vals))
	var total uint64
	for _, v := range vals {
		s := stats[v.Operator]
		rows = append(rows, ValidatorRow{v.Operator, len(v.ConsensusPub), v.Power, s.Proposed, s.Signed})
		total += v.Power
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "total_power": total, "blocks": blocks})
}

// NodeInfo 是一个节点此刻的状态。哪一项取不到，哪一项就是 null。
type NodeInfo struct {
	Name      string              `json:"name"`
	URL       string              `json:"url"`
	OK        bool                `json:"ok"`
	Error     string              `json:"error,omitempty"`
	LatencyMs int64               `json:"latency_ms"`
	Status    *rpc.Status         `json:"status"`
	Consensus *rpc.ConsensusState `json:"consensus"`
	Net       *rpc.NetInfo        `json:"net"`
	Metrics   *rpc.NodeMetrics    `json:"metrics"`
}

// nodeTimeout 是查看一个节点状态最多等的时间。
const nodeTimeout = 3 * time.Second

func (a *API) nodes(w http.ResponseWriter, r *http.Request) {
	out := make([]NodeInfo, len(a.Nodes))
	var wg sync.WaitGroup
	for i, n := range a.Nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = probe(n)
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// probe 取一个节点的状态。节点不响应时不一直等下去。
func probe(n Node) NodeInfo {
	done := make(chan NodeInfo, 1)
	go func() {
		info := NodeInfo{Name: n.Name, URL: n.URL}
		start := time.Now()
		var st rpc.Status
		if err := n.Src.Call(rpc.MethodStatus, nil, &st); err != nil {
			info.Error = err.Error()
			done <- info
			return
		}
		info.LatencyMs = time.Since(start).Milliseconds()
		info.OK, info.Status = true, &st
		var cs rpc.ConsensusState
		if n.Src.Call(rpc.MethodConsensus, nil, &cs) == nil {
			info.Consensus = &cs
		}
		var net rpc.NetInfo
		if n.Src.Call(rpc.MethodNetInfo, nil, &net) == nil {
			info.Net = &net
		}
		var m rpc.NodeMetrics
		if n.Src.Call(rpc.MethodMetrics, nil, &m) == nil {
			info.Metrics = &m
		}
		done <- info
	}()
	select {
	case info := <-done:
		return info
	case <-time.After(nodeTimeout):
		return NodeInfo{Name: n.Name, URL: n.URL, Error: fmt.Sprintf("%s 内没有响应", nodeTimeout)}
	}
}

func (a *API) params(w http.ResponseWriter, r *http.Request) {
	chainID, genesis, _, ok := a.Index.Chain()
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "not_synced", "还没有连上节点")
		return
	}
	params, vals := a.Index.Params()
	writeJSON(w, http.StatusOK, map[string]any{
		"chain_id": chainID, "genesis_hash": genesis, "params": params, "validators": vals,
	})
}

// SearchResult 是搜索的结果。Kind 为空表示没有唯一的结果，这时看 Matches。
type SearchResult struct {
	Kind    string  `json:"kind"`
	Ref     string  `json:"ref"`
	Matches []Match `json:"matches"`
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return s != ""
}

func (a *API) search(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	out := SearchResult{Matches: []Match{}}
	defer func() { writeJSON(w, http.StatusOK, out) }()

	// 纯数字先当高度。很短的数字同时也是合法的十六进制前缀，高度优先。
	if h, err := strconv.ParseUint(q, 10, 64); err == nil {
		st, _ := a.Follower.Status()
		if h >= 1 && (h <= st.Height || h <= a.Index.Height()) {
			out.Kind, out.Ref = "block", q
			return
		}
	}
	if !isHex(q) {
		return
	}
	if len(q) == 2*codec.HashSize {
		id, _ := codec.ParseHash(q)
		if _, ok := a.Index.Tx(id); ok {
			out.Kind, out.Ref = "tx", q
			return
		}
		if h, ok := a.Index.BlockHeight(id); ok {
			out.Kind, out.Ref = "block", strconv.FormatUint(h, 10)
			return
		}
		if _, ok := a.Index.Asset(id); ok {
			out.Kind, out.Ref = "asset", q
			return
		}
		// 索引里没有的再问一下节点：交易可能还在交易池里；刚上链的交易、区块和
		// 仓单，索引要过一会儿才有。地址和它们一样长，不问的话就会被当成空账户。
		var tx rpc.Tx
		if a.Src.Call(rpc.MethodTx, rpc.TxParam{TxID: id}, &tx) == nil {
			out.Kind, out.Ref = "tx", q
			return
		}
		var blk rpc.Block
		if a.Src.Call(rpc.MethodBlock, rpc.BlockParam{ID: &id}, &blk) == nil {
			out.Kind, out.Ref = "block", strconv.FormatUint(blk.Header.Height, 10)
			return
		}
		var asset rpc.Asset
		if a.Src.Call(rpc.MethodAsset, rpc.AssetParam{ID: id}, &asset) == nil {
			out.Kind, out.Ref = "asset", q
			return
		}
		// 其余的完整哈希都当地址：任何地址都查得到，没用过的显示为空账户。
		out.Kind, out.Ref = "address", q
		return
	}
	if len(q) < 4 {
		return
	}
	out.Matches = append(out.Matches, a.Index.PrefixSearch(q, 5)...)
	if len(out.Matches) == 1 {
		out.Kind, out.Ref = out.Matches[0].Kind, out.Matches[0].Ref
	}
}

func (a *API) series(w http.ResponseWriter, r *http.Request) {
	n := 120
	if s := r.URL.Query().Get("limit"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v <= 0 {
			badRequest(w, errors.New("limit 必须是正整数"))
			return
		}
		n = min(v, 1000)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": a.Index.Recent(n)})
}

// stream 是 SSE 推送：每索引一个新区块发一条 block，索引被清空时发一条 reset。
func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "no_stream", "连接不支持推送")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(name string, data any) bool {
		raw, err := json.Marshal(data)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, raw); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	events, cancel := a.Hub.Subscribe()
	defer cancel()
	_, _, epoch, _ := a.Index.Chain()
	if !send("hello", map[string]any{"epoch": epoch, "indexed": a.Index.Height()}) {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e := <-events:
			if !send(e.Name, e.Data) {
				return
			}
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}
