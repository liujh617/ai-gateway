package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"open-ai-gateway/internal/api"
	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/conversation"
	"open-ai-gateway/internal/middleware"
	"open-ai-gateway/internal/provider"
	"open-ai-gateway/internal/provider/deepseek"
	providerdialect "open-ai-gateway/internal/provider/dialect"
	"open-ai-gateway/internal/provider/fake"
	"open-ai-gateway/internal/reasoningenvelope"
	"open-ai-gateway/internal/responsestore"
	"open-ai-gateway/internal/router"
)

func TestResponsesNonStreamOK(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model","input":"hello"}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var got compat.Response
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Object != "response" || got.Model != "test-model" || len(got.Output) != 1 || got.Output[0].Content[0].Text != "Hello from open-ai-gateway." {
		t.Fatalf("unexpected response: %#v", got)
	}
}

func TestResponsesDeepSeekStatelessReasoningToolRoundTrip(t *testing.T) {
	provider := &deepseekRoundTripProvider{Provider: fake.New()}
	registry := providerdialect.NewRegistry()
	if err := registry.Register(providerdialect.NewOpenAICompatible()); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(deepseek.NewDialectWithIDGenerator(func() (string, error) { return "env_roundtrip", nil })); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	codecConfig := reasoningenvelope.Config{
		ActiveKey: reasoningenvelope.Key{ID: "active", Bytes: bytes.Repeat([]byte{9}, 32)},
		TTL:       time.Hour, MaxEnvelopeBytes: 1 << 20, MaxPlaintextBytes: 1 << 19,
		Now: func() time.Time { return now },
	}
	codecA, err := reasoningenvelope.New(codecConfig)
	if err != nil {
		t.Fatal(err)
	}
	codecB, err := reasoningenvelope.New(codecConfig)
	if err != nil {
		t.Fatal(err)
	}
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "codex-model", UpstreamModel: "deepseek-chat", ProviderName: "deepseek-primary",
		Dialect: "deepseek", ReasoningReplay: true, Capabilities: map[string]bool{"chat": true}, Provider: provider,
	}})
	handlerA := api.NewServer(modelRouter, testAPIKey, slog.New(slog.NewTextHandler(io.Discard, nil)), api.Options{
		Dialects: registry, ReasoningEnvelope: codecA, ReasoningAudience: "test-audience",
		ConversationLimits: conversation.Limits{MaxItems: 256, MaxToolCallsPerTurn: 64, MaxReasoningBytes: 1 << 19},
	}).Handler()
	handlerB := api.NewServer(modelRouter, testAPIKey, slog.New(slog.NewTextHandler(io.Discard, nil)), api.Options{
		Dialects: registry, ReasoningEnvelope: codecB, ReasoningAudience: "test-audience",
		ConversationLimits: conversation.Limits{MaxItems: 256, MaxToolCallsPerTurn: 64, MaxReasoningBytes: 1 << 19},
	}).Handler()
	first := doResponsesJSON(handlerA, `{"model":"codex-model","store":false,"input":"weather","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	if strings.Contains(first.Body.String(), "private reasoning") {
		t.Fatalf("raw reasoning leaked: %s", first.Body.String())
	}
	var firstResponse compat.Response
	if err := json.Unmarshal(first.Body.Bytes(), &firstResponse); err != nil {
		t.Fatal(err)
	}
	if len(firstResponse.Output) != 3 || firstResponse.Output[0].Type != "reasoning" || firstResponse.Output[0].EncryptedContent == "" || firstResponse.Output[1].Type != "message" || firstResponse.Output[2].Type != "function_call" {
		t.Fatalf("first response=%#v", firstResponse)
	}
	input := []any{
		map[string]any{"type": "message", "role": "user", "content": "weather"},
		firstResponse.Output[0], firstResponse.Output[1], firstResponse.Output[2],
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "sunny"},
	}
	secondBody, _ := json.Marshal(map[string]any{"model": "codex-model", "store": false, "input": input})
	second := doResponsesJSON(handlerB, string(secondBody), true)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), "final answer") {
		t.Fatalf("second status=%d body=%s", second.Code, second.Body.String())
	}
	if len(provider.requests) != 2 {
		t.Fatalf("requests=%#v", provider.requests)
	}
	assistant := provider.requests[1].Messages[1]
	if assistant.Role != "assistant" || string(assistant.Content) != `"checking"` || string(assistant.Extra["reasoning_content"]) != `"private reasoning"` || !strings.Contains(string(assistant.Extra["tool_calls"]), `"id":"call_1"`) || provider.requests[1].Messages[2].Role != "tool" {
		t.Fatalf("continuation=%#v", provider.requests[1].Messages)
	}
}

func TestResponsesReasoningReplayStaysPinnedToOriginalRoute(t *testing.T) {
	primary := &pinnedReasoningProvider{Provider: fake.New()}
	fallback := &countingChatProvider{Provider: fake.New()}
	registry := providerdialect.NewRegistry()
	if err := registry.Register(providerdialect.NewOpenAICompatible()); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(deepseek.NewDialectWithIDGenerator(func() (string, error) { return "env_pinned", nil })); err != nil {
		t.Fatal(err)
	}
	codec, err := reasoningenvelope.New(reasoningenvelope.Config{
		ActiveKey: reasoningenvelope.Key{ID: "active", Bytes: bytes.Repeat([]byte{7}, 32)},
		TTL:       time.Hour, MaxEnvelopeBytes: 1 << 20, MaxPlaintextBytes: 1 << 19,
	})
	if err != nil {
		t.Fatal(err)
	}
	modelRouter := router.NewModelRouter([]router.ModelRoute{{
		ExternalModel: "codex-model", UpstreamModel: "deepseek-chat", ProviderName: "primary",
		Dialect: "deepseek", ReasoningReplay: true, Capabilities: map[string]bool{"chat": true}, Provider: primary,
		Fallbacks: []router.ProviderRoute{{UpstreamModel: "deepseek-chat", ProviderName: "fallback", Dialect: "deepseek", ReasoningReplay: true, Provider: fallback}},
	}})
	handler := api.NewServer(modelRouter, testAPIKey, slog.New(slog.NewTextHandler(io.Discard, nil)), api.Options{
		Dialects: registry, ReasoningEnvelope: codec, ReasoningAudience: "test-audience",
	}).Handler()
	first := doResponsesJSON(handler, `{"model":"codex-model","store":false,"input":"weather"}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var response compat.Response
	if err := json.Unmarshal(first.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	input := []any{response.Output[0], response.Output[1], map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "sunny"}}
	body, _ := json.Marshal(map[string]any{"model": "codex-model", "store": false, "input": input})
	second := doResponsesJSON(handler, string(body), true)
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status=%d body=%s", second.Code, second.Body.String())
	}
	if fallback.calls != 0 {
		t.Fatalf("reasoning replay crossed routes: fallback calls=%d", fallback.calls)
	}
}

