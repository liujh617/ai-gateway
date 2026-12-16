package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"open-ai-gateway/internal/api"
	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/middleware"
	"open-ai-gateway/internal/provider"
	"open-ai-gateway/internal/provider/fake"
	"open-ai-gateway/internal/router"
)

const testAPIKey = "test-key"

func TestChatCompletionsNonStreamOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got compat.ChatCompletionResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Object != "chat.completion" {
		t.Fatalf("object = %q", got.Object)
	}
	if got.Model != "test-model" {
		t.Fatalf("model = %q", got.Model)
	}
	if len(got.Choices) != 1 || got.Choices[0].Message.Role != "assistant" {
		t.Fatalf("unexpected choices: %+v", got.Choices)
	}
}

func TestAuditChatCompletionsNonStream(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: rec})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(audit.TraceIDHeader, "trace-agent-1")
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != audit.EventRequest || events[0].TraceID != "trace-agent-1" || events[0].Path != "/v1/chat/completions" {
		t.Fatalf("request audit = %#v", events[0])
	}
	if events[0].ExternalModel != "test-model" || events[0].Client != "default" {
		t.Fatalf("request audit labels = %#v", events[0])
	}
	// 默认 summary：请求 Body 不落原始 "messages"，只保留结构化摘要。
	if strings.Contains(string(events[0].Body), `"messages"`) {
		t.Fatalf("request body should not contain raw messages: %s", events[0].Body)
	}
	if events[0].Summary == nil || events[0].Summary.MessageCount != 1 || events[0].Summary.Model != "test-model" {
		t.Fatalf("request summary = %#v", events[0].Summary)
	}
	if events[1].Event != audit.EventResponse || events[1].Status != http.StatusOK {
		t.Fatalf("response audit = %#v", events[1])
	}
	if events[1].Provider != "fake-provider" || events[1].UpstreamModel != "upstream-test-model" {
		t.Fatalf("response route labels = %#v", events[1])
	}
	// 默认 summary：响应 Body 不落原始 "choices"。
	if strings.Contains(string(events[1].Body), `"choices"`) {
		t.Fatalf("response body should not contain raw choices: %s", events[1].Body)
	}
	if events[1].Summary == nil || events[1].Summary.ResponseBytes == 0 {
		t.Fatalf("response summary = %#v", events[1].Summary)
	}
}

func TestAuditDoesNotRecordRequestBodyForRejectedRequest(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		Audit:              rec,
		PIIDetector:        audit.NewRegexDetector(),
		PIIDetectionAction: audit.PIIActionReject,
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"call me at 13812345678"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	for _, event := range rec.Events() {
		if event.Event == audit.EventRequest {
			t.Fatalf("rejected request must not be audited before gating: %#v", event)
		}
		if strings.Contains(string(event.Body), "13812345678") {
			t.Fatalf("rejected request leaked plaintext body: %s", event.Body)
		}
	}
}

// 审计不可用时安全拦截仍必须生效。
func TestSecurityGateIndependentOfAudit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		Audit:              audit.NoopRecorder{},
		PIIDetector:        audit.NewRegexDetector(),
		PIIDetectionAction: audit.PIIActionReject,
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"call me at 13812345678"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

// 真实 JSONL 审计管线（非 memory recorder）不得 panic，且默认不落原文。
func TestChatCompletionsWithJSONLAuditPipeline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec, err := audit.NewJSONLRecorder(path)
	if err != nil {
		t.Fatalf("NewJSONLRecorder: %v", err)
	}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: rec, AuditMode: audit.ModeSummary})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	if strings.Contains(string(raw), `"messages"`) || strings.Contains(string(raw), `"choices"`) {
		t.Fatalf("audit file contains raw body: %s", raw)
	}
}

// 客户端断开（context 取消）也必须留下一条最终审计事件。
func TestSSEAbortRecordsFinalEvent(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(&delayedStreamProvider{}, api.Options{Audit: rec})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	found := false
	for _, event := range rec.Events() {
		if event.Event == audit.EventError && event.Error == "context_canceled" {
			found = true
			if event.Summary == nil || !event.Summary.Stream {
				t.Fatalf("abort summary = %#v", event.Summary)
			}
		}
	}
	if !found {
		t.Fatalf("missing abort audit event: %#v", rec.Events())
	}
}

func TestChatCompletionsStreamOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content-type = %q", got)
	}
	text := rr.Body.String()
	if !strings.Contains(text, "data: {") {
		t.Fatalf("missing SSE data chunk: %s", text)
	}
	if !strings.Contains(text, `"object":"chat.completion.chunk"`) {
		t.Fatalf("missing chunk object: %s", text)
	}
	if !strings.Contains(text, "data: [DONE]\n\n") {
		t.Fatalf("missing DONE event: %s", text)
	}
}

func TestAuditChatCompletionsStream(t *testing.T) {
	rec := &memoryAuditRecorder{}
	// RecordStreamChunks 已废弃：即使旧配置开启，也只落一条最终事件。
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: rec, RecordStreamChunks: true})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	var requestSeen, doneSeen, chunkSeen bool
	for _, event := range events {
		switch event.Event {
		case audit.EventRequest:
			requestSeen = true
			if len(event.Body) != 0 {
				t.Fatalf("request body should be empty, got %s", event.Body)
			}
		case audit.EventStreamChunk:
			chunkSeen = true
		case audit.EventStreamDone:
			doneSeen = true
			if event.Status != http.StatusOK || event.Provider != "fake-provider" {
				t.Fatalf("done audit = %#v", event)
			}
			if event.Summary == nil || !event.Summary.Stream {
				t.Fatalf("done summary = %#v", event.Summary)
			}
		}
	}
	if !requestSeen || !doneSeen {
		t.Fatalf("events = %#v", events)
	}
	if chunkSeen {
		t.Fatalf("stream chunks must not be audited: %#v", events)
	}
}

func TestChatCompletionsStreamRecordsUsageMetrics(t *testing.T) {
	handler := newPricingTestHandler(&usageStreamProvider{}, router.TokenPricing{
		PromptUSDPer1MTokens:     1000000,
		CompletionUSDPer1MTokens: 2000000,
	})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := rr.Body.String()
	if !strings.Contains(text, `"usage":{"prompt_tokens":3,"completion_tokens":5,"total_tokens":8}`) {
		t.Fatalf("missing usage chunk: %s", text)
	}
	for _, want := range []string{
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="prompt",client="default"} 3`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="completion",client="default"} 5`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="default"} 8`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="prompt",client="default"} 3.000000000`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="completion",client="default"} 10.000000000`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="default"} 13.000000000`,
	} {
		assertMetricsContains(t, handler, want)
	}
}

