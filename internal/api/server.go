package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/conversation"
	"open-ai-gateway/internal/middleware"
	providerdialect "open-ai-gateway/internal/provider/dialect"
	realtoken "open-ai-gateway/internal/realtimetoken"
	"open-ai-gateway/internal/reasoningenvelope"
	"open-ai-gateway/internal/requestctx"
	"open-ai-gateway/internal/responsestore"
	"open-ai-gateway/internal/router"
	"open-ai-gateway/internal/routes"
	"open-ai-gateway/internal/version"
	"open-ai-gateway/internal/wsproxy"
)

type Server struct {
	router                *router.ModelRouter
	logger                *slog.Logger
	credentials           []middleware.AuthCredential
	requestTimeout        time.Duration
	streamTimeout         time.Duration
	rateLimiter           *middleware.RateLimiter
	metrics               *middleware.Metrics
	providerHealth        *providerHealth
	clientModels          map[string]map[string]bool
	maxBodyBytes          int64
	audit                 audit.Recorder
	auditMode             string
	auditContentPolicy    string
	auditPrefixMaxBytes   int
	recordStreamChunks    bool
	piiDetector           audit.Detector
	piiAction             audit.PIIDetectionAction
	contentSafetyDetector audit.ContentSafetyDetector
	contentSafetyAction   audit.ContentSafetyAction
	intentClassifier      audit.IntentClassifier
	intentPolicy          audit.IntentPolicy
	intentMode            audit.IntentMode
	intentFailOpen        bool
	realtimeConfig        *wsproxy.Config
	realtimeTokens        *realtoken.Store
	realtimeClientQuotas  *wsproxy.ClientQuota
	responseStore         *responsestore.Store
	dialects              *providerdialect.Registry
	reasoningEnvelope     *reasoningenvelope.Codec
	reasoningAudience     string
	conversationLimits    conversation.Limits
}

type Options struct {
	RequestTimeout        time.Duration
	StreamTimeout         time.Duration
	RateLimiter           *middleware.RateLimiter
	Metrics               *middleware.Metrics
	ProviderHealthOptions ProviderHealthOptions
	Credentials           []middleware.AuthCredential
	ClientModels          map[string][]string
	MaxBodyBytes          int64
	Audit                 audit.Recorder
	AuditMode             string
	AuditContentPolicy    string
	AuditPrefixMaxBytes   int
	RecordStreamChunks    bool
	PIIDetector           audit.Detector
	PIIDetectionAction    audit.PIIDetectionAction
	ContentSafetyDetector audit.ContentSafetyDetector
	ContentSafetyAction   audit.ContentSafetyAction
	IntentClassifier      audit.IntentClassifier
	IntentPolicy          audit.IntentPolicy
	IntentMode            audit.IntentMode
	IntentFailOpen        bool
	ResponseStore         *responsestore.Store
	RealtimeConfig        *wsproxy.Config
	Dialects              *providerdialect.Registry
	ReasoningEnvelope     *reasoningenvelope.Codec
	ReasoningAudience     string
	ConversationLimits    conversation.Limits
}