type deepseekRoundTripProvider struct {
	*fake.Provider
	requests []compat.ChatCompletionRequest
}

type pinnedReasoningProvider struct {
	*fake.Provider
	calls int
}

func (p *pinnedReasoningProvider) CreateChatCompletion(_ context.Context, _ compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.calls++
	if p.calls > 1 {
		return nil, compat.ServerError(http.StatusServiceUnavailable, "primary unavailable")
	}
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{
		Role: "assistant", Content: json.RawMessage(`""`), Extra: map[string]json.RawMessage{
			"reasoning_content": json.RawMessage(`"private reasoning"`),
			"tool_calls":        json.RawMessage(`[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]`),
		},
	}, FinishReason: "tool_calls"}}}, nil
}

type countingChatProvider struct {
	*fake.Provider
	calls int
}

func (p *countingChatProvider) CreateChatCompletion(_ context.Context, _ compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.calls++
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{Role: "assistant", Content: json.RawMessage(`"wrong route"`)}, FinishReason: "stop"}}}, nil
}

func (p *deepseekRoundTripProvider) CreateChatCompletion(_ context.Context, request compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.requests = append(p.requests, request)
	if len(p.requests) == 1 {
		return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{
			Role: "assistant", Content: json.RawMessage(`"checking"`), Extra: map[string]json.RawMessage{
				"reasoning_content": json.RawMessage(`"private reasoning"`),
				"tool_calls":        json.RawMessage(`[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]`),
			},
		}, FinishReason: "tool_calls"}}}, nil
	}
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{Role: "assistant", Content: json.RawMessage(`"final answer"`)}, FinishReason: "stop"}}}, nil
}

func TestResponsesNonStreamContinuesStoredResponse(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var firstResponse compat.Response
	if err := json.NewDecoder(first.Body).Decode(&firstResponse); err != nil {
		t.Fatal(err)
	}
	if !firstResponse.Store {
		t.Fatalf("response should report stored: %#v", firstResponse)
	}

	second := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+firstResponse.ID+`"}`, true)
	if second.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", second.Code, second.Body.String())
	}
	if len(p.requests) != 2 {
		t.Fatalf("requests=%d", len(p.requests))
	}
	messages := p.requests[1].Messages
	if len(messages) != 3 || messageText(messages[0]) != "hello" || messageText(messages[1]) != "answer-1" || messageText(messages[2]) != "again" {
		t.Fatalf("continuation messages=%#v", messages)
	}
}

func TestResponsesContinuesLegacyStoredTranscript(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	if err := store.Put(responsestore.Record{ID: "resp_legacy", Client: "default", Model: "test-model", Transcript: []compat.ChatMessage{
		{Role: "user", Content: json.RawMessage(`"hello"`)},
		{Role: "assistant", Content: json.RawMessage(`"legacy answer"`)},
	}}); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	response := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"resp_legacy","store":false}`, true)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if len(p.requests) != 1 || len(p.requests[0].Messages) != 3 || messageText(p.requests[0].Messages[1]) != "legacy answer" {
		t.Fatalf("legacy transcript was not restored: %#v", p.requests)
	}
}

func TestRetrieveStoredResponse(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello","store":true}`, true)
	if createdRecorder.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", createdRecorder.Code, createdRecorder.Body.String())
	}
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created response: %v", err)
	}

	rr := retrieveResponse(handler, created.ID, testAPIKey, http.MethodGet)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var retrieved compat.Response
	if err := json.Unmarshal(rr.Body.Bytes(), &retrieved); err != nil {
		t.Fatalf("decode retrieved response: %v", err)
	}
	if !reflect.DeepEqual(retrieved, created) {
		t.Fatalf("retrieved=%#v created=%#v", retrieved, created)
	}
	if len(p.requests) != 1 {
		t.Fatalf("retrieve called provider: requests=%d", len(p.requests))
	}
}

