package rpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"eondeed/internal/chain"
	"eondeed/internal/codec"
	"eondeed/internal/mempool"
	"eondeed/internal/state"
	"eondeed/internal/types"
)

// maxBodyBytes 是单个请求体的上限。最大的交易 16 KiB，十六进制后 32 KiB。
const maxBodyBytes = 128 << 10

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Server 把链的查询和交易提交暴露为 JSON-RPC。
type Server struct {
	c       *chain.Chain
	backend Backend
	lim     *limiter
	log     *slog.Logger
}

// SetBackend 接上节点的共识和网络信息。不设置时相关方法返回空结果，
// 提交的交易也只进本节点的交易池。
func (s *Server) SetBackend(b Backend) { s.backend = b }

// NewServer 创建服务。ratePerSec 是每个来源地址每秒允许的请求数，
// 0 表示不限。
func NewServer(c *chain.Chain, ratePerSec int, log *slog.Logger) *Server {
	s := &Server{c: c, log: log}
	if ratePerSec > 0 {
		s.lim = newLimiter(float64(ratePerSec), float64(2*ratePerSec))
	}
	return s
}

// ServeHTTP 实现 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只接受 POST", http.StatusMethodNotAllowed)
		return
	}
	if s.lim != nil {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if !s.lim.allow(host) {
			writeJSON(w, http.StatusTooManyRequests, response{JSONRPC: "2.0", Error: &Error{Code: CodeRateLimited, Message: "请求过于频繁"}})
			return
		}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, response{JSONRPC: "2.0", Error: &Error{Code: CodeInvalidRequest, Message: "请求体过大或读取失败"}})
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusOK, response{JSONRPC: "2.0", Error: &Error{Code: CodeParse, Message: "JSON 无法解析"}})
		return
	}
	resp := response{JSONRPC: "2.0", ID: req.ID}
	if req.JSONRPC != "2.0" || req.Method == "" {
		resp.Error = &Error{Code: CodeInvalidRequest, Message: "不是有效的 JSON-RPC 2.0 请求"}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	result, rpcErr := s.dispatch(req.Method, req.Params)
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		resp.Result = result
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeParams 严格解析参数：未知字段会被拒绝。
func decodeParams(raw json.RawMessage, v any) *Error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &Error{Code: CodeInvalidParams, Message: "缺少参数"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &Error{Code: CodeInvalidParams, Message: "参数无效: " + err.Error()}
	}
	return nil
}

// droppedKind 把交易池的移出种类换成接口里的写法。
func droppedKind(k mempool.DropKind) string {
	switch k {
	case mempool.DropFailed:
		return DroppedFailed
	case mempool.DropReplaced:
		return DroppedReplaced
	case mempool.DropObsolete:
		return DroppedObsolete
	default:
		return DroppedEvicted
	}
}

func (s *Server) internal(err error) *Error {
	var dropped *chain.DroppedError
	if errors.As(err, &dropped) {
		return &Error{Code: CodeNotFound, Message: dropped.Error(),
			Data: &ErrorData{Dropped: dropped.Reason, Kind: droppedKind(dropped.Kind), Final: dropped.Final}}
	}
	if errors.Is(err, chain.ErrNotFound) {
		return &Error{Code: CodeNotFound, Message: "未找到"}
	}
	if s.log != nil {
		s.log.Error("RPC 内部错误", "err", err)
	}
	return &Error{Code: CodeInternal, Message: "内部错误"}
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *Error) {
	switch method {
	case MethodStatus:
		return s.status(), nil
	case MethodParams:
		g := s.c.Genesis()
		return ChainParams{ChainID: g.ChainID, GenesisHash: s.c.GenesisHash(), Params: g.Params, Validators: g.Validators}, nil
	case MethodAccount:
		var p AddressParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.account(p.Address)
	case MethodAccountKeys:
		var p AddressParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		keys, err := s.c.View().Keys(p.Address)
		if err != nil {
			return nil, s.internal(err)
		}
		if keys == nil {
			return nil, &Error{Code: CodeNotFound, Message: "该地址尚未登记公钥"}
		}
		return keys, nil
	case MethodSubmit:
		var p SubmitParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		id, err := s.c.SubmitTx(p.Tx)
		res := SubmitResult{TxID: id}
		raw := p.Tx
		var stale *state.NonceError
		switch {
		case err == nil:
		case errors.Is(err, mempool.ErrKnown):
			// 重复提交同一笔交易不算错，并且再广播一次：上一次广播时这个节点
			// 可能正好没有连着别的节点。
			//
			// 交易 ID 只覆盖正文，这次送来的字节没有验过签名：正文相同、签名是
			// 乱写的也会走到这里。所以广播的是池里验过的那一份，不是送来的这一份。
			info, terr := s.c.Tx(id)
			if terr != nil {
				// 刚才还在池里，现在查不到：它这一瞬间被移出了。
				return nil, s.internal(terr)
			}
			if info.Confirmed {
				return SubmitResult{TxID: id, Status: TxConfirmed}, nil
			}
			res.Status, raw = TxPending, info.Tx.Raw()
		case errors.As(err, &stale):
			// 序号已经用过。如果用掉它的正是这笔交易，说明它早已确认。
			if info, terr := s.c.Tx(id); terr == nil && info.Confirmed {
				return SubmitResult{TxID: id, Status: TxConfirmed}, nil
			}
			return nil, &Error{Code: CodeTxRejected, Message: err.Error()}
		default:
			// 交易被拒绝的原因直接告诉提交者。
			return nil, &Error{Code: CodeTxRejected, Message: err.Error()}
		}
		if s.backend != nil {
			s.backend.BroadcastTx(raw)
		}
		return res, nil
	case MethodTx:
		var p TxParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.tx(p)
	case MethodBlock:
		var p BlockParam
		if len(bytes.TrimSpace(params)) > 0 {
			if e := decodeParams(params, &p); e != nil {
				return nil, e
			}
		}
		return s.block(p)
	case MethodStateProof:
		var p StateProofParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.stateProof(p)
	case MethodAsset:
		var p AssetParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.asset(p)
	case MethodAssetHistory:
		var p AssetHistoryParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.assetHistory(p)
	case MethodAssetList:
		var p AssetListParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		return s.assetList(p)
	case MethodConsensus:
		if s.backend != nil {
			if st := s.backend.ConsensusState(); st != nil {
				return st, nil
			}
		}
		return nil, &Error{Code: CodeNotFound, Message: "共识尚未启动"}
	case MethodMetrics:
		if s.backend == nil {
			return nil, &Error{Code: CodeNotFound, Message: "这个节点不提供运行指标"}
		}
		return s.backend.Metrics(), nil
	case MethodNetInfo:
		info := NetInfo{}
		if s.backend != nil {
			info = s.backend.NetInfo()
		}
		if info.Listen == nil {
			info.Listen = []string{}
		}
		if info.Peers == nil {
			info.Peers = []Peer{}
		}
		return info, nil
	default:
		return nil, &Error{Code: CodeMethodNotFound, Message: "未知方法 " + method}
	}
}

