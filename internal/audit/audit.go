package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"open-ai-gateway/internal/requestctx"
)

const TraceIDHeader = "X-Agent-Trace-Id"

const (
	EventRequest     = "request"
	EventResponse    = "response"
	EventStreamChunk = "stream_chunk"
	EventStreamDone  = "stream_done"
	EventError       = "error"
)

type Event struct {
	Timestamp          time.Time       `json:"timestamp"`
	Event              string          `json:"event"`
	RequestID          string          `json:"request_id,omitempty"`
	TraceID            string          `json:"trace_id,omitempty"`
	Path               string          `json:"path,omitempty"`
	Client             string          `json:"client,omitempty"`
	ExternalModel      string          `json:"external_model,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	Provider           string          `json:"provider,omitempty"`
	UpstreamModel      string          `json:"upstream_model,omitempty"`
	Status             int             `json:"status,omitempty"`
	DurationMS         int64           `json:"duration_ms,omitempty"`
	Body               json.RawMessage `json:"body,omitempty"`
	BodyEncrypted      bool            `json:"body_encrypted,omitempty"` // 标记Body是否加密
	Error              string          `json:"error,omitempty"`

	// PII 检测结果
	PIIHasDetected bool       `json:"has_pii,omitempty"`
	PIIMatches     []PIIMatch `json:"pii_matches,omitempty"`
	PIIAction      string     `json:"pii_action,omitempty"`

	// 内容安全检测结果
	ContentSafetyHasViolation bool                    `json:"has_content_safety,omitempty"`
	ContentSafetyCategories   []ContentSafetyCategory `json:"content_safety_categories,omitempty"`
	ContentSafetyAction       string                  `json:"content_safety_action,omitempty"`
}

type Recorder interface {
	Record(ctx context.Context, event Event)
	Close() error
}

type NoopRecorder struct{}

func (NoopRecorder) Record(context.Context, Event) {}

func (NoopRecorder) Close() error {
	return nil
}

type JSONLRecorder struct {
	mu           sync.Mutex
	path         string
	file         *os.File
	currentBytes int64
	maxFileBytes int64
	logger       *slog.Logger
	now          func() time.Time
	encryptor    Encryptor // 加密器（可选）
}

type JSONLRecorderOptions struct {
	MaxFileBytes int64
}

func NewJSONLRecorder(path string) (*JSONLRecorder, error) {
	return NewJSONLRecorderWithOptions(path, JSONLRecorderOptions{}, nil)
}

func NewJSONLRecorderWithOptions(path string, options JSONLRecorderOptions, encryptor Encryptor) (*JSONLRecorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &JSONLRecorder{
		path:         path,
		file:         file,
		currentBytes: info.Size(),
		maxFileBytes: options.MaxFileBytes,
		logger:       slog.Default(),
		now:          time.Now,
		encryptor:    encryptor,
	}, nil
}

func (r *JSONLRecorder) Record(ctx context.Context, event Event) {
	if r == nil || r.file == nil {
		return
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = r.now().UTC()
	}

	// 加密Body字段（如果启用加密且Body非空）
	if r.encryptor != nil && len(event.Body) > 0 {
		encryptedBody, err := r.encryptor.Encrypt(event.Body)
		if err != nil {
			r.logger.Debug("failed to encrypt audit body", "error", err)
			// 加密失败，继续记录但标记未加密（降级处理）
			event.BodyEncrypted = false
		} else {
			// 用加密后的字符串替换Body
			event.Body = json.RawMessage(strconv.Quote(encryptedBody))
			event.BodyEncrypted = true
		}
	}

	payload, err := json.Marshal(event)
	if err != nil {
		r.logger.Debug("failed to marshal audit event", "error", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	line := append(payload, '\n')
	if err := r.rotateIfNeededLocked(int64(len(line))); err != nil {
		r.logger.Debug("failed to rotate audit file", "error", err)
	}
	n, err := r.file.Write(line)
	if err != nil {
		r.logger.Debug("failed to write audit event", "error", err)
		return
	}
	r.currentBytes += int64(n)
}

func (r *JSONLRecorder) rotateIfNeededLocked(nextBytes int64) error {
	if r.maxFileBytes <= 0 || r.currentBytes == 0 || r.currentBytes+nextBytes <= r.maxFileBytes {
		return nil
	}
	if err := r.file.Close(); err != nil {
		return err
	}
	rotatedPath := r.path + ".1"
	if err := os.Remove(rotatedPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(r.path, rotatedPath); err != nil {
		return err
	}
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	r.file = file
	r.currentBytes = 0
	return nil
}

func (r *JSONLRecorder) Close() error {
	if r == nil || r.file == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.file.Close()
	r.file = nil
	return err
}

func TraceIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if traceID := strings.TrimSpace(r.Header.Get(TraceIDHeader)); traceID != "" {
		return traceID
	}
	return requestctx.RequestID(r.Context())
}