func TestRetrieveStoredResponseHead(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	rr := retrieveResponse(handler, created.ID, testAPIKey, http.MethodHead)
	if rr.Code != http.StatusOK || rr.Body.Len() != 0 {
		t.Fatalf("status=%d body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type=%q", got)
	}
}

func TestRetrieveResponseNotFoundCases(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	assertResponseNotFound(t, retrieveResponse(handler, "resp_missing", testAPIKey, http.MethodGet))

	unstoredRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello","store":false}`, true)
	var unstored compat.Response
	if err := json.Unmarshal(unstoredRecorder.Body.Bytes(), &unstored); err != nil {
		t.Fatal(err)
	}
	assertResponseNotFound(t, retrieveResponse(handler, unstored.ID, testAPIKey, http.MethodGet))
	assertResponseNotFound(t, retrieveResponse(newTestHandler(fake.New()), "resp_missing", testAPIKey, http.MethodGet))
}

func TestRetrieveResponseIsClientIsolated(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newResponseStateIsolationHandler(&responseStateProvider{}, store)
	createdRecorder := doResponsesJSONWithKey(handler, `{"model":"test-model","input":"hello"}`, "alpha-secret")
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	assertResponseNotFound(t, retrieveResponse(handler, created.ID, "beta-secret", http.MethodGet))
}

func TestRetrieveResponseRequiresAuth(t *testing.T) {
	rr := retrieveResponse(newTestHandler(fake.New()), "resp_missing", "", http.MethodGet)
	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func TestRetrieveResponseMethodNotAllowed(t *testing.T) {
	handler := newTestHandler(fake.New())
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		rr := retrieveResponse(handler, "resp_1", testAPIKey, method)
		assertError(t, rr, http.StatusMethodNotAllowed, "invalid_request_error")
		if got := rr.Header().Get("Allow"); got != "GET, HEAD, DELETE" {
			t.Fatalf("%s Allow=%q", method, got)
		}
	}
}

func TestDeleteStoredResponse(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	rr := retrieveResponse(handler, created.ID, testAPIKey, http.MethodDelete)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content-type=%q", got)
	}
	var deleted compat.DeletedResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &deleted); err != nil {
		t.Fatal(err)
	}
	if deleted.ID != created.ID || deleted.Object != "response" || !deleted.Deleted {
		t.Fatalf("deleted=%#v", deleted)
	}
	assertResponseNotFound(t, retrieveResponse(handler, created.ID, testAPIKey, http.MethodGet))
	if len(p.requests) != 1 {
		t.Fatalf("delete called provider: requests=%d", len(p.requests))
	}
}

func TestDeletedResponseCannotBeContinued(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if rr := retrieveResponse(handler, created.ID, testAPIKey, http.MethodDelete); rr.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rr.Code, rr.Body.String())
	}
	continued := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+created.ID+`"}`, true)
	assertError(t, continued, http.StatusNotFound, "invalid_request_error")
}

func TestDeleteResponseDoesNotCascadeToDescendant(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	firstRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"first"}`, true)
	var first compat.Response
	if err := json.Unmarshal(firstRecorder.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	secondRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"second","previous_response_id":"`+first.ID+`"}`, true)
	var second compat.Response
	if err := json.Unmarshal(secondRecorder.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if rr := retrieveResponse(handler, first.ID, testAPIKey, http.MethodDelete); rr.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := retrieveResponse(handler, second.ID, testAPIKey, http.MethodGet); rr.Code != http.StatusOK {
		t.Fatalf("descendant GET status=%d body=%s", rr.Code, rr.Body.String())
	}
	continued := doResponsesJSON(handler, `{"model":"test-model","input":"third","previous_response_id":"`+second.ID+`"}`, true)
	if continued.Code != http.StatusOK {
		t.Fatalf("descendant continuation status=%d body=%s", continued.Code, continued.Body.String())
	}
}

func TestDeleteResponseNotFoundCases(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	assertResponseNotFound(t, retrieveResponse(handler, "resp_missing", testAPIKey, http.MethodDelete))
	assertResponseNotFound(t, retrieveResponse(newTestHandler(fake.New()), "resp_missing", testAPIKey, http.MethodDelete))

	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if rr := retrieveResponse(handler, created.ID, testAPIKey, http.MethodDelete); rr.Code != http.StatusOK {
		t.Fatalf("first delete status=%d body=%s", rr.Code, rr.Body.String())
	}
	assertResponseNotFound(t, retrieveResponse(handler, created.ID, testAPIKey, http.MethodDelete))
}