func (s *Server) status() Status {
	head := s.c.Head()
	n, b := s.c.Pool().Stats()
	peers := 0
	if s.backend != nil {
		for _, p := range s.backend.NetInfo().Peers {
			if p.Connected {
				peers++
			}
		}
	}
	return Status{
		Validators:   s.c.Validators().Len(),
		Peers:        peers,
		ChainID:      s.c.Genesis().ChainID,
		GenesisHash:  s.c.GenesisHash(),
		Height:       head.Height,
		BlockID:      head.BlockID,
		StateRoot:    head.StateRoot,
		TimeMs:       head.TimeMs,
		MempoolTxs:   n,
		MempoolBytes: b,
	}
}

func (s *Server) account(addr types.Address) (any, *Error) {
	// 高度和账户取自同一个链头。
	head, view := s.c.Snapshot()
	acc, err := view.Account(addr)
	if err != nil {
		return nil, s.internal(err)
	}
	return Account{
		Address:      addr,
		Height:       head.Height,
		Nonce:        acc.Nonce,
		Balance:      acc.Balance,
		Registered:   acc.Registered,
		PendingNonce: s.c.Pool().PendingNonce(addr, acc.Nonce),
	}, nil
}

func (s *Server) tx(p TxParam) (any, *Error) {
	info, err := s.c.Tx(p.TxID)
	if err != nil {
		return nil, s.internal(err)
	}
	tx := info.Tx
	out := Tx{
		TxID:   tx.ID(),
		WID:    tx.WID(),
		Status: TxPending,
		Type:   tx.Body.Type.String(),
		Sender: tx.Body.Sender,
		Nonce:  tx.Body.Nonce,
		Fee:    tx.Body.Fee,
		Size:   tx.Size(),
	}
	for _, a := range tx.SigAlgs() {
		out.SigAlgs = append(out.SigAlgs, a.String())
	}
	out.Payload = s.payloadView(tx)
	if info.Confirmed {
		out.Status = TxConfirmed
		out.Height = info.Height
		out.Index = info.Index
		id := info.BlockID
		out.BlockID = &id
		out.TxCount = info.Total
		out.Proof = info.Proof
	}
	if p.Raw {
		out.Raw = tx.Raw()
	}
	return out, nil
}

func (s *Server) block(p BlockParam) (any, *Error) {
	var b *types.Block
	var err error
	switch {
	case p.Height != nil && p.ID != nil:
		return nil, &Error{Code: CodeInvalidParams, Message: "height 和 id 只能给一个"}
	case p.ID != nil:
		b, err = s.c.BlockByID(*p.ID)
	case p.Height != nil:
		b, err = s.c.BlockAt(*p.Height)
	default:
		b, err = s.c.BlockAt(s.c.Head().Height)
	}
	if err != nil {
		return nil, s.internal(err)
	}
	out := Block{
		ID:      b.Header.ID(),
		Header:  b.Header,
		TxCount: len(b.Txs),
		TxBytes: b.TxBytes(),
		TxIDs:   make([]codec.Hash, 0, len(b.Txs)),
	}
	encoded := b.Encode()
	out.BlockBytes, out.LastCommitBytes = len(encoded), len(b.LastCommit)
	for _, raw := range b.Txs {
		tx, err := types.DecodeTx(raw)
		if err != nil {
			return nil, s.internal(err)
		}
		out.TxIDs = append(out.TxIDs, tx.ID())
	}
	if cm, err := s.c.CommitAt(b.Header.Height); err == nil {
		vals := s.c.Validators()
		bc := &BlockCommit{Round: cm.Round, Power: cm.Power(vals), TotalPower: vals.TotalPower()}
		for _, sig := range cm.Sigs {
			bc.Signers = append(bc.Signers, sig.Validator)
		}
		out.Commit = bc
	} else if !errors.Is(err, chain.ErrNotFound) {
		return nil, s.internal(err)
	}
	if p.Raw {
		out.Raw = encoded
	}
	return out, nil
}