func NewServer(modelRouter *router.ModelRouter, apiKey string, logger *slog.Logger, options ...Options) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	opts := Options{
		RequestTimeout: 60 * time.Second,
		StreamTimeout:  10 * time.Minute,
	}
	if len(options) > 0 {
		opts = options[0]
		if opts.RequestTimeout == 0 {
			opts.RequestTimeout = 60 * time.Second
		}
		if opts.StreamTimeout == 0 {
			opts.StreamTimeout = 10 * time.Minute
		}
	}
	if opts.Metrics == nil {
		opts.Metrics = middleware.NewMetrics()
	}
	opts.Metrics.SetResponseStore(opts.ResponseStore)
	if opts.Audit == nil {
		opts.Audit = audit.NoopRecorder{}
	}
	if opts.AuditMode == "" {
		opts.AuditMode = audit.DefaultMode
	}
	if opts.AuditContentPolicy == "" {
		opts.AuditContentPolicy = audit.DefaultContentPolicy
	}
	if opts.AuditPrefixMaxBytes == 0 {
		opts.AuditPrefixMaxBytes = audit.DefaultPrefixMaxBytes
	}
	if opts.Dialects == nil {
		opts.Dialects = providerdialect.NewRegistry()
		_ = opts.Dialects.Register(providerdialect.NewOpenAICompatible())
	}
	if opts.ConversationLimits.MaxItems == 0 {
		opts.ConversationLimits = conversation.Limits{MaxItems: 256, MaxToolCallsPerTurn: 64, MaxReasoningBytes: 524288}
	}
	if opts.RateLimiter != nil {
		opts.RateLimiter.SetRejectionObserver(opts.Metrics)
	}
	credentials := append([]middleware.AuthCredential(nil), opts.Credentials...)
	if len(credentials) == 0 && apiKey != "" {
		credentials = []middleware.AuthCredential{{
			Client: "default",
			APIKey: apiKey,
		}}
	}
	providerHealth := newProviderHealth(opts.ProviderHealthOptions)
	for _, providerName := range modelRouter.ProviderNames() {
		providerHealth.Register(providerName)
		opts.Metrics.ObserveProviderHealth(providerName, true)
	}
	return &Server{
		router:                modelRouter,
		credentials:           credentials,
		logger:                logger,
		requestTimeout:        opts.RequestTimeout,
		streamTimeout:         opts.StreamTimeout,
		rateLimiter:           opts.RateLimiter,
		metrics:               opts.Metrics,
		providerHealth:        providerHealth,
		clientModels:          copyClientModels(opts.ClientModels),
		maxBodyBytes:          opts.MaxBodyBytes,
		audit:                 opts.Audit,
		auditMode:             opts.AuditMode,
		auditContentPolicy:    opts.AuditContentPolicy,
		auditPrefixMaxBytes:   opts.AuditPrefixMaxBytes,
		recordStreamChunks:    opts.RecordStreamChunks,
		piiDetector:           opts.PIIDetector,
		piiAction:             opts.PIIDetectionAction,
		contentSafetyDetector: opts.ContentSafetyDetector,
		contentSafetyAction:   opts.ContentSafetyAction,
		intentClassifier:      opts.IntentClassifier,
		intentPolicy:          opts.IntentPolicy,
		intentMode:            opts.IntentMode,
		intentFailOpen:        opts.IntentFailOpen,
		realtimeConfig:        opts.RealtimeConfig,
		realtimeTokens:        realtoken.NewStore(),
		responseStore:         opts.ResponseStore,
		dialects:              opts.Dialects,
		reasoningEnvelope:     opts.ReasoningEnvelope,
		reasoningAudience:     opts.ReasoningAudience,
		conversationLimits:    opts.ConversationLimits,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	handlers := s.routeHandlers()
	for _, route := range routes.All() {
		handler, ok := handlers[route.Path]
		if !ok {
			panic("missing handler for route " + route.Path)
		}
		mux.HandleFunc(route.RegistrationPattern(), handler)
	}
	mux.HandleFunc("/", s.handleNotFound)

	var handler http.Handler = mux
	handler = s.methodNotAllowed(handler)
	if s.rateLimiter != nil {
		handler = s.rateLimiter.Middleware(s)(handler)
	}
	handler = middleware.UserContext(s)(handler)
	handler = middleware.Auth(s.credentials, s)(handler)
	if s.metrics != nil {
		handler = s.metrics.Middleware(handler)
	}
	handler = middleware.Logging(s.logger)(handler)
	handler = middleware.RequestID(handler)
	handler = middleware.Recovery(s.logger, s)(handler)
	handler = middleware.SecurityHeaders(handler)
	return handler
}