func TestChatCompletionsStreamFallsBackOnOpenError(t *testing.T) {
	primary := fake.New()
	primary.StreamErr = errors.New("stream connect failed")
	fallback := fake.New()
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := rr.Body.String()
	if !strings.Contains(text, `"model":"test-model"`) {
		t.Fatalf("missing external model in fallback stream: %s", text)
	}
	if !strings.Contains(text, "data: [DONE]\n\n") {
		t.Fatalf("missing DONE event: %s", text)
	}

	assertMetricsContains(t, handler, `open_ai_gateway_provider_fallbacks_total{path="/v1/chat/completions",model="test-model",from_provider="primary-provider",to_provider="backup-provider",client="default"} 1`)
}

func TestChatCompletionsStreamSkipsUnhealthyProvider(t *testing.T) {
	primary := &countingProvider{err: errors.New("stream connect failed")}
	fallback := fake.New()
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	for i := 0; i < 2; i++ {
		rr := doJSON(handler, body, true)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i, rr.Code, rr.Body.String())
		}
	}
	if calls := primary.ChatCalls(); calls != 2 {
		t.Fatalf("primary calls before circuit = %d, want 2", calls)
	}

	rr := doJSON(handler, body, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if calls := primary.ChatCalls(); calls != 2 {
		t.Fatalf("primary was called while unhealthy: calls = %d", calls)
	}
	assertMetricsContains(t, handler, `open_ai_gateway_provider_circuit_open_total{path="/v1/chat/completions",model="test-model",provider="primary-provider",client="default"} 1`)
}

func TestChatCompletionsInvalidJSON(t *testing.T) {
	handler := newTestHandler(fake.New())

	rr := doJSON(handler, `{`, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestChatCompletionsRequiresJSONContentType(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	missing := doJSONWithContentType(handler, body, true, "")
	assertError(t, missing, http.StatusUnsupportedMediaType, "invalid_request_error")

	text := doJSONWithContentType(handler, body, true, "text/plain")
	assertError(t, text, http.StatusUnsupportedMediaType, "invalid_request_error")

	withCharset := doJSONWithContentType(handler, body, true, "application/json; charset=utf-8")
	if withCharset.Code != http.StatusOK {
		t.Fatalf("charset status = %d, body = %s", withCharset.Code, withCharset.Body.String())
	}
}

func TestChatCompletionsRejectsTrailingJSON(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}{}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestChatCompletionsBodyTooLarge(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		MaxBodyBytes: 8,
	})

	rr := doJSON(handler, `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`, true)

	assertError(t, rr, http.StatusRequestEntityTooLarge, "invalid_request_error")
}

func TestChatCompletionsPreservesExtraRequestFields(t *testing.T) {
	p := &captureProvider{}
	handler := newTestHandler(p)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"auto","response_format":{"type":"json_object"}}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if p.chatReq.Model != "upstream-test-model" {
		t.Fatalf("model = %q", p.chatReq.Model)
	}
	if string(p.chatReq.Extra["tools"]) == "" {
		t.Fatal("tools field was not preserved")
	}
	if string(p.chatReq.Extra["tool_choice"]) != `"auto"` {
		t.Fatalf("tool_choice = %s", p.chatReq.Extra["tool_choice"])
	}
	if string(p.chatReq.Extra["response_format"]) != `{"type":"json_object"}` {
		t.Fatalf("response_format = %s", p.chatReq.Extra["response_format"])
	}
}