func (s *Server) stateProof(p StateProofParam) (any, *Error) {
	height := s.c.Head().Height
	if p.Height != nil {
		height = *p.Height
	}
	var sp *chain.StateProof
	var err error
	switch {
	case p.Address != nil && p.AssetID == nil:
		sp, err = s.c.ProveAccount(*p.Address, height)
	case p.AssetID != nil && p.Address == nil:
		sp, err = s.c.ProveAsset(*p.AssetID, height)
	default:
		return nil, &Error{Code: CodeInvalidParams, Message: "address 和 asset_id 必须给且只给一个"}
	}
	if err != nil {
		return nil, s.internal(err)
	}
	return StateProof{
		Address:   p.Address,
		AssetID:   p.AssetID,
		Height:    sp.Height,
		StateRoot: sp.StateRoot,
		Value:     sp.Value,
		Proof:     *sp.Proof,
	}, nil
}

// payloadView 把交易载荷转成 JSON 形式。
func (s *Server) payloadView(tx *types.Tx) any {
	switch {
	case tx.Register() != nil:
		return tx.Register()
	case tx.Pay() != nil:
		return PayView{To: tx.Pay().To, Amount: tx.Pay().Amount}
	case tx.Issue() != nil:
		p := tx.Issue()
		id, _ := tx.AssetID()
		return IssueView{
			AssetID: id, Holder: p.Holder, Commitment: p.Commitment, RetentionDays: p.RetentionDays,
			Tier: s.c.Executor().Tier(p.RetentionDays).String(),
		}
	case tx.Transfer() != nil:
		p := tx.Transfer()
		return TransferView{AssetID: p.AssetID, To: p.To, ExpectedVersion: p.ExpectedVersion}
	case tx.Redeem() != nil:
		p := tx.Redeem()
		return RedeemView{AssetID: p.AssetID, ExpectedVersion: p.ExpectedVersion}
	}
	return nil
}

func (s *Server) asset(p AssetParam) (any, *Error) {
	height := s.c.Head().Height
	if p.Height != nil {
		height = *p.Height
	}
	a, err := s.c.AssetAt(p.ID, height)
	if err != nil {
		return nil, s.internal(err)
	}
	return NewAsset(p.ID, height, a), nil
}

func listLimit(n int) (int, *Error) {
	switch {
	case n < 0:
		return 0, &Error{Code: CodeInvalidParams, Message: "limit 不能为负"}
	case n == 0 || n > MaxListLimit:
		return MaxListLimit, nil
	default:
		return n, nil
	}
}

func (s *Server) assetHistory(p AssetHistoryParam) (any, *Error) {
	limit, e := listLimit(p.Limit)
	if e != nil {
		return nil, e
	}
	steps, err := s.c.AssetHistory(p.ID, p.From, limit)
	if err != nil {
		return nil, s.internal(err)
	}
	out := make([]AssetStep, 0, len(steps))
	for _, st := range steps {
		info, err := s.c.Tx(st.TxID)
		if err != nil {
			return nil, s.internal(err)
		}
		step := AssetStep{
			Version: st.Version, TxID: st.TxID,
			Type: info.Tx.Body.Type.String(), Sender: info.Tx.Body.Sender, Size: info.Tx.Size(),
			Height: info.Height, Index: info.Index,
		}
		for _, alg := range info.Tx.SigAlgs() {
			step.SigAlgs = append(step.SigAlgs, alg.String())
		}
		out = append(out, step)
	}
	return out, nil
}

func (s *Server) assetList(p AssetListParam) (any, *Error) {
	limit, e := listLimit(p.Limit)
	if e != nil {
		return nil, e
	}
	ids, head, err := s.c.Holdings(p.Holder, p.After, limit)
	if err != nil {
		return nil, s.internal(err)
	}
	out := make([]Asset, 0, len(ids))
	for _, id := range ids {
		a, err := s.c.AssetAt(id, head.Height)
		if err != nil {
			return nil, s.internal(err)
		}
		out = append(out, NewAsset(id, head.Height, a))
	}
	return out, nil
}

// limiter 是按来源地址计数的令牌桶。
type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(rate, burst float64) *limiter {
	return &limiter{rate: rate, burst: burst, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 10_000 {
		// 来源太多时整体重置，避免表无限增长。
		l.buckets = map[string]*bucket{}
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
