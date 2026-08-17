package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// LogReader reads and parses JSONL audit logs
type LogReader struct {
	auditPath     string
	encryptionKey []byte
	decrypt       bool
}

// AuditLog represents a single audit log entry
type AuditLog struct {
	ID            string                 `json:"id"`
	Event         string                 `json:"event"`
	Timestamp     time.Time              `json:"timestamp"`
	RequestID     string                 `json:"request_id"`
	TraceID       string                 `json:"trace_id"`
	Method        string                 `json:"method"`
	Path          string                 `json:"path"`
	Provider      string                 `json:"provider"`
	Model         string                 `json:"model"`
	StatusCode    int                    `json:"status_code"`
	LatencyMs     int64                  `json:"duration_ms"`
	Tokens        *TokenUsage            `json:"tokens,omitempty"`
	PIIDetected   bool                   `json:"has_pii"`
	PIITypes      []string               `json:"pii_types,omitempty"`
	PIIAction     string                 `json:"pii_action,omitempty"`
	Body          string                 `json:"body,omitempty"` // 截断的请求体摘要
	ContentSafety bool                   `json:"has_content_safety"`
	Error         string                 `json:"error,omitempty"`
	Metadata      map[string]interface{} `json:"metadata,omitempty"`
}

// UnmarshalJSON 兼容审计 JSONL 文件中的 Event 格式（external_model/status/duration_ms）
func (l *AuditLog) UnmarshalJSON(data []byte) error {
	var raw struct {
		Event            string    `json:"event"`
		Timestamp        time.Time `json:"timestamp"`
		RequestID        string    `json:"request_id"`
		TraceID          string    `json:"trace_id"`
		Path             string    `json:"path"`
		Provider         string    `json:"provider"`
		ExternalModel    string    `json:"external_model"`
		Status           int       `json:"status"`
		DurationMS       int64     `json:"duration_ms"`
		HasPII           bool      `json:"has_pii"`
		PIIMatches       []struct {
			Type string `json:"type"`
		} `json:"pii_matches"`
		PIIAction       string          `json:"pii_action"`
		Body            json.RawMessage `json:"body"`
		HasContentSafety bool           `json:"has_content_safety"`
		Error           string          `json:"error"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	l.Timestamp = raw.Timestamp
	l.Event = raw.Event
	l.ID = raw.RequestID
	l.RequestID = raw.RequestID
	l.TraceID = raw.TraceID
	l.Path = raw.Path
	l.Provider = raw.Provider
	l.Model = raw.ExternalModel
	l.StatusCode = raw.Status
	l.LatencyMs = raw.DurationMS
	l.PIIDetected = raw.HasPII
	for _, match := range raw.PIIMatches {
		l.PIITypes = append(l.PIITypes, match.Type)
	}
	l.PIIAction = raw.PIIAction
	l.ContentSafety = raw.HasContentSafety
	l.Error = raw.Error
	// 只保留请求体摘要，避免占用过多内存
	body := string(raw.Body)
	if len(body) > 512 {
		body = body[:512]
	}
	l.Body = body
	return nil
}

// TokenUsage represents token usage information
type TokenUsage struct {
	Prompt     int `json:"prompt"`
	Completion int `json:"completion"`
	Total      int `json:"total"`
}

// AuditLogFilter represents filters for audit logs
type AuditLogFilter struct {
	StartTime *time.Time
	EndTime   *time.Time
	Provider  string
	Model     string
	Status    *int
	RequestID string
	Page      int
	Size      int
}

// ParseAuditLogFilter parses query parameters into AuditLogFilter
func ParseAuditLogFilter(r *http.Request) *AuditLogFilter {
	q := r.URL.Query()
	filter := &AuditLogFilter{Page: 1, Size: 50}

	if v, err := strconv.Atoi(q.Get("page")); err == nil && v > 0 {
		filter.Page = v
	}
	if v, err := strconv.Atoi(q.Get("page_size")); err == nil && v > 0 && v <= 500 {
		filter.Size = v
	}
	filter.Provider = q.Get("provider")
	filter.Model = q.Get("model")
	if v, err := strconv.Atoi(q.Get("status_code")); err == nil {
		filter.Status = &v
	}
	if v := q.Get("start_time"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			filter.StartTime = &t
		}
	}
	if v := q.Get("end_time"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			filter.EndTime = &t
		}
	}
	filter.RequestID = q.Get("request_id")

	return filter
}

// NewLogReader creates a new LogReader instance
func NewLogReader(auditPath string, encryptionKey []byte, decrypt bool) (*LogReader, error) {
	// Check if audit path exists
	if _, err := os.Stat(auditPath); err != nil {
		// Create directory if not exists
		if err := os.MkdirAll(filepath.Dir(auditPath), 0755); err != nil {
			return nil, fmt.Errorf("create audit directory: %w", err)
		}
	}

	return &LogReader{
		auditPath:     auditPath,
		encryptionKey: encryptionKey,
		decrypt:       decrypt,
	}, nil
}

// ListLogs returns a paginated list of audit logs
func (lr *LogReader) ListLogs(ctx context.Context, filter *AuditLogFilter) ([]*AuditLog, int, error) {
	file, err := os.Open(lr.auditPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []*AuditLog{}, 0, nil
		}
		return nil, 0, fmt.Errorf("open audit file: %w", err)
	}
	defer file.Close()

	var logs []*AuditLog
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024) // 支持最大 16MB 的审计行
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()

		var log AuditLog
		if err := json.Unmarshal([]byte(line), &log); err != nil {
			// Skip malformed lines
			continue
		}

		// Apply filters
		if !lr.matchesFilter(&log, filter) {
			continue
		}

		// Decrypt body if needed
		if lr.decrypt {
			// TODO: Decrypt body_encrypted field
		}

		logs = append(logs, &log)

		// Check context cancellation
		if lineNum%1000 == 0 {
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			default:
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, 0, fmt.Errorf("scan audit file: %w", err)
	}

	// 时间倒序：最新的记录在前
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}

	// Apply pagination
	total := len(logs)
	start := (filter.Page - 1) * filter.Size
	end := start + filter.Size

	if start >= total {
		return []*AuditLog{}, total, nil
	}
	if end > total {
		end = total
	}

	return logs[start:end], total, nil
}

// RequestSummary 按 request_id 聚合的请求级审计摘要
type RequestSummary struct {
	ID               string    `json:"id"`
	RequestID        string    `json:"request_id"`
	Timestamp        time.Time `json:"timestamp"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	Path             string    `json:"path"`
	StatusCode       int       `json:"status_code"`
	DurationMS       int64     `json:"duration_ms"`
	EventCount       int       `json:"event_count"`
	ChunkCount       int       `json:"chunk_count"`
	HasPII           bool      `json:"has_pii"`
	HasContentSafety bool      `json:"has_content_safety"`
	Error            string    `json:"error,omitempty"`
}

// ListRequests returns request-level summaries grouped by request_id, newest first
func (lr *LogReader) ListRequests(ctx context.Context, filter *AuditLogFilter) ([]RequestSummary, int, error) {
	// 先全量扫描并应用事件级过滤，聚合后再做请求级分页
	scanFilter := &AuditLogFilter{
		StartTime: filter.StartTime,
		EndTime:   filter.EndTime,
		Provider:  filter.Provider,
		Model:     filter.Model,
		Status:    filter.Status,
		RequestID: filter.RequestID,
		Page:      1,
		Size:      100000,
	}
	logs, _, err := lr.ListLogs(ctx, scanFilter)
	if err != nil {
		return nil, 0, err
	}

	byID := make(map[string]*RequestSummary)
	order := make([]string, 0)
	for _, log := range logs {
		id := log.RequestID
		if id == "" {
			continue
		}
		summary, ok := byID[id]
		if !ok {
			summary = &RequestSummary{
				ID:         id,
				RequestID:  id,
				Timestamp:  log.Timestamp,
				Provider:   log.Provider,
				Model:      log.Model,
				Path:       log.Path,
				StatusCode: log.StatusCode,
				DurationMS: log.LatencyMs,
			}
			byID[id] = summary
			order = append(order, id)
		}
		summary.EventCount++
		if log.Event == "stream_chunk" {
			summary.ChunkCount++
		}
		summary.HasPII = summary.HasPII || log.PIIDetected
		summary.HasContentSafety = summary.HasContentSafety || log.ContentSafety
		if log.Event == "error" && summary.Error == "" {
			summary.Error = log.Error
		}
		// 状态与耗时以 stream_done/response/error 事件为准
		switch log.Event {
		case "stream_done", "response", "error":
			if log.StatusCode != 0 {
				summary.StatusCode = log.StatusCode
			}
			if log.LatencyMs > 0 {
				summary.DurationMS = log.LatencyMs
			}
		}
	}

	summaries := make([]RequestSummary, 0, len(order))
	for _, id := range order {
		summaries = append(summaries, *byID[id])
	}
	// 时间倒序：最新请求在前
	for i, j := 0, len(summaries)-1; i < j; i, j = i+1, j-1 {
		summaries[i], summaries[j] = summaries[j], summaries[i]
	}

	total := len(summaries)
	start := (filter.Page - 1) * filter.Size
	end := start + filter.Size
	if start >= total {
		return []RequestSummary{}, total, nil
	}
	if end > total {
		end = total
	}
	return summaries[start:end], total, nil
}

// GetRequestEvents returns all audit events for a request, in file order
func (lr *LogReader) GetRequestEvents(ctx context.Context, requestID string) ([]AuditLog, error) {
	file, err := os.Open(lr.auditPath)
	if err != nil {
		return nil, fmt.Errorf("open audit file: %w", err)
	}
	defer file.Close()

	var events []AuditLog
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024) // 支持最大 16MB 的审计行
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var log AuditLog
		if err := json.Unmarshal(scanner.Bytes(), &log); err != nil {
			continue
		}
		if log.RequestID == requestID {
			events = append(events, log)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan audit file: %w", err)
	}
	return events, nil
}