func (s *Server) routeHandlers() map[string]func(http.ResponseWriter, *http.Request) {
	return map[string]func(http.ResponseWriter, *http.Request){
		routes.HealthzPath:                  s.handleHealthz,
		routes.ReadyzPath:                   s.handleReadyz,
		routes.VersionPath:                  s.handleVersion,
		routes.MetricsPath:                  s.handleMetrics,
		routes.ModelsPath:                   s.handleModels,
		routes.ModelsRetrievePath:           s.handleModel,
		routes.ChatCompletionsPath:          s.handleChatCompletions,
		routes.ResponsesPath:                s.handleResponses,
		routes.ResponsesRetrievePath:        s.handleResponse,
		routes.CompletionsPath:              s.handleCompletions,
		routes.ImageGenerationsPath:         s.handleImageGenerations,
		routes.ModerationsPath:              s.handleModerations,
		routes.EmbeddingsPath:               s.handleEmbeddings,
		routes.AudioTranscriptionsPath:      s.handleAudioTranscriptions,
		routes.AudioTranslationsPath:        s.handleAudioTranslations,
		routes.AudioSpeechPath:              s.handleAudioSpeech,
		routes.BatchesPath:                  s.handleBatches,
		routes.BatchesRetrievePath:          s.handleRetrieveBatch,
		routes.BatchesCancelPath:            s.handleCancelBatch,
		routes.FilesPath:                    s.handleFiles,
		routes.FilesRetrievePath:            s.handleRetrieveFile,
		routes.FilesContentPath:             s.handleRetrieveFile,
		routes.FineTuningJobsPath:           s.handleFineTuningJobs,
		routes.FineTuningJobRetrievePath:    s.handleRetrieveFineTuningJob,
		routes.FineTuningJobEventsPath:      s.handleFineTuningJobEvents,
		routes.FineTuningJobCancelPath:      s.handleCancelFineTuningJob,
		routes.FineTuningJobCheckpointsPath: s.handleFineTuningJobCheckpoints,
		routes.AnthropicMessagesPath:        s.handleAnthropicMessages,
		routes.AnthropicCountTokensPath:     s.handleAnthropicMessages,
		routes.RealtimePath:                 s.handleRealtime,
		routes.RealtimeTokensPath:           s.handleRealtimeTokens,
	}
}

func (s *Server) WriteError(w http.ResponseWriter, err *compat.Error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(err.Status)
	_ = json.NewEncoder(w).Encode(compat.ErrorResponseFor(err))
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err *compat.Error) {
	middleware.SetLogError(r.Context(), err.Type, err.Code)
	s.WriteError(w, err)
}

// checkUserRateLimit 在请求体仅携带 user 字段时执行 end-user 级限流检查。
// X-User-Id 已在 middleware 层完成检查，存在时直接放行。
// 返回 false 表示请求已被拒绝。
func (s *Server) checkUserRateLimit(w http.ResponseWriter, r *http.Request, rawUser string) bool {
	if s.rateLimiter == nil || middleware.UserFromContext(r.Context()) != "" {
		return true
	}
	user := middleware.NormalizeEndUser(rawUser)
	if user == "" {
		return true
	}
	middleware.SetLogUser(r.Context(), user)
	client := middleware.ClientFromContext(r.Context())
	allowed, retryAfter := s.rateLimiter.CheckUser(client, user)
	if allowed {
		return true
	}
	middleware.SetLogError(r.Context(), "rate_limit_error", nil)
	if s.metrics != nil {
		if client == "" {
			client = "unconfigured"
		}
		s.metrics.ObserveRateLimitRejection(r.URL.Path, client, middleware.RateLimitLevelUser)
	}
	w.Header().Set("Retry-After", middleware.RetryAfterSeconds(retryAfter))
	s.WriteError(w, compat.RateLimit("user rate limit exceeded"))
	return false
}

func (s *Server) writeAuditedError(w http.ResponseWriter, r *http.Request, path string, externalModel string, err *compat.Error) {
	s.writeError(w, r, err)
	event := s.auditBaseEvent(r, audit.EventError, path, externalModel)
	event.Status = err.Status
	event.Body = rawBody(compat.ErrorResponseFor(err))
	s.recordAudit(r.Context(), event)
}

// recordAudit 在交给 Recorder 之前完成模式裁剪、脱敏与摘要，
// 保证 handler 不会把原始 Body 透传到持久层；JSONLRecorder 仍会再执行一次
// 同样的管线作为防御纵深。
func (s *Server) recordAudit(ctx context.Context, event audit.Event) {
	opts := audit.PrepareOptions{
		Mode:                  s.auditMode,
		ContentPolicy:         s.auditContentPolicy,
		PrefixMaxBytes:        s.auditPrefixMaxBytes,
		Detector:              s.piiDetector,
		PIIAction:             s.piiAction,
		ContentSafetyDetector: s.contentSafetyDetector,
		ContentSafetyAction:   s.contentSafetyAction,
	}
	if !audit.PrepareEvent(ctx, &event, opts) {
		return
	}
	s.audit.Record(ctx, event)
}

