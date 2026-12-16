package dashboard

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestRouter(t *testing.T) http.Handler {
	t.Helper()
	api, err := NewAPI(&Config{})
	if err != nil {
		t.Fatalf("NewAPI: %v", err)
	}
	return api.Router()
}

func get(t *testing.T, router http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// 入口页必须返回 HTML，而不是全局中间件预设的 application/json。
func TestStaticIndexServedAsHTML(t *testing.T) {
	router := newTestRouter(t)
	for _, path := range []string{"/dashboard/", "/dashboard/index.html"} {
		rec := get(t, router, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("%s: content-type = %q, want text/html", path, ct)
		}
		if body := rec.Body.String(); !strings.Contains(body, "AI Gateway Dashboard") {
			t.Fatalf("%s: body does not contain dashboard title", path)
		}
	}
}

// /dashboard 不带尾斜杠时重定向到 /dashboard/。
func TestStaticDashboardRedirectsToTrailingSlash(t *testing.T) {
	router := newTestRouter(t)
	rec := get(t, router, "/dashboard")
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/dashboard/" {
		t.Fatalf("location = %q, want /dashboard/", loc)
	}
}

// 前端是单页应用，未知子路径回落到入口页。
func TestStaticSPAFallback(t *testing.T) {
	router := newTestRouter(t)
	rec := get(t, router, "/dashboard/audit/logs")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "AI Gateway Dashboard") {
		t.Fatal("fallback body does not contain dashboard title")
	}
}

// 构建产物中的每个 assets 文件都必须能取到，并带正确 mime。
func TestStaticAssetsServed(t *testing.T) {
	router := newTestRouter(t)
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	entries, err := fs.ReadDir(sub, "assets")
	if err != nil {
		t.Fatalf("read assets dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("embedded assets directory is empty")
	}
	for _, entry := range entries {
		path := "/dashboard/assets/" + entry.Name()
		rec := get(t, router, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", path, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("%s: empty body", path)
		}
		if ct := rec.Header().Get("Content-Type"); strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s: content-type = %q, want asset mime", path, ct)
		}
	}
}
