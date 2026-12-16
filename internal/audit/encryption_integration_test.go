package audit_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"open-ai-gateway/internal/audit"
)

func readFirstAuditLine(t *testing.T, path string) map[string]any {
	t.Helper()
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
	return got
}

func TestJSONLRecorderEncryptsPreviewWhenEncryptorProvided(t *testing.T) {
	key := "test-encryption-key-32-bytes!!!!"
	encryptor, err := audit.NewAES256GCMEncryptor(key)
	if err != nil {
		t.Fatalf("NewAES256GCMEncryptor: %v", err)
	}

	path := filepath.Join(t.TempDir(), "audit", "encrypted.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeFull}, encryptor)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}

	sensitiveBody := json.RawMessage(`{"messages":[{"role":"user","content":"secret data"}],"model":"gpt-4"}`)
	rec.Record(context.Background(), audit.Event{
		Timestamp: time.Date(2026, 8, 3, 21, 20, 0, 0, time.UTC),
		Event:     audit.EventRequest,
		RequestID: "req_encrypted",
		Client:    "finance-team",
		Body:      sensitiveBody,
	})

	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := readFirstAuditLine(t, path)
	if got["event"] != "request" || got["request_id"] != "req_encrypted" {
		t.Fatalf("audit event = %#v", got)
	}
	// body 不再落盘；敏感文本进入 preview 并被加密。
	if _, ok := got["body"]; ok {
		t.Fatalf("body must not be persisted: %#v", got["body"])
	}
	preview, ok := got["preview"].(map[string]any)
	if !ok {
		t.Fatalf("preview = %#v", got["preview"])
	}
	if encrypted, _ := preview["encrypted"].(bool); !encrypted {
		t.Fatal("preview.encrypted should be true")
	}
	bodyStr, ok := preview["text"].(string)
	if !ok || bodyStr == "" {
		t.Fatalf("encrypted preview text = %#v", preview["text"])
	}
	if strings.Contains(bodyStr, "secret data") {
		t.Fatal("encrypted preview leaked plaintext")
	}
	decrypted, err := encryptor.Decrypt(bodyStr)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !strings.Contains(string(decrypted), "secret data") {
		t.Fatalf("decrypted preview = %q", decrypted)
	}
}

func TestJSONLRecorderDoesNotEncryptWhenNoEncryptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "plain.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeFull}, nil)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}

	body := json.RawMessage(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`)
	rec.Record(context.Background(), audit.Event{
		Timestamp: time.Date(2026, 8, 3, 21, 20, 0, 0, time.UTC),
		Event:     audit.EventRequest,
		RequestID: "req_plain",
		Body:      body,
	})

	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := readFirstAuditLine(t, path)
	if _, ok := got["body"]; ok {
		t.Fatalf("body must not be persisted: %#v", got["body"])
	}
	preview, ok := got["preview"].(map[string]any)
	if !ok {
		t.Fatalf("preview = %#v", got["preview"])
	}
	if _, encrypted := preview["encrypted"]; encrypted {
		t.Fatal("preview should not be marked encrypted without encryptor")
	}
	text, _ := preview["text"].(string)
	if !strings.Contains(text, "hello") {
		t.Fatalf("preview text = %q", text)
	}
}

type failingEncryptor struct{}

func (failingEncryptor) Encrypt([]byte) (string, error) {
	return "", errors.New("encryption backend unavailable")
}

func (failingEncryptor) Decrypt(string) ([]byte, error) {
	return nil, errors.New("not implemented")
}

// 加密失败必须丢弃事件并计数，绝不能降级写明文。
func TestJSONLRecorderDropsEventOnEncryptionFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "fallback.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeFull}, failingEncryptor{})
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}

	rec.Record(context.Background(), audit.Event{
		Event:     audit.EventRequest,
		RequestID: "req_fallback",
		Body:      json.RawMessage(`{"messages":[{"role":"user","content":"should not leak"}]}`),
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
	if scanner.Scan() {
		t.Fatalf("encryption failure must not persist plaintext: %s", scanner.Text())
	}
}

func TestJSONLRecorderEncryptsLargePreview(t *testing.T) {
	key := "test-encryption-key-32-bytes!!!!"
	encryptor, err := audit.NewAES256GCMEncryptor(key)
	if err != nil {
		t.Fatalf("NewAES256GCMEncryptor: %v", err)
	}

	path := filepath.Join(t.TempDir(), "audit", "large.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeFull}, encryptor)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}

	largeBody := make([]byte, 10*1024)
	for i := range largeBody {
		largeBody[i] = 'a' + byte(i%26)
	}
	bodyJSON := json.RawMessage(`{"messages":[{"role":"user","content":"` + string(largeBody) + `"}]}`)

	rec.Record(context.Background(), audit.Event{
		Event:     audit.EventRequest,
		RequestID: "req_large",
		Body:      bodyJSON,
	})

	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := readFirstAuditLine(t, path)
	preview, ok := got["preview"].(map[string]any)
	if !ok {
		t.Fatalf("preview = %#v", got["preview"])
	}
	if encrypted, _ := preview["encrypted"].(bool); !encrypted {
		t.Fatal("large preview should be encrypted")
	}
	bodyStr, ok := preview["text"].(string)
	if !ok {
		t.Fatalf("preview text = %#v", preview["text"])
	}
	decrypted, err := encryptor.Decrypt(bodyStr)
	if err != nil {
		t.Fatalf("Decrypt large preview: %v", err)
	}
	if len(decrypted) == 0 || len(decrypted) > audit.FullPreviewMaxBytes {
		t.Fatalf("decrypted preview length = %d", len(decrypted))
	}
}

func TestJSONLRecorderEncryptsEmptyBody(t *testing.T) {
	key := "test-encryption-key-32-bytes!!!!"
	encryptor, err := audit.NewAES256GCMEncryptor(key)
	if err != nil {
		t.Fatalf("NewAES256GCMEncryptor: %v", err)
	}

	path := filepath.Join(t.TempDir(), "audit", "empty.jsonl")
	rec, err := audit.NewJSONLRecorderWithOptions(path, audit.JSONLRecorderOptions{Mode: audit.ModeFull}, encryptor)
	if err != nil {
		t.Fatalf("NewJSONLRecorderWithOptions: %v", err)
	}

	rec.Record(context.Background(), audit.Event{
		Event:     audit.EventError,
		RequestID: "req_empty",
		Error:     "test error",
	})

	if err := rec.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := readFirstAuditLine(t, path)
	if _, ok := got["preview"]; ok {
		t.Fatal("empty body should not have preview")
	}
}