func TestChatCompletionsMissingModel(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestChatCompletionsMissingMessages(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model"}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestAuditChatCompletionsValidationError(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: rec})
	body := `{"model":"test-model"}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
	events := rec.Events()
	if len(events) != 1 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != audit.EventError || events[0].Status != http.StatusBadRequest {
		t.Fatalf("error audit = %#v", events[0])
	}
	if events[0].Path != "/v1/chat/completions" || events[0].ExternalModel != "test-model" {
		t.Fatalf("error audit labels = %#v", events[0])
	}
	// 错误事件只记录结构化摘要，不落错误正文。
	if len(events[0].Body) != 0 {
		t.Fatalf("error body should be empty, got %s", events[0].Body)
	}
}

func TestChatCompletionsMissingMessageRole(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","messages":[{"content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestChatCompletionsMissingMessageContent(t *testing.T) {
	handler := newTestHandler(fake.New())
	// content field completely missing (not even empty string)
	body := `{"model":"test-model","messages":[{"role":"user"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestChatCompletionsUnauthorized(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, false)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestChatCompletionsModelNotFound(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"unknown","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
}

func TestChatCompletionsProviderError(t *testing.T) {
	p := fake.New()
	p.Err = errors.New("upstream failed")
	handler := newTestHandler(p)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadGateway, "server_error")
}

func TestChatCompletionsFallsBackOnProviderError(t *testing.T) {
	primary := fake.New()
	primary.Err = errors.New("upstream failed")
	fallback := &captureProvider{}
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got compat.ChatCompletionResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Model != "test-model" {
		t.Fatalf("model = %q", got.Model)
	}
	if fallback.chatReq.Model != "backup-test-model" {
		t.Fatalf("fallback model = %q", fallback.chatReq.Model)
	}

	assertMetricsContains(t, handler, `open_ai_gateway_provider_fallbacks_total{path="/v1/chat/completions",model="test-model",from_provider="primary-provider",to_provider="backup-provider",client="default"} 1`)
}

func TestChatCompletionsFallbackUsesFallbackPricing(t *testing.T) {
	primary := fake.New()
	primary.Err = errors.New("upstream failed")
	fallback := fake.New()
	handler := newFallbackPricingTestHandler(primary, fallback)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	assertMetricsContains(t, handler, `open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="backup-provider",type="prompt",client="default"} 3.000000000`)
	assertMetricsContains(t, handler, `open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="backup-provider",type="completion",client="default"} 4.000000000`)
	assertMetricsNotContains(t, handler, `open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="primary-provider"`)
}

func TestChatCompletionsSkipsUnhealthyProvider(t *testing.T) {
	primary := &countingProvider{err: errors.New("upstream failed")}
	fallback := &captureProvider{}
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	for i := 0; i < 2; i++ {
		rr := doJSON(handler, body, true)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i, rr.Code, rr.Body.String())
		}
	}
	if calls := primary.ChatCalls(); calls != 2 {
		t.Fatalf("primary calls before circuit = %d, want 2", calls)
	}

	rr := doJSON(handler, body, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if calls := primary.ChatCalls(); calls != 2 {
		t.Fatalf("primary was called while unhealthy: calls = %d", calls)
	}
	assertMetricsContains(t, handler, `open_ai_gateway_provider_circuit_open_total{path="/v1/chat/completions",model="test-model",provider="primary-provider",client="default"} 1`)
	assertMetricsContains(t, handler, `open_ai_gateway_provider_health_status{provider="primary-provider",state="healthy"} 0`)
	assertMetricsContains(t, handler, `open_ai_gateway_provider_health_status{provider="primary-provider",state="unhealthy"} 1`)
}

func TestChatCompletionsProviderHealthRecoversAfterCooldown(t *testing.T) {
	primary := &countingProvider{err: errors.New("upstream failed"), responseText: "primary ok"}
	fallback := &captureProvider{}
	handler := newFallbackTestHandlerWithOptions(primary, fallback, api.Options{
		ProviderHealthOptions: api.ProviderHealthOptions{
			FailureThreshold: 2,
			Cooldown:         time.Millisecond,
		},
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	for i := 0; i < 2; i++ {
		rr := doJSON(handler, body, true)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i, rr.Code, rr.Body.String())
		}
	}
	primary.SetError(nil)
	time.Sleep(5 * time.Millisecond)

	rr := doJSON(handler, body, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got compat.ChatCompletionResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if string(got.Choices[0].Message.Content) != `"primary ok"` {
		t.Fatalf("response content = %s", got.Choices[0].Message.Content)
	}
	if calls := primary.ChatCalls(); calls != 3 {
		t.Fatalf("primary calls after recovery = %d, want 3", calls)
	}
	assertMetricsContains(t, handler, `open_ai_gateway_provider_health_status{provider="primary-provider",state="healthy"} 1`)
	assertMetricsContains(t, handler, `open_ai_gateway_provider_health_status{provider="primary-provider",state="unhealthy"} 0`)
}

func TestChatCompletionsDoesNotFallBackOnInvalidRequest(t *testing.T) {
	primary := fake.New()
	primary.Err = compat.InvalidRequest("upstream rejected request", "body")
	fallback := &captureProvider{}
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
	if fallback.chatReq.Model != "" {
		t.Fatalf("fallback was called with model %q", fallback.chatReq.Model)
	}
	assertMetricsNotContains(t, handler, "open_ai_gateway_provider_fallbacks_total{")
}

func TestChatCompletionsProviderTimeout(t *testing.T) {
	handler := newTestHandlerWithOptions(&slowProvider{}, api.Options{
		RequestTimeout: 10 * time.Millisecond,
		StreamTimeout:  time.Second,
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusGatewayTimeout, "server_error")
}

func TestChatCompletionsRateLimit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewRateLimiter(1),
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doJSON(handler, body, true)

	assertError(t, second, http.StatusTooManyRequests, "rate_limit_error")
	assertRetryAfterBetween(t, second, 1, 60)
	assertMetricsContains(t, handler, `open_ai_gateway_rate_limit_rejections_total{path="/v1/chat/completions",client="default",level="client"} 1`)
}

func TestHealthzBypassesRateLimit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewRateLimiter(1),
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doJSON(handler, body, true)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestReadyzBypassesRateLimit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewRateLimiter(1),
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doJSON(handler, body, true)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("readyz status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestVersionBypassesRateLimit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewRateLimiter(1),
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doJSON(handler, body, true)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("version status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestMetricsDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); !strings.Contains(got, "text/plain") {
		t.Fatalf("content-type = %q", got)
	}
	if !strings.Contains(rr.Body.String(), "open_ai_gateway_http_requests_total") {
		t.Fatalf("missing metrics: %s", rr.Body.String())
	}
}

func TestMetricsHeadDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/metrics", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); !strings.Contains(got, "text/plain") {
		t.Fatalf("content-type = %q", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := newTestHandler(fake.New())

	health := httptest.NewRecorder()
	handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	assertNoSniff(t, health)

	metrics := httptest.NewRecorder()
	handler.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	assertNoSniff(t, metrics)

	unauthorized := doJSON(handler, `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`, false)
	assertNoSniff(t, unauthorized)
}

func TestMetricsRecordsRequests(t *testing.T) {
	handler := newPricingTestHandler(fake.New(), router.TokenPricing{
		PromptUSDPer1MTokens:     1000000,
		CompletionUSDPer1MTokens: 2000000,
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	ok := doJSON(handler, body, true)
	if ok.Code != http.StatusOK {
		t.Fatalf("ok status = %d, body = %s", ok.Code, ok.Body.String())
	}
	bad := doJSON(handler, `{`, true)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d, body = %s", bad.Code, bad.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	text := rr.Body.String()
	for _, want := range []string{
		`open_ai_gateway_http_requests_total{method="POST",path="/v1/chat/completions",status="200",client="default"} 1`,
		`open_ai_gateway_http_requests_total{method="POST",path="/v1/chat/completions",status="400",client="default"} 1`,
		`open_ai_gateway_http_request_duration_seconds_total{method="POST",path="/v1/chat/completions",status="200",client="default"}`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="prompt",client="default"} 1`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="completion",client="default"} 1`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="default"} 2`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="prompt",client="default"} 1.000000000`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="completion",client="default"} 2.000000000`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="default"} 3.000000000`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %s: %s", want, text)
		}
	}
}

func TestMetricsAndLogsIncludeClientLabelWithoutToken(t *testing.T) {
	var logs bytes.Buffer
	handler := newCredentialTestHandler(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)))
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	alpha := doJSONWithKey(handler, body, "alpha-secret")
	if alpha.Code != http.StatusOK {
		t.Fatalf("alpha status = %d, body = %s", alpha.Code, alpha.Body.String())
	}
	beta := doJSONWithKey(handler, body, "beta-secret")
	if beta.Code != http.StatusOK {
		t.Fatalf("beta status = %d, body = %s", beta.Code, beta.Body.String())
	}

	metrics := collectMetrics(t, handler)
	for _, want := range []string{
		`open_ai_gateway_http_requests_total{method="POST",path="/v1/chat/completions",status="200",client="alpha"} 1`,
		`open_ai_gateway_http_requests_total{method="POST",path="/v1/chat/completions",status="200",client="beta"} 1`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="alpha"} 2`,
		`open_ai_gateway_tokens_total{path="/v1/chat/completions",model="test-model",provider="fake-provider",type="total",client="beta"} 2`,
	} {
		if !strings.Contains(metrics, want) {
			t.Fatalf("metrics missing %s: %s", want, metrics)
		}
	}
	text := logs.String()
	for _, want := range []string{`"client":"alpha"`, `"client":"beta"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("logs missing %s: %s", want, text)
		}
	}
	for _, secret := range []string{"alpha-secret", "beta-secret"} {
		if strings.Contains(text, secret) || strings.Contains(metrics, secret) {
			t.Fatalf("secret leaked: logs=%s metrics=%s", text, metrics)
		}
	}
}

func TestProviderFallbackMetricsIncludeClientLabel(t *testing.T) {
	primary := fake.New()
	primary.Err = errors.New("upstream failed")
	handler := newCredentialFallbackTestHandler(primary, fake.New())
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	alpha := doJSONWithKey(handler, body, "alpha-secret")
	if alpha.Code != http.StatusOK {
		t.Fatalf("alpha status = %d, body = %s", alpha.Code, alpha.Body.String())
	}
	beta := doJSONWithKey(handler, body, "beta-secret")
	if beta.Code != http.StatusOK {
		t.Fatalf("beta status = %d, body = %s", beta.Code, beta.Body.String())
	}

	assertMetricsContains(t, handler, `open_ai_gateway_provider_fallbacks_total{path="/v1/chat/completions",model="test-model",from_provider="primary-provider",to_provider="backup-provider",client="alpha"} 1`)
	assertMetricsContains(t, handler, `open_ai_gateway_provider_fallbacks_total{path="/v1/chat/completions",model="test-model",from_provider="primary-provider",to_provider="backup-provider",client="beta"} 1`)
}

