package dashboard

import (
	"net/http"
	"strings"

	gwmiddleware "open-ai-gateway/internal/middleware"
)

// TokenUsageItem is one aggregated token counter bucket.
type TokenUsageItem struct {
	Path     string `json:"path"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Type     string `json:"type"` // "prompt" | "completion" | "total" | ...
	Client   string `json:"client"`
	Tokens   int64  `json:"tokens"`
}

// CostUsageItem is one aggregated token cost bucket.
type CostUsageItem struct {
	Path     string  `json:"path"`
	Model    string  `json:"model"`
	Provider string  `json:"provider"`
	Type     string  `json:"type"`
	Client   string  `json:"client"`
	CostUSD  float64 `json:"cost_usd"`
}

// RateLimitClientUsage is the live state of one active rate limit bucket.
type RateLimitClientUsage struct {
	Client string `json:"client"`
	// User 为空表示 client 级桶；非空表示 end-user 级桶，展示为 "client/user"。
	User            string `json:"user,omitempty"`
	Count           int    `json:"count"`
	Limit           int    `json:"limit"`     // 0 = unlimited
	Remaining       int    `json:"remaining"` // -1 when unlimited
	ResetsInSeconds int    `json:"resets_in_seconds"`
}

// RateLimitUsage is the live rate limiter state.
type RateLimitUsage struct {
	DefaultRequestsPerMinute     int                    `json:"default_requests_per_minute"`
	DefaultUserRequestsPerMinute int                    `json:"default_user_requests_per_minute"`
	WindowSeconds                int                    `json:"window_seconds"`
	Clients                      []RateLimitClientUsage `json:"clients"`
}

// RateLimitRejectionItem is one aggregated rate limit rejection bucket.
type RateLimitRejectionItem struct {
	Path   string `json:"path"`
	Client string `json:"client"`
	Count  int64  `json:"count"`
}

// UsageResponse is the payload of GET /api/v1/usage.
type UsageResponse struct {
	Tokens          []TokenUsageItem         `json:"tokens"`
	Costs           []CostUsageItem          `json:"costs"`
	RateLimit       RateLimitUsage           `json:"rate_limit"`
	Rejections      []RateLimitRejectionItem `json:"rejections"`
	TotalTokens     int64                    `json:"total_tokens"`
	TotalCostUSD    float64                  `json:"total_cost_usd"`
	TotalRejections int64                    `json:"total_rejections"`
}

// handleUsage returns token usage, cost, and rate limit state.
func (a *API) handleUsage(w http.ResponseWriter, r *http.Request) {
	resp := UsageResponse{
		Tokens:     make([]TokenUsageItem, 0),
		Costs:      make([]CostUsageItem, 0),
		Rejections: make([]RateLimitRejectionItem, 0),
		RateLimit:  RateLimitUsage{WindowSeconds: 60, Clients: make([]RateLimitClientUsage, 0)},
	}

	if a.metrics != nil {
		for _, item := range a.metrics.TokenSnapshot() {
			resp.Tokens = append(resp.Tokens, TokenUsageItem{
				Path:     item.Key.Path,
				Model:    item.Key.Model,
				Provider: item.Key.Provider,
				Type:     item.Key.Type,
				Client:   item.Key.Client,
				Tokens:   item.Value,
			})
			resp.TotalTokens += item.Value
		}
		for _, item := range a.metrics.CostSnapshot() {
			resp.Costs = append(resp.Costs, CostUsageItem{
				Path:     item.Key.Path,
				Model:    item.Key.Model,
				Provider: item.Key.Provider,
				Type:     item.Key.Type,
				Client:   item.Key.Client,
				CostUSD:  item.Value,
			})
			resp.TotalCostUSD += item.Value
		}
		for _, item := range a.metrics.RateLimitRejectionSnapshot() {
			resp.Rejections = append(resp.Rejections, RateLimitRejectionItem{
				Path:   item.Key.Path,
				Client: item.Key.Client,
				Count:  item.Value,
			})
			resp.TotalRejections += item.Value
		}
	}

	if a.rateLimiter != nil {
		snap := a.rateLimiter.Snapshot()
		if snap != nil {
			resp.RateLimit.DefaultRequestsPerMinute = snap.DefaultRequestsPerMinute
			resp.RateLimit.DefaultUserRequestsPerMinute = snap.DefaultUserRequestsPerMinute
			resp.RateLimit.WindowSeconds = snap.WindowSeconds
			for _, bucket := range snap.Buckets {
				resp.RateLimit.Clients = append(resp.RateLimit.Clients, RateLimitClientUsage{
					Client:          displayBucketClient(bucket),
					User:            bucket.User,
					Count:           bucket.Count,
					Limit:           bucket.Limit,
					Remaining:       bucket.Remaining,
					ResetsInSeconds: bucket.ResetsInSeconds,
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// displayBucketClient renders a rate limit bucket key for display.
// Named clients are shown as-is; raw API keys / IPs are masked because the
// dashboard API has no authentication of its own.
func displayBucketClient(bucket gwmiddleware.RateLimitBucketSnapshot) string {
	if bucket.Client != "" {
		return bucket.Client
	}
	key := strings.TrimPrefix(bucket.Key, "client:")
	if key == "anonymous" || key == "" {
		return key
	}
	return maskAPIKey(key)
}
