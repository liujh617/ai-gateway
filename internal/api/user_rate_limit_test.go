package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"open-ai-gateway/internal/api"
	"open-ai-gateway/internal/middleware"
	"open-ai-gateway/internal/provider/fake"
)

// doUserRateLimitJSON 向指定路径发 JSON 请求，可选携带 X-User-Id header。
func doUserRateLimitJSON(handler http.Handler, path, body, userIDHeader string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	if userIDHeader != "" {
		req.Header.Set(middleware.EndUserIDHeader, userIDHeader)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func newUserRateLimitHandler() http.Handler {
	// client 级 10（宽松），user 级 1（收紧），隔离两级行为。
	return newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewTieredRateLimiter(10, nil, 1, nil),
	})
}

func TestChatCompletionsBodyUserRateLimit(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"user":"alice"}`

	first := doUserRateLimitJSON(handler, "/v1/chat/completions", body, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/chat/completions", body, "")

	// assertError 会消费响应体，先检查消息内容再断言结构。
	if msg := second.Body.String(); !strings.Contains(msg, "user rate limit exceeded") {
		t.Fatalf("body = %s", msg)
	}
	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
	assertRetryAfterBetween(t, second, 1, 60)
	assertMetricsContains(t, handler, `open_ai_gateway_rate_limit_rejections_total{path="/v1/chat/completions",client="default",level="user"} 1`)
}

func TestChatCompletionsHeaderUserTakesPrecedenceOverBody(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"user":"body-user"}`

	// header alice 已用掉 user 桶额度；body user 不得再开新桶。
	first := doUserRateLimitJSON(handler, "/v1/chat/completions", body, "alice")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/chat/completions", body, "alice")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}

func TestChatCompletionsBodyUserNormalizationSharesBucket(t *testing.T) {
	handler := newUserRateLimitHandler()

	first := doUserRateLimitJSON(handler, "/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"user":" alice#1 "}`, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	// 规范化后同为 alice_1，共享同一个 user 桶。
	second := doUserRateLimitJSON(handler, "/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"user":"alice_1"}`, "")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}

func TestChatCompletionsEmptyBodyUserSkipsUserBucket(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"user":"   "}`

	for i := 0; i < 3; i++ {
		rr := doUserRateLimitJSON(handler, "/v1/chat/completions", body, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i+1, rr.Code, rr.Body.String())
		}
	}
}

func TestEmbeddingsBodyUserRateLimit(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","input":"hello","user":"alice"}`

	first := doUserRateLimitJSON(handler, "/v1/embeddings", body, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/embeddings", body, "")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}

func TestCompletionsBodyUserRateLimit(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","prompt":"hello","user":"alice"}`

	first := doUserRateLimitJSON(handler, "/v1/completions", body, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/completions", body, "")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}

func TestResponsesBodyUserRateLimit(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","input":"hello","user":"alice"}`

	first := doUserRateLimitJSON(handler, "/v1/responses", body, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/responses", body, "")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}

func TestImageGenerationsBodyUserRateLimit(t *testing.T) {
	handler := newUserRateLimitHandler()
	body := `{"model":"test-model","prompt":"a cat","user":"alice"}`

	first := doUserRateLimitJSON(handler, "/v1/images/generations", body, "")
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doUserRateLimitJSON(handler, "/v1/images/generations", body, "")

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
}