func TestMetricsRecordsEmbeddingUsage(t *testing.T) {
	handler := newPricingTestHandler(fake.New(), router.TokenPricing{
		PromptUSDPer1MTokens:     1000000,
		CompletionUSDPer1MTokens: 2000000,
	})
	body := `{"model":"test-model","input":"hello"}`

	ok := doEmbeddingsJSON(handler, body, true)
	if ok.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", ok.Code, ok.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	text := rr.Body.String()
	for _, want := range []string{
		`open_ai_gateway_tokens_total{path="/v1/embeddings",model="test-model",provider="fake-provider",type="prompt",client="default"} 1`,
		`open_ai_gateway_tokens_total{path="/v1/embeddings",model="test-model",provider="fake-provider",type="total",client="default"} 1`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/embeddings",model="test-model",provider="fake-provider",type="prompt",client="default"} 1.000000000`,
		`open_ai_gateway_token_cost_usd_total{path="/v1/embeddings",model="test-model",provider="fake-provider",type="total",client="default"} 1.000000000`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %s: %s", want, text)
		}
	}
	if strings.Contains(text, `open_ai_gateway_tokens_total{path="/v1/embeddings",model="test-model",provider="fake-provider",type="completion"}`) {
		t.Fatalf("metrics recorded zero completion tokens: %s", text)
	}
}

func TestMetricsNormalizesUnknownPaths(t *testing.T) {
	handler := newTestHandler(fake.New())

	for _, path := range []string{"/v1/unknown-one", "/v1/unknown-two"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	text := rr.Body.String()
	want := `open_ai_gateway_http_requests_total{method="GET",path="/__unknown__",status="404",client="default"} 2`
	if !strings.Contains(text, want) {
		t.Fatalf("metrics missing %s: %s", want, text)
	}
	for _, rawPath := range []string{"/v1/unknown-one", "/v1/unknown-two"} {
		if strings.Contains(text, rawPath) {
			t.Fatalf("metrics leaked raw unknown path %q: %s", rawPath, text)
		}
	}
}

func TestMetricsKeepsKnownPathForMethodNotAllowed(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsRR := httptest.NewRecorder()
	handler.ServeHTTP(metricsRR, metricsReq)

	want := `open_ai_gateway_http_requests_total{method="GET",path="/v1/chat/completions",status="405",client="default"} 1`
	if !strings.Contains(metricsRR.Body.String(), want) {
		t.Fatalf("metrics missing %s: %s", want, metricsRR.Body.String())
	}
}

func TestMetricsBypassesRateLimit(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		RateLimiter: middleware.NewRateLimiter(1),
	})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := doJSON(handler, body, true)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestChatCompletionsStreamUsesStreamTimeout(t *testing.T) {
	handler := newTestHandlerWithOptions(&delayedStreamProvider{}, api.Options{
		RequestTimeout: time.Nanosecond,
		StreamTimeout:  time.Second,
	})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("missing DONE event: %s", rr.Body.String())
	}
}

func TestChatCompletionsStreamTimeoutMarksProviderFailure(t *testing.T) {
	fallback := &countingProvider{}
	handler := newFallbackTestHandlerWithOptions(&delayedStreamProvider{}, fallback, api.Options{
		StreamTimeout: 5 * time.Millisecond,
		ProviderHealthOptions: api.ProviderHealthOptions{
			FailureThreshold: 1,
			Cooldown:         time.Minute,
		},
	})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	first := doJSON(handler, body, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	if strings.Contains(first.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("first stream unexpectedly completed: %s", first.Body.String())
	}

	second := doJSON(handler, body, true)
	if second.Code != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("second stream did not use fallback: %s", second.Body.String())
	}
	if calls := fallback.ChatCalls(); calls != 1 {
		t.Fatalf("fallback stream calls = %d, want 1", calls)
	}
	assertMetricsContains(t, handler, `open_ai_gateway_provider_circuit_open_total{path="/v1/chat/completions",model="test-model",provider="primary-provider",client="default"} 1`)
}

func TestChatCompletionsClientCancelClosesStream(t *testing.T) {
	p := newBlockingProvider()
	handler := newTestHandler(p)
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(rr, req)
		close(done)
	}()

	select {
	case <-p.stream.entered:
	case <-time.After(time.Second):
		t.Fatal("stream Next was not entered")
	}
	cancel()

	select {
	case <-p.stream.closed:
	case <-time.After(time.Second):
		t.Fatal("stream was not closed after client cancellation")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not return after client cancellation")
	}
}

func TestModelsOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"id":"test-model"`) {
		t.Fatalf("missing model: %s", rr.Body.String())
	}
}

func TestRetrieveModelOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/models/test-model", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var model compat.Model
	if err := json.Unmarshal(rr.Body.Bytes(), &model); err != nil {
		t.Fatalf("decode model: %v", err)
	}
	if model.ID != "test-model" || model.Object != "model" || model.OwnedBy != "open-ai-gateway" {
		t.Fatalf("model = %#v", model)
	}
}

func TestRetrieveModelHeadOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/v1/models/test-model", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || rr.Body.Len() != 0 {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestRetrieveModelRequiresAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/models/test-model", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestRetrieveModelNotFound(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/models/missing", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
}

func TestRetrieveModelRespectsClientAllowlist(t *testing.T) {
	handler, _ := newClientModelAccessTestHandler()
	for _, tc := range []struct {
		model string
		want  int
	}{{"test-model", http.StatusOK}, {"other-model", http.StatusNotFound}} {
		req := httptest.NewRequest(http.MethodGet, "/v1/models/"+tc.model, nil)
		req.Header.Set("Authorization", "Bearer alpha-secret")
		rr := httptest.NewRecorder()

		handler.ServeHTTP(rr, req)

		if rr.Code != tc.want {
			t.Fatalf("model %q status = %d, body = %s", tc.model, rr.Code, rr.Body.String())
		}
	}
}

func TestRetrieveModelMethodNotAllowed(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodPost, "/v1/models/test-model", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")
	if got := rr.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("allow = %q", got)
	}
}

func TestModelsFilteredByClientAccess(t *testing.T) {
	handler, _ := newClientModelAccessTestHandler()

	alphaReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	alphaReq.Header.Set("Authorization", "Bearer alpha-secret")
	alphaRR := httptest.NewRecorder()
	handler.ServeHTTP(alphaRR, alphaReq)

	if alphaRR.Code != http.StatusOK {
		t.Fatalf("alpha status = %d, body = %s", alphaRR.Code, alphaRR.Body.String())
	}
	if !strings.Contains(alphaRR.Body.String(), `"id":"test-model"`) {
		t.Fatalf("alpha missing allowed model: %s", alphaRR.Body.String())
	}
	if strings.Contains(alphaRR.Body.String(), `"id":"other-model"`) {
		t.Fatalf("alpha saw disallowed model: %s", alphaRR.Body.String())
	}

	betaReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	betaReq.Header.Set("Authorization", "Bearer beta-secret")
	betaRR := httptest.NewRecorder()
	handler.ServeHTTP(betaRR, betaReq)

	if betaRR.Code != http.StatusOK {
		t.Fatalf("beta status = %d, body = %s", betaRR.Code, betaRR.Body.String())
	}
	if !strings.Contains(betaRR.Body.String(), `"id":"test-model"`) || !strings.Contains(betaRR.Body.String(), `"id":"other-model"`) {
		t.Fatalf("beta models = %s", betaRR.Body.String())
	}
}

func TestChatCompletionsRejectsClientDisallowedModel(t *testing.T) {
	handler, provider := newClientModelAccessTestHandler()
	body := `{"model":"other-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSONWithKey(handler, body, "alpha-secret")

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	if calls := provider.ChatCalls(); calls != 0 {
		t.Fatalf("provider chat calls = %d", calls)
	}
}

