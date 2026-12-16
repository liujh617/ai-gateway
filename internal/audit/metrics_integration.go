package audit

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	// Audit metrics (task00 §5.8 六指标)
	auditEventsTotal   *prometheus.CounterVec
	auditEventsDropped *prometheus.CounterVec
	auditWriteErrors   *prometheus.CounterVec
	auditQueueDepth    prometheus.Gauge
	auditStorageBytes  *prometheus.GaugeVec
	auditCleanupTotal  *prometheus.CounterVec

	// PII metrics
	piiDetectedTotal *prometheus.CounterVec
	piiBlockedTotal  *prometheus.CounterVec

	// Content safety metrics
	contentSafetyViolationsTotal *prometheus.CounterVec
	contentSafetyBlockedTotal    *prometheus.CounterVec

	// Encryption metrics
	encryptionOpsTotal *prometheus.CounterVec
)

// init registers all audit-related Prometheus metrics
func init() {
	// Audit metrics
	auditEventsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_audit_events_total",
			Help: "Total number of audit events successfully enqueued",
		},
		[]string{"mode", "event_type"},
	)

	auditEventsDropped = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_audit_events_dropped_total",
			Help: "Total number of audit events dropped due to queue overflow, encryption failure, or oversize",
		},
		[]string{"reason"},
	)

	auditWriteErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_audit_write_errors_total",
			Help: "Total number of audit write/rotate errors",
		},
		[]string{"error_type"},
	)

	auditQueueDepth = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "ai_gateway_audit_queue_depth",
			Help: "Current number of audit events waiting in the queue",
		},
	)

	auditStorageBytes = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "ai_gateway_audit_storage_bytes",
			Help: "Current total bytes of audit shards for an audit path",
		},
		[]string{"file"},
	)

	auditCleanupTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_audit_cleanup_total",
			Help: "Total number of audit cleanup actions",
		},
		[]string{"result"},
	)

	// PII metrics
	piiDetectedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_pii_detected_total",
			Help: "Total number of PII detections",
		},
		[]string{"provider", "model", "pii_type", "action"},
	)

	piiBlockedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_pii_blocked_total",
			Help: "Total number of requests blocked by PII detection",
		},
		[]string{"provider", "model"},
	)

	// Content safety metrics
	contentSafetyViolationsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_content_safety_violations_total",
			Help: "Total number of content safety violations detected",
		},
		[]string{"provider", "model", "category", "action"},
	)

	contentSafetyBlockedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_content_safety_blocked_total",
			Help: "Total number of requests blocked by content safety detection",
		},
		[]string{"provider", "model"},
	)

	// Encryption metrics
	encryptionOpsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "ai_gateway_encryption_operations_total",
			Help: "Total number of encryption operations",
		},
		[]string{"operation", "status"},
	)

	// Register all metrics
	prometheus.MustRegister(
		auditEventsTotal,
		auditEventsDropped,
		auditWriteErrors,
		auditQueueDepth,
		auditStorageBytes,
		auditCleanupTotal,
		piiDetectedTotal,
		piiBlockedTotal,
		contentSafetyViolationsTotal,
		contentSafetyBlockedTotal,
		encryptionOpsTotal,
	)
}

// RecordAuditEvent increments audit event counter on successful enqueue.
func RecordAuditEvent(mode, eventType string) {
	auditEventsTotal.WithLabelValues(mode, eventType).Inc()
}

// RecordAuditDropped increments audit dropped counter.
func RecordAuditDropped(reason string) {
	auditEventsDropped.WithLabelValues(reason).Inc()
}

// RecordAuditWriteError increments audit write error counter.
func RecordAuditWriteError(errorType string) {
	auditWriteErrors.WithLabelValues(errorType).Inc()
}

// SetAuditQueueDepth updates the audit queue depth gauge.
func SetAuditQueueDepth(depth int) {
	auditQueueDepth.Set(float64(depth))
}

// SetAuditStorageBytes updates the audit storage size gauge.
func SetAuditStorageBytes(file string, sizeBytes int64) {
	auditStorageBytes.WithLabelValues(file).Set(float64(sizeBytes))
}

// RecordAuditCleanup increments audit cleanup counter.
func RecordAuditCleanup(result string) {
	auditCleanupTotal.WithLabelValues(result).Inc()
}

// initAuditMetrics 预创建常见标签序列，使六指标在 /metrics 中始终可见。
func initAuditMetrics(mode string) {
	for _, eventType := range []string{EventRequest, EventResponse, EventStreamDone, EventError, EventModeChange} {
		auditEventsTotal.WithLabelValues(mode, eventType).Add(0)
	}
	for _, reason := range []string{"queue_full", "encryption_error", "oversize", "marshal_error"} {
		auditEventsDropped.WithLabelValues(reason).Add(0)
	}
	for _, errorType := range []string{"write", "rotate"} {
		auditWriteErrors.WithLabelValues(errorType).Add(0)
	}
	for _, result := range []string{"deleted", "error", "truncated_active"} {
		auditCleanupTotal.WithLabelValues(result).Add(0)
	}
	auditQueueDepth.Set(0)
}

// RecordPIIDetected increments PII detection counter
func RecordPIIDetected(provider, model, piiType, action string) {
	piiDetectedTotal.WithLabelValues(provider, model, piiType, action).Inc()
}

// RecordPIIBlocked increments PII blocked counter
func RecordPIIBlocked(provider, model string) {
	piiBlockedTotal.WithLabelValues(provider, model).Inc()
}

// RecordContentSafetyViolation increments content safety violation counter
func RecordContentSafetyViolation(provider, model, category, action string) {
	contentSafetyViolationsTotal.WithLabelValues(provider, model, category, action).Inc()
}

// RecordContentSafetyBlocked increments content safety blocked counter
func RecordContentSafetyBlocked(provider, model string) {
	contentSafetyBlockedTotal.WithLabelValues(provider, model).Inc()
}

// RecordEncryptionOp increments encryption operation counter
func RecordEncryptionOp(operation, status string) {
	encryptionOpsTotal.WithLabelValues(operation, status).Inc()
}

// InstrumentPIIDetection wraps PII detection with metrics recording
func InstrumentPIIDetection(ctx context.Context, provider, model string, result *PIIDetectionResult, action PIIDetectionAction) {
	if result == nil || !result.HasPII {
		return
	}

	for _, match := range result.Matches {
		RecordPIIDetected(provider, model, string(match.Type), string(action))
	}

	if action == PIIActionReject {
		RecordPIIBlocked(provider, model)
	}
}

// InstrumentContentSafetyDetection wraps content safety detection with metrics recording
func InstrumentContentSafetyDetection(ctx context.Context, provider, model string, result *ContentSafetyResult, action ContentSafetyAction) {
	if result == nil || !result.HasViolation {
		return
	}

	for category, count := range result.ByCategory {
		for i := 0; i < count; i++ {
			RecordContentSafetyViolation(provider, model, string(category), string(action))
		}
	}

	if action == ContentSafetyActionReject {
		RecordContentSafetyBlocked(provider, model)
	}
}
