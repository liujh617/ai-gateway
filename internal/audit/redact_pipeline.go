package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	shardTimestampLayout = "20060102-150405"
	maxAuditFileShards   = 4096 // 清理枚举上限，防止目录被塞满时无限扫描
)

// JSONLRecorderOptions 控制审计写入管线。
// MaxFileBytes 是旧字段，等价于 FileMaxBytes。
type JSONLRecorderOptions struct {
	MaxFileBytes int64

	Mode            string
	ContentPolicy   string
	PrefixMaxBytes  int
	MaxEventBytes   int
	QueueCapacity   int
	FileMaxBytes    int64
	RotateInterval  time.Duration
	RetentionTTL    time.Duration
	MaxTotalBytes   int64
	CleanupInterval time.Duration
	// CleanupOnStart 为 nil 时默认 true。
	CleanupOnStart *bool
	FullModeTTL    time.Duration
	RevertTo       string

	Detector              Detector
	PIIAction             PIIDetectionAction
	ContentSafetyDetector ContentSafetyDetector
	ContentSafetyAction   ContentSafetyAction

	Now func() time.Time
}

func (o JSONLRecorderOptions) fileMaxBytes() int64 {
	if o.FileMaxBytes > 0 {
		return o.FileMaxBytes
	}
	if o.MaxFileBytes > 0 {
		return o.MaxFileBytes
	}
	return 10 << 20
}

func (o JSONLRecorderOptions) mode() string {
	if o.Mode == "" {
		return DefaultMode
	}
	return o.Mode
}

func (o JSONLRecorderOptions) queueCapacity() int {
	if o.QueueCapacity > 0 {
		return o.QueueCapacity
	}
	return 1024
}

func (o JSONLRecorderOptions) maxEventBytes() int {
	if o.MaxEventBytes > 0 {
		return o.MaxEventBytes
	}
	return DefaultMaxEventBytes
}

func (o JSONLRecorderOptions) cleanupOnStart() bool {
	if o.CleanupOnStart == nil {
		return true
	}
	return *o.CleanupOnStart
}

type shardInfo struct {
	path string
	at   time.Time
	size int64
}

type JSONLRecorder struct {
	path string

	mu           sync.Mutex
	file         *os.File
	openedAt     time.Time
	currentBytes int64
	shardBytes   int64
	lastCleanup  time.Time

	logger    *slog.Logger
	now       func() time.Time
	encryptor Encryptor
	opts      JSONLRecorderOptions

	modeMu        sync.Mutex
	mode          string
	fullExpiresAt time.Time
	statePath     string

	queue chan []byte
	done  chan struct{}

	sendMu    sync.RWMutex
	closed    atomic.Bool
	dropped   atomic.Int64
	closeOnce sync.Once
}

func NewJSONLRecorder(path string) (*JSONLRecorder, error) {
	return NewJSONLRecorderWithOptions(path, JSONLRecorderOptions{}, nil)
}

func NewJSONLRecorderWithOptions(path string, options JSONLRecorderOptions, encryptor Encryptor) (*JSONLRecorder, error) {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	recorder := &JSONLRecorder{
		path:      path,
		logger:    slog.Default(),
		now:       now,
		encryptor: encryptor,
		opts:      options,
		mode:      options.mode(),
		statePath: path + ".full-mode",
	}
	if recorder.mode == ModeOff {
		// off 模式不创建目录或文件。
		return recorder, nil
	}
	initAuditMetrics(recorder.mode)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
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
	recorder.file = file
	recorder.currentBytes = info.Size()
	recorder.openedAt = now()

	var modeChange *Event
	if recorder.mode == ModeFull {
		modeChange = recorder.initFullModeLocked(now())
	}
	if options.cleanupOnStart() {
		recorder.mu.Lock()
		recorder.cleanupLocked(now())
		recorder.mu.Unlock()
	} else {
		recorder.shardBytes = recorder.scanShardBytesLocked()
	}
	SetAuditStorageBytes(recorder.path, recorder.currentBytes+recorder.shardBytes)
	recorder.queue = make(chan []byte, recorder.opts.queueCapacity())
	recorder.done = make(chan struct{})
	if modeChange != nil {
		if line, ok := finalizeAuditEvent(*modeChange, recorder.opts.maxEventBytes()); ok {
			_ = recorder.writeLine(line)
		}
	}
	go recorder.consume()
	return recorder, nil
}

