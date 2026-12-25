package walletapp

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"time"

	"eondeed/internal/codec"
	"eondeed/internal/rpc"
	"eondeed/internal/types"
)

// 图形钱包和本进程之间的协议：标准输入输出上的 JSON-RPC，一行一条。
//
//	请求  {"id":1,"method":"keys.list","params":{...}}
//	应答  {"id":1,"result":...}  或  {"id":1,"error":{"code":"locked","message":"..."}}
//	通知  {"method":"tx.confirmed","params":{...}}        （没有 id，由本进程主动发出）
//
// 请求并发处理：签名（尤其是 SLH-DSA）和等确认都不该挡住别的查询。
// 标准输出只走协议，口令只出现在请求里，不落盘也不写日志。

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
}

// maxLine 是一行请求的长度上限。签发时仓单资料随请求传进来。
const maxLine = 4 << 20

// confirmTimeout 是提交之后等确认的最长时间。
const confirmTimeout = 2 * time.Minute

// Server 在一对读写流上提供钱包服务。
type Server struct {
	svc *Service

	outMu sync.Mutex
	out   *bufio.Writer

	stop chan struct{}
	wg   sync.WaitGroup
}

// Serve 处理 in 上的请求直到它被关闭。返回前锁上全部账户。
func Serve(svc *Service, in io.Reader, out io.Writer) error {
	s := &Server{svc: svc, out: bufio.NewWriter(out), stop: make(chan struct{})}
	defer svc.Lock("")

	s.wg.Add(1)
	go s.watch()
	// 上次退出时还没等到结果的交易，接着等。
	for _, id := range svc.Pending() {
		s.awaitConfirm(id)
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil || req.Method == "" {
			s.write(response{ID: req.ID, Error: errf(CodeInvalid, "请求不是合法的 JSON-RPC")})
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			result, err := s.handle(&req)
			if len(req.ID) == 0 {
				return // 对方不要应答
			}
			if err != nil {
				s.write(response{ID: req.ID, Error: AsError(err)})
				return
			}
			if result == nil {
				result = struct{}{}
			}
			s.write(response{ID: req.ID, Result: result})
		}()
	}
	close(s.stop)
	s.wg.Wait()
	return sc.Err()
}

func (s *Server) write(r response) {
	r.Version = "2.0"
	data, err := json.Marshal(r)
	if err != nil {
		data, _ = json.Marshal(response{Version: "2.0", ID: r.ID, Error: errf(CodeInternal, "结果无法编码：%v", err)})
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = s.out.Write(data)
	_ = s.out.WriteByte('\n')
	_ = s.out.Flush()
}

func (s *Server) notify(method string, params any) {
	s.write(response{Method: method, Params: params})
}

// HeadEvent 是 chain.head 通知的内容。
type HeadEvent struct {
	Connected bool        `json:"connected"`
	Status    *rpc.Status `json:"status,omitempty"`
	Error     string      `json:"error,omitempty"`
	ErrorEN   string      `json:"error_en,omitempty"`
}

// watch 每秒看一次节点：链头变了或连接状态变了就通知界面；顺带做闲置上锁。
func (s *Server) watch() {
	defer s.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var lastHeight uint64
	var lastID codec.Hash
	known, connected := false, false
	for {
		st, err := s.svc.Status()
		switch {
		case err != nil:
			if !known || connected {
				s.notify("chain.head", HeadEvent{Connected: false, Error: err.Error(), ErrorEN: english(err.Error())})
			}
			known, connected = true, false
		case !known || !connected || st.Height != lastHeight || st.BlockID != lastID:
			s.notify("chain.head", HeadEvent{Connected: true, Status: st})
			known, connected, lastHeight, lastID = true, true, st.Height, st.BlockID
		}
		if names := s.svc.LockIdle(time.Now()); len(names) > 0 {
			s.notify("session.locked", map[string]any{"names": names, "reason": "idle"})
		}
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
	}
}

// awaitConfirm 在后台等一笔交易确认，等到了发 tx.confirmed，超时发 tx.timeout。
func (s *Server) awaitConfirm(id codec.Hash) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		c, err := s.svc.WaitConfirmed(id, confirmTimeout, s.stop)
		switch {
		case err != nil:
			s.notify("tx.timeout", map[string]any{"txid": id, "message": err.Error()})
		case c != nil:
			s.notify("tx.confirmed", c)
		}
	}()
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, errf(CodeInvalid, "参数格式不对：%v", err)
	}
	return v, nil
}

type nameParam struct {
	Name     string `json:"name"`
	Password string `json:"password,omitempty"`
	Dest     string `json:"dest,omitempty"`
}

