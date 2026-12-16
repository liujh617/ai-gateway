package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"open-ai-gateway/internal/api"
	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/config"
	"open-ai-gateway/internal/conversation"
	"open-ai-gateway/internal/dashboard"
	"open-ai-gateway/internal/middleware"
	"open-ai-gateway/internal/provider"
	"open-ai-gateway/internal/provider/anthropic"
	"open-ai-gateway/internal/provider/azureopenai"
	"open-ai-gateway/internal/provider/deepseek"
	providerdialect "open-ai-gateway/internal/provider/dialect"
	"open-ai-gateway/internal/provider/fake"
	"open-ai-gateway/internal/provider/openai"
	"open-ai-gateway/internal/reasoningenvelope"
	"open-ai-gateway/internal/responsestore"
	"open-ai-gateway/internal/router"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if shouldHealthcheck(os.Args) {
		if err := runHealthcheckCommand(os.Getenv("GATEWAY_HEALTHCHECK_URL"), os.Getenv("GATEWAY_ADDR")); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck failed:", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if shouldInspectAudit(os.Args) {
		path, page, size := auditInspectArgs(os.Args)
		if err := runAuditInspectPage(os.Stdout, path, page, size); err != nil {
			logger.Error("audit inspect failed", "error", err)
			os.Exit(1)
		}
		return
	}

	configPath := os.Getenv("GATEWAY_CONFIG")
	if configPath == "" {
		configPath = config.FindConfig()
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	logger = newLogger(cfg.Log)
	if !cfg.ResponseStore.Enabled() {
		logger.Warn("response store disabled because at least one configured limit is zero")
	}

	if shouldCheckConfig(os.Args, os.Getenv("GATEWAY_CHECK_CONFIG")) {
		if err := runConfigCheck(os.Stdout, configPath); err != nil {
			logger.Error("config check failed", "error", err)
			os.Exit(1)
		}
		return
	}

	modelRouter, err := buildRouter(cfg)
	if err != nil {
		logger.Error("failed to build model router", "error", err)
		os.Exit(1)
	}
	dialects, reasoningCodec, conversationLimits, err := buildReasoningSupport(cfg)
	if err != nil {
		logger.Error("failed to configure reasoning support", "error", err)
		os.Exit(1)
	}

	piiDetector, contentSafetyDetector, err := buildDetectors(cfg)
	if err != nil {
		logger.Error("failed to configure request detectors", "error", err)
		os.Exit(1)
	}
	intentClassifier, intentPolicy, err := buildIntentDetection(cfg)
	if err != nil {
		logger.Error("failed to configure intent detection", "error", err)
		os.Exit(1)
	}
	auditRecorder, err := buildAuditRecorder(cfg, logger, piiDetector, contentSafetyDetector)
	if err != nil {
		logger.Error("failed to configure audit", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := auditRecorder.Close(); err != nil {
			logger.Debug("failed to close audit recorder", "error", err)
		}
	}()

	rateLimiter := middleware.NewTieredRateLimiter(
		cfg.RateLimit.RequestsPerMinute,
		cfg.ClientRateLimitMap(),
		cfg.RateLimit.UserRequestsPerMinute,
		cfg.ClientUserRateLimitMap(),
	)
	metrics := middleware.NewMetrics()
	apiServer := api.NewServer(modelRouter, cfg.APIKey, logger, api.Options{
		RequestTimeout: cfg.RequestTimeout(),
		StreamTimeout:  cfg.StreamTimeout(),
		RateLimiter:    rateLimiter,
		Metrics:        metrics,
		Credentials:    gatewayCredentials(cfg),
		ClientModels:   gatewayClientModels(cfg),
		ProviderHealthOptions: api.ProviderHealthOptions{
			FailureThreshold: cfg.ProviderHealth.FailureThreshold,
			Cooldown:         cfg.ProviderHealthCooldown(),
		},
		MaxBodyBytes:          cfg.MaxRequestBodyBytes,
		Audit:                 auditRecorder,
		AuditMode:             cfg.Audit.ActiveMode(),
		AuditContentPolicy:    cfg.Audit.ContentPolicy,
		AuditPrefixMaxBytes:   cfg.Audit.PrefixMaxBytes,
		RecordStreamChunks:    cfg.Audit.RecordStreamChunks,
		PIIDetector:           piiDetector,
		PIIDetectionAction:    audit.PIIDetectionAction(cfg.PIIDetection.Action),
		ContentSafetyDetector: contentSafetyDetectorOption(contentSafetyDetector),
		ContentSafetyAction:   audit.ContentSafetyAction(cfg.ContentSafety.Action),
		IntentClassifier:      intentClassifier,
		IntentPolicy:          intentPolicy,
		IntentMode:            audit.IntentMode(cfg.IntentDetection.Mode),
		IntentFailOpen:        cfg.IntentDetection.FailOpen,
		ResponseStore: responsestore.New(responsestore.Config{
			TTL:             time.Duration(cfg.ResponseStore.TTLSeconds) * time.Second,
			MaxEntries:      cfg.ResponseStore.MaxEntries,
			MaxContextBytes: cfg.ResponseStore.MaxContextBytes,
			MaxTotalBytes:   cfg.ResponseStore.MaxTotalBytes,
		}, nil),
		Dialects:           dialects,
		ReasoningEnvelope:  reasoningCodec,
		ReasoningAudience:  cfg.ReasoningEnvelope.Audience,
		ConversationLimits: conversationLimits,
	})
	// Dashboard 管理 API（/api/v1/*，MVP 无独立鉴权，仅建议本机使用）
	var dashboardKey []byte
	if cfg.Audit.Encryption.Enabled {
		dashboardKey, err = loadEncryptionKey(cfg.Audit.Encryption.KeyEnv)
		if err != nil {
			logger.Error("failed to load audit encryption key for dashboard", "error", err)
			os.Exit(1)
		}
	}
	dashboardAPI, err := dashboard.NewAPI(&dashboard.Config{
		AuditPath:        cfg.Audit.Path,
		AlertsPath:       cfg.Alerting.Storage.Path,
		EncryptionKey:    dashboardKey,
		EnableDecryption: cfg.Audit.Encryption.Enabled,
		Metrics:          metrics,
		RateLimiter:      rateLimiter,
		AuthTokens:       dashboardAuthTokens(cfg),
		RequireAuth:      true,
	})
	if err != nil {
		logger.Error("failed to configure dashboard", "error", err)
		os.Exit(1)
	}
	// 配置管理 API：需要存在可写的配置文件（默认 fake 模式没有文件，跳过挂载）
	if configPath != "" {
		configAPI := dashboard.NewConfigAPI(configPath, cfg, nil)
		configAPI.SetRateLimiter(rateLimiter)
		dashboardAPI.MountConfigAPI(configAPI)
	}
	gatewayHandler := apiServer.Handler()
	dashboardRouter := dashboardAPI.Router()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") || strings.HasPrefix(r.URL.Path, "/dashboard") {
			dashboardRouter.ServeHTTP(w, r)
			return
		}
		gatewayHandler.ServeHTTP(w, r)
	})

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout(),
		ReadTimeout:       cfg.ReadTimeout(),
		WriteTimeout:      cfg.WriteTimeout(),
		IdleTimeout:       cfg.IdleTimeout(),
	}

	logger.Info("open-ai-gateway configured",
		"providers", cfg.ProviderNames(),
		"models", cfg.ModelNames(),
		"gateway_api_key_count", len(cfg.GatewayAPIClients()),
		"request_timeout_seconds", cfg.RequestTimeoutSeconds,
		"stream_timeout_seconds", cfg.StreamTimeoutSeconds,
		"read_header_timeout_seconds", cfg.ReadHeaderTimeoutSeconds,
		"read_timeout_seconds", cfg.ReadTimeoutSeconds,
		"write_timeout_seconds", cfg.WriteTimeoutSeconds,
		"idle_timeout_seconds", cfg.IdleTimeoutSeconds,
		"shutdown_timeout_seconds", cfg.ShutdownTimeoutSeconds,
		"max_request_body_bytes", cfg.MaxRequestBodyBytes,
		"log_format", cfg.Log.Format,
		"log_level", cfg.Log.Level,
		"audit_enabled", cfg.Audit.Enabled,
		"audit_path", cfg.Audit.Path,
		"audit_encryption_enabled", cfg.Audit.Encryption.Enabled,
		"audit_encryption_algorithm", cfg.Audit.Encryption.Algorithm,
		"pii_detection_enabled", cfg.PIIDetection.Enabled,
		"pii_detection_action", cfg.PIIDetection.Action,
		"content_safety_enabled", cfg.ContentSafety.Enabled,
		"content_safety_action", cfg.ContentSafety.Action,
		"content_safety_threshold", cfg.ContentSafety.Threshold,
		"content_safety_categories", cfg.ContentSafety.GetCategoriesString(),
		"intent_detection_enabled", cfg.IntentDetection.Enabled,
		"intent_detection_mode", cfg.IntentDetection.Mode,
		"intent_detection_provider", cfg.IntentDetection.Provider,
		"intent_detection_fail_open", cfg.IntentDetection.FailOpen,
		"intent_detection_unknown_action", cfg.IntentDetection.UnknownAction,
		"intent_detection_blocked_labels", len(cfg.IntentDetection.BlockedLabels),
		"rate_limit_requests_per_minute", cfg.RateLimit.RequestsPerMinute,
		"user_rate_limit_requests_per_minute", cfg.RateLimit.UserRequestsPerMinute,
		"client_rate_limit_overrides", len(cfg.ClientRateLimitMap()),
		"client_user_rate_limit_overrides", len(cfg.ClientUserRateLimitMap()),
		"client_model_overrides", len(gatewayClientModels(cfg)),
		"provider_health_failure_threshold", cfg.ProviderHealth.FailureThreshold,
		"provider_health_cooldown_seconds", cfg.ProviderHealth.CooldownSeconds,
		"response_store_enabled", cfg.ResponseStore.Enabled(),
	)

	if err := serve(ctx, httpServer, cfg.ShutdownTimeout(), logger); err != nil {
		os.Exit(1)
	}
}

