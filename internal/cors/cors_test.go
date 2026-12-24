package cors

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	got, err := Parse(" https://www.eondeed.com , http://localhost:5175,")
	if err != nil || !slices.Equal(got, []string{"https://www.eondeed.com", "http://localhost:5175"}) {
		t.Errorf("得到 %q，%v", got, err)
	}
	if got, err := Parse(""); err != nil || len(got) != 0 {
		t.Errorf("空字符串应得到空列表，得到 %q，%v", got, err)
	}
	for _, bad := range []string{"eondeed.com", "https://eondeed.com/", "https://", "ftp://eondeed.com", "https://a.com/x", "null"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
}

func TestAllow(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	call := func(origins []string, method, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		Allow(origins, "GET, POST", inner).ServeHTTP(w, r)
		return w
	}
	const header = "Access-Control-Allow-Origin"
	list := []string{"https://a.example", "https://b.example"}
	for _, o := range list {
		w := call(list, "GET", o)
		if w.Header().Get(header) != o || w.Header().Get("Vary") != "Origin" || w.Body.String() != "ok" {
			t.Errorf("%s 得到 %v %q", o, w.Header(), w.Body)
		}
	}
	for _, o := range []string{"", "https://c.example", "https://a.example.evil.com", "null"} {
		w := call(list, "GET", o)
		if _, ok := w.Header()[header]; ok || w.Header().Get("Vary") != "Origin" {
			t.Errorf("%q 不在名单里，得到 %v", o, w.Header())
		}
	}
	if w := call(list, "OPTIONS", list[1]); w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Methods") != "GET, POST, OPTIONS" || w.Body.Len() != 0 {
		t.Errorf("预检得到 %d %v", w.Code, w.Header())
	}
	if w := call(list, "OPTIONS", "https://c.example"); w.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Errorf("名单外的预检不应放行: %v", w.Header())
	}
	if w := call([]string{Any}, "GET", "https://c.example"); w.Header().Get(header) != Any {
		t.Errorf("* 应放行任何来源: %v", w.Header())
	}
	if w := call(nil, "GET", "https://a.example"); w.Header().Get(header) != "" || w.Header().Get("Vary") != "" {
		t.Errorf("没有名单时不应加头: %v", w.Header())
	}
}
