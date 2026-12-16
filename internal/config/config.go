package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"open-ai-gateway/internal/upstreamurl"
)

type Config struct {
	Addr                     string                    `json:"addr"`
	APIKey                   string                    `json:"api_key"`
	APIKeys                  []string                  `json:"api_keys"`
	APIClients               []GatewayClientConfig     `json:"api_clients"`
	RequestTimeoutSeconds    int                       `json:"request_timeout_seconds"`
	StreamTimeoutSeconds     int                       `json:"stream_timeout_seconds"`
	ReadHeaderTimeoutSeconds int                       `json:"read_header_timeout_seconds"`
	ReadTimeoutSeconds       int                       `json:"read_timeout_seconds"`
	WriteTimeoutSeconds      int                       `json:"write_timeout_seconds"`
	IdleTimeoutSeconds       int                       `json:"idle_timeout_seconds"`
	ShutdownTimeoutSeconds   int                       `json:"shutdown_timeout_seconds"`
	MaxRequestBodyBytes      int64                     `json:"max_request_body_bytes"`
	Log                      LogConfig                 `json:"log"`
	Audit                    AuditConfig               `json:"audit"`
	PIIDetection             PIIDetectionConfig        `json:"pii_detection"`
	ContentSafety            ContentSafetyConfig       `json:"content_safety"`
	IntentDetection          IntentDetectionConfig     `json:"intent_detection"`
	Alerting                 AlertingConfig            `json:"alerting"`
	Telemetry                TelemetryConfig           `json:"telemetry"`
	Realtime                 RealtimeConfig            `json:"realtime"`
	RateLimit                RateLimitConfig           `json:"rate_limit"`
	ProviderHealth           ProviderHealthConfig      `json:"provider_health"`
	ResponseStore            *ResponseStoreConfig      `json:"response_store,omitempty"`
	ReasoningEnvelope        ReasoningEnvelopeConfig   `json:"reasoning_envelope"`
	Providers                map[string]ProviderConfig `json:"providers"`
	Models                   map[string]ModelConfig    `json:"models"`

	auditEnabledEnvInvalid       bool
	auditMaxFileBytesEnvInvalid  bool
	auditEncryptionKeyEnvInvalid bool
	auditRetentionEnvInvalid     bool
}