// recordStreamAbort 记录 SSE 断连/失败时的最终审计事件（不缓存响应正文）。
func (s *Server) recordStreamAbort(r *http.Request, path, externalModel, providerName, upstreamModel, reason string, agg *audit.StreamAggregator) {
	event := s.auditBaseEvent(r, audit.EventError, path, externalModel)
	event.Provider = providerName
	event.UpstreamModel = upstreamModel
	event.Error = reason
	agg.Apply(&event)
	s.recordAudit(r.Context(), event)
}

func (s *Server) auditBaseEvent(r *http.Request, event string, path string, externalModel string) audit.Event {
	ev := audit.Event{
		Event:         event,
		RequestID:     requestctx.RequestID(r.Context()),
		TraceID:       audit.TraceIDFromRequest(r),
		Path:          path,
		Client:        clientFromContext(r.Context()),
		ExternalModel: externalModel,
	}
	if detection, ok := audit.IntentDetectionFromContext(r.Context()); ok {
		ev.IntentDetection = &detection
	}
	if started := requestctx.StartedAt(r.Context()); !started.IsZero() {
		ev.DurationMS = time.Since(started).Milliseconds()
	}
	return ev
}

func rawBody(value any) json.RawMessage {
	payload, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return payload
}

// gateRejections runs request-side PII and content safety detection.
// Returns a rejection message when the request must be blocked, or "" to allow.
func (s *Server) gateRejections(ctx context.Context, body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if s.piiDetector != nil && s.piiAction == audit.PIIActionReject {
		if result, err := s.piiDetector.Detect(ctx, string(body)); err == nil && result.HasPII {
			return fmt.Sprintf("PII detected in request: %d instances found", result.TotalCount)
		}
	}
	if s.contentSafetyDetector != nil && s.contentSafetyAction == audit.ContentSafetyActionReject {
		if result, err := s.contentSafetyDetector.Detect(ctx, string(body)); err == nil && result.HasViolation {
			return fmt.Sprintf("content safety violation detected in request (%d matches)", result.TotalCount)
		}
	}
	return ""
}

func (s *Server) checkIntent(w http.ResponseWriter, r *http.Request, text string) (*http.Request, bool) {
	if s.intentClassifier == nil || s.intentPolicy == nil || s.intentMode == audit.IntentModeOff {
		return r, true
	}
	if strings.TrimSpace(text) == "" {
		return r, true
	}
	started := time.Now()
	classification, err := s.intentClassifier.Classify(r.Context(), text)
	if s.metrics != nil {
		s.metrics.ObserveIntentInference(time.Since(started))
	}
	if err != nil {
		if s.metrics != nil {
			s.metrics.ObserveIntentFailure(intentFailureReason(err))
		}
		if s.intentFailOpen {
			return r, true
		}
		middleware.SetLogError(r.Context(), "server_error", nil)
		s.WriteError(w, compat.ServerError(http.StatusServiceUnavailable, "intent classifier unavailable"))
		return r, false
	}
	decision := s.intentPolicy.Decide(classification)
	if s.metrics != nil {
		s.metrics.ObserveIntentClassification(classification.Label, string(decision.Action))
	}
	detection := audit.IntentDetection{
		LabelID:    classification.LabelID,
		Label:      classification.Label,
		Confidence: classification.Confidence,
		Action:     string(decision.Action),
	}
	r = r.WithContext(audit.WithIntentDetection(r.Context(), detection))
	if s.intentMode != audit.IntentModeEnforce {
		return r, true
	}
	if decision.Action == audit.IntentActionBlock || decision.Action == audit.IntentActionReview {
		middleware.SetLogError(r.Context(), "invalid_request_error", nil)
		s.WriteError(w, compat.NewError(http.StatusForbidden, "invalid_request_error", "request blocked by safety policy", nil))
		return r, false
	}
	return r, true
}

