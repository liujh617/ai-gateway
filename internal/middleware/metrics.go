package middleware

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"open-ai-gateway/internal/responsestore"
	"open-ai-gateway/internal/routes"
)

type Metrics struct {
	mu                    sync.Mutex
	requests              map[metricKey]requestMetric
	tokens                map[TokenMetricKey]int64
	costs                 map[CostMetricKey]float64
	rateLimitRejections   map[RateLimitRejectionMetricKey]int64
	intentClassifications map[intentClassificationMetricKey]int64
	intentFailures        map[string]int64
	intentInferenceMS     float64
	circuitOpen           map[circuitOpenMetricKey]int64
	fallbacks             map[fallbackMetricKey]int64
	health                map[string]bool
	responseStore         *responsestore.Store
}

func (m *Metrics) SetResponseStore(store *responsestore.Store) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.responseStore = store
	m.mu.Unlock()
}

type metricsFieldsKey struct{}

type MetricsFields struct {
	Client string
}

type metricKey struct {
	Method string
	Path   string
	Status int
	Client string
}

type requestMetric struct {
	Count           int64
	DurationSeconds float64
}

type TokenMetricKey struct {
	Path     string
	Model    string
	Provider string
	Type     string
	Client   string
}

type CostMetricKey struct {
	Path     string
	Model    string
	Provider string
	Type     string
	Client   string
}

type RateLimitRejectionMetricKey struct {
	Path   string
	Client string
	Level  string // "client" 或 "user"，标识触发限流的层级
}

type intentClassificationMetricKey struct {
	Label  string
	Action string
}

type circuitOpenMetricKey struct {
	Path     string
	Model    string
	Provider string
	Client   string
}

type fallbackMetricKey struct {
	Path         string
	Model        string
	FromProvider string
	ToProvider   string
	Client       string
}

func NewMetrics() *Metrics {
	return &Metrics{
		requests:              make(map[metricKey]requestMetric),
		tokens:                make(map[TokenMetricKey]int64),
		costs:                 make(map[CostMetricKey]float64),
		rateLimitRejections:   make(map[RateLimitRejectionMetricKey]int64),
		intentClassifications: make(map[intentClassificationMetricKey]int64),
		intentFailures:        make(map[string]int64),
		circuitOpen:           make(map[circuitOpenMetricKey]int64),
		fallbacks:             make(map[fallbackMetricKey]int64),
		health:                make(map[string]bool),
	}
}

func (m *Metrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		fields := &MetricsFields{}
		r = r.WithContext(context.WithValue(r.Context(), metricsFieldsKey{}, fields))
		rec := &metricsRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		client := fields.Client
		if client == "" {
			if routes.IsPublicPath(r.URL.Path) {
				client = "public"
			} else {
				client = "unauthenticated"
			}
		}
		m.Observe(r.Method, routes.NormalizePath(r.URL.Path), rec.status, client, time.Since(started))
	})
}

func SetMetricsClient(ctx context.Context, client string) {
	fields, _ := ctx.Value(metricsFieldsKey{}).(*MetricsFields)
	if fields == nil {
		return
	}
	fields.Client = client
}

func (m *Metrics) Observe(method, path string, status int, client string, duration time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := metricKey{Method: method, Path: path, Status: status, Client: client}
	current := m.requests[key]
	current.Count++
	current.DurationSeconds += duration.Seconds()
	m.requests[key] = current
}

func (m *Metrics) ObserveTokens(path, model, providerName, tokenType, client string, tokens int) {
	if m == nil || tokens <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := TokenMetricKey{
		Path:     routes.NormalizePath(path),
		Model:    model,
		Provider: providerName,
		Type:     tokenType,
		Client:   client,
	}
	m.tokens[key] += int64(tokens)
}

func (m *Metrics) ObserveTokenCostUSD(path, model, providerName, tokenType, client string, cost float64) {
	if m == nil || cost <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := CostMetricKey{
		Path:     routes.NormalizePath(path),
		Model:    model,
		Provider: providerName,
		Type:     tokenType,
		Client:   client,
	}
	m.costs[key] += cost
}

