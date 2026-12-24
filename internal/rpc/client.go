package rpc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// Client 是 JSON-RPC 客户端。
type Client struct {
	url  string
	http *http.Client
	id   atomic.Uint64
}

// NewClient 创建指向 url 的客户端。连接会被复用；压测工具并发提交时
// 同时打开的连接多，所以空闲连接的上限比标准库的默认值（2）高。
//
// 节点会关掉空闲 15 秒的连接（cmd/rwad 里 RPC 服务的 ReadTimeout）。客户端
// 这边空闲的连接要更早丢掉：隔着 Docker 的端口转发，节点关连接的消息不一定
// 及时传到，再用这样的连接发 POST 会得到 EOF，而标准库不会自动重发 POST。
func NewClient(url string) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 512
	tr.MaxIdleConnsPerHost = 256
	tr.IdleConnTimeout = 10 * time.Second
	return &Client{url: url, http: &http.Client{Timeout: 15 * time.Second, Transport: tr}}
}

// Call 调用一个方法并把结果解到 result。节点返回的错误以 *Error 形式返回。
func (c *Client) Call(method string, params, result any) error {
	reqBody := map[string]any{"jsonrpc": "2.0", "id": c.id.Add(1), "method": method}
	if params != nil {
		reqBody["params"] = params
	}
	data, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	resp, err := c.http.Post(c.url, "application/json", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("无法连接节点 %s: %w", c.url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("节点返回了无法解析的响应（HTTP %d）", resp.StatusCode)
	}
	if env.Error != nil {
		return env.Error
	}
	if result == nil {
		return nil
	}
	// 结果里没有固定类型的部分（例如交易的载荷）按原样保留数字。默认的做法是
	// 把它们解成浮点数，超过 2^53 的金额再输出时末位会变。
	dec := json.NewDecoder(bytes.NewReader(env.Result))
	dec.UseNumber()
	if err := dec.Decode(result); err != nil {
		return fmt.Errorf("结果无法解析: %w", err)
	}
	return nil
}
