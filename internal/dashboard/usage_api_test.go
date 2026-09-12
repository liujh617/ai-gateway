package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/config"
	gwmiddleware "open-ai-gateway/internal/middleware"
)

func newTestAPI(t *testing.T, metrics *gwmiddleware.Metrics, limiter *gwmiddleware.RateLimiter) *API {
	t.Helper()
	api, err := NewAPI(&Config{
		AuditPath:   filepath.Join(t.TempDir(), "audit.jsonl"),
		Metrics:     metrics,
		RateLimiter: limiter,
	})
	if err != nil {
		t.Fatalf("NewAPI: %v", err)
	}
	return api
}

func performRequest(t *testing.T, api *API, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	rr := httptest.NewRecorder()
	api.Router().ServeHTTP(rr, req)
	return rr
}

type testErrorWriter struct{}

func (testErrorWriter) WriteError(w http.ResponseWriter, err *compat.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(err.Status)
	_ = json.NewEncoder(w).Encode(compat.ErrorResponseFor(err))
}

// driveRateLimitRequest sends one request through the limiter middleware for the
// given client, creating an active rate limit bucket.
func driveRateLimitRequest(t *testing.T, limiter *gwmiddleware.RateLimiter, client string) {
	t.Helper()
	handler := limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req = req.WithContext(gwmiddleware.WithClient(req.Context(), client))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("client %q status = %d, body = %s", client, rr.Code, rr.Body.String())
	}
}

func TestUsageEndpoint(t *testing.T) {
	metrics := gwmiddleware.NewMetrics()
	metrics.ObserveTokens("/v1/chat/completions", "m1", "p1", "prompt", "alpha", 100)
	metrics.ObserveTokens("/v1/chat/completions", "m1", "p1", "completion", "alpha", 50)
	metrics.ObserveTokenCostUSD("/v1/chat/completions", "m1", "p1", "prompt", "alpha", 0.05)
	metrics.ObserveRateLimitRejection("/v1/chat/completions", "alpha", "client")

	limiter := gwmiddleware.NewClientRateLimiter(60, nil)
	limiter.SetRejectionObserver(metrics)
	driveRateLimitRequest(t, limiter, "alpha")

	api := newTestAPI(t, metrics, limiter)
	rr := performRequest(t, api, http.MethodGet, "/api/v1/usage", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var resp UsageResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.TotalTokens != 150 {
		t.Fatalf("TotalTokens = %d, want 150", resp.TotalTokens)
	}
	if resp.TotalCostUSD != 0.05 {
		t.Fatalf("TotalCostUSD = %v, want 0.05", resp.TotalCostUSD)
	}
	if resp.TotalRejections != 1 {
		t.Fatalf("TotalRejections = %d, want 1", resp.TotalRejections)
	}
	if len(resp.Tokens) != 2 {
		t.Fatalf("len(Tokens) = %d, want 2", len(resp.Tokens))
	}
	if len(resp.Costs) != 1 || len(resp.Rejections) != 1 {
		t.Fatalf("Costs/Rejections lengths = %d/%d, want 1/1", len(resp.Costs), len(resp.Rejections))
	}
	if resp.RateLimit.DefaultRequestsPerMinute != 60 || resp.RateLimit.WindowSeconds != 60 {
		t.Fatalf("RateLimit = %+v, want default 60 window 60", resp.RateLimit)
	}
	if len(resp.RateLimit.Clients) != 1 {
		t.Fatalf("len(RateLimit.Clients) = %d, want 1", len(resp.RateLimit.Clients))
	}
	client := resp.RateLimit.Clients[0]
	if client.Client != "alpha" || client.Count != 1 || client.Limit != 60 || client.Remaining != 59 {
		t.Fatalf("client usage = %+v", client)
	}
}

func TestUsageEndpointNilSources(t *testing.T) {
	api := newTestAPI(t, nil, nil)
	rr := performRequest(t, api, http.MethodGet, "/api/v1/usage", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	for _, want := range []string{
		`"tokens":[]`,
		`"costs":[]`,
		`"rejections":[]`,
		`"default_requests_per_minute":0`,
		`"window_seconds":60`,
		`"clients":[]`,
	} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("missing %s in body: %s", want, rr.Body.String())
		}
	}
}