func TestChatCompletionsStreamRejectsClientDisallowedModel(t *testing.T) {
	handler, provider := newClientModelAccessTestHandler()
	body := `{"model":"other-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSONWithKey(handler, body, "alpha-secret")

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	if calls := provider.ChatCalls(); calls != 0 {
		t.Fatalf("provider chat calls = %d", calls)
	}
}

func TestEmbeddingsRejectsClientDisallowedModel(t *testing.T) {
	handler, provider := newClientModelAccessTestHandler()
	body := `{"model":"other-model","input":"hello"}`

	rr := doEmbeddingsJSONWithKey(handler, body, "alpha-secret")

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	if calls := provider.EmbeddingCalls(); calls != 0 {
		t.Fatalf("provider embedding calls = %d", calls)
	}
}

func TestModelsHeadRequiresAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/v1/models", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestModelsHeadOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestUnknownRouteReturnsJSONError(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/unknown", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestUnknownRouteRequiresAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/unknown", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestKnownRouteWrongMethodReturnsJSONError(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")
	if got := rr.Header().Get("Allow"); got != "POST" {
		t.Fatalf("allow = %q", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestKnownRouteWrongMethodRequiresAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestEmbeddingsWrongMethodReturnsJSONError(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/embeddings", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")
	if got := rr.Header().Get("Allow"); got != "POST" {
		t.Fatalf("allow = %q", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestEmbeddingsWrongMethodRequiresAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/v1/embeddings", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestPublicRouteWrongMethodReturnsJSONError(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")
	if got := rr.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("allow = %q", got)
	}
}

func TestHealthzDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}

func TestHealthzHeadDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/healthz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestReadyzDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"status":"ready"`) {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"models":1`) {
		t.Fatalf("missing model count: %s", rr.Body.String())
	}
}

func TestReadyzHeadDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/readyz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestReadyzReturnsUnavailableWithoutModels(t *testing.T) {
	modelRouter := router.NewModelRouter(nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := api.NewServer(modelRouter, testAPIKey, logger).Handler()
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"status":"not_ready"`) {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}

func TestReadyzHeadReturnsUnavailableWithoutModels(t *testing.T) {
	modelRouter := router.NewModelRouter(nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := api.NewServer(modelRouter, testAPIKey, logger).Handler()
	req := httptest.NewRequest(http.MethodHead, "/readyz", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestVersionDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodGet, "/version", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	for _, want := range []string{`"version":"dev"`, `"commit":"unknown"`, `"build_time":"unknown"`} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("version response missing %s: %s", want, rr.Body.String())
		}
	}
}

func TestVersionHeadDoesNotRequireAuth(t *testing.T) {
	handler := newTestHandler(fake.New())
	req := httptest.NewRequest(http.MethodHead, "/version", nil)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("HEAD response body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type = %q", got)
	}
}

func TestEmbeddingsOK(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","input":"hello"}`

	rr := doEmbeddingsJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got compat.EmbeddingResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Object != "list" || got.Model != "test-model" {
		t.Fatalf("unexpected response: %+v", got)
	}
	if len(got.Data) != 1 || len(got.Data[0].Embedding) == 0 {
		t.Fatalf("missing embedding data: %+v", got.Data)
	}
}

func TestAuditEmbeddings(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: rec})
	body := `{"model":"test-model","input":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	if len(events) != 2 {
		t.Fatalf("events = %#v", events)
	}
	if events[0].Event != audit.EventRequest || events[0].Path != "/v1/embeddings" {
		t.Fatalf("request audit = %#v", events[0])
	}
	if strings.Contains(string(events[0].Body), `"input"`) {
		t.Fatalf("request body should not contain raw input: %s", events[0].Body)
	}
	if events[0].Summary == nil || events[0].Summary.Model != "test-model" {
		t.Fatalf("request summary = %#v", events[0].Summary)
	}
	if events[1].Event != audit.EventResponse || events[1].Status != http.StatusOK {
		t.Fatalf("response audit = %#v", events[1])
	}
	if events[1].Provider != "fake-provider" || events[1].UpstreamModel != "upstream-test-model" {
		t.Fatalf("response route labels = %#v", events[1])
	}
	if strings.Contains(string(events[1].Body), `"embedding"`) {
		t.Fatalf("response body should not contain raw embedding: %s", events[1].Body)
	}
}

func TestEmbeddingsMissingInput(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model"}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestEmbeddingsEmptyInput(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","input":"   "}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestEmbeddingsRequiresJSONContentType(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","input":"hello"}`

	missing := doEmbeddingsJSONWithContentType(handler, body, true, "")
	assertError(t, missing, http.StatusUnsupportedMediaType, "invalid_request_error")

	text := doEmbeddingsJSONWithContentType(handler, body, true, "text/plain")
	assertError(t, text, http.StatusUnsupportedMediaType, "invalid_request_error")

	withCharset := doEmbeddingsJSONWithContentType(handler, body, true, "application/json; charset=utf-8")
	if withCharset.Code != http.StatusOK {
		t.Fatalf("charset status = %d, body = %s", withCharset.Code, withCharset.Body.String())
	}
}

func TestEmbeddingsRejectsTrailingJSON(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"test-model","input":"hello"}{}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestEmbeddingsBodyTooLarge(t *testing.T) {
	handler := newTestHandlerWithOptions(fake.New(), api.Options{
		MaxBodyBytes: 8,
	})

	rr := doEmbeddingsJSON(handler, `{"model":"test-model","input":"hello"}`, true)

	assertError(t, rr, http.StatusRequestEntityTooLarge, "invalid_request_error")
}

func TestEmbeddingsPreservesExtraRequestFields(t *testing.T) {
	p := &captureProvider{}
	handler := newTestHandler(p)
	body := `{"model":"test-model","input":"hello","dimensions":512}`

	rr := doEmbeddingsJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if p.embeddingReq.Model != "upstream-test-model" {
		t.Fatalf("model = %q", p.embeddingReq.Model)
	}
	if string(p.embeddingReq.Extra["dimensions"]) != `512` {
		t.Fatalf("dimensions = %s", p.embeddingReq.Extra["dimensions"])
	}
}