func (m *Metrics) ObserveRateLimitRejection(path, client, level string) {
	if m == nil {
		return
	}
	if client == "" {
		client = "unconfigured"
	}
	if level == "" {
		level = "client"
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := RateLimitRejectionMetricKey{
		Path:   routes.NormalizePath(path),
		Client: client,
		Level:  level,
	}
	m.rateLimitRejections[key]++
}

func (m *Metrics) ObserveIntentClassification(label, action string) {
	if m == nil {
		return
	}
	if label == "" {
		label = "unknown"
	}
	if action == "" {
		action = "allow"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intentClassifications[intentClassificationMetricKey{Label: label, Action: action}]++
}

func (m *Metrics) ObserveIntentFailure(reason string) {
	if m == nil {
		return
	}
	if reason == "" {
		reason = "request_error"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intentFailures[reason]++
}

func (m *Metrics) ObserveIntentInference(duration time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intentInferenceMS += float64(duration.Milliseconds())
}

func (m *Metrics) ObserveProviderCircuitOpen(path, model, providerName, client string) {
	if m == nil || model == "" || providerName == "" {
		return
	}
	if client == "" {
		client = "unconfigured"
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := circuitOpenMetricKey{
		Path:     routes.NormalizePath(path),
		Model:    model,
		Provider: providerName,
		Client:   client,
	}
	m.circuitOpen[key]++
}

func (m *Metrics) ObserveProviderFallback(path, model, fromProvider, toProvider, client string) {
	if m == nil || model == "" || fromProvider == "" || toProvider == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	key := fallbackMetricKey{
		Path:         routes.NormalizePath(path),
		Model:        model,
		FromProvider: fromProvider,
		ToProvider:   toProvider,
		Client:       client,
	}
	m.fallbacks[key]++
}

func (m *Metrics) ObserveProviderHealth(providerName string, healthy bool) {
	if m == nil || providerName == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.health[providerName] = healthy
}

func (m *Metrics) WritePrometheus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if m == nil {
		return
	}

	snapshot := m.RequestSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_http_requests_total Total HTTP requests.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_http_requests_total counter")
	for _, item := range snapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_http_requests_total{method=%q,path=%q,status=%q,client=%q} %d\n",
			item.Key.Method,
			item.Key.Path,
			fmt.Sprint(item.Key.Status),
			item.Key.Client,
			item.Value.Count,
		)
	}

	fmt.Fprintln(w, "# HELP open_ai_gateway_http_request_duration_seconds_total Total HTTP request duration in seconds.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_http_request_duration_seconds_total counter")
	for _, item := range snapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_http_request_duration_seconds_total{method=%q,path=%q,status=%q,client=%q} %.9f\n",
			item.Key.Method,
			item.Key.Path,
			fmt.Sprint(item.Key.Status),
			item.Key.Client,
			item.Value.DurationSeconds,
		)
	}

	tokenSnapshot := m.TokenSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_tokens_total Total provider-reported tokens.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_tokens_total counter")
	for _, item := range tokenSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_tokens_total{path=%q,model=%q,provider=%q,type=%q,client=%q} %d\n",
			item.Key.Path,
			item.Key.Model,
			item.Key.Provider,
			item.Key.Type,
			item.Key.Client,
			item.Value,
		)
	}

	costSnapshot := m.CostSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_token_cost_usd_total Total provider-reported token cost in USD.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_token_cost_usd_total counter")
	for _, item := range costSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_token_cost_usd_total{path=%q,model=%q,provider=%q,type=%q,client=%q} %.9f\n",
			item.Key.Path,
			item.Key.Model,
			item.Key.Provider,
			item.Key.Type,
			item.Key.Client,
			item.Value,
		)
	}

	rateLimitRejectionSnapshot := m.RateLimitRejectionSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_rate_limit_rejections_total Total gateway rate limit rejections.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_rate_limit_rejections_total counter")
	for _, item := range rateLimitRejectionSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_rate_limit_rejections_total{path=%q,client=%q,level=%q} %d\n",
			item.Key.Path,
			item.Key.Client,
			item.Key.Level,
			item.Value,
		)
	}

	intentSnapshot := m.IntentClassificationSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_intent_classifications_total Total intent classification decisions.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_intent_classifications_total counter")
	for _, item := range intentSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_intent_classifications_total{label=%q,action=%q} %d\n",
			item.Key.Label,
			item.Key.Action,
			item.Value,
		)
	}

	intentFailureSnapshot := m.IntentFailureSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_intent_failures_total Total intent classification failures.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_intent_failures_total counter")
	for _, item := range intentFailureSnapshot {
		fmt.Fprintf(w, "open_ai_gateway_intent_failures_total{reason=%q} %d\n", item.Reason, item.Value)
	}

	fmt.Fprintln(w, "# HELP open_ai_gateway_intent_inference_duration_ms_total Total intent inference duration in milliseconds.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_intent_inference_duration_ms_total counter")
	fmt.Fprintf(w, "open_ai_gateway_intent_inference_duration_ms_total %.0f\n", m.IntentInferenceSnapshot())

	circuitOpenSnapshot := m.CircuitOpenSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_provider_circuit_open_total Total provider attempts skipped because the circuit was open.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_provider_circuit_open_total counter")
	for _, item := range circuitOpenSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_provider_circuit_open_total{path=%q,model=%q,provider=%q,client=%q} %d\n",
			item.Key.Path,
			item.Key.Model,
			item.Key.Provider,
			item.Key.Client,
			item.Value,
		)
	}

	fallbackSnapshot := m.FallbackSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_provider_fallbacks_total Total provider fallback attempts.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_provider_fallbacks_total counter")
	for _, item := range fallbackSnapshot {
		fmt.Fprintf(w,
			"open_ai_gateway_provider_fallbacks_total{path=%q,model=%q,from_provider=%q,to_provider=%q,client=%q} %d\n",
			item.Key.Path,
			item.Key.Model,
			item.Key.FromProvider,
			item.Key.ToProvider,
			item.Key.Client,
			item.Value,
		)
	}

	healthSnapshot := m.HealthSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_provider_health_status Current provider health status.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_provider_health_status gauge")
	for _, item := range healthSnapshot {
		healthyValue := 0
		unhealthyValue := 1
		if item.Healthy {
			healthyValue = 1
			unhealthyValue = 0
		}
		fmt.Fprintf(w, "open_ai_gateway_provider_health_status{provider=%q,state=%q} %d\n", item.Provider, "healthy", healthyValue)
		fmt.Fprintf(w, "open_ai_gateway_provider_health_status{provider=%q,state=%q} %d\n", item.Provider, "unhealthy", unhealthyValue)
	}

	storeSnapshot := m.responseStoreSnapshot()
	fmt.Fprintln(w, "# HELP open_ai_gateway_response_store_entries Current stored response entries.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_response_store_entries gauge")
	fmt.Fprintf(w, "open_ai_gateway_response_store_entries %d\n", storeSnapshot.Entries)
	fmt.Fprintln(w, "# HELP open_ai_gateway_response_store_bytes Current stored response transcript bytes.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_response_store_bytes gauge")
	fmt.Fprintf(w, "open_ai_gateway_response_store_bytes %d\n", storeSnapshot.Bytes)
	fmt.Fprintln(w, "# HELP open_ai_gateway_response_store_evictions_total Total response store evictions.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_response_store_evictions_total counter")
	for _, reason := range []responsestore.EvictionReason{responsestore.EvictionExpired, responsestore.EvictionCapacity} {
		fmt.Fprintf(w, "open_ai_gateway_response_store_evictions_total{reason=%q} %d\n", reason, storeSnapshot.Evictions[reason])
	}
	fmt.Fprintln(w, "# HELP open_ai_gateway_response_store_misses_total Total response store lookup misses.")
	fmt.Fprintln(w, "# TYPE open_ai_gateway_response_store_misses_total counter")
	for _, reason := range []responsestore.MissReason{responsestore.MissNotFound, responsestore.MissExpired, responsestore.MissClient, responsestore.MissModel} {
		fmt.Fprintf(w, "open_ai_gateway_response_store_misses_total{reason=%q} %d\n", reason, storeSnapshot.Misses[reason])
	}
}

