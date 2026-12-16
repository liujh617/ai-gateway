package dashboard

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	gwmiddleware "open-ai-gateway/internal/middleware"
)

// API represents the dashboard API server
type API struct {
	config      *Config
	logReader   *LogReader
	stats       *StatsCollector
	metrics     *gwmiddleware.Metrics
	rateLimiter *gwmiddleware.RateLimiter
	mux         *chi.Mux
	apiV1       chi.Router
}

// Config holds dashboard configuration
type Config struct {
	AuditPath        string
	AlertsPath       string
	EncryptionKey    []byte
	MaxLogLines      int
	EnableDecryption bool
	Metrics          *gwmiddleware.Metrics
	RateLimiter      *gwmiddleware.RateLimiter
	// AuthTokens 保护 /api/v1/* 读取端；RequireAuth=true 时必须配置。
	AuthTokens  []string
	RequireAuth bool
}

// NewAPI creates a new dashboard API instance
func NewAPI(cfg *Config) (*API, error) {
	logReader, err := NewLogReader(cfg.AuditPath, cfg.EncryptionKey, cfg.EnableDecryption)
	if err != nil {
		return nil, err
	}

	stats := NewStatsCollector(logReader)

	return &API{
		config:      cfg,
		logReader:   logReader,
		stats:       stats,
		metrics:     cfg.Metrics,
		rateLimiter: cfg.RateLimiter,
	}, nil
}

// Router returns the chi router for the dashboard API
func (a *API) Router() http.Handler {
	if a.mux != nil {
		return a.mux
	}
	r := chi.NewRouter()

	// Middleware
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.SetHeader("Content-Type", "application/json"))

	// CORS headers (for development)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Dashboard-Token")

			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}

			next.ServeHTTP(w, r)
		})
	})

	// API routes（/api/v1/* 读取端独立鉴权）
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(a.apiAuthMiddleware)
		a.apiV1 = r
		// Status and Health
		r.Get("/status", a.handleStatus)
		r.Get("/stats", a.handleStats)

		// Usage / traffic control
		r.Get("/usage", a.handleUsage)

		// Audit Logs
		r.Get("/audit/logs", a.handleAuditLogs)
		r.Get("/audit/logs/{id}", a.handleAuditLogDetail)

		// PII Detection
		r.Get("/pii/violations", a.handlePIIViolations)
		r.Get("/pii/stats", a.handlePIIStats)

		// Content Safety
		r.Get("/content-safety/violations", a.handleContentSafetyViolations)
		r.Get("/content-safety/stats", a.handleContentSafetyStats)

		// Alerts
		r.Get("/alerts", a.handleAlerts)
		r.Get("/alerts/stats", a.handleAlertsStats)
	})

	// Serve static files for the web dashboard（构建产物由 go:embed 嵌入）
	r.Get("/dashboard", http.RedirectHandler("/dashboard/", http.StatusMovedPermanently).ServeHTTP)
	r.Get("/dashboard/*", a.staticHandler().ServeHTTP)

	a.mux = r
	return r
}

// MountConfigAPI mounts the configuration management routes onto the dashboard router
func (a *API) MountConfigAPI(c *ConfigAPI) {
	a.Router() // ensure mux exists
	c.RegisterRoutes(a.apiV1)
}

// handleStatus returns gateway status
func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	status := map[string]interface{}{
		"status":    "running",
		"version":   "1.4.0",
		"timestamp": getCurrentTimestamp(),
		"features": map[string]bool{
			"audit_enabled":  true,
			"pii_detection":  true,
			"content_safety": true,
			"alerting":       true,
		},
	}

	writeJSON(w, http.StatusOK, status)
}

// handleStats returns summary statistics
func (a *API) handleStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stats, err := a.stats.GetSummary(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get stats")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// handleAuditLogs returns audit logs with filters
func (a *API) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Parse query parameters
	filter := ParseAuditLogFilter(r)

	// 按 request_id 聚合，一条请求一行
	requests, total, err := a.logReader.ListRequests(ctx, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list audit logs")
		return
	}

	response := map[string]interface{}{
		"logs":  requests,
		"total": total,
		"page":  filter.Page,
		"size":  filter.Size,
	}

	writeJSON(w, http.StatusOK, response)
}

