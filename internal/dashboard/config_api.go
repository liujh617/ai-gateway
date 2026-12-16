package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"open-ai-gateway/internal/config"
	gwmiddleware "open-ai-gateway/internal/middleware"
)

// ConfigAPI handles configuration management endpoints
type ConfigAPI struct {
	configPath  string
	config      *config.Config
	reloadFunc  func() error
	rateLimiter *gwmiddleware.RateLimiter
}

// NewConfigAPI creates a new ConfigAPI instance
func NewConfigAPI(configPath string, cfg *config.Config, reloadFunc func() error) *ConfigAPI {
	return &ConfigAPI{
		configPath: configPath,
		config:     cfg,
		reloadFunc: reloadFunc,
	}
}

// SetRateLimiter wires the live rate limiter so that rate limit config
// changes can be hot-applied without a gateway restart.
func (api *ConfigAPI) SetRateLimiter(rl *gwmiddleware.RateLimiter) {
	api.rateLimiter = rl
}

// RegisterRoutes registers configuration API routes
func (api *ConfigAPI) RegisterRoutes(r chi.Router) {
	// Provider configuration
	r.Get("/config/providers", api.listProviders)
	r.Post("/config/providers", api.addProvider)
	r.Put("/config/providers/{name}", api.updateProvider)
	r.Delete("/config/providers/{name}", api.deleteProvider)

	// Audit configuration
	r.Get("/config/audit", api.getAuditConfig)
	r.Put("/config/audit", api.updateAuditConfig)
	r.Post("/config/audit/key", api.generateAuditKey)

	// PII configuration
	r.Get("/config/pii", api.getPIIConfig)
	r.Put("/config/pii", api.updatePIIConfig)

	// Content Safety configuration
	r.Get("/config/content-safety", api.getContentSafetyConfig)
	r.Put("/config/content-safety", api.updateContentSafetyConfig)

	// Keywords management
	r.Get("/config/keywords", api.listKeywords)
	r.Post("/config/keywords", api.uploadKeyword)
	r.Delete("/config/keywords/{name}", api.deleteKeyword)

	// Rate limit configuration
	r.Get("/config/rate-limit", api.getRateLimitConfig)
	r.Put("/config/rate-limit", api.updateRateLimitConfig)
}

// Provider Response structures

type ProviderResponse struct {
	Name            string             `json:"name"`
	BaseURL         string             `json:"base_url"`
	APIKeyMasked    string             `json:"api_key_masked"` // Masked for security
	Enabled         bool               `json:"enabled"`
	Models          []string           `json:"models"`
	DefaultModel    string             `json:"default_model"`
	TimeoutSeconds  int                `json:"timeout_seconds"`
	MaxRetries      int                `json:"max_retries"`
	RateLimit       *RateLimitResponse `json:"rate_limit,omitempty"`
	RequiresRestart bool               `json:"requires_restart"`
}

type RateLimitResponse struct {
	RequestsPerMinute int `json:"requests_per_minute"`
	BurstSize         int `json:"burst_size"`
}

type CreateProviderRequest struct {
	Name           string            `json:"name"`
	BaseURL        string            `json:"base_url"`
	APIKey         string            `json:"api_key"`
	Enabled        bool              `json:"enabled"`
	Models         []string          `json:"models"`
	DefaultModel   string            `json:"default_model"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	MaxRetries     int               `json:"max_retries"`
	RateLimit      *RateLimitRequest `json:"rate_limit,omitempty"`
}

type UpdateProviderRequest struct {
	BaseURL        string            `json:"base_url"`
	APIKey         string            `json:"api_key,omitempty"` // Optional: omit to keep existing
	Enabled        bool              `json:"enabled"`
	Models         []string          `json:"models"`
	DefaultModel   string            `json:"default_model"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	MaxRetries     int               `json:"max_reries"`
	RateLimit      *RateLimitRequest `json:"rate_limit,omitempty"`
}

type RateLimitRequest struct {
	RequestsPerMinute int `json:"requests_per_minute"`
	BurstSize         int `json:"burst_size"`
	// UserRequestsPerMinute 是全局默认每 end-user RPM；
	// nil 表示保持现值不变（指针用于区分未提供与显式 0）。
	UserRequestsPerMinute *int `json:"user_requests_per_minute,omitempty"`
}