func shouldCheckConfig(args []string, env string) bool {
	if env == "1" || strings.EqualFold(env, "true") {
		return true
	}
	return len(args) > 1 && args[1] == "check-config"
}

func shouldInspectAudit(args []string) bool {
	return len(args) > 1 && args[1] == "audit-inspect"
}

func auditInspectPath(args []string) string {
	path, _, _ := auditInspectArgs(args)
	return path
}

// auditInspectArgs 解析 `audit-inspect [path] [--page N] [--size N]`。
func auditInspectArgs(args []string) (string, int, int) {
	path := ""
	page, size := 1, 0
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "--page":
			if i+1 < len(args) {
				if value, err := strconv.Atoi(args[i+1]); err == nil && value > 0 {
					page = value
				}
				i++
			}
		case "--size":
			if i+1 < len(args) {
				if value, err := strconv.Atoi(args[i+1]); err == nil && value > 0 && value <= 5000 {
					size = value
				}
				i++
			}
		default:
			if path == "" && !strings.HasPrefix(args[i], "--") && strings.TrimSpace(args[i]) != "" {
				path = args[i]
			}
		}
	}
	if path == "" {
		if env := os.Getenv("GATEWAY_AUDIT_PATH"); env != "" {
			path = env
		} else {
			path = "audit/agent-trace.jsonl"
		}
	}
	return path, page, size
}