func TestDeleteResponseIsClientIsolated(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newResponseStateIsolationHandler(&responseStateProvider{}, store)
	createdRecorder := doResponsesJSONWithKey(handler, `{"model":"test-model","input":"hello"}`, "alpha-secret")
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	assertResponseNotFound(t, retrieveResponse(handler, created.ID, "beta-secret", http.MethodDelete))
	if rr := retrieveResponse(handler, created.ID, "alpha-secret", http.MethodGet); rr.Code != http.StatusOK {
		t.Fatalf("owner GET status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestDeleteResponseRequiresAuth(t *testing.T) {
	rr := retrieveResponse(newTestHandler(fake.New()), "resp_missing", "", http.MethodDelete)
	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

type responseStoreClock struct{ now time.Time }

func (c *responseStoreClock) Now() time.Time { return c.now }

func TestDeleteExpiredResponseReturnsNotFound(t *testing.T) {
	clock := &responseStoreClock{now: time.Unix(100, 0)}
	store := responsestore.New(responsestore.Config{TTL: time.Minute, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, clock)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store})
	createdRecorder := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var created compat.Response
	if err := json.Unmarshal(createdRecorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(time.Minute)
	assertResponseNotFound(t, retrieveResponse(handler, created.ID, testAPIKey, http.MethodDelete))
}

func retrieveResponse(handler http.Handler, id, key, method string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/v1/responses/"+id, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func assertResponseNotFound(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var got compat.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error.Type != "invalid_request_error" || got.Error.Param == nil || *got.Error.Param != "response_id" {
		t.Fatalf("error=%#v", got)
	}
}

func TestResponsesStoreFalseDoesNotCreatePreviousResponse(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","input":"hello","store":false}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var response compat.Response
	if err := json.NewDecoder(first.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Store {
		t.Fatal("response unexpectedly stored")
	}
	second := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+response.ID+`"}`, true)
	if second.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", second.Code, second.Body.String())
	}
	var errorResponse compat.ErrorResponse
	if err := json.NewDecoder(second.Body).Decode(&errorResponse); err != nil {
		t.Fatal(err)
	}
	if errorResponse.Error.Type != "invalid_request_error" || errorResponse.Error.Param == nil || *errorResponse.Error.Param != "previous_response_id" {
		t.Fatalf("error=%#v", errorResponse)
	}
}

func TestResponsesStoreFalseCanReadPreviousWithoutInheritingInstructions(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","instructions":"first-turn-only","input":"hello"}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var firstResponse compat.Response
	if err := json.NewDecoder(first.Body).Decode(&firstResponse); err != nil {
		t.Fatal(err)
	}

	second := doResponsesJSON(handler, `{"model":"test-model","input":"again","store":false,"previous_response_id":"`+firstResponse.ID+`"}`, true)
	if second.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", second.Code, second.Body.String())
	}
	var secondResponse compat.Response
	if err := json.NewDecoder(second.Body).Decode(&secondResponse); err != nil {
		t.Fatal(err)
	}
	if secondResponse.Store {
		t.Fatal("store:false response unexpectedly stored")
	}
	for _, message := range p.requests[1].Messages {
		if message.Role == "developer" && messageText(message) == "first-turn-only" {
			t.Fatalf("instructions inherited: %#v", p.requests[1].Messages)
		}
	}
	third := doResponsesJSON(handler, `{"model":"test-model","input":"third","previous_response_id":"`+secondResponse.ID+`"}`, true)
	if third.Code != http.StatusNotFound {
		t.Fatalf("third status=%d body=%s", third.Code, third.Body.String())
	}
}

func TestResponsesPreviousResponseIsClientAndModelIsolated(t *testing.T) {
	p := &responseStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newResponseStateIsolationHandler(p, store)
	first := doResponsesJSONWithKey(handler, `{"model":"test-model","input":"hello"}`, "alpha-secret")
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var response compat.Response
	if err := json.NewDecoder(first.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}

	otherClient := doResponsesJSONWithKey(handler, `{"model":"test-model","input":"again","previous_response_id":"`+response.ID+`"}`, "beta-secret")
	if otherClient.Code != http.StatusNotFound {
		t.Fatalf("client status=%d body=%s", otherClient.Code, otherClient.Body.String())
	}
	otherModel := doResponsesJSONWithKey(handler, `{"model":"other-model","input":"again","previous_response_id":"`+response.ID+`"}`, "alpha-secret")
	if otherModel.Code != http.StatusBadRequest || !strings.Contains(otherModel.Body.String(), `"param":"previous_response_id"`) {
		t.Fatalf("model status=%d body=%s", otherModel.Code, otherModel.Body.String())
	}
}