func TestEmbeddingsModelNotFound(t *testing.T) {
	handler := newTestHandler(fake.New())
	body := `{"model":"unknown","input":"hello"}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
}

func TestEmbeddingsProviderError(t *testing.T) {
	p := fake.New()
	p.Err = errors.New("upstream failed")
	handler := newTestHandler(p)
	body := `{"model":"test-model","input":"hello"}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusBadGateway, "server_error")
}

func TestEmbeddingsFallsBackOnProviderError(t *testing.T) {
	primary := fake.New()
	primary.Err = errors.New("upstream failed")
	fallback := &captureProvider{}
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","input":"hello"}`

	rr := doEmbeddingsJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got compat.EmbeddingResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Model != "test-model" {
		t.Fatalf("model = %q", got.Model)
	}
	if fallback.embeddingReq.Model != "backup-test-model" {
		t.Fatalf("fallback model = %q", fallback.embeddingReq.Model)
	}

	assertMetricsContains(t, handler, `open_ai_gateway_provider_fallbacks_total{path="/v1/embeddings",model="test-model",from_provider="primary-provider",to_provider="backup-provider",client="default"} 1`)
}

func TestEmbeddingsSkipsUnhealthyProvider(t *testing.T) {
	primary := &countingProvider{err: errors.New("upstream failed")}
	fallback := &captureProvider{}
	handler := newFallbackTestHandler(primary, fallback)
	body := `{"model":"test-model","input":"hello"}`

	for i := 0; i < 2; i++ {
		rr := doEmbeddingsJSON(handler, body, true)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i, rr.Code, rr.Body.String())
		}
	}
	if calls := primary.EmbeddingCalls(); calls != 2 {
		t.Fatalf("primary calls before circuit = %d, want 2", calls)
	}

	rr := doEmbeddingsJSON(handler, body, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if calls := primary.EmbeddingCalls(); calls != 2 {
		t.Fatalf("primary was called while unhealthy: calls = %d", calls)
	}
	assertMetricsContains(t, handler, `open_ai_gateway_provider_circuit_open_total{path="/v1/embeddings",model="test-model",provider="primary-provider",client="default"} 1`)
	assertMetricsContains(t, handler, `open_ai_gateway_provider_health_status{provider="primary-provider",state="unhealthy"} 1`)
}

func TestChatCompletionsRejectsEmbeddingOnlyModel(t *testing.T) {
	handler := newCapabilityTestHandler(fake.New())
	body := `{"model":"embedding-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
}

func TestEmbeddingsRejectsChatOnlyModel(t *testing.T) {
	handler := newCapabilityTestHandler(fake.New())
	body := `{"model":"chat-model","input":"hello"}`

	rr := doEmbeddingsJSON(handler, body, true)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
}

func TestAccessLogIncludesRouteFields(t *testing.T) {
	var logs bytes.Buffer
	handler := newTestHandlerWithLogger(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := logs.String()
	for _, want := range []string{
		`"external_model":"test-model"`,
		`"provider":"fake-provider"`,
		`"upstream_model":"upstream-test-model"`,
		`"stream":false`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("log missing %s: %s", want, text)
		}
	}
	if strings.Contains(text, "Bearer") || strings.Contains(text, testAPIKey) {
		t.Fatalf("log leaked auth material: %s", text)
	}
}

func TestAccessLogIncludesErrorType(t *testing.T) {
	var logs bytes.Buffer
	handler := newTestHandlerWithLogger(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{})
	body := `{"model":"unknown","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := logs.String()
	if !strings.Contains(text, `"error_type":"invalid_request_error"`) {
		t.Fatalf("log missing error type: %s", text)
	}
	if !strings.Contains(text, `"external_model":"unknown"`) {
		t.Fatalf("log missing external model: %s", text)
	}
}

func TestAccessLogIncludesAuthErrorWithoutToken(t *testing.T) {
	var logs bytes.Buffer
	handler := newTestHandlerWithLogger(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, false)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := logs.String()
	if !strings.Contains(text, `"error_type":"authentication_error"`) {
		t.Fatalf("log missing error type: %s", text)
	}
	if strings.Contains(text, "Bearer") || strings.Contains(text, testAPIKey) {
		t.Fatalf("log leaked auth material: %s", text)
	}
}

func TestAccessLogNormalizesUnknownPath(t *testing.T) {
	var logs bytes.Buffer
	handler := newTestHandlerWithLogger(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{})
	req := httptest.NewRequest(http.MethodGet, "/v1/probe/123", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	assertError(t, rr, http.StatusNotFound, "invalid_request_error")
	text := logs.String()
	if !strings.Contains(text, `"path":"/__unknown__"`) {
		t.Fatalf("log missing normalized path: %s", text)
	}
	if !strings.Contains(text, `"raw_path":"/v1/probe/123"`) {
		t.Fatalf("log missing raw_path for unknown path: %s", text)
	}
}

func TestAccessLogStreamStatus(t *testing.T) {
	var logs bytes.Buffer
	handler := newTestHandlerWithLogger(fake.New(), slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	text := logs.String()
	if !strings.Contains(text, `"status":200`) {
		t.Fatalf("log missing status: %s", text)
	}
	if !strings.Contains(text, `"stream":true`) {
		t.Fatalf("log missing stream flag: %s", text)
	}
}

func newTestHandler(p provider.Provider) http.Handler {
	return newTestHandlerWithOptions(p, api.Options{})
}

type memoryAuditRecorder struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *memoryAuditRecorder) Record(ctx context.Context, event audit.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *memoryAuditRecorder) Close() error {
	return nil
}

func (r *memoryAuditRecorder) Events() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Event(nil), r.events...)
}

func newTestHandlerWithOptions(p provider.Provider, opts api.Options) http.Handler {
	return newTestHandlerWithLogger(p, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
}

func newTestHandlerWithLogger(p provider.Provider, logger *slog.Logger, opts api.Options) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "fake-provider",
		Provider:      p,
	}})
	return api.NewServer(modelRouter, testAPIKey, logger, opts).Handler()
}

func newPricingTestHandler(p provider.Provider, pricing router.TokenPricing) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "fake-provider",
		Provider:      p,
		Pricing:       pricing,
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewServer(modelRouter, testAPIKey, logger).Handler()
}

func newCredentialTestHandler(p provider.Provider, logger *slog.Logger) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "fake-provider",
		Provider:      p,
	}})
	return api.NewServer(modelRouter, "", logger, api.Options{
		Credentials: []middleware.AuthCredential{
			{Client: "alpha", APIKey: "alpha-secret"},
			{Client: "beta", APIKey: "beta-secret"},
		},
	}).Handler()
}