// initFullModeLocked 读取绝对到期时间；缺失时创建，过期时回落（Q6）。
func (r *JSONLRecorder) initFullModeLocked(now time.Time) *Event {
	ttl := r.opts.FullModeTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	if data, err := os.ReadFile(r.statePath); err == nil {
		if parsed, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); parseErr == nil {
			r.fullExpiresAt = parsed
		}
	}
	if r.fullExpiresAt.IsZero() {
		r.fullExpiresAt = now.Add(ttl).UTC()
		_ = os.WriteFile(r.statePath, []byte(r.fullExpiresAt.Format(time.RFC3339)+"\n"), 0o600)
	}
	if !now.Before(r.fullExpiresAt) {
		revert := r.opts.RevertTo
		if revert == "" {
			revert = ModeSummary
		}
		r.mode = revert
		r.fullExpiresAt = time.Time{}
		_ = os.Remove(r.statePath)
		return &Event{
			Timestamp: now.UTC(),
			Event:     EventModeChange,
			Mode:      revert,
			Reason:    "full_mode_expired",
		}
	}
	return nil
}

func (r *JSONLRecorder) Record(ctx context.Context, event Event) {
	if r == nil || r.closed.Load() || r.queue == nil {
		return
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = r.now().UTC()
	}
	mode, expiry, change := r.modeFor(r.now())
	opts := PrepareOptions{
		Mode:                  mode,
		ContentPolicy:         r.opts.ContentPolicy,
		PrefixMaxBytes:        r.opts.PrefixMaxBytes,
		Detector:              r.opts.Detector,
		PIIAction:             r.opts.PIIAction,
		ContentSafetyDetector: r.opts.ContentSafetyDetector,
		ContentSafetyAction:   r.opts.ContentSafetyAction,
	}
	if !PrepareEvent(ctx, &event, opts) {
		return
	}
	if mode == ModeFull && !expiry.IsZero() {
		event.FullExpiresAt = &expiry
	}
	line, ok := r.finalizeAndEncrypt(event)
	if !ok {
		return
	}
	r.enqueue(line, mode, event.Event)
	if change != nil {
		if changeLine, ok := finalizeAuditEvent(*change, r.opts.maxEventBytes()); ok {
			r.enqueue(changeLine, change.Mode, change.Event)
		}
	}
}

func (r *JSONLRecorder) modeFor(now time.Time) (string, time.Time, *Event) {
	r.modeMu.Lock()
	defer r.modeMu.Unlock()
	if r.mode == ModeFull && !r.fullExpiresAt.IsZero() && !now.Before(r.fullExpiresAt) {
		revert := r.opts.RevertTo
		if revert == "" {
			revert = ModeSummary
		}
		r.mode = revert
		r.fullExpiresAt = time.Time{}
		_ = os.Remove(r.statePath)
		return r.mode, time.Time{}, &Event{
			Timestamp: now.UTC(),
			Event:     EventModeChange,
			Mode:      revert,
			Reason:    "full_mode_expired",
		}
	}
	if r.mode != ModeFull {
		return r.mode, time.Time{}, nil
	}
	return r.mode, r.fullExpiresAt, nil
}

func (r *JSONLRecorder) finalizeAndEncrypt(event Event) ([]byte, bool) {
	if r.encryptor != nil {
		if len(event.Body) > 0 {
			ciphertext, err := r.encryptor.Encrypt(event.Body)
			if err != nil {
				r.dropEncryptionFailure(err)
				return nil, false
			}
			event.Body = json.RawMessage(strconv.Quote(ciphertext))
			event.BodyEncrypted = true
		}
		if event.Preview != nil && event.Preview.Text != "" {
			ciphertext, err := r.encryptor.Encrypt([]byte(event.Preview.Text))
			if err != nil {
				r.dropEncryptionFailure(err)
				return nil, false
			}
			event.Preview.Text = ciphertext
			event.Preview.Encrypted = true
		}
	}
	return finalizeAuditEvent(event, r.opts.maxEventBytes())
}

func (r *JSONLRecorder) dropEncryptionFailure(err error) {
	r.dropped.Add(1)
	RecordAuditDropped("encryption_error")
	r.logger.Error("dropping audit event because encryption failed", "error", err)
}

func (r *JSONLRecorder) enqueue(line []byte, mode, eventType string) {
	r.sendMu.RLock()
	defer r.sendMu.RUnlock()
	if r.closed.Load() {
		return
	}
	select {
	case r.queue <- line:
		RecordAuditEvent(mode, eventType)
		SetAuditQueueDepth(len(r.queue))
	default:
		r.dropped.Add(1)
		RecordAuditDropped("queue_full")
	}
}

// Dropped 返回因队列满/加密失败等被丢弃的事件数（用于测试与内部诊断）。
func (r *JSONLRecorder) Dropped() int64 {
	if r == nil {
		return 0
	}
	return r.dropped.Load()
}

