package audit

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func boolPointer(value bool) *bool { return &value }

func readAuditLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open audit file: %v", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	var lines []map[string]any
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("invalid audit line %q: %v", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan audit file: %v", err)
	}
	return lines
}

func newTestRecorder(t *testing.T, path string, options JSONLRecorderOptions) *JSONLRecorder {
	t.Helper()
	if options.CleanupOnStart == nil {
		options.CleanupOnStart = boolPointer(false)
	}
	rec, err := NewJSONLRecorderWithOptions(path, options, nil)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}
	return rec
}

func TestAuditModes(t *testing.T) {
	cases := []struct {
		mode        string
		wantFile    bool
		wantPreview bool
	}{
		{ModeOff, false, false},
		{ModeMetadata, true, false},
		{ModeSummary, true, false},
		{ModeFull, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
			rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: tc.mode})
			rec.Record(context.Background(), Event{
				Event:     EventRequest,
				RequestID: "req_mode",
				Body:      json.RawMessage(`{"model":"test-model","messages":[{"role":"user","content":"hello prompt"}]}`),
			})
			if err := rec.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if !tc.wantFile {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("off mode created file: %v", err)
				}
				return
			}
			lines := readAuditLines(t, path)
			if len(lines) != 1 {
				t.Fatalf("lines = %d", len(lines))
			}
			line := lines[0]
			if line["mode"] != tc.mode {
				t.Fatalf("mode = %v", line["mode"])
			}
			if _, ok := line["body"]; ok {
				t.Fatalf("body must not be persisted: %#v", line["body"])
			}
			_, hasPreview := line["preview"]
			if hasPreview != tc.wantPreview {
				t.Fatalf("preview present = %t, want %t", hasPreview, tc.wantPreview)
			}
			if tc.mode == ModeMetadata {
				if _, ok := line["summary"]; ok {
					t.Fatal("metadata mode should not include summary")
				}
			}
		})
	}
}

func TestDefaultModeHasNoRawText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec, err := NewJSONLRecorder(path)
	if err != nil {
		t.Fatalf("NewJSONLRecorder: %v", err)
	}
	rec.Record(context.Background(), Event{
		Event: EventRequest,
		Body:  json.RawMessage(`{"messages":[{"role":"user","content":"TOP SECRET PROMPT"}]}`),
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.Contains(string(raw), "TOP SECRET PROMPT") {
		t.Fatalf("default mode persisted raw text: %s", raw)
	}
}

func TestPrefixRedactsBeforeTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:           ModeFull,
		ContentPolicy:  ContentPolicyPrefix,
		PrefixMaxBytes: 256,
		Detector:       NewRegexDetector(),
	})
	text := strings.Repeat("a", 250) + "13812345678"
	body, _ := json.Marshal(map[string]any{"messages": []map[string]any{{"role": "user", "content": text}}})
	rec.Record(context.Background(), Event{Event: EventRequest, Body: body})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lines := readAuditLines(t, path)
	preview, _ := lines[0]["preview"].(map[string]any)
	got, _ := preview["text"].(string)
	if strings.Contains(got, "138") {
		t.Fatalf("preview leaked partial PII: %q", got)
	}
}

func TestPrefixTruncatesUTF8Safely(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:           ModeFull,
		ContentPolicy:  ContentPolicyPrefix,
		PrefixMaxBytes: 256,
	})
	text := strings.Repeat("敏感数据", 200)
	body, _ := json.Marshal(map[string]any{"messages": []map[string]any{{"role": "user", "content": text}}})
	rec.Record(context.Background(), Event{Event: EventRequest, Body: body})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lines := readAuditLines(t, path)
	preview, _ := lines[0]["preview"].(map[string]any)
	got, _ := preview["text"].(string)
	if len(got) > 256 {
		t.Fatalf("preview length = %d", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatalf("preview is not valid UTF-8: %q", got)
	}
	if truncated, _ := preview["truncated"].(bool); !truncated {
		t.Fatal("preview should be marked truncated")
	}
}

func TestEventSizeCapKeepsValidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeSummary, MaxEventBytes: 4096})
	rec.Record(context.Background(), Event{
		Event:     EventRequest,
		RequestID: strings.Repeat("r", 10000),
		Path:      strings.Repeat("p", 10000),
		Client:    strings.Repeat("c", 10000),
		Error:     strings.Repeat("e", 10000),
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	if !scanner.Scan() {
		t.Fatal("missing line")
	}
	line := scanner.Bytes()
	if len(line) > 4096 {
		t.Fatalf("line length = %d, want <= 4096", len(line))
	}
	var decoded Event
	if err := json.Unmarshal(line, &decoded); err != nil {
		t.Fatalf("capped line is not valid JSON: %v", err)
	}
}

func TestCleanupExpiredByClock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.jsonl")
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	writeShard := func(name string, size int) string {
		shard := filepath.Join(dir, name)
		if err := os.WriteFile(shard, make([]byte, size), 0o600); err != nil {
			t.Fatalf("write shard: %v", err)
		}
		return shard
	}
	expired := writeShard("agent.jsonl.20261210-120000", 64)
	fresh := writeShard("agent.jsonl.20261213-110000", 64)
	other := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(other, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write other: %v", err)
	}
	rec := newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:           ModeSummary,
		RetentionTTL:   48 * time.Hour,
		MaxTotalBytes:  100 << 20,
		CleanupOnStart: boolPointer(true),
		Now:            func() time.Time { return now },
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired shard not removed: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh shard removed: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("non-audit file removed: %v", err)
	}
}

