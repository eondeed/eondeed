package rpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"eondeed/internal/chain"
	"eondeed/internal/mempool"
)

// reply 启动一个假节点。它对每个请求都用 answer 给出的状态和正文答复，
// answer 拿到的是这次请求的 id。
func reply(t *testing.T, answer func(id json.RawMessage) (status int, body string)) *Client {
	t.Helper()
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(data, &req)
		status, body := answer(req.ID)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(svr.Close)
	return NewClient(svr.URL)
}

// 只有“一个错误对象”和“一份对得上这次请求的结果”算得到了答复。别的答复来自
// 出了故障的网关，请求有没有到节点并不知道，不能当成成功，也不能当成节点的拒绝。
func TestClientAcceptsOnlyProperAnswers(t *testing.T) {
	const good = `{"height":7}`
	cases := []struct {
		name   string
		status int
		// body 里的 %s 换成这次请求的 id。
		body string
		ok   bool
	}{
		{"正常的答复", 200, `{"jsonrpc":"2.0","id":%s,"result":` + good + `}`, true},
		{"状态不是 2xx 却带着结果", 502, `{"jsonrpc":"2.0","id":%s,"result":` + good + `}`, false},
		{"状态是 3xx", 302, `{"jsonrpc":"2.0","id":%s,"result":` + good + `}`, false},
		{"id 是别的请求的", 200, `{"jsonrpc":"2.0","id":999999,"result":` + good + `}`, false},
		{"没有 id", 200, `{"jsonrpc":"2.0","result":` + good + `}`, false},
		{"id 是 null", 200, `{"jsonrpc":"2.0","id":null,"result":` + good + `}`, false},
		{"id 是字符串", 200, `{"jsonrpc":"2.0","id":"%s","result":` + good + `}`, false},
		{"结果是 null", 200, `{"jsonrpc":"2.0","id":%s,"result":null}`, false},
		{"没有结果", 200, `{"jsonrpc":"2.0","id":%s}`, false},
		{"不是 JSON", 200, `<html>bad gateway</html>`, false},
		{"错误是给别的请求的", 200, `{"jsonrpc":"2.0","id":999999,"error":{"code":-32000,"message":"交易池已满"}}`, false},
		{"限流是给别的请求的", 429, `{"jsonrpc":"2.0","id":999999,"error":{"code":-32002,"message":"请求过于频繁"}}`, false},
		{"拒绝没有带 id", 200, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"交易池已满"}}`, false},
		{"未找到没有带 id", 200, `{"jsonrpc":"2.0","error":{"code":-32001,"message":"未找到"}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := reply(t, func(id json.RawMessage) (int, string) {
				body := tc.body
				if n := countVerbs(body); n > 0 {
					body = fmt.Sprintf(body, string(id))
				}
				return tc.status, body
			})
			var out struct {
				Height uint64 `json:"height"`
			}
			err := c.Call(MethodStatus, nil, &out)
			if tc.ok {
				if err != nil || out.Height != 7 {
					t.Fatalf("应当得到结果，实际 %v %+v", err, out)
				}
				return
			}
			var rpcErr *Error
			if err == nil {
				t.Fatalf("这样的答复不应当算成功，结果是 %+v", out)
			}
			if errors.As(err, &rpcErr) {
				t.Fatalf("这样的答复不是节点给的错误，不应当以 *Error 返回: %v", err)
			}
		})
	}
}

func countVerbs(s string) int {
	n := 0
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '%' && s[i+1] == 's' {
			n++
		}
	}
	return n
}

// 对得上这次请求的错误对象照实返回，不论 HTTP 状态。本来就不带 id 的几种也照实
// 返回：限流的答复是 429，由节点或者它前面的 nginx 直接给出，没有看过请求。
func TestClientReturnsErrorObject(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		code   int
	}{
		{"节点的拒绝", 200, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"交易池已满"}}`, CodeTxRejected},
		{"节点的限流", 429, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"请求过于频繁"}}`, CodeRateLimited},
		{"网关的限流，没有 id", 429, `{"jsonrpc":"2.0","id":null,"error":{"code":-32002,"message":"请求过于频繁"}}`, CodeRateLimited},
		{"节点的限流，不带 id 这一项", 429, `{"jsonrpc":"2.0","error":{"code":-32002,"message":"请求过于频繁"}}`, CodeRateLimited},
		{"请求读不出来", 200, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"JSON 无法解析"}}`, CodeParse},
		{"未找到", 200, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"message":"未找到"}}`, CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := reply(t, func(id json.RawMessage) (int, string) {
				body := tc.body
				if countVerbs(body) > 0 {
					body = fmt.Sprintf(body, string(id))
				}
				return tc.status, body
			})
			var out map[string]any
			var rpcErr *Error
			if err := c.Call(MethodStatus, nil, &out); !errors.As(err, &rpcErr) || rpcErr.Code != tc.code {
				t.Fatalf("应当返回错误码 %d 的 *Error，实际 %v", tc.code, err)
			}
		})
	}
}

// 不要结果的调用不因为结果是空的而失败，但 id 和状态照样要对。
func TestClientWithoutResult(t *testing.T) {
	ok := reply(t, func(id json.RawMessage) (int, string) {
		return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":null}`, id)
	})
	if err := ok.Call(MethodStatus, nil, nil); err != nil {
		t.Fatalf("不要结果时空结果应当可以: %v", err)
	}
	wrong := reply(t, func(json.RawMessage) (int, string) {
		return 200, `{"jsonrpc":"2.0","id":424242,"result":null}`
	})
	if err := wrong.Call(MethodStatus, nil, nil); err == nil {
		t.Fatal("id 对不上时不应当算成功")
	}
}

// 交易被移出交易池的每一种原因在接口里都有自己的写法，是不是定论照实带上。
func TestDroppedErrorOnTheWire(t *testing.T) {
	cases := []struct {
		kind  mempool.DropKind
		wire  string
		final bool
	}{
		{mempool.DropFailed, DroppedFailed, false},
		{mempool.DropReplaced, DroppedReplaced, true},
		{mempool.DropEvicted, DroppedEvicted, false},
		{mempool.DropObsolete, DroppedObsolete, true},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		d := mempool.Dropped{Kind: tc.kind, Reason: "原因"}
		if d.Final() != tc.final {
			t.Fatalf("种类 %d 是不是定论应当为 %v", tc.kind, tc.final)
		}
		got := (&Server{}).internal(&chain.DroppedError{Kind: d.Kind, Reason: d.Reason, Final: d.Final()})
		if got.Code != CodeNotFound || got.Data == nil || got.Data.Kind != tc.wire || got.Data.Final != tc.final || got.Data.Dropped != "原因" {
			t.Fatalf("种类 %d 的答复不对: %+v %+v", tc.kind, got, got.Data)
		}
		if seen[tc.wire] {
			t.Fatalf("两种原因用了同一个写法 %q", tc.wire)
		}
		seen[tc.wire] = true
	}
}