type ProviderConfig struct {
	Type           string `json:"type"`
	BaseURL        string `json:"base_url"`
	APIKey         string `json:"api_key"`
	APIKeyEnv      string `json:"api_key_env"`
	APIVersion     string `json:"api_version"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type GatewayClientConfig struct {
	Name      string                `json:"name"`
	APIKey    string                `json:"api_key"`
	Models    []string              `json:"models"`
	RateLimit ClientRateLimitConfig `json:"rate_limit"`
	// UserRateLimit 覆盖该 client 下每个 end-user 的 RPM；
	// RequestsPerMinute 显式为 0 表示关闭该 client 的 user 级限流。
	UserRateLimit ClientRateLimitConfig `json:"user_rate_limit"`
}

type ClientRateLimitConfig struct {
	RequestsPerMinute *int `json:"requests_per_minute,omitempty"`
}

type ModelConfig struct {
	Provider        string                `json:"provider"`
	UpstreamModel   string                `json:"upstream_model"`
	Dialect         string                `json:"dialect"`
	ReasoningReplay bool                  `json:"reasoning_replay"`
	Capabilities    []string              `json:"capabilities"`
	Pricing         PricingConfig         `json:"pricing"`
	Fallbacks       []ModelFallbackConfig `json:"fallbacks"`
}

type ModelFallbackConfig struct {
	Provider        string        `json:"provider"`
	UpstreamModel   string        `json:"upstream_model"`
	Dialect         string        `json:"dialect"`
	ReasoningReplay bool          `json:"reasoning_replay"`
	Pricing         PricingConfig `json:"pricing"`
}

type PricingConfig struct {
	PromptUSDPer1MTokens     float64 `json:"prompt_usd_per_1m_tokens"`
	CompletionUSDPer1MTokens float64 `json:"completion_usd_per_1m_tokens"`
}

type RateLimitConfig struct {
	RequestsPerMinute int `json:"requests_per_minute"`
	// UserRequestsPerMinute 是所有 client 共享的每 end-user 默认 RPM；
	// 0 表示默认不启用 end-user 级限流。
	UserRequestsPerMinute int `json:"user_requests_per_minute"`
}

type ProviderHealthConfig struct {
	FailureThreshold int `json:"failure_threshold"`
	CooldownSeconds  int `json:"cooldown_seconds"`
}

type ResponseStoreConfig struct {
	TTLSeconds      int   `json:"ttl_seconds"`
	MaxEntries      int   `json:"max_entries"`
	MaxContextBytes int64 `json:"max_context_bytes"`
	MaxTotalBytes   int64 `json:"max_total_bytes"`
}

type ReasoningEnvelopeKeyConfig struct {
	ID     string `json:"id"`
	KeyEnv string `json:"key_env"`
}

type ReasoningEnvelopeConfig struct {
	Enabled             bool                         `json:"enabled"`
	Audience            string                       `json:"audience"`
	TTLSeconds          int                          `json:"ttl_seconds"`
	MaxEnvelopeBytes    int                          `json:"max_envelope_bytes"`
	MaxPlaintextBytes   int                          `json:"max_plaintext_bytes"`
	MaxItemsPerRequest  int                          `json:"max_items_per_request"`
	MaxToolCallsPerTurn int                          `json:"max_tool_calls_per_turn"`
	ActiveKey           ReasoningEnvelopeKeyConfig   `json:"active_key"`
	PreviousKeys        []ReasoningEnvelopeKeyConfig `json:"previous_keys"`
}

func (c *ReasoningEnvelopeConfig) UnmarshalJSON(data []byte) error {
	type plain ReasoningEnvelopeConfig
	value := defaultReasoningEnvelopeConfig()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(&value)); err != nil {
		return err
	}
	*c = value
	return nil
}

func defaultReasoningEnvelopeConfig() ReasoningEnvelopeConfig {
	return ReasoningEnvelopeConfig{
		TTLSeconds:          3600,
		MaxEnvelopeBytes:    1048576,
		MaxPlaintextBytes:   524288,
		MaxItemsPerRequest:  256,
		MaxToolCallsPerTurn: 64,
	}
}

func (c *ResponseStoreConfig) Enabled() bool {
	return c != nil && c.TTLSeconds > 0 && c.MaxEntries > 0 && c.MaxContextBytes > 0 && c.MaxTotalBytes > 0
}

type LogConfig struct {
	Format string `json:"format"`
	Level  string `json:"level"`
}

const (
	AuditModeOff      = "off"
	AuditModeMetadata = "metadata"
	AuditModeSummary  = "summary"
	AuditModeFull     = "full"

	AuditContentPolicyNone    = "none"
	AuditContentPolicyPrefix  = "prefix"
	AuditContentPolicySummary = "summary"

	DefaultAuditMode             = AuditModeSummary
	DefaultAuditContentPolicy    = AuditContentPolicySummary
	DefaultAuditPrefixMaxBytes   = 256
	DefaultAuditMaxEventBytes    = 4096
	DefaultAuditTargetEventBytes = 2048
	DefaultAuditQueueCapacity    = 1024
	DefaultAuditTTLHours         = 48
	DefaultAuditMaxTotalBytes    = 100 << 20
	DefaultAuditCleanupMinutes   = 5
	DefaultAuditFileMaxBytes     = 10 << 20
	DefaultAuditRotateMinutes    = 60
	DefaultAuditFullTTLHours     = 1
)

type AuditConfig struct {
	// Enabled 是旧字段，保留以兼容旧配置；新配置请使用 Mode。
	Enabled      bool   `json:"enabled"`
	Path         string `json:"path"`
	MaxFileBytes int64  `json:"max_file_bytes"`

	Mode               string                `json:"mode"`
	ContentPolicy      string                `json:"content_policy"`
	PrefixMaxBytes     int                   `json:"prefix_max_bytes"`
	Retention          AuditRetentionConfig  `json:"retention"`
	File               AuditFileConfig       `json:"file"`
	Queue              AuditQueueConfig      `json:"queue"`
	FullMode           AuditFullModeConfig   `json:"full_mode"`
	Encryption         AuditEncryptionConfig `json:"encryption"`
	RecordStreamChunks bool                  `json:"record_stream_chunks"`

	enabledPresent bool
}

type AuditRetentionConfig struct {
	TTLHours              int   `json:"ttl_hours"`
	MaxTotalBytes         int64 `json:"max_total_bytes"`
	CleanupIntervalMinute int   `json:"cleanup_interval_minutes"`
	CleanupOnStart        bool  `json:"cleanup_on_start"`
}

type AuditFileConfig struct {
	MaxBytes             int64 `json:"max_bytes"`
	RotateIntervalMinute int   `json:"rotate_interval_minutes"`
}

type AuditQueueConfig struct {
	Capacity            int `json:"capacity"`
	MaxEventBytes       int `json:"max_event_bytes"`
	TargetAvgEventBytes int `json:"target_avg_event_bytes"`
}

type AuditFullModeConfig struct {
	TTLHours int    `json:"ttl_hours"`
	RevertTo string `json:"revert_to"`
}

type AuditEncryptionConfig struct {
	Enabled   bool   `json:"enabled"`
	Algorithm string `json:"algorithm"` // "aes-256-gcm"
	KeyEnv    string `json:"key_env"`   // 环境变量名，如 "AUDIT_ENCRYPTION_KEY"
}

func defaultAuditRetentionConfig() AuditRetentionConfig {
	return AuditRetentionConfig{
		TTLHours:              DefaultAuditTTLHours,
		MaxTotalBytes:         DefaultAuditMaxTotalBytes,
		CleanupIntervalMinute: DefaultAuditCleanupMinutes,
		CleanupOnStart:        true,
	}
}

func defaultAuditFileConfig() AuditFileConfig {
	return AuditFileConfig{MaxBytes: DefaultAuditFileMaxBytes, RotateIntervalMinute: DefaultAuditRotateMinutes}
}

func defaultAuditQueueConfig() AuditQueueConfig {
	return AuditQueueConfig{Capacity: DefaultAuditQueueCapacity, MaxEventBytes: DefaultAuditMaxEventBytes, TargetAvgEventBytes: DefaultAuditTargetEventBytes}
}

func defaultAuditFullModeConfig() AuditFullModeConfig {
	return AuditFullModeConfig{TTLHours: DefaultAuditFullTTLHours, RevertTo: AuditModeSummary}
}

// UnmarshalJSON 记录旧字段 enabled/max_file_bytes 是否显式出现，用于旧配置映射。
func (c *AuditConfig) UnmarshalJSON(data []byte) error {
	type plain AuditConfig
	value := plain{
		Mode:           DefaultAuditMode,
		ContentPolicy:  DefaultAuditContentPolicy,
		PrefixMaxBytes: DefaultAuditPrefixMaxBytes,
		Retention:      defaultAuditRetentionConfig(),
		File:           defaultAuditFileConfig(),
		Queue:          defaultAuditQueueConfig(),
		FullMode:       defaultAuditFullModeConfig(),
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(&value)); err != nil {
		return err
	}
	var presence map[string]json.RawMessage
	if err := json.Unmarshal(data, &presence); err != nil {
		return err
	}
	_, value.enabledPresent = presence["enabled"]
	_, modePresent := presence["mode"]
	_, queuePresent := presence["queue"]
	_, filePresent := presence["file"]
	*c = AuditConfig(value)
	if !modePresent && c.enabledPresent {
		if c.Enabled {
			c.Mode = AuditModeSummary
		} else {
			c.Mode = AuditModeOff
		}
	}
	if !filePresent && c.MaxFileBytes > 0 {
		c.File.MaxBytes = c.MaxFileBytes
	}
	if queuePresent && c.Queue.Capacity <= 0 {
		c.Queue.Capacity = DefaultAuditQueueCapacity
	}
	return nil
}

func (c *AuditRetentionConfig) UnmarshalJSON(data []byte) error {
	type plain AuditRetentionConfig
	value := plain(defaultAuditRetentionConfig())
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = AuditRetentionConfig(value)
	return nil
}

func (c *AuditFileConfig) UnmarshalJSON(data []byte) error {
	type plain AuditFileConfig
	value := plain(defaultAuditFileConfig())
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = AuditFileConfig(value)
	return nil
}

func (c *AuditQueueConfig) UnmarshalJSON(data []byte) error {
	type plain AuditQueueConfig
	value := plain(defaultAuditQueueConfig())
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = AuditQueueConfig(value)
	return nil
}

func (c *AuditFullModeConfig) UnmarshalJSON(data []byte) error {
	type plain AuditFullModeConfig
	value := plain(defaultAuditFullModeConfig())
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = AuditFullModeConfig(value)
	return nil
}

// ActiveMode 返回有效的审计模式（不会返回空字符串）。
func (c AuditConfig) ActiveMode() string {
	if c.Mode == "" {
		return DefaultAuditMode
	}
	return c.Mode
}

type RealtimeConfig struct {
	Enabled         bool     `json:"enabled"`
	MaxMessageBytes int64    `json:"max_message_bytes"`
	MaxDurationSec  int      `json:"max_duration_seconds"`
	MaxConcurrency  int      `json:"max_concurrency"`
	AllowedOrigins  []string `json:"allowed_origins"`
}

type CheckReport struct {
	Addr                           string                   `json:"addr"`
	GatewayAPIKeyCount             int                      `json:"gateway_api_key_count"`
	GatewayClients                 []GatewayClientSummary   `json:"gateway_clients"`
	RequestTimeoutSeconds          int                      `json:"request_timeout_seconds"`
	StreamTimeoutSeconds           int                      `json:"stream_timeout_seconds"`
	ReadHeaderTimeoutSeconds       int                      `json:"read_header_timeout_seconds"`
	ReadTimeoutSeconds             int                      `json:"read_timeout_seconds"`
	WriteTimeoutSeconds            int                      `json:"write_timeout_seconds"`
	IdleTimeoutSeconds             int                      `json:"idle_timeout_seconds"`
	ShutdownTimeoutSeconds         int                      `json:"shutdown_timeout_seconds"`
	MaxRequestBodyBytes            int64                    `json:"max_request_body_bytes"`
	LogFormat                      string                   `json:"log_format"`
	LogLevel                       string                   `json:"log_level"`
	AuditEnabled                   bool                     `json:"audit_enabled"`
	AuditMode                      string                   `json:"audit_mode"`
	AuditContentPolicy             string                   `json:"audit_content_policy"`
	AuditPath                      string                   `json:"audit_path"`
	AuditMaxFileBytes              int64                    `json:"audit_max_file_bytes"`
	AuditEncryptionEnabled         bool                     `json:"audit_encryption_enabled"`
	AuditEncryptionAlgorithm       string                   `json:"audit_encryption_algorithm"`
	IntentDetectionEnabled         bool                     `json:"intent_detection_enabled"`
	IntentDetectionMode            string                   `json:"intent_detection_mode"`
	IntentDetectionProvider        string                   `json:"intent_detection_provider"`
	IntentDetectionFailOpen        bool                     `json:"intent_detection_fail_open"`
	IntentDetectionUnknownAction   string                   `json:"intent_detection_unknown_action"`
	IntentDetectionBlockedLabels   int                      `json:"intent_detection_blocked_labels"`
	RateLimitRequestsPerMinute     int                      `json:"rate_limit_requests_per_minute"`
	RateLimitUserRequestsPerMinute int                      `json:"rate_limit_user_requests_per_minute"`
	ProviderHealthFailureThreshold int                      `json:"provider_health_failure_threshold"`
	ProviderHealthCooldownSeconds  int                      `json:"provider_health_cooldown_seconds"`
	ResponseStore                  ResponseStoreSummary     `json:"response_store"`
	ReasoningEnvelope              ReasoningEnvelopeSummary `json:"reasoning_envelope"`
	ProviderCount                  int                      `json:"provider_count"`
	ModelCount                     int                      `json:"model_count"`
	Providers                      []ProviderSummary        `json:"providers"`
	Models                         []ModelSummary           `json:"models"`
	Warnings                       []string                 `json:"warnings"`
}

type ResponseStoreSummary struct {
	Enabled         bool  `json:"enabled"`
	TTLSeconds      int   `json:"ttl_seconds"`
	MaxEntries      int   `json:"max_entries"`
	MaxContextBytes int64 `json:"max_context_bytes"`
	MaxTotalBytes   int64 `json:"max_total_bytes"`
}

type ReasoningEnvelopeSummary struct {
	Enabled             bool   `json:"enabled"`
	Audience            string `json:"audience"`
	TTLSeconds          int    `json:"ttl_seconds"`
	MaxEnvelopeBytes    int    `json:"max_envelope_bytes"`
	MaxPlaintextBytes   int    `json:"max_plaintext_bytes"`
	MaxItemsPerRequest  int    `json:"max_items_per_request"`
	MaxToolCallsPerTurn int    `json:"max_tool_calls_per_turn"`
	ActiveKeyID         string `json:"active_key_id"`
	ActiveKeySet        bool   `json:"active_key_set"`
	PreviousKeyCount    int    `json:"previous_key_count"`
}

type GatewayClientSummary struct {
	Name                           string   `json:"name"`
	Models                         []string `json:"models"`
	RateLimitRequestsPerMinute     *int     `json:"rate_limit_requests_per_minute"`
	UserRateLimitRequestsPerMinute *int     `json:"user_rate_limit_requests_per_minute"`
}

type ProviderSummary struct {
	Name           string `json:"name"`
	Type           string `json:"type"`
	BaseURL        string `json:"base_url"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	APIKeySet      bool   `json:"api_key_set"`
	APIKeyEnv      string `json:"api_key_env"`
	APIKeyEnvSet   bool   `json:"api_key_env_set"`
	APIVersion     string `json:"api_version,omitempty"`
}

