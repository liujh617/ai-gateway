package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"open-ai-gateway/internal/audit"
)

func writeAuditEvents(t *testing.T, path string, events ...audit.Event) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, event := range events {
		if err := encoder.Encode(event); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
}

func TestLogReaderParsesNewEventsAndHidesRawBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent-trace.jsonl")
	writeAuditEvents(t, path, audit.Event{
		Timestamp:     time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
		Event:         audit.EventRequest,
		RequestID:     "req-1",
		ExternalModel: "test-model",
		Mode:          audit.ModeSummary,
		Summary:       &audit.Summary{MessageCount: 2, Model: "test-model"},
	})
	reader, err := NewLogReader(path, nil, false)
	if err != nil {
		t.Fatalf("NewLogReader: %v", err)
	}
	logs, total, err := reader.ListLogs(context.Background(), &AuditLogFilter{Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("ListLogs: %v", err)
	}
	if total != 1 || len(logs) != 1 {
		t.Fatalf("logs = %d, total = %d", len(logs), total)
	}
	if logs[0].Body != "" {
		t.Fatalf("dashboard must not return raw body: %q", logs[0].Body)
	}
	if logs[0].Mode != audit.ModeSummary || logs[0].Summary == nil || logs[0].Summary.MessageCount != 2 {
		t.Fatalf("parsed event = %#v", logs[0])
	}
}

func TestLogReaderReadsMultipleShards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-trace.jsonl")
	writeAuditEvents(t, filepath.Join(dir, "agent-trace.jsonl.20261213-100000"), audit.Event{Event: audit.EventResponse, RequestID: "old"})
	writeAuditEvents(t, filepath.Join(dir, "agent-trace.jsonl.20261213-110000"), audit.Event{Event: audit.EventResponse, RequestID: "mid"})
	writeAuditEvents(t, path, audit.Event{Event: audit.EventStreamDone, RequestID: "new"})

	reader, err := NewLogReader(path, nil, false)
	if err != nil {
		t.Fatalf("NewLogReader: %v", err)
	}
	logs, total, err := reader.ListLogs(context.Background(), &AuditLogFilter{Page: 1, Size: 2})
	if err != nil {
		t.Fatalf("ListLogs: %v", err)
	}
	if total != 3 || len(logs) != 2 {
		t.Fatalf("total = %d, len = %d", total, len(logs))
	}
	// 最新记录在前。
	if logs[0].RequestID != "new" {
		t.Fatalf("first log = %#v", logs[0])
	}

	second, _, err := reader.ListLogs(context.Background(), &AuditLogFilter{Page: 2, Size: 2})
	if err != nil {
		t.Fatalf("ListLogs page 2: %v", err)
	}
	if len(second) != 1 || second[0].RequestID != "old" {
		t.Fatalf("second page = %#v", second)
	}
}

func TestDashboardAuditRoutesRequireAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent-trace.jsonl")
	writeAuditEvents(t, path, audit.Event{Event: audit.EventResponse, RequestID: "req"})

	api, err := NewAPI(&Config{AuditPath: path, AuthTokens: []string{"secret-token"}, RequireAuth: true})
	if err != nil {
		t.Fatalf("NewAPI: %v", err)
	}
	router := api.Router()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit/logs", nil)
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, body = %s", rr.Code, rr.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/audit/logs", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, body = %s", rr.Code, rr.Body.String())
	}
}

func TestPIIViolationsDoNotReturnSamples(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent-trace.jsonl")
	writeAuditEvents(t, path, audit.Event{
		Event:          audit.EventRequest,
		RequestID:      "req-pii",
		PIIHasDetected: true,
		PIIMatches:     []audit.PIIMatch{{Type: audit.PIIPhoneNumber, Name: "phone"}},
		PIIAction:      "alert",
		Body:           json.RawMessage(`{"messages":[{"role":"user","content":"13812345678"}]}`),
	})
	reader, err := NewLogReader(path, nil, false)
	if err != nil {
		t.Fatalf("NewLogReader: %v", err)
	}
	stats := NewStatsCollector(reader)
	violations, total, err := stats.GetPIIViolations(context.Background(), &PIIViolationFilter{Page: 1, Size: 10})
	if err != nil {
		t.Fatalf("GetPIIViolations: %v", err)
	}
	if total != 1 || len(violations) != 1 {
		t.Fatalf("violations = %d, total = %d", len(violations), total)
	}
	if violations[0].Sample != "" {
		t.Fatalf("PII sample leaked: %q", violations[0].Sample)
	}
	if strings.Contains(violations[0].Type, "phone") == false {
		t.Fatalf("PII type = %q", violations[0].Type)
	}
}
