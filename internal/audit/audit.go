package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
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
	EventModeChange  = "mode_change"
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

	// 轻量化相关字段（全部 omitempty，旧 reader 可忽略）。
	Mode          string       `json:"mode,omitempty"`
	Reason        string       `json:"reason,omitempty"`
	Summary       *Summary     `json:"summary,omitempty"`
	Preview       *TextPreview `json:"preview,omitempty"`
	Truncated     bool         `json:"truncated,omitempty"`
	FullExpiresAt *time.Time   `json:"full_expires_at,omitempty"`

	IntentDetection *IntentDetection `json:"intent_detection,omitempty"`

	// PII 检测结果
	PIIHasDetected bool       `json:"has_pii,omitempty"`
	PIIMatches     []PIIMatch `json:"pii_matches,omitempty"`
	PIIAction      string     `json:"pii_action,omitempty"`

	// 内容安全检测结果
	ContentSafetyHasViolation bool                    `json:"has_content_safety,omitempty"`
	ContentSafetyCategories   []ContentSafetyCategory `json:"content_safety_categories,omitempty"`
	ContentSafetyAction       string                  `json:"content_safety_action,omitempty"`
}

type IntentDetection struct {
	LabelID    string  `json:"label_id,omitempty"`
	Label      string  `json:"label,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	Action     string  `json:"action,omitempty"`
}

type intentDetectionContextKey struct{}

type Recorder interface {
	Record(ctx context.Context, event Event)
	Close() error
}

type NoopRecorder struct{}

func (NoopRecorder) Record(context.Context, Event) {}

func (NoopRecorder) Close() error {
	return nil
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

func WithIntentDetection(ctx context.Context, detection IntentDetection) context.Context {
	return context.WithValue(ctx, intentDetectionContextKey{}, detection)
}

func IntentDetectionFromContext(ctx context.Context) (IntentDetection, bool) {
	value, ok := ctx.Value(intentDetectionContextKey{}).(IntentDetection)
	return value, ok
}

// rotateIfNeededLocked 按大小或时间滚动活跃文件，分片名内嵌 UTC 时间戳。
// 轮转失败时回退到继续写原文件，避免出现“已关闭但非 nil”的静默丢写状态。
func (r *JSONLRecorder) rotateIfNeededLocked(now time.Time, nextBytes int64) error {
	maxBytes := r.opts.fileMaxBytes()
	interval := r.opts.RotateInterval
	if interval <= 0 {
		interval = time.Hour
	}
	sizeExceeded := maxBytes > 0 && r.currentBytes > 0 && r.currentBytes+nextBytes > maxBytes
	timeExceeded := r.currentBytes > 0 && !r.openedAt.IsZero() && now.Sub(r.openedAt) >= interval
	if !sizeExceeded && !timeExceeded {
		return nil
	}
	rotatedBytes := r.currentBytes
	if err := r.file.Close(); err != nil {
		return err
	}
	shard := r.nextShardPath(now)
	if err := os.Rename(r.path, shard); err != nil {
		// 回滚：重新打开原文件继续写。
		file, openErr := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		r.file = file
		if openErr != nil {
			return fmt.Errorf("reopen active audit file: %w (rotate: %v)", openErr, err)
		}
		return err
	}
	file, err := os.OpenFile(r.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		r.file = nil
		return err
	}
	r.file = file
	r.currentBytes = 0
	r.openedAt = now
	r.shardBytes += rotatedBytes
	SetAuditStorageBytes(r.path, r.currentBytes+r.shardBytes)
	return nil
}

func (r *JSONLRecorder) nextShardPath(now time.Time) string {
	base := r.path + "." + now.UTC().Format(shardTimestampLayout)
	candidate := base
	// 同一秒内多次轮转时追加有界序号，避免覆盖已有分片。
	for i := 1; i < 100; i++ {
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
		candidate = base + "-" + strconv.Itoa(i)
	}
	return base + "-" + strconv.FormatInt(now.UnixNano(), 10)
}

// StreamAggregator 以栈上计数器的形式聚合 SSE 增量统计。
// 不缓存任何响应正文，生命周期与单个请求一致，天然有界。
type StreamAggregator struct {
	bytes      int
	chunks     int
	prompt     int
	completion int
	total      int
}

func NewStreamAggregator() *StreamAggregator {
	return &StreamAggregator{}
}

func (a *StreamAggregator) AddChunk(bytes int) {
	if a == nil {
		return
	}
	a.chunks++
	if bytes > 0 {
		a.bytes += bytes
	}
}

func (a *StreamAggregator) AddUsage(prompt, completion, total int) {
	if a == nil {
		return
	}
	if prompt > a.prompt {
		a.prompt = prompt
	}
	if completion > a.completion {
		a.completion = completion
	}
	if total > a.total {
		a.total = total
	}
}

func (a *StreamAggregator) Apply(event *Event) {
	if a == nil || event == nil {
		return
	}
	if event.Summary == nil {
		event.Summary = &Summary{}
	}
	event.Summary.Stream = true
	event.Summary.ChunkCount = a.chunks
	if a.bytes > 0 {
		event.Summary.ResponseBytes = a.bytes
	}
	if a.prompt > 0 {
		event.Summary.PromptTokens = a.prompt
	}
	if a.completion > 0 {
		event.Summary.CompletionTokens = a.completion
	}
	if a.total == 0 {
		a.total = a.prompt + a.completion
	}
	if a.total > 0 {
		event.Summary.TotalTokens = a.total
	}
}
