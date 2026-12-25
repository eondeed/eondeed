package rpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

// idText 把答复里的 id 写成报错用的文字。
func idText(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "空的"
	}
	if len(raw) > 40 {
		return string(raw[:40]) + "…"
	}
	return string(raw)
}

// noID 报告答复里是不是没有 id：缺这一项，或者写着 null。
func noID(raw json.RawMessage) bool {
	r := bytes.TrimSpace(raw)
	return len(r) == 0 || bytes.Equal(r, []byte("null"))
}

// withoutID 报告一种错误是不是本来就不带 id：答的时候还没有读到请求，或者请求读不
// 出来。限流的答复可能是节点给的，也可能是它前面的 nginx 给的，两者都不看请求。
func withoutID(code int) bool {
	return code == CodeRateLimited || code == CodeParse || code == CodeInvalidRequest
}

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
//
// 只有对得上这次请求的答复才算数，结果和错误都一样。别的都按“没有得到答复”处理，
// 返回普通的错误：答复的 id 不是这次请求的，HTTP 状态不是 2xx 却带着结果，要结果
// 而结果是空的。节点自己不会这样答；会这样答的是出了故障的网关或代理，那时请求有
// 没有到节点是不知道的。调用方对“不知道”都有相应的处理（钱包把交易留着再查），把
// 这样的答复当成成功或者当成拒绝，都绕过了它。
//
// 有几种错误本来就不带 id，见 withoutID。它们照样以 *Error 返回，但只说明这次没有
// 问成，不能凭它断定节点没有处理过请求。
func (c *Client) Call(method string, params, result any) error {
	id := c.id.Add(1)
	reqBody := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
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
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("节点返回了无法解析的响应（HTTP %d）", resp.StatusCode)
	}
	if env.Error == nil && (resp.StatusCode < 200 || resp.StatusCode > 299) {
		return fmt.Errorf("节点返回了 HTTP %d，没有按约定答复", resp.StatusCode)
	}
	if got, err := strconv.ParseUint(string(bytes.TrimSpace(env.ID)), 10, 64); err != nil || got != id {
		if env.Error != nil && noID(env.ID) && withoutID(env.Error.Code) {
			return env.Error
		}
		msg := ""
		if env.Error != nil {
			msg = "，内容是错误：" + env.Error.Message
		}
		return fmt.Errorf("节点的答复对不上这次请求（请求的 id 是 %d，答复的是 %s%s）", id, idText(env.ID), msg)
	}
	if env.Error != nil {
		return env.Error
	}
	if result == nil {
		return nil
	}
	if r := bytes.TrimSpace(env.Result); len(r) == 0 || bytes.Equal(r, []byte("null")) {
		return errors.New("节点的答复里没有结果")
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