func TestResponsesContinuesFunctionCallOutputFromPreviousResponse(t *testing.T) {
	p := &responseFunctionStateProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","input":"weather","tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`, true)
	if first.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	var firstResponse compat.Response
	if err := json.NewDecoder(first.Body).Decode(&firstResponse); err != nil {
		t.Fatal(err)
	}
	second := doResponsesJSON(handler, `{"model":"test-model","previous_response_id":"`+firstResponse.ID+`","input":[{"type":"function_call_output","call_id":"call_1","output":"sunny"}]}`, true)
	if second.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", second.Code, second.Body.String())
	}
	if len(p.requests) != 2 || len(p.requests[1].Messages) != 3 || p.requests[1].Messages[1].Extra["tool_calls"] == nil || p.requests[1].Messages[2].Role != "tool" {
		t.Fatalf("requests=%#v", p.requests)
	}
}

func TestResponsesRejectsPreviousResponseWhenStoreDisabled(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model","input":"next","previous_response_id":"resp_missing"}`, true)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "response store is disabled") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestResponsesRejectsTranscriptOverStoreLimit(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 2, MaxTotalBytes: 100}, nil)
	rr := doResponsesJSON(newTestHandlerWithOptions(&responseStateProvider{}, api.Options{ResponseStore: store}), `{"model":"test-model","input":"hello"}`, true)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"param":"previous_response_id"`) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

type responseFunctionStateProvider struct {
	requests []compat.ChatCompletionRequest
}

func (p *responseFunctionStateProvider) ListModels(context.Context) ([]compat.Model, error) {
	return nil, nil
}
func (p *responseFunctionStateProvider) CreateChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.requests = append(p.requests, req)
	message := compat.ChatMessage{Role: "assistant", Content: json.RawMessage(`"done"`)}
	if len(p.requests) == 1 {
		message.Content = json.RawMessage("null")
		message.Extra = map[string]json.RawMessage{"tool_calls": json.RawMessage(`[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{}"}}]`)}
	}
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: message, FinishReason: "stop"}}}, nil
}
func (p *responseFunctionStateProvider) StreamChatCompletion(context.Context, compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return nil, errors.New("unused")
}
func (p *responseFunctionStateProvider) CreateCompletion(context.Context, compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("unused")
}
func (p *responseFunctionStateProvider) StreamCompletion(context.Context, compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("unused")
}
func (p *responseFunctionStateProvider) CreateEmbedding(context.Context, compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("unused")
}

func (p *responseFunctionStateProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseFunctionStateProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseFunctionStateProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseFunctionStateProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseFunctionStateProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

func newResponseStateIsolationHandler(p provider.Provider, store *responsestore.Store) http.Handler {
	modelRouter := router.NewModelRouter([]router.ModelRoute{
		{ExternalModel: "test-model", UpstreamModel: "upstream-test-model", ProviderName: "fake-provider", Provider: p},
		{ExternalModel: "other-model", UpstreamModel: "upstream-other-model", ProviderName: "fake-provider", Provider: p},
	})
	return api.NewServer(modelRouter, "", slog.New(slog.NewTextHandler(io.Discard, nil)), api.Options{
		ResponseStore: store,
		Credentials:   []middleware.AuthCredential{{Client: "alpha", APIKey: "alpha-secret"}, {Client: "beta", APIKey: "beta-secret"}},
	}).Handler()
}

func doResponsesJSONWithKey(handler http.Handler, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

type responseStateProvider struct {
	requests []compat.ChatCompletionRequest
}

func (p *responseStateProvider) ListModels(context.Context) ([]compat.Model, error) { return nil, nil }
func (p *responseStateProvider) CreateChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.requests = append(p.requests, req)
	content, _ := json.Marshal(fmt.Sprintf("answer-%d", len(p.requests)))
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{Role: "assistant", Content: content}, FinishReason: "stop"}}}, nil
}
func (p *responseStateProvider) StreamChatCompletion(context.Context, compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	return nil, errors.New("unused")
}
func (p *responseStateProvider) CreateEmbedding(context.Context, compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("unused")
}
func (p *responseStateProvider) CreateCompletion(context.Context, compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("unused")
}
func (p *responseStateProvider) StreamCompletion(context.Context, compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("unused")
}

func (p *responseStateProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

func messageText(message compat.ChatMessage) string {
	var text string
	_ = json.Unmarshal(message.Content, &text)
	return text
}

func TestResponsesRejectsUnsupportedField(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model","input":"hello","tools":[]}`, true)
	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestResponsesStreamOK(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model","input":"hello","stream":true}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content-type=%q", got)
	}
	text := rr.Body.String()
	wantOrder := []string{"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added", "response.output_text.delta", "response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed"}
	last := -1
	for _, event := range wantOrder {
		index := strings.Index(text, "event: "+event+"\n")
		if index <= last {
			t.Fatalf("event %q missing or out of order: %s", event, text)
		}
		last = index
	}
	// Responses 协议以 response.completed 作为流终止信号，不使用 chat-completions 的 [DONE] 哨兵。
	if strings.Contains(text, "[DONE]") {
		t.Fatalf("Responses stream must not contain [DONE]: %s", text)
	}
}

func TestResponsesCompletedStreamCanBeContinued(t *testing.T) {
	p := &responseStateStreamProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	streamed := doResponsesJSON(handler, `{"model":"test-model","input":"hello","stream":true}`, true)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", streamed.Code, streamed.Body.String())
	}
	responseID := completedResponseID(t, streamed.Body.String())
	continued := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+responseID+`"}`, true)
	if continued.Code != http.StatusOK {
		t.Fatalf("continued status=%d body=%s", continued.Code, continued.Body.String())
	}
	if len(p.requests) != 2 || len(p.requests[1].Messages) != 3 || messageText(p.requests[1].Messages[1]) != "stream-answer" {
		t.Fatalf("requests=%#v", p.requests)
	}
}

func TestRetrieveStoredStreamingResponse(t *testing.T) {
	p := &responseStateStreamProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	streamed := doResponsesJSON(handler, `{"model":"test-model","input":"hello","stream":true,"store":true}`, true)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", streamed.Code, streamed.Body.String())
	}
	completed := completedResponseFromSSE(t, streamed.Body.String())

	rr := retrieveResponse(handler, completed.ID, testAPIKey, http.MethodGet)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var retrieved compat.Response
	if err := json.Unmarshal(rr.Body.Bytes(), &retrieved); err != nil {
		t.Fatalf("decode retrieved response: %v", err)
	}
	if !reflect.DeepEqual(retrieved, completed) {
		t.Fatalf("retrieved=%#v completed=%#v", retrieved, completed)
	}
	if len(p.requests) != 1 {
		t.Fatalf("retrieve called provider: requests=%d", len(p.requests))
	}
}

