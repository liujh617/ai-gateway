package audit_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/requestctx"
)

func TestJSONLRecorderWritesEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec, err := audit.NewJSONLRecorder(path)
	if err != nil {
		t.Fatalf("NewJSONLRecorder: %v", err)
	}
	defer rec.Close()

	body := json.RawMessage(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`)
	rec.Record(context.Background(), audit.Event{
		Timestamp:     time.Date(2026, 7, 11, 1, 2, 3, 4, time.UTC),
		Event:         audit.EventRequest,
		RequestID:     "req_1",
		TraceID:       "trace_1",
		Path:          "/v1/chat/completions",
		Client:        "alpha",
		ExternalModel: "test-model",
		Provider:      "fake-provider",
		UpstreamModel: "upstream-test-model",
		Body:          body,
	})

	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open audit file: %v", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		t.Fatal("missing audit line")
	}
	var got map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &got); err != nil {
		t.Fatalf("decode audit line: %v", err)
	}
	if got["event"] != "request" || got["request_id"] != "req_1" || got["trace_id"] != "trace_1" {
		t.Fatalf("audit event = %#v", got)
	}
	// 新契约：默认 summary 模式不落原始 Body，只落结构化摘要。
	if _, ok := got["body"]; ok {
		t.Fatalf("default audit mode must not persist raw body: %#v", got["body"])
	}
	if got["mode"] != "summary" {
		t.Fatalf("mode = %#v, want summary", got["mode"])
	}
	summary, ok := got["summary"].(map[string]any)
	if !ok {
		t.Fatalf("summary = %#v", got["summary"])
	}
	if summary["message_count"] != float64(1) || summary["model"] != "test-model" {
		t.Fatalf("summary = %#v", summary)
	}
	if scanner.Scan() {
		t.Fatalf("unexpected second audit line: %s", scanner.Text())
	}
}

// NoopRecorder 本身不接触文件系统；用 off 模式验证“off 不建文件”的契约。
func TestNoopRecorderDoesNotCreateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeOff}, nil)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}
	rec.Record(context.Background(), audit.Event{Event: audit.EventRequest, Body: json.RawMessage(`{"ok":true}`)})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stat = %v, want not exist", err)
	}
	var noop audit.NoopRecorder
	noop.Record(context.Background(), audit.Event{Event: audit.EventRequest})
	if err := noop.Close(); err != nil {
		t.Fatalf("noop Close: %v", err)
	}
}

// Close 之后再 Record 必须是安全 no-op。
func TestJSONLRecorderRecordAfterCloseDoesNotPanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	rec, err := audit.NewJSONLRecorder(path)
	if err != nil {
		t.Fatalf("NewJSONLRecorder: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	rec.Record(context.Background(), audit.Event{Event: audit.EventRequest, Body: json.RawMessage(`{"ok":true}`)})

	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat after close: %v", err)
	}
	if after.Size() != before.Size() {
		t.Fatalf("closed recorder wrote %d bytes", after.Size()-before.Size())
	}
}

func TestJSONLRecorderRotatesWhenMaxFileBytesExceeded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{MaxFileBytes: 180}, nil)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}
	defer rec.Close()

	rec.Record(context.Background(), audit.Event{
		Timestamp: time.Date(2026, 7, 11, 1, 2, 3, 0, time.UTC),
		Event:     audit.EventRequest,
		RequestID: "req_1",
		Body:      json.RawMessage(`{"message":"first event should rotate out"}`),
	})
	rec.Record(context.Background(), audit.Event{
		Timestamp: time.Date(2026, 7, 11, 1, 2, 4, 0, time.UTC),
		Event:     audit.EventResponse,
		RequestID: "req_2",
		Body:      json.RawMessage(`{"message":"second event should stay current"}`),
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read current audit file: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read audit dir: %v", err)
	}
	var rotated []byte
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == filepath.Base(path) {
			continue
		}
		rotated, err = os.ReadFile(filepath.Join(filepath.Dir(path), entry.Name()))
		if err != nil {
			t.Fatalf("read rotated audit file: %v", err)
		}
	}
	if len(rotated) == 0 {
		t.Fatal("missing rotated shard")
	}
	if !strings.Contains(string(rotated), `"request_id":"req_1"`) {
		t.Fatalf("rotated file = %s", rotated)
	}
	if !strings.Contains(string(current), `"request_id":"req_2"`) {
		t.Fatalf("current file = %s", current)
	}
}

func TestTraceIDFromRequest(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req = req.WithContext(requestctx.WithRequestID(req.Context(), "req_fallback"))
	if got := audit.TraceIDFromRequest(req); got != "req_fallback" {
		t.Fatalf("trace id fallback = %q", got)
	}
	req.Header.Set(audit.TraceIDHeader, " agent-session-1 ")
	if got := audit.TraceIDFromRequest(req); got != "agent-session-1" {
		t.Fatalf("trace id header = %q", got)
	}
}