func (r *JSONLRecorder) consume() {
	defer close(r.done)
	for line := range r.queue {
		SetAuditQueueDepth(len(r.queue))
		if err := r.writeLine(line); err != nil {
			RecordAuditWriteError("write")
			r.logger.Debug("failed to write audit event", "error", err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		if err := r.file.Close(); err != nil {
			r.logger.Debug("failed to close audit file", "error", err)
		}
		r.file = nil
	}
}

func (r *JSONLRecorder) writeLine(line []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return fmt.Errorf("audit file is closed")
	}
	now := r.now()
	r.maybeCleanupLocked(now)
	if err := r.rotateIfNeededLocked(now, int64(len(line))); err != nil {
		r.logger.Debug("failed to rotate audit file", "error", err)
		RecordAuditWriteError("rotate")
	}
	if r.file == nil {
		return fmt.Errorf("audit file is unavailable")
	}
	payload := append(line, '\n')
	n, err := r.file.Write(payload)
	if err != nil {
		return err
	}
	r.currentBytes += int64(n)
	SetAuditStorageBytes(r.path, r.currentBytes+r.shardBytes)
	return nil
}

func (r *JSONLRecorder) maybeCleanupLocked(now time.Time) {
	interval := r.opts.CleanupInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if !r.lastCleanup.IsZero() && now.Sub(r.lastCleanup) < interval {
		return
	}
	r.cleanupLocked(now)
}

// cleanupLocked 先按时间后按容量清理分片；只匹配本审计路径派生的分片命名。
func (r *JSONLRecorder) cleanupLocked(now time.Time) {
	r.lastCleanup = now
	dir := filepath.Dir(r.path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		RecordAuditCleanup("error")
		r.logger.Debug("failed to list audit directory for cleanup", "error", err)
		return
	}
	shards, total := r.collectShardsLocked(entries, now)
	if len(shards) == 0 && r.currentBytes == 0 {
		r.shardBytes = 0
		SetAuditStorageBytes(r.path, 0)
		return
	}
	ttl := r.opts.RetentionTTL
	if ttl <= 0 {
		ttl = 48 * time.Hour
	}
	cutoff := now.Add(-ttl)
	sort.Slice(shards, func(i, j int) bool { return shards[i].at.Before(shards[j].at) })
	remaining := make([]shardInfo, 0, len(shards))
	for _, shard := range shards {
		if shard.at.Before(cutoff) && r.removeShard(shard) {
			total -= shard.size
			continue
		}
		remaining = append(remaining, shard)
	}
	maxTotal := r.opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = 100 << 20
	}
	for _, shard := range remaining {
		if total <= maxTotal {
			break
		}
		if r.removeShard(shard) {
			total -= shard.size
		}
	}
	// 活跃文件最后处理：仅当没有任何分片可删且仍超限时截断。
	if total > maxTotal && r.currentBytes > 0 && r.file != nil {
		if err := r.file.Truncate(0); err == nil {
			if _, seekErr := r.file.Seek(0, io.SeekStart); seekErr == nil {
				total -= r.currentBytes
				r.currentBytes = 0
				RecordAuditCleanup("truncated_active")
			}
		}
	}
	if total < 0 {
		total = 0
	}
	if total >= r.currentBytes {
		r.shardBytes = total - r.currentBytes
	} else {
		r.shardBytes = 0
	}
	SetAuditStorageBytes(r.path, total)
}

