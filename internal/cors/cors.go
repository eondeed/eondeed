// Package cors 让指定来源的网页可以跨域访问接口。
package cors

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Any 表示允许任何来源。
const Any = "*"

// Parse 解析逗号分隔的来源。每一项写成 协议://主机[:端口]，和浏览器发来的 Origin
// 完全一致；单独一个 * 表示任何来源。空字符串得到空列表，即不允许跨域。
func Parse(spec string) ([]string, error) {
	var out []string
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item != Any {
			u, err := url.Parse(item)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || item != u.Scheme+"://"+u.Host {
				return nil, fmt.Errorf("来源 %q 无效，应写成 https://example.com，末尾不带斜杠", item)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// Allow 给 next 加上跨域响应头，并回答预检请求。origins 为空时原样返回 next。
// 不在名单里的来源照常得到响应，但没有跨域头，浏览器不会把内容交给那个网页。
func Allow(origins []string, methods string, next http.Handler) http.Handler {
	if len(origins) == 0 {
		return next
	}
	anyOrigin := slices.Contains(origins, Any)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		origin := r.Header.Get("Origin")
		allowed := true
		switch {
		case anyOrigin:
			h.Set("Access-Control-Allow-Origin", Any)
		case slices.Contains(origins, origin):
			h.Add("Vary", "Origin")
			h.Set("Access-Control-Allow-Origin", origin)
		default:
			h.Add("Vary", "Origin")
			allowed = false
		}
		if r.Method == http.MethodOptions {
			if allowed {
				h.Set("Access-Control-Allow-Methods", methods+", OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Content-Type")
				h.Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