func (m *Metrics) responseStoreSnapshot() responsestore.Stats {
	m.mu.Lock()
	store := m.responseStore
	m.mu.Unlock()
	if store == nil {
		return responsestore.Stats{Evictions: map[responsestore.EvictionReason]uint64{}, Misses: map[responsestore.MissReason]uint64{}}
	}
	return store.Snapshot()
}

type RequestMetricItem struct {
	Key   metricKey
	Value requestMetric
}

func (m *Metrics) RequestSnapshot() []RequestMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]RequestMetricItem, 0, len(m.requests))
	for key, value := range m.requests {
		items = append(items, RequestMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Method, right.Method); cmp != 0 {
			return cmp < 0
		}
		if left.Status != right.Status {
			return left.Status < right.Status
		}
		return left.Client < right.Client
	})
	return items
}

type TokenMetricItem struct {
	Key   TokenMetricKey
	Value int64
}

func (m *Metrics) TokenSnapshot() []TokenMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]TokenMetricItem, 0, len(m.tokens))
	for key, value := range m.tokens {
		items = append(items, TokenMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Model, right.Model); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Provider, right.Provider); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Type, right.Type); cmp != 0 {
			return cmp < 0
		}
		return left.Client < right.Client
	})
	return items
}

type CostMetricItem struct {
	Key   CostMetricKey
	Value float64
}

