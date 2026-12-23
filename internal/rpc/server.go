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
	c   *chain.Chain
	lim *limiter
	log *slog.Logger
}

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
			writeJSON(w, http.StatusTooManyRequests, response{JSONRPC: "2.0", Error: &Error{CodeRateLimited, "请求过于频繁"}})
			return
		}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, response{JSONRPC: "2.0", Error: &Error{CodeInvalidRequest, "请求体过大或读取失败"}})
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusOK, response{JSONRPC: "2.0", Error: &Error{CodeParse, "JSON 无法解析"}})
		return
	}
	resp := response{JSONRPC: "2.0", ID: req.ID}
	if req.JSONRPC != "2.0" || req.Method == "" {
		resp.Error = &Error{CodeInvalidRequest, "不是有效的 JSON-RPC 2.0 请求"}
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
		return &Error{CodeInvalidParams, "缺少参数"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &Error{CodeInvalidParams, "参数无效: " + err.Error()}
	}
	return nil
}

func (s *Server) internal(err error) *Error {
	if errors.Is(err, chain.ErrNotFound) {
		return &Error{CodeNotFound, "未找到"}
	}
	if s.log != nil {
		s.log.Error("RPC 内部错误", "err", err)
	}
	return &Error{CodeInternal, "内部错误"}
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *Error) {
	switch method {
	case MethodStatus:
		return s.status(), nil
	case MethodParams:
		g := s.c.Genesis()
		return ChainParams{ChainID: g.ChainID, Params: g.Params, Validators: g.Validators}, nil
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
			return nil, &Error{CodeNotFound, "该地址尚未登记公钥"}
		}
		return keys, nil
	case MethodSubmit:
		var p SubmitParam
		if e := decodeParams(params, &p); e != nil {
			return nil, e
		}
		id, err := s.c.SubmitTx(p.Tx)
		if err != nil {
			// 交易被拒绝的原因直接告诉提交者。
			return nil, &Error{CodeTxRejected, err.Error()}
		}
		return SubmitResult{TxID: id}, nil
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
	default:
		return nil, &Error{CodeMethodNotFound, "未知方法 " + method}
	}
}

func (s *Server) status() Status {
	head := s.c.Head()
	n, b := s.c.Pool().Stats()
	return Status{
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
	head := s.c.Head()
	acc, err := s.c.View().Account(addr)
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
	switch {
	case tx.Register() != nil:
		out.Payload = tx.Register()
	case tx.Pay() != nil:
		out.Payload = PayView{To: tx.Pay().To, Amount: tx.Pay().Amount}
	}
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
		return nil, &Error{CodeInvalidParams, "height 和 id 只能给一个"}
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
	for _, raw := range b.Txs {
		tx, err := types.DecodeTx(raw)
		if err != nil {
			return nil, s.internal(err)
		}
		out.TxIDs = append(out.TxIDs, tx.ID())
	}
	if p.Raw {
		out.Raw = b.Encode()
	}
	return out, nil
}

func (s *Server) stateProof(p StateProofParam) (any, *Error) {
	height := s.c.Head().Height
	if p.Height != nil {
		height = *p.Height
	}
	ap, err := s.c.ProveAccount(p.Address, height)
	if err != nil {
		return nil, s.internal(err)
	}
	return StateProof{
		Address:   p.Address,
		Height:    ap.Height,
		StateRoot: ap.StateRoot,
		Value:     ap.Value,
		Proof:     *ap.Proof,
	}, nil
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