func runConfigCheck(w io.Writer, path string) error {
	_, report, err := config.Check(path)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}

type auditInspectSummary struct {
	Timestamp     time.Time `json:"timestamp"`
	Event         string    `json:"event"`
	RequestID     string    `json:"request_id,omitempty"`
	TraceID       string    `json:"trace_id,omitempty"`
	Path          string    `json:"path,omitempty"`
	Client        string    `json:"client,omitempty"`
	ExternalModel string    `json:"external_model,omitempty"`
	Provider      string    `json:"provider,omitempty"`
	UpstreamModel string    `json:"upstream_model,omitempty"`
	Status        int       `json:"status,omitempty"`
	DurationMS    int64     `json:"duration_ms,omitempty"`
	BodyBytes     int       `json:"body_bytes,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	MessageCount  int       `json:"message_count,omitempty"`
	TotalTokens   int       `json:"total_tokens,omitempty"`
	Truncated     bool      `json:"truncated,omitempty"`
	Error         string    `json:"error,omitempty"`
}

func runAuditInspect(w io.Writer, path string) error {
	return runAuditInspectPage(w, path, 1, 0)
}

// runAuditInspectPage 读取活跃文件与所有分片，按时间倒序分页输出摘要。
func runAuditInspectPage(w io.Writer, path string, page, size int) error {
	files, err := audit.AuditFiles(path)
	if err != nil {
		return fmt.Errorf("open audit file: %w", err)
	}
	if len(files) == 0 {
		return fmt.Errorf("open audit file: %w", os.ErrNotExist)
	}
	const maxInspectLines = 200000
	summaries := make([]auditInspectSummary, 0, 256)
	lineCount := 0
	for _, filePath := range files {
		file, openErr := os.Open(filePath)
		if openErr != nil {
			if os.IsNotExist(openErr) {
				continue
			}
			return fmt.Errorf("open audit file: %w", openErr)
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for scanner.Scan() {
			lineCount++
			if lineCount > maxInspectLines {
				break
			}
			var event audit.Event
			if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
				_ = file.Close()
				return fmt.Errorf("decode audit line %d: %w", lineCount, err)
			}
			summary := auditInspectSummary{
				Timestamp:     event.Timestamp,
				Event:         event.Event,
				RequestID:     event.RequestID,
				TraceID:       event.TraceID,
				Path:          event.Path,
				Client:        event.Client,
				ExternalModel: event.ExternalModel,
				Provider:      event.Provider,
				UpstreamModel: event.UpstreamModel,
				Status:        event.Status,
				DurationMS:    event.DurationMS,
				BodyBytes:     auditBodyBytes(event),
				Mode:          event.Mode,
				Truncated:     event.Truncated,
				Error:         event.Error,
			}
			if event.Summary != nil {
				summary.MessageCount = event.Summary.MessageCount
				summary.TotalTokens = event.Summary.TotalTokens
			}
			summaries = append(summaries, summary)
		}
		scanErr := scanner.Err()
		_ = file.Close()
		if scanErr != nil {
			return fmt.Errorf("read audit file: %w", scanErr)
		}
		if lineCount > maxInspectLines {
			break
		}
	}
	for i, j := 0, len(summaries)-1; i < j; i, j = i+1, j-1 {
		summaries[i], summaries[j] = summaries[j], summaries[i]
	}
	if size > 0 {
		start := (page - 1) * size
		if start > len(summaries) {
			start = len(summaries)
		}
		end := start + size
		if end > len(summaries) {
			end = len(summaries)
		}
		summaries = summaries[start:end]
	}
	encoder := json.NewEncoder(w)
	for _, summary := range summaries {
		if err := encoder.Encode(summary); err != nil {
			return fmt.Errorf("write audit summary: %w", err)
		}
	}
	return nil
}

func auditBodyBytes(event audit.Event) int {
	if event.Preview != nil {
		return event.Preview.Bytes
	}
	if event.Summary != nil {
		if event.Summary.RequestBytes > 0 {
			return event.Summary.RequestBytes
		}
		return event.Summary.ResponseBytes
	}
	return len(event.Body)
}

// buildDetectors builds the PII and content safety detectors used both by
// request-side gating and audit recording.
func buildDetectors(cfg *config.Config) (audit.Detector, *audit.KeywordDetector, error) {
	// Build PII detector if PII detection is enabled
	var detector audit.Detector
	if cfg.PIIDetection.Enabled {
		detector = audit.NewRegexDetector()
	}

	// Build content safety detector if content safety is enabled
	var contentSafetyDetector *audit.KeywordDetector
	if cfg.ContentSafety.Enabled {
		// Create keyword detector
		threshold := audit.Threshold(cfg.ContentSafety.Threshold)
		categories := make([]audit.ContentSafetyCategory, len(cfg.ContentSafety.Categories))
		for i, cat := range cfg.ContentSafety.Categories {
			categories[i] = audit.ContentSafetyCategory(cat)
		}
		contentSafetyDetector = audit.NewKeywordDetector(threshold, categories)

		// Load built-in keywords
		loader := audit.NewKeywordLoader("internal/audit/keywords")
		builtins, err := loader.LoadBuiltinKeywords()
		if err != nil {
			// Log warning but continue
			slog.Default().Warn("failed to load built-in keywords", "error", err)
		}
		for category, keywords := range builtins {
			if err := contentSafetyDetector.LoadKeywords(category, keywords); err != nil {
				slog.Default().Warn("failed to load keywords", "category", category, "error", err)
			}
		}

		// Load custom keywords if configured
		if cfg.ContentSafety.CustomKeywords.Enabled && len(cfg.ContentSafety.CustomKeywords.Paths) > 0 {
			customKeywords, err := loader.LoadCustomKeywords(cfg.ContentSafety.CustomKeywords.Paths)
			if err != nil {
				return nil, nil, fmt.Errorf("load custom keywords: %w", err)
			}
			for category, keywords := range customKeywords {
				if err := contentSafetyDetector.LoadKeywords(category, keywords); err != nil {
					return nil, nil, fmt.Errorf("load custom keywords for category %s: %w", category, err)
				}
			}
		}
	}

	return detector, contentSafetyDetector, nil
}

func buildIntentDetection(cfg *config.Config) (audit.IntentClassifier, audit.IntentPolicy, error) {
	if !cfg.IntentDetection.Enabled || cfg.IntentDetection.Mode == string(config.IntentModeOff) {
		return nil, nil, nil
	}
	classifier := audit.NewSidecarIntentClassifier(
		cfg.IntentDetection.Endpoint,
		time.Duration(cfg.IntentDetection.TimeoutMS)*time.Millisecond,
	)
	policy := audit.NewStaticIntentPolicy(
		cfg.IntentDetection.BlockedLabels,
		audit.IntentAction(cfg.IntentDetection.UnknownAction),
	)
	return classifier, policy, nil
}

func buildAuditRecorder(cfg *config.Config, logger *slog.Logger, detector audit.Detector, contentSafetyDetector *audit.KeywordDetector) (audit.Recorder, error) {
	if cfg.Audit.ActiveMode() == config.AuditModeOff {
		return audit.NoopRecorder{}, nil
	}

	// Build encryptor if encryption is enabled
	var encryptor audit.Encryptor
	if cfg.Audit.Encryption.Enabled {
		key, err := loadEncryptionKey(cfg.Audit.Encryption.KeyEnv)
		if err != nil {
			return nil, fmt.Errorf("load audit encryption key: %w", err)
		}
		encryptor, err = audit.NewAES256GCMEncryptor(string(key))
		if err != nil {
			return nil, fmt.Errorf("create audit encryptor: %w", err)
		}
	}

	cleanupOnStart := cfg.Audit.Retention.CleanupOnStart
	options := audit.JSONLRecorderOptions{
		Mode:            cfg.Audit.ActiveMode(),
		ContentPolicy:   cfg.Audit.ContentPolicy,
		PrefixMaxBytes:  cfg.Audit.PrefixMaxBytes,
		MaxEventBytes:   cfg.Audit.Queue.MaxEventBytes,
		QueueCapacity:   cfg.Audit.Queue.Capacity,
		FileMaxBytes:    cfg.Audit.File.MaxBytes,
		RotateInterval:  time.Duration(cfg.Audit.File.RotateIntervalMinute) * time.Minute,
		RetentionTTL:    time.Duration(cfg.Audit.Retention.TTLHours) * time.Hour,
		MaxTotalBytes:   cfg.Audit.Retention.MaxTotalBytes,
		CleanupInterval: time.Duration(cfg.Audit.Retention.CleanupIntervalMinute) * time.Minute,
		CleanupOnStart:  &cleanupOnStart,
		FullModeTTL:     time.Duration(cfg.Audit.FullMode.TTLHours) * time.Hour,
		RevertTo:        cfg.Audit.FullMode.RevertTo,
		PIIAction:       audit.PIIDetectionAction(cfg.PIIDetection.Action),
	}
	if detector != nil {
		options.Detector = detector
	}
	if contentSafetyDetector != nil {
		options.ContentSafetyDetector = contentSafetyDetector
		options.ContentSafetyAction = audit.ContentSafetyAction(cfg.ContentSafety.Action)
	}

	recorder, err := audit.NewJSONLRecorderWithOptions(cfg.Audit.Path, options, encryptor)
	if err != nil {
		// Q10：审计目录不可用时运行期降级 + 告警，不阻塞主链路。
		logger.Error("audit directory unavailable, degrading to no-op audit recorder", "error", err, "path", cfg.Audit.Path)
		return audit.NoopRecorder{}, nil
	}
	var wrapped audit.Recorder = recorder

	// Wrap recorder with PII detection if enabled
	if detector != nil {
		action := audit.PIIDetectionAction(cfg.PIIDetection.Action)
		wrapped = audit.NewPIIAuditorRecorder(wrapped, audit.NewPIIAuditor(detector, action, nil))
	}

	// Wrap recorder with content safety detection if enabled
	if contentSafetyDetector != nil {
		action := audit.ContentSafetyAction(cfg.ContentSafety.Action)
		wrapped = audit.NewContentSafetyAuditorRecorder(wrapped, audit.NewContentSafetyAuditor(contentSafetyDetector, action, nil))
	}

	return wrapped, nil
}

func contentSafetyDetectorOption(detector *audit.KeywordDetector) audit.ContentSafetyDetector {
	if detector == nil {
		return nil
	}
	return detector
}

func loadEncryptionKey(keyEnv string) ([]byte, error) {
	if keyEnv == "" {
		return nil, fmt.Errorf("encryption key environment variable name is empty")
	}
	keyB64 := os.Getenv(keyEnv)
	if keyB64 == "" {
		return nil, fmt.Errorf("environment variable %q is not set", keyEnv)
	}
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil {
		return nil, fmt.Errorf("decode base64 key: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

func newLogger(cfg config.LogConfig) *slog.Logger {
	level := new(slog.LevelVar)
	level.Set(slogLevel(cfg.Level))
	options := &slog.HandlerOptions{Level: level}
	if cfg.Format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, options))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options))
}

func slogLevel(level string) slog.Level {
	switch level {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func serve(ctx context.Context, server *http.Server, shutdownTimeout time.Duration, logger *slog.Logger) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("open-ai-gateway listening", "addr", server.Addr)
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			return err
		}
		logger.Info("open-ai-gateway stopped")
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			logger.Info("open-ai-gateway stopped")
			return nil
		}
		logger.Error("server stopped", "error", err)
		return err
	}
}

func buildRouter(cfg *config.Config) (*router.ModelRouter, error) {
	providers := make(map[string]routerProvider, len(cfg.Providers))
	for name, providerConfig := range cfg.Providers {
		switch providerConfig.Type {
		case "fake":
			providers[name] = fake.New()
		case "openai-compatible":
			provider, err := openai.New(providerConfig.BaseURL, providerConfig.ResolvedAPIKey(), providerConfig.Timeout())
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", name, err)
			}
			providers[name] = provider
		case "azure-openai":
			provider, err := azureopenai.New(providerConfig.BaseURL, providerConfig.ResolvedAPIKey(), providerConfig.APIVersion, providerConfig.Timeout())
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", name, err)
			}
			providers[name] = provider
		case "anthropic":
			provider, err := anthropic.New(providerConfig.BaseURL, providerConfig.ResolvedAPIKey(), providerConfig.Timeout())
			if err != nil {
				return nil, fmt.Errorf("provider %q: %w", name, err)
			}
			providers[name] = provider
		default:
			return nil, fmt.Errorf("provider %q has unsupported type %q", name, providerConfig.Type)
		}
	}

	routes := make([]router.ModelRoute, 0, len(cfg.Models))
	for externalModel, modelConfig := range cfg.Models {
		provider, ok := providers[modelConfig.Provider]
		if !ok {
			return nil, fmt.Errorf("model %q references unknown provider %q", externalModel, modelConfig.Provider)
		}
		upstreamModel := modelConfig.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = externalModel
		}
		dialect := modelConfig.Dialect
		if dialect == "" {
			dialect = "openai-compatible"
		}
		fallbacks, err := fallbackRoutes(externalModel, modelConfig.Fallbacks, providers)
		if err != nil {
			return nil, err
		}
		routes = append(routes, router.ModelRoute{
			ExternalModel:   externalModel,
			UpstreamModel:   upstreamModel,
			ProviderName:    modelConfig.Provider,
			Dialect:         dialect,
			ReasoningReplay: modelConfig.ReasoningReplay,
			Capabilities:    capabilities(modelConfig.Capabilities),
			Provider:        provider,
			Pricing:         pricing(modelConfig.Pricing),
			Fallbacks:       fallbacks,
		})
	}
	return router.NewModelRouter(routes), nil
}

func buildReasoningSupport(cfg *config.Config) (*providerdialect.Registry, *reasoningenvelope.Codec, conversation.Limits, error) {
	registry := providerdialect.NewRegistry()
	for _, dialect := range []providerdialect.Dialect{providerdialect.NewOpenAICompatible(), deepseek.NewDialect()} {
		if err := registry.Register(dialect); err != nil {
			return nil, nil, conversation.Limits{}, err
		}
	}
	for modelName, model := range cfg.Models {
		path := fmt.Sprintf("model %q", modelName)
		if err := preflightReasoningAttempt(registry, path, model.Dialect, model.ReasoningReplay, cfg.ReasoningEnvelope.Enabled); err != nil {
			return nil, nil, conversation.Limits{}, err
		}
		for index, fallback := range model.Fallbacks {
			fallbackPath := fmt.Sprintf("model %q fallback %d", modelName, index)
			if err := preflightReasoningAttempt(registry, fallbackPath, fallback.Dialect, fallback.ReasoningReplay, cfg.ReasoningEnvelope.Enabled); err != nil {
				return nil, nil, conversation.Limits{}, err
			}
		}
	}
	limits := conversation.Limits{
		MaxItems:            cfg.ReasoningEnvelope.MaxItemsPerRequest,
		MaxToolCallsPerTurn: cfg.ReasoningEnvelope.MaxToolCallsPerTurn,
		MaxReasoningBytes:   cfg.ReasoningEnvelope.MaxPlaintextBytes,
	}
	if !cfg.ReasoningEnvelope.Enabled {
		return registry, nil, limits, nil
	}
	active, err := reasoningEnvelopeKey("reasoning_envelope.active_key", cfg.ReasoningEnvelope.ActiveKey)
	if err != nil {
		return nil, nil, conversation.Limits{}, err
	}
	previous := make([]reasoningenvelope.Key, 0, len(cfg.ReasoningEnvelope.PreviousKeys))
	for index, keyConfig := range cfg.ReasoningEnvelope.PreviousKeys {
		key, err := reasoningEnvelopeKey(fmt.Sprintf("reasoning_envelope.previous_keys[%d]", index), keyConfig)
		if err != nil {
			return nil, nil, conversation.Limits{}, err
		}
		previous = append(previous, key)
	}
	codec, err := reasoningenvelope.New(reasoningenvelope.Config{
		ActiveKey: active, PreviousKeys: previous,
		TTL:              time.Duration(cfg.ReasoningEnvelope.TTLSeconds) * time.Second,
		MaxEnvelopeBytes: cfg.ReasoningEnvelope.MaxEnvelopeBytes, MaxPlaintextBytes: cfg.ReasoningEnvelope.MaxPlaintextBytes,
	})
	if err != nil {
		return nil, nil, conversation.Limits{}, fmt.Errorf("reasoning_envelope: %w", err)
	}
	return registry, codec, limits, nil
}

func preflightReasoningAttempt(registry *providerdialect.Registry, path, dialectName string, replay, envelopeEnabled bool) error {
	if dialectName == "" {
		dialectName = "openai-compatible"
	}
	dialect, err := registry.Get(dialectName)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if replay && !dialect.Capabilities().ReasoningReplay {
		return fmt.Errorf("%s: dialect %q does not support reasoning replay", path, dialectName)
	}
	if (replay || dialect.Capabilities().ProducesReasoning) && !envelopeEnabled {
		return fmt.Errorf("%s: dialect %q requires reasoning_envelope.enabled", path, dialectName)
	}
	return nil
}

func reasoningEnvelopeKey(path string, keyConfig config.ReasoningEnvelopeKeyConfig) (reasoningenvelope.Key, error) {
	encoded, ok := os.LookupEnv(keyConfig.KeyEnv)
	if !ok || encoded == "" {
		return reasoningenvelope.Key{}, fmt.Errorf("%s.key_env %q is not set", path, keyConfig.KeyEnv)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(decoded) != 32 {
		return reasoningenvelope.Key{}, fmt.Errorf("%s.key_env must contain a base64url-encoded 32-byte key", path)
	}
	return reasoningenvelope.Key{ID: keyConfig.ID, Bytes: decoded}, nil
}

type routerProvider = provider.Provider

func capabilities(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

func fallbackRoutes(externalModel string, fallbacks []config.ModelFallbackConfig, providers map[string]routerProvider) ([]router.ProviderRoute, error) {
	routes := make([]router.ProviderRoute, 0, len(fallbacks))
	for _, fallback := range fallbacks {
		provider, ok := providers[fallback.Provider]
		if !ok {
			return nil, fmt.Errorf("model %q fallback references unknown provider %q", externalModel, fallback.Provider)
		}
		upstreamModel := fallback.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = externalModel
		}
		dialect := fallback.Dialect
		if dialect == "" {
			dialect = "openai-compatible"
		}
		routes = append(routes, router.ProviderRoute{
			UpstreamModel:   upstreamModel,
			ProviderName:    fallback.Provider,
			Dialect:         dialect,
			ReasoningReplay: fallback.ReasoningReplay,
			Provider:        provider,
			Pricing:         pricing(fallback.Pricing),
		})
	}
	return routes, nil
}

// dashboardAuthTokens 复用网关 API key 作为 Dashboard 读取端凭据。
// 未配置 api_clients 时回退到顶层 api_key，与 NewServer 的凭据逻辑一致。
func dashboardAuthTokens(cfg *config.Config) []string {
	tokens := cfg.GatewayAPIKeys()
	if len(tokens) == 0 && cfg.APIKey != "" {
		tokens = []string{cfg.APIKey}
	}
	return tokens
}

func gatewayCredentials(cfg *config.Config) []middleware.AuthCredential {
	clients := cfg.GatewayAPIClients()
	credentials := make([]middleware.AuthCredential, 0, len(clients))
	for _, client := range clients {
		credentials = append(credentials, middleware.AuthCredential{
			Client: client.Name,
			APIKey: client.APIKey,
		})
	}
	return credentials
}

func gatewayClientModels(cfg *config.Config) map[string][]string {
	clients := cfg.GatewayAPIClients()
	models := make(map[string][]string)
	for _, client := range clients {
		if len(client.Models) > 0 {
			models[client.Name] = append([]string(nil), client.Models...)
		}
	}
	return models
}

func pricing(value config.PricingConfig) router.TokenPricing {
	return router.TokenPricing{
		PromptUSDPer1MTokens:     value.PromptUSDPer1MTokens,
		CompletionUSDPer1MTokens: value.CompletionUSDPer1MTokens,
	}
}
