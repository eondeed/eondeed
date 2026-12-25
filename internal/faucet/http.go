package faucet

import (
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"eondeed/internal/cors"
	"eondeed/internal/types"
)

// maxBody 够放一个地址。
const maxBody = 1 << 10

// HTTPOptions 是 HTTP 接口的设置。
type HTTPOptions struct {
	// CORSOrigins 是允许跨域访问的来源。
	CORSOrigins []string
	// TrustProxy 为真时从 X-Forwarded-For 取访客地址。只有前面是自己的 nginx、
	// 别人连不到这个端口时才能打开，否则谁都可以伪造来源。
	TrustProxy bool
}

// Handler 返回 HTTP 接口。金额以十进制字符串输出，和浏览器后端一致。
func (f *Faucet) Handler(opt HTTPOptions) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /faucet/v1/info", func(w http.ResponseWriter, _ *http.Request) {
		info, err := f.Info()
		if err != nil {
			f.writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"amount":    strconv.FormatUint(info.Amount, 10),
			"balance":   strconv.FormatUint(info.Balance, 10),
			"available": info.Available,
		})
	})
	mux.HandleFunc("POST /faucet/v1/claim", func(w http.ResponseWriter, r *http.Request) {
		// 只收 JSON：别的网站要发 JSON 必须先过浏览器的预检，不能借访客的浏览器偷偷领取。
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			f.writeErr(w, &Error{Status: http.StatusUnsupportedMediaType, Code: "bad_request", Message: "请求体要用 JSON"})
			return
		}
		var req struct {
			Address string `json:"address"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
			f.writeErr(w, &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "请求体无法解析"})
			return
		}
		to, err := types.ParseAddress(req.Address)
		if err != nil {
			f.writeErr(w, errBadAddress)
			return
		}
		id, err := f.Claim(r.Context(), to, source(r, opt.TrustProxy))
		if err != nil {
			f.writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"txid":   id,
			"amount": strconv.FormatUint(f.cfg.Amount, 10),
		})
	})
	// 给容器的健康检查用，只说明进程活着。节点连不上时重启它没有用。
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return cors.Allow(opt.CORSOrigins, "GET, POST", mux)
}

// source 返回访客的来源。IPv6 用户一般分到整个 /64，按单个地址限次没有意义。
func source(r *http.Request, trustProxy bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if trustProxy {
		// 有多个时，最后一个是我们自己的 nginx 填的。
		if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 {
			list := strings.Split(all[len(all)-1], ",")
			host = strings.TrimSpace(list[len(list)-1])
		}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	if ip = ip.Unmap().WithZone(""); ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

func (f *Faucet) writeErr(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		f.cfg.Log.Error("领取失败", "err", err)
		e = &Error{Status: http.StatusInternalServerError, Code: "unknown", Message: "领取失败"}
	}
	body := map[string]any{"code": e.Code, "message": e.Message}
	if !e.RetryAt.IsZero() {
		body["retry_at_ms"] = e.RetryAt.UnixMilli()
	}
	writeJSON(w, e.Status, map[string]any{"error": body})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