// GetLogDetail returns a single audit log by request ID
func (lr *LogReader) GetLogDetail(ctx context.Context, requestID string) (*AuditLog, error) {
	file, err := os.Open(lr.auditPath)
	if err != nil {
		return nil, fmt.Errorf("open audit file: %w", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024) // 支持最大 16MB 的审计行
	for scanner.Scan() {
		line := scanner.Text()

		var log AuditLog
		if err := json.Unmarshal([]byte(line), &log); err != nil {
			continue
		}

		if log.RequestID == requestID {
			// Decrypt body if needed
			if lr.decrypt {
				// TODO: Decrypt body_encrypted field
			}
			return &log, nil
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan audit file: %w", err)
	}

	return nil, fmt.Errorf("audit log not found: %s", requestID)
}

// matchesFilter checks if a log entry matches the filter criteria
func (lr *LogReader) matchesFilter(log *AuditLog, filter *AuditLogFilter) bool {
	if filter == nil {
		return true
	}

	if filter.StartTime != nil && log.Timestamp.Before(*filter.StartTime) {
		return false
	}

	if filter.EndTime != nil && log.Timestamp.After(*filter.EndTime) {
		return false
	}

	if filter.Provider != "" && log.Provider != filter.Provider {
		return false
	}

	if filter.Model != "" && log.Model != filter.Model {
		return false
	}

	if filter.Status != nil && log.StatusCode != *filter.Status {
		return false
	}

	if filter.RequestID != "" && log.RequestID != filter.RequestID {
		return false
	}

	return true
}

// StreamLogs streams audit logs in real-time (for future use)
func (lr *LogReader) StreamLogs(ctx context.Context) (<-chan *AuditLog, error) {
	// TODO: Implement tail -f style streaming
	return nil, fmt.Errorf("not implemented")
}

// Close closes the log reader
func (lr *LogReader) Close() error {
	// No persistent resources to close
	return nil
}