func TestResponsesFailedStreamCannotBeContinued(t *testing.T) {
	p := &responseStateStreamProvider{streamErr: errors.New("stream failed")}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	streamed := doResponsesJSON(handler, `{"model":"test-model","input":"hello","stream":true}`, true)
	if strings.Contains(streamed.Body.String(), "response.completed") {
		t.Fatalf("unexpected completion: %s", streamed.Body.String())
	}
	if stats := store.Snapshot(); stats.Entries != 0 {
		t.Fatalf("stored failed stream: %+v", stats)
	}
}

func completedResponseID(t *testing.T, stream string) string {
	return completedResponseFromSSE(t, stream).ID
}

func completedResponseFromSSE(t *testing.T, stream string) compat.Response {
	t.Helper()
	for _, block := range strings.Split(stream, "\n\n") {
		if !strings.HasPrefix(block, "event: response.completed\n") {
			continue
		}
		line := strings.TrimPrefix(strings.SplitN(block, "\n", 2)[1], "data: ")
		var event struct {
			Response compat.Response `json:"response"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		return event.Response
	}
	t.Fatalf("missing response.completed: %s", stream)
	return compat.Response{}
}

type responseStateStreamProvider struct {
	requests  []compat.ChatCompletionRequest
	streamErr error
}

func (p *responseStateStreamProvider) ListModels(context.Context) ([]compat.Model, error) {
	return nil, nil
}
func (p *responseStateStreamProvider) CreateChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.requests = append(p.requests, req)
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{Role: "assistant", Content: json.RawMessage(`"continued"`)}, FinishReason: "stop"}}}, nil
}
func (p *responseStateStreamProvider) StreamChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	p.requests = append(p.requests, req)
	return &responseStateStream{err: p.streamErr}, nil
}
func (p *responseStateStreamProvider) CreateEmbedding(context.Context, compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("unused")
}
func (p *responseStateStreamProvider) CreateCompletion(context.Context, compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("unused")
}
func (p *responseStateStreamProvider) StreamCompletion(context.Context, compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("unused")
}

func (p *responseStateStreamProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateStreamProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateStreamProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateStreamProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateStreamProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}

type responseStateStream struct {
	sent     bool
	finished bool
	err      error
}

func (s *responseStateStream) Next(context.Context) (*compat.ChatCompletionChunk, error) {
	if !s.sent {
		s.sent = true
		return &compat.ChatCompletionChunk{Choices: []compat.ChatCompletionChunkChoice{{Index: 0, Delta: compat.ChatMessageDelta{Content: "stream-answer"}}}}, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	if !s.finished {
		s.finished = true
		finish := "stop"
		return &compat.ChatCompletionChunk{Choices: []compat.ChatCompletionChunkChoice{{Index: 0, FinishReason: &finish}}}, nil
	}
	return nil, io.EOF
}
func (s *responseStateStream) Close() error { return nil }

func TestResponsesAuditUsesResponsesBodies(t *testing.T) {
	recorder := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: recorder})
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"test-model","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	req.Header.Set(audit.TraceIDHeader, "responses-trace")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	events := recorder.Events()
	if len(events) != 2 || events[0].Path != "/v1/responses" || events[1].Path != "/v1/responses" {
		t.Fatalf("events=%#v", events)
	}
	if strings.Contains(string(events[0].Body), `"input":"hello"`) {
		t.Fatalf("request body should not contain raw input: %s", events[0].Body)
	}
	if events[0].Summary == nil || events[0].Summary.Model != "test-model" {
		t.Fatalf("request summary = %#v", events[0].Summary)
	}
	if strings.Contains(string(events[1].Body), `"object":"response"`) {
		t.Fatalf("response body should not contain raw object: %s", events[1].Body)
	}
}

func TestResponsesAuditRecordsPreviousResponseID(t *testing.T) {
	recorder := &memoryAuditRecorder{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateProvider{}, api.Options{Audit: recorder, ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var response compat.Response
	if err := json.NewDecoder(first.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	second := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+response.ID+`"}`, true)
	if second.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", second.Code, second.Body.String())
	}
	events := recorder.Events()
	found := false
	for _, event := range events {
		if event.Event == audit.EventRequest && event.PreviousResponseID == response.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("previous response id missing from audit: %#v", events)
	}
}

func TestResponsesAccessLogDoesNotRecordPreviousResponseID(t *testing.T) {
	var logs bytes.Buffer
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithLogger(&responseStateProvider{}, slog.New(slog.NewJSONHandler(&logs, nil)), api.Options{ResponseStore: store})
	first := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	var response compat.Response
	if err := json.NewDecoder(first.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	second := doResponsesJSON(handler, `{"model":"test-model","input":"again","previous_response_id":"`+response.ID+`"}`, true)
	if second.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", second.Code, second.Body.String())
	}
	if !strings.Contains(logs.String(), `"previous_response":true`) || strings.Contains(logs.String(), response.ID) {
		t.Fatalf("unsafe access log: %s", logs.String())
	}
}

func TestResponsesMetricsUseResponsesPath(t *testing.T) {
	handler := newTestHandler(fake.New())
	rr := doResponsesJSON(handler, `{"model":"test-model","input":"hello"}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	assertMetricsContains(t, handler, `open_ai_gateway_tokens_total{path="/v1/responses",model="test-model",provider="fake-provider",type="total",client="default"} 2`)
}

func TestResponsesStreamAuditsTypedEvents(t *testing.T) {
	recorder := &memoryAuditRecorder{}
	handler := newTestHandlerWithOptions(fake.New(), api.Options{Audit: recorder, RecordStreamChunks: true})
	rr := doResponsesJSON(handler, `{"model":"test-model","input":"hello","stream":true}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	// 新契约：SSE 不逐事件落盘，单请求只产生一条最终 stream_done 事件。
	done := 0
	for _, event := range recorder.Events() {
		if event.Event == audit.EventStreamChunk {
			t.Fatalf("stream chunks must not be audited: %#v", event)
		}
		if event.Event == audit.EventStreamDone {
			done++
			if event.Summary == nil || !event.Summary.Stream {
				t.Fatalf("stream_done summary = %#v", event.Summary)
			}
		}
	}
	if done != 1 {
		t.Fatalf("stream_done events = %d, want 1: %#v", done, recorder.Events())
	}
}

func TestResponsesStreamFunctionCall(t *testing.T) {
	p := &functionStreamProvider{}
	rr := doResponsesJSON(newTestHandler(p), `{"model":"test-model","input":"weather","stream":true,"tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	text := rr.Body.String()
	for _, event := range []string{"response.output_item.added", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.done", "response.completed"} {
		if !strings.Contains(text, "event: "+event+"\n") {
			t.Fatalf("missing %s: %s", event, text)
		}
	}
	if !strings.Contains(text, `"arguments":"{\"location\":\"Paris\"}"`) || !strings.Contains(text, `"call_id":"call_1"`) {
		t.Fatalf("stream=%s", text)
	}
	if strings.Count(text, "event: response.function_call_arguments.delta\n") != 2 || strings.Index(text, "event: response.function_call_arguments.delta\n") > strings.Index(text, "event: response.function_call_arguments.done\n") {
		t.Fatalf("function arguments were not emitted incrementally: %s", text)
	}
	if !p.closed {
		t.Fatal("stream not closed")
	}
}

func TestResponsesStreamPreservesToolBeforeTextOutputOrder(t *testing.T) {
	p := &functionStreamProvider{toolBeforeText: true}
	rr := doResponsesJSON(newTestHandler(p), `{"model":"test-model","input":"weather","stream":true,"tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	stream := rr.Body.String()
	if strings.Contains(stream, "event: error\n") {
		t.Fatalf("stream error: %s", stream)
	}
	functionPos := strings.Index(stream, `"type":"function_call"`)
	messagePos := strings.Index(stream, `"type":"message"`)
	if functionPos < 0 || messagePos < 0 || functionPos > messagePos {
		t.Fatalf("function lifecycle must precede message lifecycle: %s", stream)
	}
	completed := completedResponseFromSSE(t, stream)
	if len(completed.Output) != 2 || completed.Output[0].Type != "function_call" || completed.Output[1].Type != "message" {
		t.Fatalf("completed output=%#v", completed.Output)
	}
}

func TestResponsesCompletedFunctionStreamCanBeContinued(t *testing.T) {
	p := &functionStreamProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	streamed := doResponsesJSON(handler, `{"model":"test-model","input":"weather","stream":true,"tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`, true)
	if streamed.Code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", streamed.Code, streamed.Body.String())
	}
	responseID := completedResponseID(t, streamed.Body.String())
	continued := doResponsesJSON(handler, `{"model":"test-model","previous_response_id":"`+responseID+`","input":[{"type":"function_call_output","call_id":"call_1","output":"sunny"}]}`, true)
	if continued.Code != http.StatusOK {
		t.Fatalf("continued status=%d body=%s", continued.Code, continued.Body.String())
	}
	if len(p.requests) != 2 || len(p.requests[1].Messages) != 3 || p.requests[1].Messages[2].Role != "tool" {
		t.Fatalf("requests=%#v", p.requests)
	}
}

func doResponsesJSON(handler http.Handler, body string, auth bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if auth {
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

type functionStreamProvider struct {
	closed         bool
	requests       []compat.ChatCompletionRequest
	toolBeforeText bool
}

func (p *functionStreamProvider) ListModels(context.Context) ([]compat.Model, error) { return nil, nil }
func (p *functionStreamProvider) CreateChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
	p.requests = append(p.requests, req)
	return &compat.ChatCompletionResponse{Choices: []compat.ChatCompletionChoice{{Index: 0, Message: compat.ChatMessage{Role: "assistant", Content: json.RawMessage(`"done"`)}, FinishReason: "stop"}}}, nil
}
func (p *functionStreamProvider) CreateEmbedding(context.Context, compat.EmbeddingRequest) (*compat.EmbeddingResponse, error) {
	return nil, errors.New("unused")
}
func (p *functionStreamProvider) CreateCompletion(context.Context, compat.CompletionsRequest) (*compat.CompletionsResponse, error) {
	return nil, errors.New("unused")
}
func (p *functionStreamProvider) StreamCompletion(context.Context, compat.CompletionsRequest) (provider.CompletionStream, error) {
	return nil, errors.New("unused")
}
func (p *functionStreamProvider) CreateImage(ctx context.Context, req compat.ImageGenerationRequest) (*compat.ImageGenerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *functionStreamProvider) CreateModeration(ctx context.Context, req compat.ModerationRequest) (*compat.ModerationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *functionStreamProvider) CreateTranscription(ctx context.Context, req compat.AudioTranscriptionRequest) (*compat.AudioTranscriptionResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *functionStreamProvider) CreateTranslation(ctx context.Context, req compat.AudioTranslationRequest) (*compat.AudioTranslationResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *functionStreamProvider) CreateSpeech(ctx context.Context, req compat.SpeechRequest) (*compat.SpeechResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) StreamChatCompletion(_ context.Context, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
	p.requests = append(p.requests, req)
	return &functionStream{p: p}, nil
}

type functionStream struct {
	p     *functionStreamProvider
	index int
}

func (s *functionStream) Next(context.Context) (*compat.ChatCompletionChunk, error) {
	if s.index >= 3 {
		return nil, io.EOF
	}
	if s.index == 2 {
		s.index++
		finish := "tool_calls"
		return &compat.ChatCompletionChunk{Choices: []compat.ChatCompletionChunkChoice{{Index: 0, FinishReason: &finish}}}, nil
	}
	if s.p.toolBeforeText && s.index == 1 {
		s.index++
		return &compat.ChatCompletionChunk{Choices: []compat.ChatCompletionChunkChoice{{Index: 0, Delta: compat.ChatMessageDelta{Content: "checking"}}}}, nil
	}
	arguments := `{"location":`
	if s.p.toolBeforeText {
		arguments = `{"location":"Paris"}`
	} else if s.index == 1 {
		arguments = `"Paris"}`
	}
	extra, _ := json.Marshal([]map[string]any{{"index": 0, "id": "call_1", "type": "function", "function": map[string]string{"name": "get_weather", "arguments": arguments}}})
	s.index++
	return &compat.ChatCompletionChunk{Choices: []compat.ChatCompletionChunkChoice{{Index: 0, Delta: compat.ChatMessageDelta{Extra: map[string]json.RawMessage{"tool_calls": extra}}}}}, nil
}
func (s *functionStream) Close() error { s.p.closed = true; return nil }

func TestResponsesStoreFalseWithStream(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(&responseStateStreamProvider{}, api.Options{ResponseStore: store})
	rr := doResponsesJSON(handler, `{"model":"test-model","input":"hello","stream":true,"store":false}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	// With store=false, the response should not be retrievable
	responseID := completedResponseID(t, rr.Body.String())
	if responseID == "" {
		t.Fatal("missing response id in SSE stream")
	}
	retrieve := retrieveResponse(handler, responseID, testAPIKey, http.MethodGet)
	if retrieve.Code != http.StatusNotFound {
		t.Fatalf("retrieve status=%d, want 404 (store=false)", retrieve.Code)
	}
}

func TestResponsesNonStreamFunctionCall(t *testing.T) {
	p := &responseStateStreamProvider{}
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 10, MaxContextBytes: 1 << 20, MaxTotalBytes: 2 << 20}, nil)
	handler := newTestHandlerWithOptions(p, api.Options{ResponseStore: store})
	rr := doResponsesJSON(handler, `{"model":"test-model","input":[{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}","status":"completed"}],"stream":false}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(p.requests) != 1 || p.requests[0].Messages[0].Role != "assistant" || p.requests[0].Messages[0].Extra["tool_calls"] == nil {
		t.Fatalf("expected assistant with tool_calls, got %#v", p.requests)
	}
}

func TestResponsesValidationMissingModel(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"input":"hello"}`, true)
	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestResponsesValidationMissingInput(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model"}`, true)
	assertError(t, rr, http.StatusBadRequest, "invalid_request_error")
}

func TestResponsesUnauthorized(t *testing.T) {
	rr := doResponsesJSON(newTestHandler(fake.New()), `{"model":"test-model","input":"hello"}`, false)
	assertError(t, rr, http.StatusUnauthorized, "authentication_error")
}

func (p *responseFunctionStateProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *responseStateStreamProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *functionStreamProvider) CreateBatch(ctx context.Context, req compat.BatchRequest) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) ListBatches(ctx context.Context, after string, limit int) (*compat.BatchList, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) RetrieveBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) CancelBatch(ctx context.Context, batchID string) (*compat.Batch, error) {
	return nil, errors.New("not implemented")
}

func (p *responseFunctionStateProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *responseFunctionStateProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *responseStateProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *responseStateStreamProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *responseStateStreamProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}

func (p *functionStreamProvider) UploadFile(ctx context.Context, req compat.FileUploadRequest) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) ListFiles(ctx context.Context) (*compat.FileList, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) RetrieveFile(ctx context.Context, fileID string) (*compat.FileObject, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) DeleteFile(ctx context.Context, fileID string) (*compat.FileDeleteResponse, error) {
	return nil, errors.New("not implemented")
}
func (p *functionStreamProvider) DownloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	return nil, "", errors.New("not implemented")
}