func TestUsageEndpointMasksRawBucketKeys(t *testing.T) {
	limiter := gwmiddleware.NewClientRateLimiter(10, nil)
	driveRateLimitRequest(t, limiter, "client-a") // no-op readability; the raw key case below

	// A request without a client in context falls back to the raw bearer key.
	handler := limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer sk-0123456789abcdef")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("raw key status = %d", rr.Code)
	}

	api := newTestAPI(t, nil, limiter)
	rr = performRequest(t, api, http.MethodGet, "/api/v1/usage", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "sk-0123456789abcdef") {
		t.Fatalf("raw bucket key leaked: %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "sk-****cdef") {
		t.Fatalf("masked bucket key missing: %s", rr.Body.String())
	}
}

func TestUsageEndpointShowsUserBuckets(t *testing.T) {
	limiter := gwmiddleware.NewTieredRateLimiter(60, nil, 30, nil)
	driveRateLimitRequest(t, limiter, "alpha")
	if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
		t.Fatal("alice user request was not allowed")
	}

	api := newTestAPI(t, nil, limiter)
	rr := performRequest(t, api, http.MethodGet, "/api/v1/usage", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"default_user_requests_per_minute":30`) {
		t.Fatalf("missing default user limit: %s", rr.Body.String())
	}
	// user 桶带 user 字段，client 桶不带。
	if !strings.Contains(rr.Body.String(), `"client":"alpha","user":"alice","count":1,"limit":30`) {
		t.Fatalf("missing user bucket entry: %s", rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), `"client":"alpha","count":1,"limit":60`) == false {
		t.Fatalf("missing client bucket entry: %s", rr.Body.String())
	}
}

func TestRateLimitConfigEndpoint(t *testing.T) {
	override := 42
	cfg := &config.Config{
		RateLimit: config.RateLimitConfig{RequestsPerMinute: 60},
		APIClients: []config.GatewayClientConfig{
			{Name: "alpha", APIKey: "k1", RateLimit: config.ClientRateLimitConfig{RequestsPerMinute: &override}},
		},
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte("{}"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	limiter := gwmiddleware.NewClientRateLimiter(60, nil)

	configAPI := NewConfigAPI(configPath, cfg, nil)
	configAPI.SetRateLimiter(limiter)
	api := newTestAPI(t, gwmiddleware.NewMetrics(), limiter)
	api.MountConfigAPI(configAPI)

	// GET returns current config with hot_apply true.
	rr := performRequest(t, api, http.MethodGet, "/api/v1/config/rate-limit", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
	}
	for _, want := range []string{
		`"requests_per_minute":60`,
		`"user_requests_per_minute":0`,
		`"hot_apply":true`,
		`"name":"alpha"`,
		`"requests_per_minute":42`,
	} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("GET missing %s in body: %s", want, rr.Body.String())
		}
	}

	// PUT hot-applies the new limits (client-level and user-level) and persists them.
	rr = performRequest(t, api, http.MethodPut, "/api/v1/config/rate-limit", `{"requests_per_minute":5,"user_requests_per_minute":3}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", rr.Code, rr.Body.String())
	}
	snap := limiter.Snapshot()
	if snap.DefaultRequestsPerMinute != 5 {
		t.Fatalf("limiter default = %d, want 5", snap.DefaultRequestsPerMinute)
	}
	if snap.DefaultUserRequestsPerMinute != 3 {
		t.Fatalf("limiter default user = %d, want 3", snap.DefaultUserRequestsPerMinute)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), `"requests_per_minute": 5`) {
		t.Fatalf("config file not updated: %s", data)
	}

	// Negative value is rejected.
	rr = performRequest(t, api, http.MethodPut, "/api/v1/config/rate-limit", `{"requests_per_minute":-1}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("negative PUT status = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Invalid body is rejected.
	rr = performRequest(t, api, http.MethodPut, "/api/v1/config/rate-limit", `not-json`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid PUT status = %d, body = %s", rr.Code, rr.Body.String())
	}
}