func intentFailureReason(err error) string {
	switch {
	case err == nil:
		return ""
	case strings.Contains(err.Error(), "context deadline exceeded"):
		return "timeout"
	case strings.Contains(err.Error(), "status"):
		return "http_error"
	case strings.Contains(err.Error(), "unmarshal"), strings.Contains(err.Error(), "invalid character"), strings.Contains(err.Error(), "empty label"):
		return "decode_error"
	default:
		return "request_error"
	}
}

func intentTextFromChatMessages(messages []compat.ChatMessage) string {
	parts := make([]string, 0, len(messages))
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		if text := textFromRawMessage(message.Content); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func intentTextFromRawInput(raw json.RawMessage) string {
	return textFromRawMessage(raw)
}

func intentTextFromResponses(raw json.RawMessage) string {
	return textFromRawMessage(raw)
}

func textFromRawMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var texts []string
	if json.Unmarshal(raw, &texts) == nil {
		for i := range texts {
			texts[i] = strings.TrimSpace(texts[i])
		}
		return strings.TrimSpace(strings.Join(texts, "\n"))
	}
	var parts []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		collected := make([]string, 0, len(parts))
		for _, part := range parts {
			switch {
			case strings.TrimSpace(part.Text) != "":
				collected = append(collected, strings.TrimSpace(part.Text))
			case len(part.Content) > 0:
				if nested := textFromRawMessage(part.Content); nested != "" {
					collected = append(collected, nested)
				}
			}
		}
		return strings.TrimSpace(strings.Join(collected, "\n"))
	}
	var object struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &object) == nil {
		if strings.TrimSpace(object.Text) != "" {
			return strings.TrimSpace(object.Text)
		}
		if len(object.Content) > 0 {
			return textFromRawMessage(object.Content)
		}
	}
	return ""
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(compat.ModelListResponse{
		Object: "list",
		Data:   s.modelsForClient(middleware.ClientFromContext(r.Context())),
	})
}

func (s *Server) handleModel(w http.ResponseWriter, r *http.Request) {
	modelID := r.PathValue("model")
	if !s.modelAllowedForRequest(r, modelID) {
		s.writeError(w, r, compat.ModelNotFound(modelID))
		return
	}
	model, ok := s.router.Model(modelID)
	if !ok {
		s.writeError(w, r, compat.ModelNotFound(modelID))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(model)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
	})
}

func (s *Server) modelAllowedForRequest(r *http.Request, model string) bool {
	client := middleware.ClientFromContext(r.Context())
	allowed, ok := s.clientModels[client]
	if !ok || len(allowed) == 0 {
		return true
	}
	return allowed[model]
}

func (s *Server) modelsForClient(client string) []compat.Model {
	models := s.router.Models()
	allowed, ok := s.clientModels[client]
	if !ok || len(allowed) == 0 {
		return models
	}
	filtered := models[:0]
	for _, model := range models {
		if allowed[model.ID] {
			filtered = append(filtered, model)
		}
	}
	return filtered
}

func copyClientModels(in map[string][]string) map[string]map[string]bool {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]map[string]bool, len(in))
	for client, models := range in {
		if client == "" || len(models) == 0 {
			continue
		}
		allowed := make(map[string]bool, len(models))
		for _, model := range models {
			if model != "" {
				allowed[model] = true
			}
		}
		if len(allowed) > 0 {
			out[client] = allowed
		}
	}
	return out
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	modelCount := s.router.ModelCount()
	if modelCount == 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method == http.MethodHead {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "not_ready",
			"models": modelCount,
		})
		return
	}
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ready",
		"models": modelCount,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	s.syncProviderHealthMetrics()
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		return
	}
	s.metrics.WritePrometheus(w)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(version.Current())
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, r, compat.NotFound("route not found"))
}

func (s *Server) methodNotAllowed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed, known := routes.MethodAllowed(r.URL.Path, r.Method)
		if !known || allowed {
			next.ServeHTTP(w, r)
			return
		}
		if allow, ok := routes.AllowHeader(r.URL.Path); ok {
			w.Header().Set("Allow", allow)
		}
		s.writeError(w, r, compat.MethodNotAllowed("method not allowed"))
	})
}