// ClientRateLimitConfigResponse is a read-only view of one client's rate limit override.
type ClientRateLimitConfigResponse struct {
	Name                  string `json:"name"`
	RequestsPerMinute     *int   `json:"requests_per_minute"`      // nil = inherit the global default
	UserRequestsPerMinute *int   `json:"user_requests_per_minute"` // nil = inherit the global default
}

// RateLimitConfigResponse is the payload of GET /api/v1/config/rate-limit.
type RateLimitConfigResponse struct {
	RequestsPerMinute     int                             `json:"requests_per_minute"`
	BurstSize             int                             `json:"burst_size"` // reserved, always 0
	UserRequestsPerMinute int                             `json:"user_requests_per_minute"`
	Clients               []ClientRateLimitConfigResponse `json:"clients"`
	HotApply              bool                            `json:"hot_apply"` // live-applies without restart
}

// getRateLimitConfig returns the current rate limit configuration.
func (api *ConfigAPI) getRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	clients := make([]ClientRateLimitConfigResponse, 0)
	for _, client := range api.config.GatewayAPIClients() {
		clients = append(clients, ClientRateLimitConfigResponse{
			Name:                  client.Name,
			RequestsPerMinute:     client.RateLimit.RequestsPerMinute,
			UserRequestsPerMinute: client.UserRateLimit.RequestsPerMinute,
		})
	}
	writeJSON(w, http.StatusOK, RateLimitConfigResponse{
		RequestsPerMinute:     api.config.RateLimit.RequestsPerMinute,
		UserRequestsPerMinute: api.config.RateLimit.UserRequestsPerMinute,
		Clients:               clients,
		HotApply:              api.rateLimiter != nil,
	})
}

// updateRateLimitConfig updates the global requests-per-minute limit.
func (api *ConfigAPI) updateRateLimitConfig(w http.ResponseWriter, r *http.Request) {
	var req RateLimitRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	if req.RequestsPerMinute < 0 {
		writeError(w, http.StatusBadRequest, "requests_per_minute must be non-negative")
		return
	}
	userRequestsPerMinute := api.config.RateLimit.UserRequestsPerMinute
	if req.UserRequestsPerMinute != nil {
		userRequestsPerMinute = *req.UserRequestsPerMinute
		if userRequestsPerMinute < 0 {
			writeError(w, http.StatusBadRequest, "user_requests_per_minute must be non-negative")
			return
		}
	}

	old := api.config.RateLimit.RequestsPerMinute
	oldUser := api.config.RateLimit.UserRequestsPerMinute
	api.config.RateLimit.RequestsPerMinute = req.RequestsPerMinute
	api.config.RateLimit.UserRequestsPerMinute = userRequestsPerMinute
	if err := api.saveConfig(); err != nil {
		api.config.RateLimit.RequestsPerMinute = old
		api.config.RateLimit.UserRequestsPerMinute = oldUser
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}
	if api.rateLimiter != nil {
		api.rateLimiter.SetLimits(req.RequestsPerMinute, api.config.ClientRateLimitMap(), userRequestsPerMinute, api.config.ClientUserRateLimitMap())
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Rate limit configuration updated successfully",
		"hot_apply":        api.rateLimiter != nil,
		"requires_restart": api.rateLimiter == nil,
	})
}

func mergeProviderModels(models []string, defaultModel string) []string {
	seen := make(map[string]struct{}, len(models)+1)
	result := make([]string, 0, len(models)+1)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		result = append(result, name)
	}
	for _, modelName := range models {
		add(modelName)
	}
	add(defaultModel)
	return result
}

// listProviders lists all providers
func (api *ConfigAPI) listProviders(w http.ResponseWriter, r *http.Request) {
	providers := make([]ProviderResponse, 0, len(api.config.Providers))

	for name, provider := range api.config.Providers {
		// Mask API key
		apiKeyMasked := maskAPIKey(provider.APIKey)

		// Get models for this provider
		models := make([]string, 0)
		for modelName, modelCfg := range api.config.Models {
			if modelCfg.Provider == name {
				models = append(models, modelName)
			}
		}

		defaultModel := ""
		if len(models) > 0 {
			defaultModel = models[0]
		}

		response := ProviderResponse{
			Name:            name,
			BaseURL:         provider.BaseURL,
			APIKeyMasked:    apiKeyMasked,
			Enabled:         true, // All providers in config are considered enabled
			Models:          models,
			DefaultModel:    defaultModel,
			TimeoutSeconds:  provider.TimeoutSeconds,
			MaxRetries:      0,
			RequiresRestart: false, // Will be set to true if API key changes
		}

		providers = append(providers, response)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"providers": providers,
		"total":     len(providers),
	})
}

