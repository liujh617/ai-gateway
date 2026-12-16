package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveHealthcheckURL(t *testing.T) {
	tests := []struct {
		name    string
		rawURL  string
		addrEnv string
		want    string
	}{
		{name: "default", want: "http://127.0.0.1:8080/healthz"},
		{name: "explicit addr", addrEnv: "127.0.0.1:18080", want: "http://127.0.0.1:18080/healthz"},
		{name: "wildcard ipv4", addrEnv: "0.0.0.0:8080", want: "http://127.0.0.1:8080/healthz"},
		{name: "wildcard ipv6", addrEnv: "[::]:8080", want: "http://127.0.0.1:8080/healthz"},
		{name: "loopback ipv6", addrEnv: "[::1]:8080", want: "http://[::1]:8080/healthz"},
		{name: "explicit url overrides addr", rawURL: "http://example.test/custom", addrEnv: "0.0.0.0:8080", want: "http://example.test/custom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveHealthcheckURL(tt.rawURL, tt.addrEnv)
			if err != nil {
				t.Fatalf("resolveHealthcheckURL: %v", err)
			}
			if got != tt.want {
				t.Fatalf("resolved URL = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveHealthcheckURLRejectsInvalidInput(t *testing.T) {
	for name, resolve := range map[string]func() (string, error){
		"invalid explicit url": func() (string, error) { return resolveHealthcheckURL("ftp://example.test/healthz", "") },
		"missing host":         func() (string, error) { return resolveHealthcheckURL("http:///healthz", "") },
		"invalid addr":         func() (string, error) { return resolveHealthcheckURL("", "not-an-address") },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := resolve(); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestRunHealthcheckCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	if err := runHealthcheckCommand(server.URL+"/healthz", ""); err != nil {
		t.Fatalf("healthcheck should succeed: %v", err)
	}
	if shouldHealthcheck([]string{"gateway", "healthcheck"}) != true {
		t.Fatal("healthcheck subcommand not detected")
	}
	if shouldHealthcheck([]string{"gateway"}) {
		t.Fatal("missing subcommand should not enable healthcheck")
	}
}

func TestRunHealthcheckCommandReportsUnhealthyStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	err := runHealthcheckCommand(server.URL+"/healthz", "")
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("error = %v, want status 503 error", err)
	}
}
