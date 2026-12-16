package config_test

import (
	"strings"
	"testing"

	"open-ai-gateway/internal/config"
)

func TestLoadIntentDetectionDefaults(t *testing.T) {
	path := writeConfig(t, `{
		"providers":{"fake":{"type":"fake"}},
		"models":{"test-model":{"provider":"fake"}}
	}`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IntentDetection.Enabled {
		t.Fatal("intent detection should be disabled by default")
	}
	if cfg.IntentDetection.Mode != "audit" || cfg.IntentDetection.Provider != "sidecar" {
		t.Fatalf("intent detection defaults = %#v", cfg.IntentDetection)
	}
	if cfg.IntentDetection.TimeoutMS != 300 || !cfg.IntentDetection.FailOpen || cfg.IntentDetection.UnknownAction != "review" {
		t.Fatalf("intent detection defaults = %#v", cfg.IntentDetection)
	}
}

func TestValidateIntentDetectionRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.IntentDetectionConfig
		want string
	}{
		{name: "invalid mode", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "x", Provider: "sidecar", Endpoint: "http://127.0.0.1:8091/classify", TimeoutMS: 300, UnknownAction: "review"}, want: "intent_detection.mode"},
		{name: "invalid provider", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "audit", Provider: "custom", Endpoint: "http://127.0.0.1:8091/classify", TimeoutMS: 300, UnknownAction: "review"}, want: "intent_detection.provider"},
		{name: "empty endpoint", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "audit", Provider: "sidecar", Endpoint: " ", TimeoutMS: 300, UnknownAction: "review"}, want: "intent_detection.endpoint"},
		{name: "negative timeout", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "audit", Provider: "sidecar", Endpoint: "http://127.0.0.1:8091/classify", TimeoutMS: -1, UnknownAction: "review"}, want: "intent_detection.timeout_ms"},
		{name: "invalid unknown action", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "audit", Provider: "sidecar", Endpoint: "http://127.0.0.1:8091/classify", TimeoutMS: 300, UnknownAction: "deny"}, want: "intent_detection.unknown_action"},
		{name: "invalid blocked label", cfg: config.IntentDetectionConfig{Enabled: true, Mode: "audit", Provider: "sidecar", Endpoint: "http://127.0.0.1:8091/classify", TimeoutMS: 300, UnknownAction: "review", BlockedLabels: []string{"not_a_label"}}, want: "intent_detection.blocked_labels"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestCheckReportSummarizesIntentDetection(t *testing.T) {
	cfg := config.Default()
	cfg.IntentDetection = config.IntentDetectionConfig{
		Enabled:       true,
		Mode:          "enforce",
		Provider:      "sidecar",
		Endpoint:      "http://127.0.0.1:8091/classify",
		TimeoutMS:     500,
		FailOpen:      false,
		UnknownAction: "block",
		BlockedLabels: []string{"prompt_injection", "policy_bypass"},
	}
	report := cfg.CheckReport()
	if !report.IntentDetectionEnabled || report.IntentDetectionMode != "enforce" || report.IntentDetectionProvider != "sidecar" {
		t.Fatalf("summary = %#v", report)
	}
	if report.IntentDetectionFailOpen || report.IntentDetectionUnknownAction != "block" || report.IntentDetectionBlockedLabels != 2 {
		t.Fatalf("summary = %#v", report)
	}
}