// addProvider adds a new provider
func (api *ConfigAPI) addProvider(w http.ResponseWriter, r *http.Request) {
	var req CreateProviderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	// Validate required fields
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "Provider name is required", nil)
		return
	}
	if req.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "Base URL is required", nil)
		return
	}
	if req.APIKey == "" {
		writeError(w, http.StatusBadRequest, "API key is required", nil)
		return
	}

	// Check if provider already exists
	if _, exists := api.config.Providers[req.Name]; exists {
		writeError(w, http.StatusConflict, "Provider already exists", nil)
		return
	}

	// Create provider config
	providerCfg := config.ProviderConfig{
		Type:           "openai-compatible",
		BaseURL:        req.BaseURL,
		APIKey:         req.APIKey,
		TimeoutSeconds: req.TimeoutSeconds,
	}

	// Add to config
	api.config.Providers[req.Name] = providerCfg

	// Add models (models list + default_model fallback)
	for _, modelName := range mergeProviderModels(req.Models, req.DefaultModel) {
		api.config.Models[modelName] = config.ModelConfig{
			Provider:      req.Name,
			UpstreamModel: modelName,
			Dialect:       "openai-compatible",
			Capabilities:  []string{"chat"},
		}
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	// Return success with restart requirement
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"message":          "Provider added successfully",
		"provider":         req.Name,
		"requires_restart": true, // New provider requires restart
	})
}

// updateProvider updates an existing provider
func (api *ConfigAPI) updateProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "Provider name is required", nil)
		return
	}

	// Check if provider exists
	provider, exists := api.config.Providers[name]
	if !exists {
		writeError(w, http.StatusNotFound, "Provider not found", nil)
		return
	}

	var req UpdateProviderRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	// Track if restart is required
	requiresRestart := false

	// Update fields
	if req.BaseURL != "" {
		provider.BaseURL = req.BaseURL
	}

	// API Key: only update if provided
	if req.APIKey != "" {
		provider.APIKey = req.APIKey
		requiresRestart = true // API key change requires restart
	}

	provider.TimeoutSeconds = req.TimeoutSeconds

	// Save back to config
	api.config.Providers[name] = provider

	// Update models (models list + default_model fallback)
	for _, modelName := range mergeProviderModels(req.Models, req.DefaultModel) {
		api.config.Models[modelName] = config.ModelConfig{
			Provider:      name,
			UpstreamModel: modelName,
			Dialect:       "openai-compatible",
			Capabilities:  []string{"chat"},
		}
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Provider updated successfully",
		"provider":         name,
		"requires_restart": requiresRestart,
	})
}

// deleteProvider deletes a provider
func (api *ConfigAPI) deleteProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "Provider name is required", nil)
		return
	}

	// Check if provider exists
	if _, exists := api.config.Providers[name]; !exists {
		writeError(w, http.StatusNotFound, "Provider not found", nil)
		return
	}

	// Delete provider
	delete(api.config.Providers, name)

	// Delete associated models
	for modelName, modelCfg := range api.config.Models {
		if modelCfg.Provider == name {
			delete(api.config.Models, modelName)
		}
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Provider deleted successfully",
		"provider":         name,
		"requires_restart": true,
	})
}

// Audit Configuration

type AuditConfigResponse struct {
	Enabled           bool   `json:"enabled"`
	Path              string `json:"path"`
	MaxFileBytes      int64  `json:"max_file_bytes"`
	EncryptionEnabled bool   `json:"encryption_enabled"`
	EncryptionKeyPath string `json:"encryption_key_path"`
	LogPII            bool   `json:"log_pii"`
	RedactPII         bool   `json:"redact_pii"`
}

type UpdateAuditConfigRequest struct {
	Enabled           *bool  `json:"enabled,omitempty"`
	Path              string `json:"path,omitempty"`
	MaxFileBytes      *int64 `json:"max_file_bytes,omitempty"`
	EncryptionEnabled *bool  `json:"encryption_enabled,omitempty"`
	LogPII            *bool  `json:"log_pii,omitempty"`
	RedactPII         *bool  `json:"redact_pii,omitempty"`
}

