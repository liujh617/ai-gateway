package config_test

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"open-ai-gateway/internal/config"
)

func TestValidateRejectsPlaceholderGatewayKeyOnNonLoopbackBind(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8080", ":8080", "[::]:8080", "192.0.2.10:8080"} {
		t.Run(addr, func(t *testing.T) {
			cfg := config.Default()
			cfg.Addr = addr
			err := cfg.Validate()
			if err == nil {
				t.Fatal("expected placeholder gateway key rejection")
			}
			if !strings.Contains(err.Error(), "placeholder") {
				t.Fatalf("error = %v, want placeholder rejection", err)
			}
			if strings.Contains(err.Error(), "test-gateway-key") {
				t.Fatalf("error must not leak the gateway key: %v", err)
			}
		})
	}
}

func TestValidateRejectsPlaceholderGatewayClientKeyOnNonLoopbackBind(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "0.0.0.0:8080"
	cfg.APIClients = []config.GatewayClientConfig{
		{Name: "default", APIKey: "local-dev-gateway-key"},
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("error = %v, want placeholder rejection", err)
	}
}

func TestValidateAcceptsStrongGatewayKeyOnNonLoopbackBind(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "0.0.0.0:8080"
	cfg.APIKey = "strong-randomized-production-key-0123456789"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateKeepsLoopbackExamplesUsable(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		t.Run(addr, func(t *testing.T) {
			cfg := config.Default()
			cfg.Addr = addr
			if err := cfg.Validate(); err != nil {
				t.Fatalf("loopback validation failed: %v", err)
			}
		})
	}
}

func TestProductionExampleRequiresInjectedGatewayKey(t *testing.T) {
	t.Setenv("GATEWAY_API_KEY", "")
	t.Setenv("GATEWAY_REASONING_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	path := filepath.Join("..", "..", "config.production.example.json")
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("error = %v, want placeholder rejection without injected gateway key", err)
	}
}

func TestProductionExampleLoadsWithInjectedKeys(t *testing.T) {
	t.Setenv("GATEWAY_API_KEY", "production-example-gateway-key-0123456789")
	t.Setenv("DEEPSEEK_API_KEY", "production-example-upstream-key")
	t.Setenv("GATEWAY_REASONING_KEY", base64.RawURLEncoding.EncodeToString(make([]byte, 32)))
	path := filepath.Join("..", "..", "config.production.example.json")
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Addr != "0.0.0.0:8080" || cfg.APIKey != "production-example-gateway-key-0123456789" {
		t.Fatalf("unexpected production config: addr=%q api_key_set=%v", cfg.Addr, cfg.APIKey != "")
	}
	if cfg.Audit.Path != "/data/audit/agent-trace.jsonl" || cfg.Audit.MaxFileBytes != 10485760 {
		t.Fatalf("unexpected audit config: %#v", cfg.Audit)
	}
}