func (r *JSONLRecorder) collectShardsLocked(entries []os.DirEntry, now time.Time) ([]shardInfo, int64) {
	base := filepath.Base(r.path)
	total := r.currentBytes
	shards := make([]shardInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		at, ok := shardTimeFromName(base, entry.Name())
		if !ok {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		shards = append(shards, shardInfo{path: filepath.Join(filepath.Dir(r.path), entry.Name()), at: at, size: info.Size()})
		total += info.Size()
		if len(shards) >= maxAuditFileShards {
			break
		}
	}
	return shards, total
}

func (r *JSONLRecorder) scanShardBytesLocked() int64 {
	entries, err := os.ReadDir(filepath.Dir(r.path))
	if err != nil {
		return r.shardBytes
	}
	shards, total := r.collectShardsLocked(entries, r.now())
	_ = shards
	if total < r.currentBytes {
		return 0
	}
	return total - r.currentBytes
}

func (r *JSONLRecorder) removeShard(shard shardInfo) bool {
	if err := os.Remove(shard.path); err != nil {
		if !os.IsNotExist(err) {
			RecordAuditCleanup("error")
			r.logger.Debug("failed to remove audit shard", "error", err)
			return false
		}
	}
	RecordAuditCleanup("deleted")
	return true
}

// AuditFiles 返回某个审计路径的读取顺序：按分片时间从旧到新，活跃文件最后。
// 只匹配 "<base>.<yyyyMMdd-HHmmss>[-n]"，不触碰目录内其它文件。
func AuditFiles(path string) ([]string, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type shard struct {
		path string
		at   time.Time
	}
	shards := make([]shard, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		at, ok := shardTimeFromName(base, entry.Name())
		if !ok {
			continue
		}
		shards = append(shards, shard{path: filepath.Join(dir, entry.Name()), at: at})
		if len(shards) >= maxAuditFileShards {
			break
		}
	}
	sort.Slice(shards, func(i, j int) bool { return shards[i].at.Before(shards[j].at) })
	out := make([]string, 0, len(shards)+1)
	for _, shard := range shards {
		out = append(out, shard.path)
	}
	if _, err := os.Stat(path); err == nil {
		out = append(out, path)
	}
	return out, nil
}

// shardTimeFromName 精确匹配 "<base>.<yyyyMMdd-HHmmss>[-n]"。
func shardTimeFromName(base, name string) (time.Time, bool) {
	prefix := base + "."
	if !strings.HasPrefix(name, prefix) {
		return time.Time{}, false
	}
	suffix := strings.TrimPrefix(name, prefix)
	if len(suffix) < len(shardTimestampLayout) {
		return time.Time{}, false
	}
	candidate := suffix[:len(shardTimestampLayout)]
	if len(suffix) > len(shardTimestampLayout) {
		rest := suffix[len(shardTimestampLayout):]
		if !strings.HasPrefix(rest, "-") {
			return time.Time{}, false
		}
		for _, ch := range rest[1:] {
			if ch < '0' || ch > '9' {
				return time.Time{}, false
			}
		}
	}
	at, err := time.ParseInLocation(shardTimestampLayout, candidate, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}

func (r *JSONLRecorder) Close() error {
	if r == nil {
		return nil
	}
	var err error
	r.closeOnce.Do(func() {
		r.sendMu.Lock()
		alreadyClosed := r.closed.Swap(true)
		if !alreadyClosed && r.queue != nil {
			close(r.queue)
		}
		r.sendMu.Unlock()
		if r.queue != nil && !alreadyClosed {
			<-r.done
		}
	})
	return err
}

// finalizeAuditEvent 先应用 4KiB 硬上限，再序列化为单行 JSON。
func finalizeAuditEvent(event Event, maxBytes int) ([]byte, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxEventBytes
	}
	payload, err := json.Marshal(event)
	if err != nil {
		RecordAuditDropped("marshal_error")
		return nil, false
	}
	if len(payload) <= maxBytes {
		return payload, true
	}
	event.Truncated = true
	steps := []func(*Event){
		func(e *Event) { e.Body = nil; e.BodyEncrypted = false },
		func(e *Event) { e.Preview = nil },
		func(e *Event) {
			if e.Summary != nil {
				e.Summary.ToolNames = nil
				e.Summary.ChunkCount = 0
				e.Summary.TextChars = 0
			}
		},
		func(e *Event) { e.Summary = nil },
		func(e *Event) { e.PIIMatches = nil; e.ContentSafetyCategories = nil; e.IntentDetection = nil },
		func(e *Event) {
			e.Error = truncateString(e.Error, 128)
			e.Reason = truncateString(e.Reason, 64)
		},
		func(e *Event) { shrinkEventStrings(e) },
	}
	for _, step := range steps {
		step(&event)
		if payload, err = json.Marshal(event); err != nil {
			RecordAuditDropped("marshal_error")
			return nil, false
		}
		if len(payload) <= maxBytes {
			return payload, true
		}
	}
	RecordAuditDropped("oversize")
	return nil, false
}

func shrinkEventStrings(event *Event) {
	event.RequestID = truncateString(event.RequestID, 128)
	event.TraceID = truncateString(event.TraceID, 128)
	event.Path = truncateString(event.Path, 128)
	event.Client = truncateString(event.Client, 128)
	event.ExternalModel = truncateString(event.ExternalModel, 128)
	event.PreviousResponseID = truncateString(event.PreviousResponseID, 128)
	event.Provider = truncateString(event.Provider, 128)
	event.UpstreamModel = truncateString(event.UpstreamModel, 128)
	event.Error = truncateString(event.Error, MaxAuditErrorMessageLen)
	event.Reason = truncateString(event.Reason, 64)
	if event.Summary != nil {
		event.Summary.Model = truncateString(event.Summary.Model, 128)
	}
}

func truncateString(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	truncated, _ := TruncateUTF8Safe(value, maxBytes)
	return truncated
}