func newCredentialFallbackTestHandler(primary provider.Provider, fallback provider.Provider) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "primary-provider",
		Provider:      primary,
		Fallbacks: []router.ProviderRoute{{
			UpstreamModel: "backup-test-model",
			ProviderName:  "backup-provider",
			Provider:      fallback,
		}},
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewServer(modelRouter, "", logger, api.Options{
		Credentials: []middleware.AuthCredential{
			{Client: "alpha", APIKey: "alpha-secret"},
			{Client: "beta", APIKey: "beta-secret"},
		},
	}).Handler()
}

func newClientModelAccessTestHandler() (http.Handler, *countingProvider) {
	p := &countingProvider{}
	modelRouter := router.NewModelRouter([]router.ModelRoute{
		{
			ExternalModel: "test-model",
			UpstreamModel: "upstream-test-model",
			ProviderName:  "fake-provider",
			Provider:      p,
		},
		{
			ExternalModel: "other-model",
			UpstreamModel: "upstream-other-model",
			ProviderName:  "fake-provider",
			Provider:      p,
		},
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := api.NewServer(modelRouter, "", logger, api.Options{
		Credentials: []middleware.AuthCredential{
			{Client: "alpha", APIKey: "alpha-secret"},
			{Client: "beta", APIKey: "beta-secret"},
		},
		ClientModels: map[string][]string{
			"alpha": {"test-model"},
		},
	}).Handler()
	return handler, p
}

func newFallbackTestHandler(primary provider.Provider, fallback provider.Provider) http.Handler {
	return newFallbackTestHandlerWithOptions(primary, fallback, api.Options{})
}

func newFallbackTestHandlerWithOptions(primary provider.Provider, fallback provider.Provider, opts api.Options) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "primary-provider",
		Provider:      primary,
		Fallbacks: []router.ProviderRoute{{
			UpstreamModel: "backup-test-model",
			ProviderName:  "backup-provider",
			Provider:      fallback,
		}},
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewServer(modelRouter, testAPIKey, logger, opts).Handler()
}

func newFallbackPricingTestHandler(primary provider.Provider, fallback provider.Provider) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "test-model",
		UpstreamModel: "upstream-test-model",
		ProviderName:  "primary-provider",
		Provider:      primary,
		Pricing: router.TokenPricing{
			PromptUSDPer1MTokens:     1000000,
			CompletionUSDPer1MTokens: 2000000,
		},
		Fallbacks: []router.ProviderRoute{{
			UpstreamModel: "backup-test-model",
			ProviderName:  "backup-provider",
			Provider:      fallback,
			Pricing: router.TokenPricing{
				PromptUSDPer1MTokens:     3000000,
				CompletionUSDPer1MTokens: 4000000,
			},
		}},
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewServer(modelRouter, testAPIKey, logger).Handler()
}

func newCapabilityTestHandler(p provider.Provider) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{
		{
			ExternalModel: "chat-model",
			UpstreamModel: "upstream-chat-model",
			ProviderName:  "fake-provider",
			Capabilities:  map[string]bool{"chat": true},
			Provider:      p,
		},
		{
			ExternalModel: "embedding-model",
			UpstreamModel: "upstream-embedding-model",
			ProviderName:  "fake-provider",
			Capabilities:  map[string]bool{"embeddings": true},
			Provider:      p,
		},
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return api.NewServer(modelRouter, testAPIKey, logger).Handler()
}

func doJSON(handler http.Handler, body string, auth bool) *httptest.ResponseRecorder {
	return doJSONWithContentType(handler, body, auth, "application/json")
}

func doJSONWithKey(handler http.Handler, body string, apiKey string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func doJSONWithContentType(handler http.Handler, body string, auth bool, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func doEmbeddingsJSON(handler http.Handler, body string, auth bool) *httptest.ResponseRecorder {
	return doEmbeddingsJSONWithContentType(handler, body, auth, "application/json")
}

func doEmbeddingsJSONWithKey(handler http.Handler, body string, apiKey string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func doEmbeddingsJSONWithContentType(handler http.Handler, body string, auth bool, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func assertError(t *testing.T, rr *httptest.ResponseRecorder, status int, typ string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status = %d, want %d, body = %s", rr.Code, status, rr.Body.String())
	}
	var got compat.ErrorResponse
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if got.Error.Type != typ {
		t.Fatalf("error type = %q, want %q", got.Error.Type, typ)
	}
}

func assertMetricsContains(t *testing.T, handler http.Handler, want string) {
	t.Helper()
	text := collectMetrics(t, handler)
	if !strings.Contains(text, want) {
		t.Fatalf("metrics missing %s: %s", want, text)
	}
}

func assertMetricsNotContains(t *testing.T, handler http.Handler, unwanted string) {
	t.Helper()
	text := collectMetrics(t, handler)
	if strings.Contains(text, unwanted) {
		t.Fatalf("metrics unexpectedly contained %s: %s", unwanted, text)
	}
}

func assertRetryAfterBetween(t *testing.T, rr *httptest.ResponseRecorder, minSeconds int, maxSeconds int) {
	t.Helper()
	raw := rr.Header().Get("Retry-After")
	got, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("Retry-After = %q, want integer seconds", raw)
	}
	if got < minSeconds || got > maxSeconds {
		t.Fatalf("Retry-After = %d, want between %d and %d", got, minSeconds, maxSeconds)
	}
}

func collectMetrics(t *testing.T, handler http.Handler) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, body = %s", rr.Code, rr.Body.String())
	}
	return rr.Body.String()
}

func assertNoSniff(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
}

type blockingProvider struct {
	stream *blockingStream
}

func newBlockingProvider() *blockingProvider {
	return &blockingProvider{stream: newBlockingStream()}
}

func (p *blockingProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *blockingProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return p.stream, nil
}

func (p *blockingProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type captureProvider struct {
	chatReq      compat.ChatCompletionRequest
	embeddingReq compat.EmbeddingRequest
}

func (p *captureProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *captureProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.chatReq = req
	return &compat.ChatCompletionResponse{
		ID:      "chatcmpl_capture",
		Object:  "chat.completion",
		Created: 1,
		Model:   req.Model,
		Choices: []compat.ChatCompletionChoice{{
			Index: 0,
			Message: compat.ChatMessage{
				Role:    "assistant",
				Content: json.RawMessage(`"ok"`),
			},
			FinishReason: "stop",
		}},
	}, nil
}

func (p *captureProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	p.embeddingReq = req
	return &compat.EmbeddingResponse{
		Object: "list",
		Model:  req.Model,
		Data: []compat.EmbeddingData{{
			Object:    "embedding",
			Index:     0,
			Embedding: []float64{0.1, 0.2},
		}},
	}, nil
}

func (p *captureProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type countingProvider struct {
	mu             sync.Mutex
	err            error
	responseText   string
	chatCalls      int
	embeddingCalls int
}

func (p *countingProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *countingProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.mu.Lock()
	p.chatCalls++
	err := p.err
	responseText := p.responseText
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if responseText == "" {
		responseText = "ok"
	}
	content, _ := json.Marshal(responseText)
	return &compat.ChatCompletionResponse{
		ID:      "chatcmpl_counting",
		Object:  "chat.completion",
		Created: 1,
		Model:   req.Model,
		Choices: []compat.ChatCompletionChoice{{
			Index: 0,
			Message: compat.ChatMessage{
				Role:    "assistant",
				Content: content,
			},
			FinishReason: "stop",
		}},
	}, nil
}

func (p *countingProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	p.mu.Lock()
	p.chatCalls++
	err := p.err
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return fake.New().StreamChatCompletion(ctx, req)
}

func (p *countingProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	p.mu.Lock()
	p.embeddingCalls++
	err := p.err
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &compat.EmbeddingResponse{
		Object: "list",
		Model:  req.Model,
		Data: []compat.EmbeddingData{{
			Object:    "embedding",
			Index:     0,
			Embedding: []float64{0.1},
		}},
	}, nil
}

func (p *countingProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) SetError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

func (p *countingProvider) ChatCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.chatCalls
}

func (p *countingProvider) EmbeddingCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.embeddingCalls
}