func (api *ConfigAPI) getAuditConfig(w http.ResponseWriter, r *http.Request) {
	response := AuditConfigResponse{
		Enabled:           api.config.Audit.Enabled,
		Path:              api.config.Audit.Path,
		MaxFileBytes:      api.config.Audit.MaxFileBytes,
		EncryptionEnabled: api.config.Audit.Encryption.Enabled,
		EncryptionKeyPath: api.config.Audit.Encryption.KeyEnv,
		LogPII:            api.config.PIIDetection.LogPII,
		RedactPII:         api.config.PIIDetection.RedactPII,
	}

	writeJSON(w, http.StatusOK, response)
}

func (api *ConfigAPI) updateAuditConfig(w http.ResponseWriter, r *http.Request) {
	var req UpdateAuditConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	// Update fields
	if req.Enabled != nil {
		api.config.Audit.Enabled = *req.Enabled
	}
	if req.Path != "" {
		api.config.Audit.Path = req.Path
	}
	if req.MaxFileBytes != nil {
		api.config.Audit.MaxFileBytes = *req.MaxFileBytes
	}
	if req.EncryptionEnabled != nil {
		api.config.Audit.Encryption.Enabled = *req.EncryptionEnabled
	}
	if req.LogPII != nil {
		api.config.PIIDetection.LogPII = *req.LogPII
	}
	if req.RedactPII != nil {
		api.config.PIIDetection.RedactPII = *req.RedactPII
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	// Check if hot reload is possible
	canHotReload := true
	requiresRestart := false

	// Encryption changes require restart
	if req.EncryptionEnabled != nil {
		canHotReload = false
		requiresRestart = true
	}

	if canHotReload && api.reloadFunc != nil {
		if err := api.reloadFunc(); err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to reload configuration", err)
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Audit configuration updated successfully",
		"requires_restart": requiresRestart,
	})
}

func (api *ConfigAPI) generateAuditKey(w http.ResponseWriter, r *http.Request) {
	// Generate a new encryption key using the keygen tool
	keyEnv := api.config.Audit.Encryption.KeyEnv
	if keyEnv == "" {
		keyEnv = "AUDIT_ENCRYPTION_KEY"
	}

	// Generate key (in production, this would call the keygen tool)
	// For now, return a message indicating manual key generation is needed
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Please use the audit-keygen tool to generate a new key",
		"key_env":          keyEnv,
		"command":          fmt.Sprintf("./audit-keygen -env %s", keyEnv),
		"requires_restart": true,
	})
}

// PII Configuration

type PIIConfigResponse struct {
	Enabled              bool   `json:"enabled"`
	Action               string `json:"action"`
	DetectPhoneNumber    bool   `json:"detect_phone_number"`
	DetectIDCard         bool   `json:"detect_id_card"`
	DetectBankCardNumber bool   `json:"detect_bank_card_number"`
	LogPII               bool   `json:"log_pii"`
	RedactPII            bool   `json:"redact_pii"`
}

type UpdatePIIConfigRequest struct {
	Enabled              *bool  `json:"enabled,omitempty"`
	Action               string `json:"action,omitempty"`
	DetectPhoneNumber    *bool  `json:"detect_phone_number,omitempty"`
	DetectIDCard         *bool  `json:"detect_id_card,omitempty"`
	DetectBankCardNumber *bool  `json:"detect_bank_card_number,omitempty"`
	LogPII               *bool  `json:"log_pii,omitempty"`
	RedactPII            *bool  `json:"redact_pii,omitempty"`
}

func (api *ConfigAPI) getPIIConfig(w http.ResponseWriter, r *http.Request) {
	response := PIIConfigResponse{
		Enabled:              api.config.PIIDetection.Enabled,
		Action:               api.config.PIIDetection.Action,
		DetectPhoneNumber:    api.config.PIIDetection.DetectPhoneNumber,
		DetectIDCard:         api.config.PIIDetection.DetectIDCard,
		DetectBankCardNumber: api.config.PIIDetection.DetectBankCardNumber,
		LogPII:               api.config.PIIDetection.LogPII,
		RedactPII:            api.config.PIIDetection.RedactPII,
	}

	writeJSON(w, http.StatusOK, response)
}