type ModelSummary struct {
	Name            string                 `json:"name"`
	Provider        string                 `json:"provider"`
	UpstreamModel   string                 `json:"upstream_model"`
	Dialect         string                 `json:"dialect"`
	ReasoningReplay bool                   `json:"reasoning_replay"`
	Capabilities    []string               `json:"capabilities"`
	Pricing         PricingConfig          `json:"pricing"`
	Fallbacks       []ModelFallbackSummary `json:"fallbacks"`
}

type ModelFallbackSummary struct {
	Provider        string        `json:"provider"`
	UpstreamModel   string        `json:"upstream_model"`
	Dialect         string        `json:"dialect"`
	ReasoningReplay bool          `json:"reasoning_replay"`
	Pricing         PricingConfig `json:"pricing"`
}

func Load(path string) (*Config, error) {
	if path == "" {
		path = findConfig()
	}
	if path == "" {
		cfg := Default()
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		return cfg, nil
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer file.Close()

	var cfg Config
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("decode config: config must contain a single JSON value")
		}
		return nil, fmt.Errorf("decode config: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// findConfig looks for config.json in the current working directory.
// It returns the path if found, or empty string otherwise.
// FindConfig returns the default config.json path if present in the current directory
func FindConfig() string {
	return findConfig()
}

func findConfig() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	path := cwd + string(os.PathSeparator) + "config.json"
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
func Check(path string) (*Config, CheckReport, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, CheckReport{}, err
	}
	report := cfg.CheckReport()
	return cfg, report, nil
}

func (c *Config) CheckReport() CheckReport {
	_, reasoningKeySet := os.LookupEnv(c.ReasoningEnvelope.ActiveKey.KeyEnv)
	reasoningKeySet = reasoningKeySet && c.ReasoningEnvelope.ActiveKey.KeyEnv != ""
	report := CheckReport{
		Addr:                           c.Addr,
		GatewayAPIKeyCount:             len(c.GatewayAPIKeys()),
		RequestTimeoutSeconds:          c.RequestTimeoutSeconds,
		StreamTimeoutSeconds:           c.StreamTimeoutSeconds,
		ReadHeaderTimeoutSeconds:       c.ReadHeaderTimeoutSeconds,
		ReadTimeoutSeconds:             c.ReadTimeoutSeconds,
		WriteTimeoutSeconds:            c.WriteTimeoutSeconds,
		IdleTimeoutSeconds:             c.IdleTimeoutSeconds,
		ShutdownTimeoutSeconds:         c.ShutdownTimeoutSeconds,
		MaxRequestBodyBytes:            c.MaxRequestBodyBytes,
		LogFormat:                      c.Log.Format,
		LogLevel:                       c.Log.Level,
		AuditEnabled:                   c.Audit.Enabled,
		AuditMode:                      c.Audit.ActiveMode(),
		AuditContentPolicy:             c.Audit.ContentPolicy,
		AuditPath:                      c.Audit.Path,
		AuditMaxFileBytes:              c.Audit.MaxFileBytes,
		AuditEncryptionEnabled:         c.Audit.Encryption.Enabled,
		AuditEncryptionAlgorithm:       c.Audit.Encryption.Algorithm,
		IntentDetectionEnabled:         c.IntentDetection.Enabled,
		IntentDetectionMode:            c.IntentDetection.Mode,
		IntentDetectionProvider:        c.IntentDetection.Provider,
		IntentDetectionFailOpen:        c.IntentDetection.FailOpen,
		IntentDetectionUnknownAction:   c.IntentDetection.UnknownAction,
		IntentDetectionBlockedLabels:   len(c.IntentDetection.BlockedLabels),
		RateLimitRequestsPerMinute:     c.RateLimit.RequestsPerMinute,
		ProviderHealthFailureThreshold: c.ProviderHealth.FailureThreshold,
		ProviderHealthCooldownSeconds:  c.ProviderHealth.CooldownSeconds,
		ResponseStore: ResponseStoreSummary{
			Enabled:         c.ResponseStore.Enabled(),
			TTLSeconds:      c.ResponseStore.TTLSeconds,
			MaxEntries:      c.ResponseStore.MaxEntries,
			MaxContextBytes: c.ResponseStore.MaxContextBytes,
			MaxTotalBytes:   c.ResponseStore.MaxTotalBytes,
		},
		ReasoningEnvelope: ReasoningEnvelopeSummary{
			Enabled:             c.ReasoningEnvelope.Enabled,
			Audience:            c.ReasoningEnvelope.Audience,
			TTLSeconds:          c.ReasoningEnvelope.TTLSeconds,
			MaxEnvelopeBytes:    c.ReasoningEnvelope.MaxEnvelopeBytes,
			MaxPlaintextBytes:   c.ReasoningEnvelope.MaxPlaintextBytes,
			MaxItemsPerRequest:  c.ReasoningEnvelope.MaxItemsPerRequest,
			MaxToolCallsPerTurn: c.ReasoningEnvelope.MaxToolCallsPerTurn,
			ActiveKeyID:         c.ReasoningEnvelope.ActiveKey.ID,
			ActiveKeySet:        reasoningKeySet,
			PreviousKeyCount:    len(c.ReasoningEnvelope.PreviousKeys),
		},
		ProviderCount: len(c.Providers),
		ModelCount:    len(c.Models),
	}
	if !c.ResponseStore.Enabled() {
		report.Warnings = append(report.Warnings, "response_store is disabled because at least one limit is zero")
	}

	for _, client := range c.GatewayAPIClients() {
		report.GatewayClients = append(report.GatewayClients, GatewayClientSummary{
			Name:                           client.Name,
			Models:                         append([]string(nil), client.Models...),
			RateLimitRequestsPerMinute:     copyIntPointer(client.RateLimit.RequestsPerMinute),
			UserRateLimitRequestsPerMinute: copyIntPointer(client.UserRateLimit.RequestsPerMinute),
		})
	}

	for _, name := range c.ProviderNames() {
		provider := c.Providers[name]
		summary := ProviderSummary{
			Name:           name,
			Type:           provider.Type,
			BaseURL:        provider.BaseURL,
			TimeoutSeconds: provider.TimeoutSeconds,
			APIKeySet:      provider.APIKey != "",
			APIKeyEnv:      provider.APIKeyEnv,
			APIVersion:     provider.APIVersion,
		}
		if provider.APIKeyEnv != "" {
			_, summary.APIKeyEnvSet = os.LookupEnv(provider.APIKeyEnv)
			if !summary.APIKeyEnvSet {
				report.Warnings = append(report.Warnings, fmt.Sprintf("provider %q api_key_env %q is not set", name, provider.APIKeyEnv))
			}
		}
		report.Providers = append(report.Providers, summary)
	}

	for _, name := range c.ModelNames() {
		model := c.Models[name]
		upstreamModel := model.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = name
		}
		report.Models = append(report.Models, ModelSummary{
			Name:            name,
			Provider:        model.Provider,
			UpstreamModel:   upstreamModel,
			Dialect:         model.Dialect,
			ReasoningReplay: model.ReasoningReplay,
			Capabilities:    append([]string(nil), model.Capabilities...),
			Pricing:         model.Pricing,
			Fallbacks:       fallbackSummaries(name, model.Fallbacks),
		})
	}
	return report
}