func (m *Metrics) CostSnapshot() []CostMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]CostMetricItem, 0, len(m.costs))
	for key, value := range m.costs {
		items = append(items, CostMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Model, right.Model); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Provider, right.Provider); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Type, right.Type); cmp != 0 {
			return cmp < 0
		}
		return left.Client < right.Client
	})
	return items
}

type FallbackMetricItem struct {
	Key   fallbackMetricKey
	Value int64
}

type RateLimitRejectionMetricItem struct {
	Key   RateLimitRejectionMetricKey
	Value int64
}

type CircuitOpenMetricItem struct {
	Key   circuitOpenMetricKey
	Value int64
}

type IntentClassificationMetricItem struct {
	Key   intentClassificationMetricKey
	Value int64
}

type IntentFailureMetricItem struct {
	Reason string
	Value  int64
}

func (m *Metrics) RateLimitRejectionSnapshot() []RateLimitRejectionMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]RateLimitRejectionMetricItem, 0, len(m.rateLimitRejections))
	for key, value := range m.rateLimitRejections {
		items = append(items, RateLimitRejectionMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		return left.Client < right.Client
	})
	return items
}

func (m *Metrics) CircuitOpenSnapshot() []CircuitOpenMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]CircuitOpenMetricItem, 0, len(m.circuitOpen))
	for key, value := range m.circuitOpen {
		items = append(items, CircuitOpenMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Model, right.Model); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Provider, right.Provider); cmp != 0 {
			return cmp < 0
		}
		return left.Client < right.Client
	})
	return items
}

func (m *Metrics) IntentClassificationSnapshot() []IntentClassificationMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]IntentClassificationMetricItem, 0, len(m.intentClassifications))
	for key, value := range m.intentClassifications {
		items = append(items, IntentClassificationMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		if cmp := strings.Compare(items[i].Key.Label, items[j].Key.Label); cmp != 0 {
			return cmp < 0
		}
		return items[i].Key.Action < items[j].Key.Action
	})
	return items
}

func (m *Metrics) IntentFailureSnapshot() []IntentFailureMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]IntentFailureMetricItem, 0, len(m.intentFailures))
	for reason, value := range m.intentFailures {
		items = append(items, IntentFailureMetricItem{Reason: reason, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Reason < items[j].Reason
	})
	return items
}

func (m *Metrics) IntentInferenceSnapshot() float64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.intentInferenceMS
}

func (m *Metrics) FallbackSnapshot() []FallbackMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]FallbackMetricItem, 0, len(m.fallbacks))
	for key, value := range m.fallbacks {
		items = append(items, FallbackMetricItem{Key: key, Value: value})
	}
	sort.Slice(items, func(i, j int) bool {
		left := items[i].Key
		right := items[j].Key
		if cmp := strings.Compare(left.Path, right.Path); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.Model, right.Model); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.FromProvider, right.FromProvider); cmp != 0 {
			return cmp < 0
		}
		if cmp := strings.Compare(left.ToProvider, right.ToProvider); cmp != 0 {
			return cmp < 0
		}
		return left.Client < right.Client
	})
	return items
}

type HealthMetricItem struct {
	Provider string
	Healthy  bool
}

func (m *Metrics) HealthSnapshot() []HealthMetricItem {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	items := make([]HealthMetricItem, 0, len(m.health))
	for providerName, healthy := range m.health {
		items = append(items, HealthMetricItem{Provider: providerName, Healthy: healthy})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Provider < items[j].Provider
	})
	return items
}

type metricsRecorder struct {
	http.ResponseWriter
	status int
}

func (r *metricsRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *metricsRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