type usageStreamProvider struct{}

func (p *usageStreamProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *usageStreamProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return &usageStream{model: req.Model}, nil
}

func (p *usageStreamProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type usageStream struct {
	model string
	index int
}

func (s *usageStream) Next(ctx context.Context) (*compat.ChatCompletionChunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.index++
	switch s.index {
	case 1:
		return &compat.ChatCompletionChunk{
			ID:      "chatcmpl_usage",
			Object:  "chat.completion.chunk",
			Created: 1,
			Model:   s.model,
			Choices: []compat.ChatCompletionChunkChoice{{
				Index: 0,
				Delta: compat.ChatMessageDelta{Content: "hello"},
			}},
		}, nil
	case 2:
		return &compat.ChatCompletionChunk{
			ID:      "chatcmpl_usage",
			Object:  "chat.completion.chunk",
			Created: 1,
			Model:   s.model,
			Usage: &compat.Usage{
				PromptTokens:     3,
				CompletionTokens: 5,
				TotalTokens:      8,
			},
		}, nil
	default:
		return nil, io.EOF
	}
}

func (s *usageStream) Close() error {
	return nil
}

type blockingStream struct {
	entered chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func newBlockingStream() *blockingStream {
	return &blockingStream{
		entered: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (s *blockingStream) Next(ctx context.Context) (*compat.ChatCompletionChunk, error) {
	s.once.Do(func() { close(s.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *blockingStream) Close() error {
	close(s.closed)
	return nil
}

type slowProvider struct{}

func (p *slowProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *slowProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *slowProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *slowProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type delayedStreamProvider struct{}

func (p *delayedStreamProvider) ListModels(ctx context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *delayedStreamProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) StreamChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return &delayedStream{}, nil
}

func (p *delayedStreamProvider) CreateEmbedding(ctx context.Context, req compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateCompletion(ctx context.Context, req compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) StreamCompletion(ctx context.Context, req compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type delayedStream struct {
	sent bool
}

func (s *delayedStream) Next(ctx context.Context) (*compat.ChatCompletionChunk, error) {
	if s.sent {
		return nil, io.EOF
	}
	select {
	case <-time.After(20 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.sent = true
	return &compat.ChatCompletionChunk{
		ID:      "chatcmpl_delayed",
		Object:  "chat.completion.chunk",
		Created: time.Now().Unix(),
		Model:   "upstream-test-model",
		Choices: []compat.ChatCompletionChunkChoice{{
			Index: 0,
			Delta: compat.ChatMessageDelta{
				Content: "hello",
			},
			FinishReason: nil,
		}},
	}, nil
}

func (s *delayedStream) Close() error {
	return nil
}

// sleepyChatProvider sleeps before returning so audit DurationMS is reliably
// non-zero. When err is set it returns the error after sleeping.
type sleepyChatProvider struct {
	delay time.Duration
	err   error
}

func (p *sleepyChatProvider) ListModels(context.Context) ([]compat.Model, error) {
	return nil, nil
}

func (p *sleepyChatProvider) CreateChatCompletion(ctx context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if p.err != nil {
		return nil, p.err
	}
	content, _ := json.Marshal("ok")
	return &compat.ChatCompletionResponse{
		ID:      "chatcmpl_sleepy",
		Object:  "chat.completion",
		Created: 1,
		Model:   req.Model,
		Choices: []compat.ChatCompletionChoice{{
			Index:   0,
			Message: compat.ChatMessage{Role: "assistant", Content: content},
		}},
	}, nil
}

func (p *sleepyChatProvider) StreamChatCompletion(context.Context, compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateCompletion(context.Context, compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) StreamCompletion(context.Context, compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateEmbedding(context.Context, compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

func TestAuditDurationMSNonStreamResponse(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(&sleepyChatProvider{delay: 15 * time.Millisecond}, api.Options{Audit: rec})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	var responseEvent *audit.Event
	for i := range events {
		if events[i].Event == audit.EventResponse {
			responseEvent = &events[i]
			break
		}
	}
	if responseEvent == nil {
		t.Fatalf("no response audit event; events = %#v", events)
	}
	if responseEvent.DurationMS <= 0 {
		t.Fatalf("response DurationMS = %d, want > 0", responseEvent.DurationMS)
	}
}

func TestAuditDurationMSStreamDone(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(&delayedStreamProvider{}, api.Options{Audit: rec})
	body := `{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	var doneEvent *audit.Event
	for i := range events {
		if events[i].Event == audit.EventStreamDone {
			doneEvent = &events[i]
			break
		}
	}
	if doneEvent == nil {
		t.Fatalf("no stream_done audit event; events = %#v", events)
	}
	if doneEvent.DurationMS <= 0 {
		t.Fatalf("stream_done DurationMS = %d, want > 0", doneEvent.DurationMS)
	}
}

func TestAuditDurationMSError(t *testing.T) {
	rec := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(&sleepyChatProvider{
		delay: 15 * time.Millisecond,
		err:   compat.InvalidRequest("upstream rejected", "body"),
	}, api.Options{Audit: rec})
	body := `{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`

	rr := doJSON(handler, body, true)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	events := rec.Events()
	var errorEvent *audit.Event
	for i := range events {
		if events[i].Event == audit.EventError {
			errorEvent = &events[i]
			break
		}
	}
	if errorEvent == nil {
		t.Fatalf("no error audit event; events = %#v", events)
	}
	if errorEvent.DurationMS <= 0 {
		t.Fatalf("error DurationMS = %d, want > 0", errorEvent.DurationMS)
	}
}

func (p *blockingProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *captureProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *countingProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *usageStreamProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *slowProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *delayedStreamProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *sleepyChatProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *blockingProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *blockingProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *captureProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *captureProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *countingProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *countingProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *usageStreamProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *usageStreamProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *slowProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *slowProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *delayedStreamProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *delayedStreamProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *sleepyChatProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *sleepyChatProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}