func fallbackSummaries(externalModel string, fallbacks []ModelFallbackConfig) []ModelFallbackSummary {
	if len(fallbacks) == 0 {
		return nil
	}
	out := make([]ModelFallbackSummary, 0, len(fallbacks))
	for _, fallback := range fallbacks {
		upstreamModel := fallback.UpstreamModel
		if upstreamModel == "" {
			upstreamModel = externalModel
		}
		out = append(out, ModelFallbackSummary{
			Provider:        fallback.Provider,
			UpstreamModel:   upstreamModel,
			Dialect:         fallback.Dialect,
			ReasoningReplay: fallback.ReasoningReplay,
			Pricing:         fallback.Pricing,
		})
	}
	return out
}

func copyIntPointer(value *int) *int {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func Default() *Config {
	cfg := &Config{
		Addr:                     "127.0.0.1:8080",
		APIKey:                   "test-gateway-key",
		RequestTimeoutSeconds:    60,
		StreamTimeoutSeconds:     600,
		ReadHeaderTimeoutSeconds: 10,
		ReadTimeoutSeconds:       0,
		WriteTimeoutSeconds:      0,
		IdleTimeoutSeconds:       120,
		ShutdownTimeoutSeconds:   10,
		MaxRequestBodyBytes:      1 << 20,
		Log: LogConfig{
			Format: "text",
			Level:  "info",
		},
		Audit: AuditConfig{
			Path:           "audit/agent-trace.jsonl",
			Mode:           DefaultAuditMode,
			ContentPolicy:  DefaultAuditContentPolicy,
			PrefixMaxBytes: DefaultAuditPrefixMaxBytes,
			Retention:      defaultAuditRetentionConfig(),
			File:           defaultAuditFileConfig(),
			Queue:          defaultAuditQueueConfig(),
			FullMode:       defaultAuditFullModeConfig(),
			MaxFileBytes:   DefaultAuditFileMaxBytes,
			Encryption: AuditEncryptionConfig{
				Enabled:   false,
				Algorithm: "aes-256-gcm",
				KeyEnv:    "AUDIT_ENCRYPTION_KEY",
			},
		},
		PIIDetection: PIIDetectionConfig{
			Enabled:              false,
			Action:               string(PIIActionAlert),
			LogPII:               false,
			RedactPII:            true,
			DetectPhoneNumber:    true,
			DetectIDCard:         true,
			DetectBankCardNumber: true,
		},
		ContentSafety: ContentSafetyConfig{
			Enabled:    false,
			Action:     string(ContentSafetyActionAlert),
			Categories: []string{"politics", "pornography", "violence", "advertising"},
			CustomKeywords: CustomKeywordsConfig{
				Enabled: false,
				Paths:   []string{},
			},
			LogMatches: true,
			Threshold:  string(ThresholdMedium),
		},
		IntentDetection: DefaultIntentDetectionConfig(),
		Alerting: AlertingConfig{
			Enabled: false,
			RateLimit: AlertRateLimitConfig{
				Enabled:            true,
				MaxAlertsPerMinute: 10,
				BurstSize:          20,
			},
			Retry: RetryConfig{
				Enabled:           true,
				MaxRetries:        3,
				RetryDelaySeconds: 5,
			},
			Storage: StorageConfig{
				Enabled:      true,
				Path:         "data/alerts.jsonl",
				MaxFileBytes: 100 * 1024 * 1024,
			},
		},
		Telemetry: TelemetryConfig{
			Enabled:        false,
			ServiceName:    "ai-gateway",
			ServiceVersion: "1.0.0",
			Tracing: TracingConfig{
				Enabled:    false,
				SampleRate: 0.1,
				Exporter:   "otlp",
				Endpoint:   "localhost:4317",
				Insecure:   false,
				Headers:    map[string]string{},
			},
			Metrics: MetricsConfig{
				Enabled:    true,
				Path:       "/metrics",
				AllowedIPs: []string{},
			},
		},
		Providers: map[string]ProviderConfig{
			"fake": {
				Type: "fake",
			},
		},
		Models: map[string]ModelConfig{
			"test-model": {
				Provider:      "fake",
				UpstreamModel: "test-model",
				Capabilities:  []string{"chat", "completions", "embeddings", "images", "moderations"},
			},
		},
	}
	cfg.applyDefaults()
	return cfg
}

func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	if strings.TrimSpace(c.Addr) == "" {
		return fmt.Errorf("addr is required")
	}
	if err := validateGatewayAPIKey(c.APIKey); err != nil {
		return err
	}
	if err := validateGatewayAPIKeys(c.APIKeys); err != nil {
		return err
	}
	if err := validateGatewayAPIClients(c.APIClients); err != nil {
		return err
	}
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return fmt.Errorf("addr must be host:port: %w", err)
	}
	if err := c.validateGatewayCredentialsForBind(); err != nil {
		return err
	}
	if len(c.Providers) == 0 {
		return fmt.Errorf("at least one provider is required")
	}
	if len(c.Models) == 0 {
		return fmt.Errorf("at least one model is required")
	}
	if c.RequestTimeoutSeconds < 0 {
		return fmt.Errorf("request_timeout_seconds must be non-negative")
	}
	if c.StreamTimeoutSeconds < 0 {
		return fmt.Errorf("stream_timeout_seconds must be non-negative")
	}
	if c.ReadHeaderTimeoutSeconds < 0 {
		return fmt.Errorf("read_header_timeout_seconds must be non-negative")
	}
	if c.ReadTimeoutSeconds < 0 {
		return fmt.Errorf("read_timeout_seconds must be non-negative")
	}
	if c.WriteTimeoutSeconds < 0 {
		return fmt.Errorf("write_timeout_seconds must be non-negative")
	}
	if c.IdleTimeoutSeconds < 0 {
		return fmt.Errorf("idle_timeout_seconds must be non-negative")
	}
	if c.ShutdownTimeoutSeconds < 0 {
		return fmt.Errorf("shutdown_timeout_seconds must be non-negative")
	}
	if c.ResponseStore == nil {
		return fmt.Errorf("response_store is required after defaults are applied")
	}
	if c.ResponseStore.TTLSeconds < 0 {
		return fmt.Errorf("response_store.ttl_seconds must be non-negative")
	}
	if c.ResponseStore.MaxEntries < 0 {
		return fmt.Errorf("response_store.max_entries must be non-negative")
	}
	if c.ResponseStore.MaxContextBytes < 0 {
		return fmt.Errorf("response_store.max_context_bytes must be non-negative")
	}
	if c.ResponseStore.MaxTotalBytes < 0 {
		return fmt.Errorf("response_store.max_total_bytes must be non-negative")
	}
	if c.MaxRequestBodyBytes < 0 {
		return fmt.Errorf("max_request_body_bytes must be non-negative")
	}
	if c.RateLimit.RequestsPerMinute < 0 {
		return fmt.Errorf("rate_limit.requests_per_minute must be non-negative")
	}
	if c.RateLimit.UserRequestsPerMinute < 0 {
		return fmt.Errorf("rate_limit.user_requests_per_minute must be non-negative")
	}
	if c.ProviderHealth.FailureThreshold < 0 {
		return fmt.Errorf("provider_health.failure_threshold must be non-negative")
	}
	if c.ProviderHealth.CooldownSeconds < 0 {
		return fmt.Errorf("provider_health.cooldown_seconds must be non-negative")
	}
	if err := c.validateReasoningEnvelope(); err != nil {
		return err
	}
	if c.auditEnabledEnvInvalid {
		return fmt.Errorf("GATEWAY_AUDIT_ENABLED must be true or false")
	}
	if c.auditMaxFileBytesEnvInvalid {
		return fmt.Errorf("GATEWAY_AUDIT_MAX_FILE_BYTES must be a non-negative integer")
	}
	if c.auditRetentionEnvInvalid {
		return fmt.Errorf("GATEWAY_AUDIT_RETENTION_TTL_HOURS must be an integer and GATEWAY_AUDIT_MAX_TOTAL_BYTES must be a non-negative integer")
	}
	if strings.TrimSpace(c.Audit.Path) == "" {
		return fmt.Errorf("audit.path must be non-empty")
	}
	if c.Audit.Path != strings.TrimSpace(c.Audit.Path) {
		return fmt.Errorf("audit.path must not contain leading or trailing whitespace")
	}
	if c.Audit.MaxFileBytes < 0 {
		return fmt.Errorf("audit.max_file_bytes must be non-negative")
	}
	switch c.Audit.ActiveMode() {
	case AuditModeOff, AuditModeMetadata, AuditModeSummary, AuditModeFull:
	default:
		return fmt.Errorf("audit.mode must be off, metadata, summary, or full")
	}
	switch c.Audit.ContentPolicy {
	case AuditContentPolicyNone, AuditContentPolicyPrefix, AuditContentPolicySummary:
	default:
		return fmt.Errorf("audit.content_policy must be none, prefix, or summary")
	}
	if c.Audit.PrefixMaxBytes < 0 || c.Audit.PrefixMaxBytes > 4096 {
		return fmt.Errorf("audit.prefix_max_bytes must be between 0 and 4096")
	}
	if c.Audit.PrefixMaxBytes > c.Audit.Queue.MaxEventBytes {
		return fmt.Errorf("audit.prefix_max_bytes must not exceed audit.queue.max_event_bytes")
	}
	if c.Audit.Retention.TTLHours < 1 {
		return fmt.Errorf("audit.retention.ttl_hours must be at least 1")
	}
	if c.Audit.Retention.MaxTotalBytes < 1<<20 {
		return fmt.Errorf("audit.retention.max_total_bytes must be at least 1048576")
	}
	if c.Audit.Retention.CleanupIntervalMinute < 1 {
		return fmt.Errorf("audit.retention.cleanup_interval_minutes must be at least 1")
	}
	if c.Audit.File.MaxBytes < 1<<20 {
		return fmt.Errorf("audit.file.max_bytes must be at least 1048576")
	}
	if c.Audit.File.RotateIntervalMinute < 1 {
		return fmt.Errorf("audit.file.rotate_interval_minutes must be at least 1")
	}
	if c.Audit.Retention.MaxTotalBytes < c.Audit.File.MaxBytes {
		return fmt.Errorf("audit.retention.max_total_bytes must be at least audit.file.max_bytes")
	}
	if c.Audit.Queue.Capacity < 1 {
		return fmt.Errorf("audit.queue.capacity must be at least 1")
	}
	if c.Audit.Queue.MaxEventBytes < 512 || c.Audit.Queue.MaxEventBytes > 65536 {
		return fmt.Errorf("audit.queue.max_event_bytes must be between 512 and 65536")
	}
	if c.Audit.Queue.TargetAvgEventBytes < 256 || c.Audit.Queue.TargetAvgEventBytes > c.Audit.Queue.MaxEventBytes {
		return fmt.Errorf("audit.queue.target_avg_event_bytes must be between 256 and audit.queue.max_event_bytes")
	}
	if c.Audit.FullMode.TTLHours < 1 {
		return fmt.Errorf("audit.full_mode.ttl_hours must be at least 1")
	}
	if c.Audit.FullMode.RevertTo != "" && c.Audit.FullMode.RevertTo != AuditModeSummary {
		return fmt.Errorf("audit.full_mode.revert_to must be summary")
	}
	// 验证审计加密配置
	if c.auditEncryptionKeyEnvInvalid {
		return fmt.Errorf("GATEWAY_AUDIT_ENCRYPTION_ENABLED must be true or false, or GATEWAY_AUDIT_ENCRYPTION_KEY must be base64 of 32 bytes")
	}
	if c.Audit.Encryption.Enabled {
		// 验证算法
		if c.Audit.Encryption.Algorithm != "aes-256-gcm" {
			return fmt.Errorf("audit.encryption.algorithm must be 'aes-256-gcm'")
		}
		// 验证密钥环境变量名
		if c.Audit.Encryption.KeyEnv == "" {
			return fmt.Errorf("audit.encryption.key_env must be non-empty when encryption is enabled")
		}
	}
	switch c.Log.Format {
	case "text", "json":
	default:
		return fmt.Errorf("log.format must be text or json")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level must be debug, info, warn, or error")
	}

	for name, provider := range c.Providers {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("provider name is required")
		}
		if name != strings.TrimSpace(name) {
			return fmt.Errorf("provider name must not contain leading or trailing whitespace")
		}
		switch provider.Type {
		case "fake":
		case "openai-compatible":
			if _, err := upstreamurl.NormalizeHTTPBaseURL(provider.BaseURL); err != nil {
				return fmt.Errorf("provider %q %w", name, err)
			}
			if provider.APIKey == "" && provider.APIKeyEnv == "" {
				return fmt.Errorf("provider %q requires api_key or api_key_env", name)
			}
		case "azure-openai":
			if _, err := upstreamurl.NormalizeHTTPBaseURL(provider.BaseURL); err != nil {
				return fmt.Errorf("provider %q %w", name, err)
			}
			if provider.APIKey == "" && provider.APIKeyEnv == "" {
				return fmt.Errorf("provider %q requires api_key or api_key_env", name)
			}
			if strings.TrimSpace(provider.APIVersion) == "" {
				return fmt.Errorf("provider %q api_version is required", name)
			}
			if provider.APIVersion != strings.TrimSpace(provider.APIVersion) {
				return fmt.Errorf("provider %q api_version must not contain leading or trailing whitespace", name)
			}
		case "anthropic":
			if _, err := upstreamurl.NormalizeHTTPBaseURL(provider.BaseURL); err != nil {
				return fmt.Errorf("provider %q %w", name, err)
			}
			if provider.APIKey == "" && provider.APIKeyEnv == "" {
				return fmt.Errorf("provider %q requires api_key or api_key_env", name)
			}
		default:
			return fmt.Errorf("provider %q has unsupported type %q", name, provider.Type)
		}
		if provider.TimeoutSeconds < 0 {
			return fmt.Errorf("provider %q timeout_seconds must be non-negative", name)
		}
	}

	for externalModel, model := range c.Models {
		if strings.TrimSpace(externalModel) == "" {
			return fmt.Errorf("model name is required")
		}
		if externalModel != strings.TrimSpace(externalModel) {
			return fmt.Errorf("model name must not contain leading or trailing whitespace")
		}
		if strings.TrimSpace(model.Provider) == "" {
			return fmt.Errorf("model %q provider is required", externalModel)
		}
		if model.Provider != strings.TrimSpace(model.Provider) {
			return fmt.Errorf("model %q provider must not contain leading or trailing whitespace", externalModel)
		}
		if _, ok := c.Providers[model.Provider]; !ok {
			return fmt.Errorf("model %q references unknown provider %q", externalModel, model.Provider)
		}
		if err := validateDialect(model.Dialect, model.ReasoningReplay); err != nil {
			return fmt.Errorf("model %q %w", externalModel, err)
		}
		if model.ReasoningReplay && !c.ReasoningEnvelope.Enabled {
			return fmt.Errorf("model %q reasoning_replay requires reasoning_envelope.enabled", externalModel)
		}
		if model.Dialect == "deepseek" && !c.ReasoningEnvelope.Enabled {
			return fmt.Errorf("model %q dialect %q requires reasoning_envelope.enabled", externalModel, model.Dialect)
		}
		for _, capability := range model.Capabilities {
			switch capability {
			case "chat", "completions", "embeddings", "images", "moderations", "transcriptions", "translations", "speech", "batches", "files", "fine_tuning", "realtime":
			default:
				return fmt.Errorf("model %q has unsupported capability %q", externalModel, capability)
			}
		}
		if err := validatePricing(model.Pricing); err != nil {
			return fmt.Errorf("model %q pricing %w", externalModel, err)
		}
		for index, fallback := range model.Fallbacks {
			if strings.TrimSpace(fallback.Provider) == "" {
				return fmt.Errorf("model %q fallback %d provider is required", externalModel, index)
			}
			if fallback.Provider != strings.TrimSpace(fallback.Provider) {
				return fmt.Errorf("model %q fallback %d provider must not contain leading or trailing whitespace", externalModel, index)
			}
			if _, ok := c.Providers[fallback.Provider]; !ok {
				return fmt.Errorf("model %q fallback %d references unknown provider %q", externalModel, index, fallback.Provider)
			}
			if err := validateDialect(fallback.Dialect, fallback.ReasoningReplay); err != nil {
				return fmt.Errorf("model %q fallback %d %w", externalModel, index, err)
			}
			if fallback.ReasoningReplay && !c.ReasoningEnvelope.Enabled {
				return fmt.Errorf("model %q fallback %d reasoning_replay requires reasoning_envelope.enabled", externalModel, index)
			}
			if fallback.Dialect == "deepseek" && !c.ReasoningEnvelope.Enabled {
				return fmt.Errorf("model %q fallback %d dialect %q requires reasoning_envelope.enabled", externalModel, index, fallback.Dialect)
			}
			if err := validatePricing(fallback.Pricing); err != nil {
				return fmt.Errorf("model %q fallback %d pricing %w", externalModel, index, err)
			}
		}
	}
	if err := c.validateGatewayClientModels(); err != nil {
		return err
	}
	// 验证PII检测配置
	if err := c.PIIDetection.Validate(); err != nil {
		return err
	}
	// 验证内容安全配置
	if err := c.ContentSafety.Validate(); err != nil {
		return err
	}
	// 验证意图识别配置
	if err := c.IntentDetection.Validate(); err != nil {
		return err
	}
	// 验证告警配置
	if err := c.Alerting.Validate(); err != nil {
		return err
	}
	return nil
}