// handleAuditLogDetail returns a single audit log detail
func (a *API) handleAuditLogDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	requestID := chi.URLParam(r, "id")

	// 返回请求级摘要 + 该请求的全部审计事件
	events, err := a.logReader.GetRequestEvents(ctx, requestID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get audit log")
		return
	}
	if len(events) == 0 {
		writeError(w, http.StatusNotFound, "audit log not found")
		return
	}

	summary := &RequestSummary{
		ID:         requestID,
		RequestID:  requestID,
		Timestamp:  events[0].Timestamp,
		Provider:   events[0].Provider,
		Model:      events[0].Model,
		Path:       events[0].Path,
		StatusCode: events[0].StatusCode,
		DurationMS: events[0].LatencyMs,
		EventCount: len(events),
	}
	for _, log := range events {
		summary.HasPII = summary.HasPII || log.PIIDetected
		summary.HasContentSafety = summary.HasContentSafety || log.ContentSafety
		if log.Event == "stream_chunk" {
			summary.ChunkCount++
		}
		if log.Event == "error" && summary.Error == "" {
			summary.Error = log.Error
		}
		switch log.Event {
		case "stream_done", "response", "error":
			if log.StatusCode != 0 {
				summary.StatusCode = log.StatusCode
			}
			if log.LatencyMs > 0 {
				summary.DurationMS = log.LatencyMs
			}
		}
	}

	type detail struct {
		RequestSummary
		Events []AuditLog `json:"events"`
	}
	writeJSON(w, http.StatusOK, detail{RequestSummary: *summary, Events: events})
}

// handlePIIViolations returns PII violations list
func (a *API) handlePIIViolations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	filter := ParsePIIViolationFilter(r)

	violations, total, err := a.stats.GetPIIViolations(ctx, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get PII violations")
		return
	}

	response := map[string]interface{}{
		"violations": violations,
		"total":      total,
		"page":       filter.Page,
		"size":       filter.Size,
	}

	writeJSON(w, http.StatusOK, response)
}

// handlePIIStats returns PII statistics
func (a *API) handlePIIStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stats, err := a.stats.GetPIIStats(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get PII stats")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// handleContentSafetyViolations returns content safety violations list
func (a *API) handleContentSafetyViolations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	filter := ParseContentSafetyViolationFilter(r)

	violations, total, err := a.stats.GetContentSafetyViolations(ctx, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get content safety violations")
		return
	}

	response := map[string]interface{}{
		"violations": violations,
		"total":      total,
		"page":       filter.Page,
		"size":       filter.Size,
	}

	writeJSON(w, http.StatusOK, response)
}

// handleContentSafetyStats returns content safety statistics
func (a *API) handleContentSafetyStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stats, err := a.stats.GetContentSafetyStats(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get content safety stats")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// handleAlerts returns alerts list
func (a *API) handleAlerts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	filter := ParseAlertFilter(r)

	alerts, total, err := a.stats.GetAlerts(ctx, filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get alerts")
		return
	}

	response := map[string]interface{}{
		"alerts": alerts,
		"total":  total,
		"page":   filter.Page,
		"size":   filter.Size,
	}

	writeJSON(w, http.StatusOK, response)
}

// handleAlertsStats returns alert statistics
func (a *API) handleAlertsStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	stats, err := a.stats.GetAlertStats(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get alert stats")
		return
	}

	writeJSON(w, http.StatusOK, stats)
}

// apiAuthMiddleware 保护 /api/v1/*。审计读取与配置接口不接受匿名访问。
func (a *API) apiAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		tokens := a.config.AuthTokens
		if len(tokens) == 0 {
			if a.config.RequireAuth {
				writeError(w, http.StatusServiceUnavailable, "dashboard auth is not configured")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		candidate := dashboardToken(r)
		if candidate == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dashboard"`)
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		for _, token := range tokens {
			if token != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(token)) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="dashboard"`)
		writeError(w, http.StatusUnauthorized, "unauthorized")
	})
}

func dashboardToken(r *http.Request) string {
	if header := strings.TrimSpace(r.Header.Get("Authorization")); header != "" {
		if len(header) > 7 && strings.EqualFold(header[:7], "bearer ") {
			return strings.TrimSpace(header[7:])
		}
	}
	if token := strings.TrimSpace(r.Header.Get("X-Dashboard-Token")); token != "" {
		return token
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}