func (api *ConfigAPI) updatePIIConfig(w http.ResponseWriter, r *http.Request) {
	var req UpdatePIIConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	// Update fields
	if req.Enabled != nil {
		api.config.PIIDetection.Enabled = *req.Enabled
	}
	if req.Action != "" {
		api.config.PIIDetection.Action = req.Action
	}
	if req.DetectPhoneNumber != nil {
		api.config.PIIDetection.DetectPhoneNumber = *req.DetectPhoneNumber
	}
	if req.DetectIDCard != nil {
		api.config.PIIDetection.DetectIDCard = *req.DetectIDCard
	}
	if req.DetectBankCardNumber != nil {
		api.config.PIIDetection.DetectBankCardNumber = *req.DetectBankCardNumber
	}
	if req.LogPII != nil {
		api.config.PIIDetection.LogPII = *req.LogPII
	}
	if req.RedactPII != nil {
		api.config.PIIDetection.RedactPII = *req.RedactPII
	}
	if api.config.PIIDetection.Action == "" {
		api.config.PIIDetection.Action = "alert"
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	// Hot reload is supported for PII config
	if api.reloadFunc != nil {
		if err := api.reloadFunc(); err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to reload configuration", err)
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "PII configuration updated successfully",
		"requires_restart": false, // PII config supports hot reload
	})
}

// Content Safety Configuration

type ContentSafetyConfigResponse struct {
	Enabled        bool                   `json:"enabled"`
	Action         string                 `json:"action"`
	Categories     []string               `json:"categories"`
	Threshold      string                 `json:"threshold"`
	CustomKeywords CustomKeywordsResponse `json:"custom_keywords"`
	LogMatches     bool                   `json:"log_matches"`
}

type CustomKeywordsResponse struct {
	Enabled bool     `json:"enabled"`
	Paths   []string `json:"paths"`
}