func validateDialect(name string, reasoningReplay bool) error {
	switch name {
	case "", "openai-compatible":
		if reasoningReplay {
			return fmt.Errorf("reasoning_replay requires a reasoning-capable dialect")
		}
	case "deepseek":
	default:
		return fmt.Errorf("has unsupported dialect %q", name)
	}
	return nil
}

func (c *Config) validateReasoningEnvelope() error {
	value := c.ReasoningEnvelope
	if !value.Enabled {
		return nil
	}
	if strings.TrimSpace(value.Audience) == "" || value.Audience != strings.TrimSpace(value.Audience) {
		return fmt.Errorf("reasoning_envelope.audience must be non-empty without leading or trailing whitespace")
	}
	if value.TTLSeconds <= 0 || value.MaxEnvelopeBytes <= 0 || value.MaxPlaintextBytes <= 0 || value.MaxItemsPerRequest <= 0 || value.MaxToolCallsPerTurn <= 0 {
		return fmt.Errorf("reasoning_envelope TTL and limits must be positive")
	}
	keys := append([]ReasoningEnvelopeKeyConfig{value.ActiveKey}, value.PreviousKeys...)
	seen := make(map[string]struct{}, len(keys))
	for index, key := range keys {
		path := "reasoning_envelope.active_key"
		if index > 0 {
			path = fmt.Sprintf("reasoning_envelope.previous_keys[%d]", index-1)
		}
		if strings.TrimSpace(key.ID) == "" || key.ID != strings.TrimSpace(key.ID) {
			return fmt.Errorf("%s.id must be non-empty without leading or trailing whitespace", path)
		}
		if _, ok := seen[key.ID]; ok {
			return fmt.Errorf("%s.id duplicates another reasoning envelope key", path)
		}
		seen[key.ID] = struct{}{}
		if strings.TrimSpace(key.KeyEnv) == "" || key.KeyEnv != strings.TrimSpace(key.KeyEnv) {
			return fmt.Errorf("%s.key_env must be non-empty without leading or trailing whitespace", path)
		}
		encoded, ok := os.LookupEnv(key.KeyEnv)
		if !ok || encoded == "" {
			return fmt.Errorf("%s.key_env %q is not set", path, key.KeyEnv)
		}
		decoded, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil || len(decoded) != 32 {
			return fmt.Errorf("%s.key_env must contain a base64url-encoded 32-byte key", path)
		}
	}
	return nil
}

