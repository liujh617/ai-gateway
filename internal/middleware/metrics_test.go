package middleware

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/responsestore"
)

func TestMetricsWritesResponseStoreSnapshot(t *testing.T) {
	store := responsestore.New(responsestore.Config{TTL: time.Hour, MaxEntries: 1, MaxContextBytes: 1024, MaxTotalBytes: 2048}, nil)
	message := []compat.ChatMessage{{Role: "user", Content: json.RawMessage(`"hello"`)}}
	if err := store.Put(responsestore.Record{ID: "resp_1", Client: "alpha", Model: "m", Transcript: message}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(responsestore.Record{ID: "resp_2", Client: "alpha", Model: "m", Transcript: message}); err != nil {
		t.Fatal(err)
	}
	store.Get("missing", "alpha", "m")
	store.Get("resp_2", "beta", "m")
	store.Get("resp_2", "alpha", "other")

	metrics := NewMetrics()
	metrics.SetResponseStore(store)
	rr := httptest.NewRecorder()
	metrics.WritePrometheus(rr)
	text := rr.Body.String()
	for _, want := range []string{
		"open_ai_gateway_response_store_entries 1",
		"open_ai_gateway_response_store_bytes ",
		`open_ai_gateway_response_store_evictions_total{reason="capacity"} 1`,
		`open_ai_gateway_response_store_misses_total{reason="not_found"} 1`,
		`open_ai_gateway_response_store_misses_total{reason="client"} 1`,
		`open_ai_gateway_response_store_misses_total{reason="model"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "resp_1") || strings.Contains(text, "resp_2") || strings.Contains(text, "alpha") {
		t.Fatalf("metrics leaked high-cardinality state: %s", text)
	}
}

func TestMetricsSnapshots(t *testing.T) {
	metrics := NewMetrics()
	metrics.ObserveTokens("/v1/chat/completions", "m1", "p1", "prompt", "alpha", 100)
	metrics.ObserveTokens("/v1/chat/completions", "m1", "p1", "completion", "alpha", 50)
	metrics.ObserveTokenCostUSD("/v1/chat/completions", "m1", "p1", "prompt", "alpha", 0.05)
	metrics.ObserveRateLimitRejection("/v1/chat/completions", "alpha", "client")
	metrics.ObserveRateLimitRejection("/v1/chat/completions", "alpha", "client")
	metrics.ObserveRateLimitRejection("/v1/chat/completions", "alpha", RateLimitLevelUser)

	tokens := metrics.TokenSnapshot()
	if len(tokens) != 2 {
		t.Fatalf("len(TokenSnapshot) = %d, want 2", len(tokens))
	}
	total := int64(0)
	for _, item := range tokens {
		if item.Key.Client != "alpha" || item.Key.Model != "m1" || item.Key.Provider != "p1" {
			t.Fatalf("unexpected token item key: %+v", item.Key)
		}
		total += item.Value
	}
	if total != 150 {
		t.Fatalf("total tokens = %d, want 150", total)
	}

	costs := metrics.CostSnapshot()
	if len(costs) != 1 || costs[0].Value != 0.05 || costs[0].Key.Type != "prompt" {
		t.Fatalf("CostSnapshot = %+v, want one prompt item with 0.05", costs)
	}

	rejections := metrics.RateLimitRejectionSnapshot()
	if len(rejections) != 2 {
		t.Fatalf("RateLimitRejectionSnapshot = %+v, want separate client/user entries", rejections)
	}
	for _, item := range rejections {
		switch item.Key.Level {
		case RateLimitLevelClient:
			if item.Value != 2 {
				t.Fatalf("client rejection count = %d, want 2", item.Value)
			}
		case RateLimitLevelUser:
			if item.Value != 1 {
				t.Fatalf("user rejection count = %d, want 1", item.Value)
			}
		default:
			t.Fatalf("unexpected rejection level %q", item.Key.Level)
		}
		if item.Key.Client != "alpha" {
			t.Fatalf("unexpected rejection client %q", item.Key.Client)
		}
	}
}