type UpdateContentSafetyConfigRequest struct {
	Enabled    *bool    `json:"enabled,omitempty"`
	Action     string   `json:"action,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Threshold  string   `json:"threshold,omitempty"`
	LogMatches *bool    `json:"log_matches,omitempty"`
}

func (api *ConfigAPI) getContentSafetyConfig(w http.ResponseWriter, r *http.Request) {
	response := ContentSafetyConfigResponse{
		Enabled:    api.config.ContentSafety.Enabled,
		Action:     api.config.ContentSafety.Action,
		Categories: api.config.ContentSafety.Categories,
		Threshold:  api.config.ContentSafety.Threshold,
		CustomKeywords: CustomKeywordsResponse{
			Enabled: api.config.ContentSafety.CustomKeywords.Enabled,
			Paths:   api.config.ContentSafety.CustomKeywords.Paths,
		},
		LogMatches: api.config.ContentSafety.LogMatches,
	}

	writeJSON(w, http.StatusOK, response)
}

func (api *ConfigAPI) updateContentSafetyConfig(w http.ResponseWriter, r *http.Request) {
	var req UpdateContentSafetyConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	// Update fields
	if req.Enabled != nil {
		api.config.ContentSafety.Enabled = *req.Enabled
	}
	if req.Action != "" {
		api.config.ContentSafety.Action = req.Action
	}
	if len(req.Categories) > 0 {
		api.config.ContentSafety.Categories = req.Categories
	}
	if req.Threshold != "" {
		api.config.ContentSafety.Threshold = req.Threshold
	}
	if req.LogMatches != nil {
		api.config.ContentSafety.LogMatches = *req.LogMatches
	}
	if api.config.ContentSafety.Action == "" {
		api.config.ContentSafety.Action = "alert"
	}
	if api.config.ContentSafety.Enabled && len(api.config.ContentSafety.Categories) == 0 {
		api.config.ContentSafety.Categories = []string{"politics", "pornography", "violence", "advertising"}
	}

	// Save config
	if err := api.saveConfig(); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to save configuration", err)
		return
	}

	// Hot reload is supported for content safety config
	if api.reloadFunc != nil {
		if err := api.reloadFunc(); err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to reload configuration", err)
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":          "Content safety configuration updated successfully",
		"requires_restart": false, // Content safety config supports hot reload
	})
}

// Keywords Management

type KeywordFileResponse struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Category string `json:"category"`
	Size     int64  `json:"size_bytes"`
	ModTime  string `json:"modified_time"`
}

func (api *ConfigAPI) listKeywords(w http.ResponseWriter, r *http.Request) {
	// List keyword files from the keywords directory
	keywordsDir := "internal/audit/keywords"

	files := make([]KeywordFileResponse, 0)

	// Walk the keywords directory
	filepath.Walk(keywordsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Skip errors
		}

		if !info.IsDir() && strings.HasSuffix(info.Name(), ".txt") {
			// Extract category from filename (e.g., "politics.txt" -> "politics")
			category := strings.TrimSuffix(info.Name(), ".txt")

			files = append(files, KeywordFileResponse{
				Name:     info.Name(),
				Path:     path,
				Category: category,
				Size:     info.Size(),
				ModTime:  info.ModTime().Format("2006-01-02T15:04:05Z"),
			})
		}

		return nil
	})

	// Add custom keyword files from config
	for _, customPath := range api.config.ContentSafety.CustomKeywords.Paths {
		if info, err := os.Stat(customPath); err == nil && !info.IsDir() {
			files = append(files, KeywordFileResponse{
				Name:     filepath.Base(customPath),
				Path:     customPath,
				Category: "custom",
				Size:     info.Size(),
				ModTime:  info.ModTime().Format("2006-01-02T15:04:05Z"),
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"keywords": files,
		"total":    len(files),
	})
}

func (api *ConfigAPI) uploadKeyword(w http.ResponseWriter, r *http.Request) {
	// Handle file upload (multipart/form-data)
	// For MVP, we'll use a simpler JSON-based approach

	var req struct {
		Category string   `json:"category"`
		Keywords []string `json:"keywords"`
	}

	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	if req.Category == "" || len(req.Keywords) == 0 {
		writeError(w, http.StatusBadRequest, "Category and keywords are required", nil)
		return
	}

	// Save to custom keywords file
	filename := fmt.Sprintf("custom_%s.txt", req.Category)
	filepath := filepath.Join("internal/audit/keywords", filename)

	// Create file
	file, err := os.Create(filepath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to create keyword file", err)
		return
	}
	defer file.Close()

	// Write keywords
	for _, keyword := range req.Keywords {
		file.WriteString(keyword + "\n")
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"message":  "Keywords uploaded successfully",
		"filename": filename,
		"path":     filepath,
		"count":    len(req.Keywords),
	})
}

func (api *ConfigAPI) deleteKeyword(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "Keyword filename is required", nil)
		return
	}

	// Only allow deleting custom keyword files
	if !strings.HasPrefix(name, "custom_") {
		writeError(w, http.StatusBadRequest, "Can only delete custom keyword files", nil)
		return
	}

	filepath := filepath.Join("internal/audit/keywords", name)

	// Delete file
	if err := os.Remove(filepath); err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "Keyword file not found", nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "Failed to delete keyword file", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message":  "Keyword file deleted successfully",
		"filename": name,
	})
}

// Helper functions

// maskAPIKey masks an API key for secure display
func maskAPIKey(apiKey string) string {
	if apiKey == "" {
		return ""
	}

	// Show first 3 and last 4 characters
	if len(apiKey) <= 7 {
		return "****"
	}

	return apiKey[:3] + "****" + apiKey[len(apiKey)-4:]
}

// saveConfig saves the configuration to file
func (api *ConfigAPI) saveConfig() error {
	// Read existing config file to preserve formatting and comments
	data, err := os.ReadFile(api.configPath)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}

	// Parse existing config to preserve structure
	var existingConfig map[string]interface{}
	if err := json.Unmarshal(data, &existingConfig); err != nil {
		return fmt.Errorf("parse existing config: %w", err)
	}

	// Update with new values
	newData, err := json.MarshalIndent(api.config, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	// Backup existing config
	backupPath := api.configPath + ".backup"
	if err := os.Rename(api.configPath, backupPath); err != nil {
		return fmt.Errorf("backup config: %w", err)
	}

	// Write new config
	if err := os.WriteFile(api.configPath, newData, 0600); err != nil {
		// Restore backup on failure
		os.Rename(backupPath, api.configPath)
		return fmt.Errorf("write config: %w", err)
	}

	// Remove backup
	os.Remove(backupPath)

	return nil
}

// decodeJSON decodes JSON from request body
func decodeJSON(r *http.Request, v interface{}) error {
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}