func TestCleanupByCapacity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.jsonl")
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var shards []string
	for i := 0; i < 4; i++ {
		name := "agent.jsonl.20261213-0" + string(rune('0'+i)) + "0000"
		shard := filepath.Join(dir, name)
		if err := os.WriteFile(shard, make([]byte, 100), 0o600); err != nil {
			t.Fatalf("write shard: %v", err)
		}
		shards = append(shards, shard)
	}
	rec := newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:           ModeSummary,
		RetentionTTL:   48 * time.Hour,
		MaxTotalBytes:  200,
		CleanupOnStart: boolPointer(true),
		Now:            func() time.Time { return now },
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	remaining := 0
	for _, shard := range shards {
		if _, err := os.Stat(shard); err == nil {
			remaining++
		}
	}
	if remaining > 2 {
		t.Fatalf("remaining shards = %d, want <= 2", remaining)
	}
	if _, err := os.Stat(shards[0]); !os.IsNotExist(err) {
		t.Fatalf("oldest shard should be removed first: %v", err)
	}
}

func TestQueueOverflowDropsWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeSummary, QueueCapacity: 1})
	// 阻塞消费者，制造确定的队列溢出。
	rec.mu.Lock()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 20; i++ {
			rec.Record(context.Background(), Event{Event: EventRequest, RequestID: "req"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		rec.mu.Unlock()
		t.Fatal("Record blocked on full queue")
	}
	rec.mu.Unlock()
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if rec.Dropped() == 0 {
		t.Fatal("expected dropped events on queue overflow")
	}
}

func TestConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeSummary, QueueCapacity: 2048})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				rec.Record(context.Background(), Event{Event: EventRequest, RequestID: "req"})
			}
		}()
	}
	wg.Wait()
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lines := readAuditLines(t, path)
	if len(lines) != 400 {
		t.Fatalf("lines = %d, want 400", len(lines))
	}
}

func TestNoCredentialsInAuditOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeFull, ContentPolicy: ContentPolicyPrefix, PrefixMaxBytes: 1024})
	body := json.RawMessage(`{"messages":[{"role":"user","content":"Authorization: Bearer super-secret-token sk-abcdefghijklmnop cookie=sessionvalue password=hunter2"}]}`)
	rec.Record(context.Background(), Event{Event: EventRequest, Body: body})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	for _, secret := range []string{"super-secret-token", "sk-abcdefghijklmnop", "sessionvalue", "hunter2"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("audit output leaked %q: %s", secret, raw)
		}
	}
}

func TestPIIValueNotPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeFull, Detector: NewRegexDetector()})
	rec.Record(context.Background(), Event{
		Event: EventRequest,
		Body:  json.RawMessage(`{"messages":[{"role":"user","content":"call 13812345678"}]}`),
	})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lines := readAuditLines(t, path)
	matches, _ := lines[0]["pii_matches"].([]any)
	if len(matches) == 0 {
		t.Fatalf("pii_matches = %#v", lines[0]["pii_matches"])
	}
	for _, match := range matches {
		entry, _ := match.(map[string]any)
		if _, ok := entry["value"]; ok {
			t.Fatalf("PII plaintext value persisted: %#v", entry)
		}
	}
}

func TestWriteFailureDegradesGracefully(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "agent.jsonl")
	rec := newTestRecorder(t, path, JSONLRecorderOptions{Mode: ModeSummary})
	// 模拟底层文件写入失败：关闭文件句柄但保留记录器运行。
	rec.mu.Lock()
	if err := rec.file.Close(); err != nil {
		rec.mu.Unlock()
		t.Fatalf("close file: %v", err)
	}
	rec.mu.Unlock()

	rec.Record(context.Background(), Event{Event: EventRequest, RequestID: "req-fail"})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFullModeExpiresToSummary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.jsonl")
	start := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	now := start
	rec := newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:        ModeFull,
		FullModeTTL: time.Hour,
		Now:         func() time.Time { return now },
	})
	rec.Record(context.Background(), Event{Event: EventRequest, Body: json.RawMessage(`{"messages":[{"role":"user","content":"hello"}]}`)})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	now = start.Add(2 * time.Hour)
	rec = newTestRecorder(t, path, JSONLRecorderOptions{
		Mode:        ModeFull,
		FullModeTTL: time.Hour,
		Now:         func() time.Time { return now },
	})
	rec.Record(context.Background(), Event{Event: EventRequest, Body: json.RawMessage(`{"messages":[{"role":"user","content":"hello"}]}`)})
	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	lines := readAuditLines(t, path)
	sawModeChange := false
	for _, line := range lines {
		if line["event"] == EventModeChange {
			sawModeChange = true
			if line["reason"] != "full_mode_expired" {
				t.Fatalf("mode_change reason = %#v", line["reason"])
			}
		}
	}
	if !sawModeChange {
		t.Fatalf("missing mode_change event: %#v", lines)
	}
	last := lines[len(lines)-1]
	if last["mode"] != ModeSummary {
		t.Fatalf("last mode = %#v", last["mode"])
	}
}