type accountParam struct {
	Account string `json:"account"`
	Limit   int    `json:"limit,omitempty"`
}

type assetParam struct {
	ID     string  `json:"id"`
	Height *uint64 `json:"height,omitempty"`
}

type fileParam struct {
	File string `json:"file"`
	Root string `json:"root,omitempty"`
}

type addressParam struct {
	Address types.Address `json:"address"`
}

// SessionStatus 是 session.status 的结果。
type SessionStatus struct {
	Accounts        []KeyEntry `json:"accounts"`
	AutoLockMinutes int        `json:"auto_lock_minutes"`
}

// AppInfo 是 app.info 的结果。
type AppInfo struct {
	Home     string   `json:"home"`
	Settings Settings `json:"settings"`
	// MinPasswordLen 是新建账户时口令的最短长度。
	MinPasswordLen int `json:"min_password_len"`
	// MaxRetentionDays 是存证天数的上限。
	MaxRetentionDays int `json:"max_retention_days"`
}

func (s *Server) handle(req *request) (any, error) {
	svc := s.svc
	switch req.Method {
	case "app.info":
		return AppInfo{Home: svc.home, Settings: svc.GetSettings(), MinPasswordLen: MinPasswordLen, MaxRetentionDays: types.MaxRetentionDays}, nil

	case "keys.list":
		return svc.KeysList()
	case "keys.create":
		p, err := decode[nameParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.KeysCreate(p.Name, []byte(p.Password))
	case "keys.show":
		p, err := decode[nameParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.KeysShow(p.Name)
	case "keys.export":
		p, err := decode[nameParam](req.Params)
		if err != nil {
			return nil, err
		}
		dest, err := svc.KeysExport(p.Name, p.Dest)
		if err != nil {
			return nil, err
		}
		return map[string]string{"file": dest}, nil

	case "session.unlock":
		p, err := decode[nameParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.Unlock(p.Name, []byte(p.Password))
	case "session.lock":
		p, err := decode[nameParam](req.Params)
		if err != nil {
			return nil, err
		}
		names := svc.Lock(p.Name)
		if names == nil {
			names = []string{}
		}
		return map[string]any{"names": names}, nil
	case "session.status":
		list, err := svc.KeysList()
		if err != nil {
			return nil, err
		}
		return SessionStatus{Accounts: list, AutoLockMinutes: svc.GetSettings().AutoLockMinutes}, nil
	case "session.touch":
		svc.Touch()
		return nil, nil

	case "chain.status":
		return svc.Chain()
	case "account.get":
		p, err := decode[accountParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.Account(p.Account)

	case "tx.preview":
		p, err := decode[TxRequest](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.PreviewTx(p)
	case "tx.send":
		p, err := decode[TxRequest](req.Params)
		if err != nil {
			return nil, err
		}
		sent, err := svc.SendTx(p, func(stage string, detail map[string]any) {
			if detail == nil {
				detail = map[string]any{}
			}
			detail["request_id"], detail["stage"] = req.ID, stage
			s.notify("tx.progress", detail)
		})
		if sent != nil {
			// 断线的那种也接着等：节点其实收到了的话，活动里很快就能看到确认。
			s.awaitConfirm(sent.TxID)
		}
		if err != nil {
			return nil, err
		}
		return sent, nil

	case "asset.list":
		p, err := decode[accountParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.AssetList(p.Account)
	case "asset.get":
		p, err := decode[assetParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.AssetGet(p.ID, p.Height)
	case "asset.history":
		p, err := decode[assetParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.AssetHistory(p.ID)
	case "asset.audit":
		p, err := decode[AuditRequest](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.Audit(p)

	case "doc.verify":
		p, err := decode[DocVerifyRequest](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.DocVerify(p)
	case "doc.grant":
		p, err := decode[DocGrantRequest](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.DocGrant(p)

	case "proof.get":
		p, err := decode[ProofGetRequest](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.ProofGet(p)
	case "proof.verify":
		p, err := decode[fileParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.ProofVerify(p.File, p.Root)

	case "book.list":
		return svc.BookList()
	case "book.put":
		p, err := decode[Contact](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.BookPut(p)
	case "book.remove":
		p, err := decode[addressParam](req.Params)
		if err != nil {
			return nil, err
		}
		return nil, svc.BookRemove(p.Address)

	case "activity.list":
		p, err := decode[accountParam](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.ActivityList(p.Account, p.Limit)

	case "settings.get":
		return svc.GetSettings(), nil
	case "settings.set":
		p, err := decode[Settings](req.Params)
		if err != nil {
			return nil, err
		}
		return svc.SetSettings(p)
	}
	return nil, errf(CodeInvalid, "没有 %q 这个方法", req.Method)
}