func validatePricing(pricing PricingConfig) error {
	if pricing.PromptUSDPer1MTokens < 0 {
		return fmt.Errorf("prompt_usd_per_1m_tokens must be non-negative")
	}
	if pricing.CompletionUSDPer1MTokens < 0 {
		return fmt.Errorf("completion_usd_per_1m_tokens must be non-negative")
	}
	return nil
}

func (c *Config) ProviderNames() []string {
	names := make([]string, 0, len(c.Providers))
	for name := range c.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) ModelNames() []string {
	names := make([]string, 0, len(c.Models))
	for name := range c.Models {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) applyAuditDefaults() {
	if c.Audit.Mode == "" {
		// 旧配置没有 mode 时以 enabled 映射；新配置默认 summary（Q1 裁决）。
		if c.Audit.enabledPresent {
			if c.Audit.Enabled {
				c.Audit.Mode = AuditModeSummary
			} else {
				c.Audit.Mode = AuditModeOff
			}
		} else {
			c.Audit.Mode = DefaultAuditMode
		}
	}
	if c.Audit.ContentPolicy == "" {
		c.Audit.ContentPolicy = DefaultAuditContentPolicy
	}
	if c.Audit.PrefixMaxBytes == 0 {
		c.Audit.PrefixMaxBytes = DefaultAuditPrefixMaxBytes
	}
	if c.Audit.Retention.TTLHours == 0 {
		c.Audit.Retention.TTLHours = DefaultAuditTTLHours
	}
	if c.Audit.Retention.MaxTotalBytes == 0 {
		c.Audit.Retention.MaxTotalBytes = DefaultAuditMaxTotalBytes
	}
	if c.Audit.Retention.CleanupIntervalMinute == 0 {
		c.Audit.Retention.CleanupIntervalMinute = DefaultAuditCleanupMinutes
	}
	if c.Audit.File.MaxBytes == 0 {
		if c.Audit.MaxFileBytes > 0 {
			c.Audit.File.MaxBytes = c.Audit.MaxFileBytes
		} else {
			c.Audit.File.MaxBytes = DefaultAuditFileMaxBytes
		}
	}
	if c.Audit.File.RotateIntervalMinute == 0 {
		c.Audit.File.RotateIntervalMinute = DefaultAuditRotateMinutes
	}
	if c.Audit.Queue.Capacity == 0 {
		c.Audit.Queue.Capacity = DefaultAuditQueueCapacity
	}
	if c.Audit.Queue.MaxEventBytes == 0 {
		c.Audit.Queue.MaxEventBytes = DefaultAuditMaxEventBytes
	}
	if c.Audit.Queue.TargetAvgEventBytes == 0 {
		c.Audit.Queue.TargetAvgEventBytes = DefaultAuditTargetEventBytes
	}
	if c.Audit.FullMode.TTLHours == 0 {
		c.Audit.FullMode.TTLHours = DefaultAuditFullTTLHours
	}
	if c.Audit.FullMode.RevertTo == "" {
		c.Audit.FullMode.RevertTo = AuditModeSummary
	}
	// 旧字段与新字段保持同步，便于 CheckReport 与既有调用方读取。
	c.Audit.MaxFileBytes = c.Audit.File.MaxBytes
	c.Audit.Enabled = c.Audit.Mode != AuditModeOff
}

func (c *Config) applyDefaults() {
	if c.ResponseStore == nil {
		c.ResponseStore = &ResponseStoreConfig{
			TTLSeconds:      3600,
			MaxEntries:      1000,
			MaxContextBytes: 4194304,
			MaxTotalBytes:   67108864,
		}
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	if c.APIKey == "" {
		c.APIKey = "test-gateway-key"
	}
	if env := os.Getenv("GATEWAY_ADDR"); env != "" {
		c.Addr = env
	}
	if env := os.Getenv("GATEWAY_API_KEY"); env != "" {
		c.APIKey = env
		c.APIKeys = nil
		c.APIClients = nil
	}
	if env := os.Getenv("GATEWAY_API_KEYS"); env != "" {
		c.APIKey = ""
		c.APIKeys = splitAPIKeys(env)
		c.APIClients = nil
	}
	if c.RequestTimeoutSeconds == 0 {
		c.RequestTimeoutSeconds = 60
	}
	if c.StreamTimeoutSeconds == 0 {
		c.StreamTimeoutSeconds = 600
	}
	if c.ReadHeaderTimeoutSeconds == 0 {
		c.ReadHeaderTimeoutSeconds = 10
	}
	if c.IdleTimeoutSeconds == 0 {
		c.IdleTimeoutSeconds = 120
	}
	if c.ShutdownTimeoutSeconds == 0 {
		c.ShutdownTimeoutSeconds = 10
	}
	if c.MaxRequestBodyBytes == 0 {
		c.MaxRequestBodyBytes = 1 << 20
	}
	if c.Log.Format == "" {
		c.Log.Format = "text"
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Audit.Path == "" {
		c.Audit.Path = "audit/agent-trace.jsonl"
	}
	c.applyAuditDefaults()
	if c.PIIDetection.Action == "" {
		c.PIIDetection.Action = string(PIIActionAlert)
	}
	if c.ContentSafety.Action == "" {
		c.ContentSafety.Action = string(ContentSafetyActionAlert)
	}
	if !c.IntentDetection.Enabled &&
		c.IntentDetection.Mode == "" &&
		c.IntentDetection.Provider == "" &&
		c.IntentDetection.Endpoint == "" &&
		c.IntentDetection.TimeoutMS == 0 &&
		!c.IntentDetection.FailOpen &&
		c.IntentDetection.UnknownAction == "" &&
		len(c.IntentDetection.BlockedLabels) == 0 {
		c.IntentDetection = DefaultIntentDetectionConfig()
	}
	if c.IntentDetection.Mode == "" {
		c.IntentDetection.Mode = string(IntentModeAudit)
	}
	if c.IntentDetection.Provider == "" {
		c.IntentDetection.Provider = "sidecar"
	}
	if c.IntentDetection.TimeoutMS == 0 {
		c.IntentDetection.TimeoutMS = 300
	}
	if c.IntentDetection.UnknownAction == "" {
		c.IntentDetection.UnknownAction = string(IntentActionReview)
	}
	if c.ContentSafety.Enabled && len(c.ContentSafety.Categories) == 0 {
		c.ContentSafety.Categories = []string{"politics", "pornography", "violence", "advertising"}
	}
	if env := os.Getenv("GATEWAY_AUDIT_MODE"); env != "" {
		c.Audit.Mode = env
	}
	if env := os.Getenv("GATEWAY_AUDIT_ENABLED"); env != "" {
		enabled, ok := parseBoolEnv(env)
		if !ok {
			c.auditEnabledEnvInvalid = true
		} else if os.Getenv("GATEWAY_AUDIT_MODE") == "" {
			if enabled {
				c.Audit.Mode = AuditModeSummary
			} else {
				c.Audit.Mode = AuditModeOff
			}
		}
	}
	if env := os.Getenv("GATEWAY_AUDIT_CONTENT_POLICY"); env != "" {
		c.Audit.ContentPolicy = env
	}
	if env := os.Getenv("GATEWAY_AUDIT_PATH"); env != "" {
		c.Audit.Path = env
	}
	if env := os.Getenv("GATEWAY_AUDIT_MAX_FILE_BYTES"); env != "" {
		maxFileBytes, err := parseNonNegativeInt64Env(env)
		if err != nil {
			c.auditMaxFileBytesEnvInvalid = true
		} else {
			c.Audit.MaxFileBytes = maxFileBytes
			c.Audit.File.MaxBytes = maxFileBytes
		}
	}
	if env := os.Getenv("GATEWAY_AUDIT_RETENTION_TTL_HOURS"); env != "" {
		value, err := strconv.Atoi(env)
		if err != nil {
			c.auditRetentionEnvInvalid = true
		} else {
			c.Audit.Retention.TTLHours = value
		}
	}
	if env := os.Getenv("GATEWAY_AUDIT_MAX_TOTAL_BYTES"); env != "" {
		value, err := parseNonNegativeInt64Env(env)
		if err != nil {
			c.auditRetentionEnvInvalid = true
		} else {
			c.Audit.Retention.MaxTotalBytes = value
		}
	}
	if c.Audit.Encryption.Algorithm == "" {
		c.Audit.Encryption.Algorithm = "aes-256-gcm"
	}
	if !c.Audit.Encryption.Enabled && c.Audit.Encryption.KeyEnv == "" {
		c.Audit.Encryption.KeyEnv = "AUDIT_ENCRYPTION_KEY"
	}
	// 审计加密配置
	if env := os.Getenv("GATEWAY_AUDIT_ENCRYPTION_ENABLED"); env != "" {
		enabled, ok := parseBoolEnv(env)
		if !ok {
			c.auditEncryptionKeyEnvInvalid = true
		} else {
			c.Audit.Encryption.Enabled = enabled
		}
	}
	if env := os.Getenv("GATEWAY_AUDIT_ENCRYPTION_KEY"); env != "" {
		// SEC-10：环境变量统一按 base64 解码后的 32 字节密钥校验，与 main.loadEncryptionKey 语义一致。
		if key, err := base64.StdEncoding.DecodeString(env); err != nil || len(key) != 32 {
			c.auditEncryptionKeyEnvInvalid = true
		} else {
			c.Audit.Encryption.KeyEnv = "GATEWAY_AUDIT_ENCRYPTION_KEY"
		}
	}
	// 设置默认加密算法
	if c.Audit.Encryption.Algorithm == "" {
		c.Audit.Encryption.Algorithm = "aes-256-gcm"
	}
	// 环境变量可能改写 mode/file/retention，最后统一同步旧字段。
	c.Audit.MaxFileBytes = c.Audit.File.MaxBytes
	c.Audit.Enabled = c.Audit.Mode != AuditModeOff
	if c.ProviderHealth.FailureThreshold == 0 {
		c.ProviderHealth.FailureThreshold = 2
	}
	if c.ProviderHealth.CooldownSeconds == 0 {
		c.ProviderHealth.CooldownSeconds = 30
	}
	for name, provider := range c.Providers {
		if provider.TimeoutSeconds == 0 {
			provider.TimeoutSeconds = 60
		}
		c.Providers[name] = provider
	}
	for name, model := range c.Models {
		if model.Dialect == "" {
			model.Dialect = "openai-compatible"
		}
		for index := range model.Fallbacks {
			if model.Fallbacks[index].Dialect == "" {
				model.Fallbacks[index].Dialect = "openai-compatible"
			}
		}
		if len(model.Capabilities) == 0 {
			model.Capabilities = []string{"chat", "completions", "embeddings", "images", "moderations"}
		}
		c.Models[name] = model
	}
}

func (c *Config) ReadHeaderTimeout() time.Duration {
	return durationFromSeconds(c.ReadHeaderTimeoutSeconds)
}

func (c *Config) ReadTimeout() time.Duration {
	return durationFromSeconds(c.ReadTimeoutSeconds)
}

func (c *Config) WriteTimeout() time.Duration {
	return durationFromSeconds(c.WriteTimeoutSeconds)
}

func (c *Config) IdleTimeout() time.Duration {
	return durationFromSeconds(c.IdleTimeoutSeconds)
}

func (c *Config) ShutdownTimeout() time.Duration {
	if c.ShutdownTimeoutSeconds <= 0 {
		return 10 * time.Second
	}
	return time.Duration(c.ShutdownTimeoutSeconds) * time.Second
}

func durationFromSeconds(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (c *Config) GatewayAPIKeys() []string {
	clients := c.GatewayAPIClients()
	if len(clients) > 0 {
		keys := make([]string, 0, len(clients))
		for _, client := range clients {
			keys = append(keys, client.APIKey)
		}
		return keys
	}
	return nil
}

func (c *Config) GatewayAPIClients() []GatewayClientConfig {
	if len(c.APIClients) > 0 {
		return append([]GatewayClientConfig(nil), c.APIClients...)
	}
	if len(c.APIKeys) > 0 {
		clients := make([]GatewayClientConfig, 0, len(c.APIKeys))
		for index, key := range c.APIKeys {
			clients = append(clients, GatewayClientConfig{
				Name:   fmt.Sprintf("key_%d", index+1),
				APIKey: key,
			})
		}
		return clients
	}
	if c.APIKey == "" {
		return nil
	}
	return []GatewayClientConfig{{
		Name:   "default",
		APIKey: c.APIKey,
	}}
}

// ClientRateLimitMap returns per-client requests-per-minute overrides derived
// from GatewayAPIClients. Clients without an explicit override are absent.
func (c *Config) ClientRateLimitMap() map[string]int {
	clients := c.GatewayAPIClients()
	limits := make(map[string]int, len(clients))
	for _, client := range clients {
		if client.RateLimit.RequestsPerMinute != nil {
			limits[client.Name] = *client.RateLimit.RequestsPerMinute
		}
	}
	return limits
}

// ClientUserRateLimitMap returns per-client end-user requests-per-minute
// overrides. Clients without an explicit override inherit the global default
// and are absent; an explicit 0 disables end-user limiting for that client.
func (c *Config) ClientUserRateLimitMap() map[string]int {
	clients := c.GatewayAPIClients()
	limits := make(map[string]int, len(clients))
	for _, client := range clients {
		if client.UserRateLimit.RequestsPerMinute != nil {
			limits[client.Name] = *client.UserRateLimit.RequestsPerMinute
		}
	}
	return limits
}

var placeholderGatewayAPIKeys = map[string]struct{}{
	"test-gateway-key":       {},
	"local-dev-gateway-key":  {},
	"trae-local-gateway-key": {},
	"local-dev-key":          {},
	"test-key":               {},
	"changeme":               {},
	"change-me":              {},
	"replace-me":             {},
}

// validateGatewayCredentialsForBind prevents documented example keys from being
// exposed when the gateway listens beyond loopback. Local tests and examples
// keep using loopback with placeholder keys.
func (c *Config) validateGatewayCredentialsForBind() error {
	if isLoopbackListenAddr(c.Addr) {
		return nil
	}
	for _, client := range c.GatewayAPIClients() {
		if isPlaceholderGatewayAPIKey(client.APIKey) {
			return fmt.Errorf("gateway API key for client %q uses a documented placeholder value while addr %q is reachable from non-loopback networks; set GATEWAY_API_KEY or api_clients to a strong secret", client.Name, c.Addr)
		}
	}
	return nil
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isPlaceholderGatewayAPIKey(key string) bool {
	_, ok := placeholderGatewayAPIKeys[strings.ToLower(strings.TrimSpace(key))]
	return ok
}

func validateGatewayAPIKey(key string) error {
	if key == "" {
		return nil
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("api_key must be non-empty")
	}
	if key != strings.TrimSpace(key) {
		return fmt.Errorf("api_key must not contain leading or trailing whitespace")
	}
	return nil
}

func validateGatewayAPIKeys(keys []string) error {
	seen := make(map[string]struct{}, len(keys))
	for index, key := range keys {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("api_keys[%d] must be non-empty", index)
		}
		if key != strings.TrimSpace(key) {
			return fmt.Errorf("api_keys[%d] must not contain leading or trailing whitespace", index)
		}
		if _, ok := seen[key]; ok {
			return fmt.Errorf("api_keys[%d] duplicates another gateway API key", index)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateGatewayAPIClients(clients []GatewayClientConfig) error {
	seenNames := make(map[string]struct{}, len(clients))
	seenKeys := make(map[string]struct{}, len(clients))
	for index, client := range clients {
		if strings.TrimSpace(client.Name) == "" {
			return fmt.Errorf("api_clients[%d].name must be non-empty", index)
		}
		if client.Name != strings.TrimSpace(client.Name) {
			return fmt.Errorf("api_clients[%d].name must not contain leading or trailing whitespace", index)
		}
		if strings.TrimSpace(client.APIKey) == "" {
			return fmt.Errorf("api_clients[%d].api_key must be non-empty", index)
		}
		if client.APIKey != strings.TrimSpace(client.APIKey) {
			return fmt.Errorf("api_clients[%d].api_key must not contain leading or trailing whitespace", index)
		}
		if client.RateLimit.RequestsPerMinute != nil && *client.RateLimit.RequestsPerMinute < 0 {
			return fmt.Errorf("api_clients[%d].rate_limit.requests_per_minute must be non-negative", index)
		}
		if client.UserRateLimit.RequestsPerMinute != nil && *client.UserRateLimit.RequestsPerMinute < 0 {
			return fmt.Errorf("api_clients[%d].user_rate_limit.requests_per_minute must be non-negative", index)
		}
		for modelIndex, model := range client.Models {
			if strings.TrimSpace(model) == "" {
				return fmt.Errorf("api_clients[%d].models[%d] must be non-empty", index, modelIndex)
			}
			if model != strings.TrimSpace(model) {
				return fmt.Errorf("api_clients[%d].models[%d] must not contain leading or trailing whitespace", index, modelIndex)
			}
		}
		if _, ok := seenNames[client.Name]; ok {
			return fmt.Errorf("api_clients[%d].name duplicates another gateway client", index)
		}
		if _, ok := seenKeys[client.APIKey]; ok {
			return fmt.Errorf("api_clients[%d].api_key duplicates another gateway API key", index)
		}
		seenNames[client.Name] = struct{}{}
		seenKeys[client.APIKey] = struct{}{}
	}
	return nil
}

func (c *Config) validateGatewayClientModels() error {
	for clientIndex, client := range c.APIClients {
		seen := make(map[string]struct{}, len(client.Models))
		for modelIndex, model := range client.Models {
			if _, ok := c.Models[model]; !ok {
				return fmt.Errorf("api_clients[%d].models[%d] references unknown model %q", clientIndex, modelIndex, model)
			}
			if _, ok := seen[model]; ok {
				return fmt.Errorf("api_clients[%d].models[%d] duplicates another model", clientIndex, modelIndex)
			}
			seen[model] = struct{}{}
		}
	}
	return nil
}

func splitAPIKeys(value string) []string {
	parts := strings.Split(value, ",")
	keys := make([]string, 0, len(parts))
	for _, part := range parts {
		keys = append(keys, strings.TrimSpace(part))
	}
	return keys
}

func parseBoolEnv(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func parseNonNegativeInt64Env(value string) (int64, error) {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, err
	}
	if parsed < 0 {
		return 0, fmt.Errorf("must be non-negative")
	}
	return parsed, nil
}

func (c *Config) RequestTimeout() time.Duration {
	if c.RequestTimeoutSeconds <= 0 {
		return 60 * time.Second
	}
	return time.Duration(c.RequestTimeoutSeconds) * time.Second
}

func (c *Config) StreamTimeout() time.Duration {
	if c.StreamTimeoutSeconds <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(c.StreamTimeoutSeconds) * time.Second
}

func (c *Config) ProviderHealthCooldown() time.Duration {
	if c.ProviderHealth.CooldownSeconds <= 0 {
		return 30 * time.Second
	}
	return time.Duration(c.ProviderHealth.CooldownSeconds) * time.Second
}

func (p ProviderConfig) ResolvedAPIKey() string {
	if p.APIKey != "" {
		return p.APIKey
	}
	if p.APIKeyEnv != "" {
		return os.Getenv(p.APIKeyEnv)
	}
	return ""
}

func (p ProviderConfig) Timeout() time.Duration {
	if p.TimeoutSeconds <= 0 {
		return 60 * time.Second
	}
	return time.Duration(p.TimeoutSeconds) * time.Second
}
