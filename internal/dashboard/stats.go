package dashboard

import (
	"context"
	"strings"
	"time"
)

// StatsCollector aggregates statistics from audit logs
type StatsCollector struct {
	logReader *LogReader
}

// SummaryStats represents overall gateway statistics
type SummaryStats struct {
	TotalRequests   int64           `json:"total_requests"`
	SuccessRequests int64           `json:"success_requests"`
	FailedRequests  int64           `json:"failed_requests"`
	TodayRequests   int64           `json:"today_requests"`
	WeekRequests    int64           `json:"week_requests"`
	MonthRequests   int64           `json:"month_requests"`
	PIISummary      *PIISummary     `json:"pii_summary"`
	ContentSummary  *ContentSummary `json:"content_summary"`
	AlertSummary    *AlertSummary   `json:"alert_summary"`
	TopProviders    []ProviderStats `json:"top_providers"`
	TopModels       []ModelStats    `json:"top_models"`
}

// PIISummary represents PII detection summary
type PIISummary struct {
	TotalViolations int64            `json:"total_violations"`
	ByType          map[string]int64 `json:"by_type"`
	ByAction        map[string]int64 `json:"by_action"`
}

// ContentSummary represents content safety summary
type ContentSummary struct {
	TotalViolations int64            `json:"total_violations"`
	ByCategory      map[string]int64 `json:"by_category"`
	ByAction        map[string]int64 `json:"by_action"`
}

// AlertSummary represents alert summary
type AlertSummary struct {
	TotalAlerts int64            `json:"total_alerts"`
	ByChannel   map[string]int64 `json:"by_channel"`
	ByStatus    map[string]int64 `json:"by_status"`
}

// ProviderStats represents provider-level statistics
type ProviderStats struct {
	Name    string `json:"name"`
	Count   int64  `json:"count"`
	Latency int64  `json:"avg_latency_ms"`
}

// ModelStats represents model-level statistics
type ModelStats struct {
	Name    string `json:"name"`
	Count   int64  `json:"count"`
	Latency int64  `json:"avg_latency_ms"`
}

// PIIViolationFilter represents filters for PII violations
type PIIViolationFilter struct {
	StartTime *time.Time
	EndTime   *time.Time
	Type      string
	Action    string
	Page      int
	Size      int
}

// ContentSafetyViolationFilter represents filters for content safety violations
type ContentSafetyViolationFilter struct {
	StartTime *time.Time
	EndTime   *time.Time
	Category  string
	Action    string
	Page      int
	Size      int
}

// AlertFilter represents filters for alerts
type AlertFilter struct {
	StartTime *time.Time
	EndTime   *time.Time
	Source    string
	Channel   string
	Status    string
	Page      int
	Size      int
}

// NewStatsCollector creates a new StatsCollector instance
func NewStatsCollector(logReader *LogReader) *StatsCollector {
	return &StatsCollector{
		logReader: logReader,
	}
}

// GetSummary returns overall gateway statistics（按请求级最终事件聚合，避免 request+response 重复计数）。
func (sc *StatsCollector) GetSummary(ctx context.Context) (*SummaryStats, error) {
	requests, _, err := sc.logReader.ListRequests(ctx, &AuditLogFilter{Page: 1, Size: 100000})
	if err != nil {
		return nil, err
	}
	logs, _, err := sc.logReader.ListLogs(ctx, &AuditLogFilter{Page: 1, Size: 100000})
	if err != nil {
		return nil, err
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	week := today.AddDate(0, 0, -7)
	month := today.AddDate(0, -1, 0)

	stats := &SummaryStats{
		PIISummary: &PIISummary{
			ByType:   make(map[string]int64),
			ByAction: make(map[string]int64),
		},
		ContentSummary: &ContentSummary{
			ByCategory: make(map[string]int64),
			ByAction:   make(map[string]int64),
		},
		AlertSummary: &AlertSummary{
			ByChannel: make(map[string]int64),
			ByStatus:  make(map[string]int64),
		},
		TopProviders: []ProviderStats{},
		TopModels:    []ModelStats{},
	}

	providerStats := make(map[string]*ProviderStats)
	modelStats := make(map[string]*ModelStats)

	for _, request := range requests {
		stats.TotalRequests++
		switch {
		case request.StatusCode >= 200 && request.StatusCode < 400:
			stats.SuccessRequests++
		case request.StatusCode > 0:
			stats.FailedRequests++
		}
		if request.Timestamp.After(today) {
			stats.TodayRequests++
		}
		if request.Timestamp.After(week) {
			stats.WeekRequests++
		}
		if request.Timestamp.After(month) {
			stats.MonthRequests++
		}
		if request.Provider != "" {
			if _, exists := providerStats[request.Provider]; !exists {
				providerStats[request.Provider] = &ProviderStats{Name: request.Provider}
			}
			providerStats[request.Provider].Count++
			providerStats[request.Provider].Latency += request.DurationMS
		}
		if request.Model != "" {
			if _, exists := modelStats[request.Model]; !exists {
				modelStats[request.Model] = &ModelStats{Name: request.Model}
			}
			modelStats[request.Model].Count++
			modelStats[request.Model].Latency += request.DurationMS
		}
	}

	// PII / 内容安全统计仍按事件级明细累计（类型信息在 request 事件上）。
	for _, log := range logs {
		if log.PIIDetected {
			stats.PIISummary.TotalViolations++
		}
		if log.ContentSafety {
			stats.ContentSummary.TotalViolations++
		}
	}

	// Calculate average latency
	for _, ps := range providerStats {
		if ps.Count > 0 {
			ps.Latency = ps.Latency / ps.Count
		}
		stats.TopProviders = append(stats.TopProviders, *ps)
	}

	for _, ms := range modelStats {
		if ms.Count > 0 {
			ms.Latency = ms.Latency / ms.Count
		}
		stats.TopModels = append(stats.TopModels, *ms)
	}

	return stats, nil
}

// PIIStatsResponse represents PII statistics for the dashboard
type PIIStatsResponse struct {
	TotalViolations  int64         `json:"total_violations"`
	PhoneNumberCount int64         `json:"phone_number_count"`
	IDCardCount      int64         `json:"id_card_count"`
	BankCardCount    int64         `json:"bank_card_count"`
	ByAction         []ActionCount `json:"by_action"`
}

// ActionCount represents an action-level count
type ActionCount struct {
	Action string `json:"action"`
	Count  int64  `json:"count"`
}

// PIIViolation represents a single PII violation for the dashboard
type PIIViolation struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Action    string `json:"action"`
	RequestID string `json:"request_id"`
	Sample    string `json:"sample"`
}

// GetPIIViolations returns paginated PII violations
func (sc *StatsCollector) GetPIIViolations(ctx context.Context, filter *PIIViolationFilter) ([]PIIViolation, int, error) {
	logs, _, err := sc.logReader.ListLogs(ctx, &AuditLogFilter{Page: 1, Size: 100000})
	if err != nil {
		return nil, 0, err
	}

	var all []PIIViolation
	for _, log := range logs {
		if !log.PIIDetected {
			continue
		}
		all = append(all, PIIViolation{
			ID:        log.ID,
			Timestamp: log.Timestamp.Format(time.RFC3339),
			Type:      strings.Join(log.PIITypes, ","),
			Action:    log.PIIAction,
			RequestID: log.RequestID,
			// 读取端只返回结构化摘要，不返回原文或明文 PII 样本。
			Sample: "",
		})
	}

	total := len(all)
	start := (filter.Page - 1) * filter.Size
	end := start + filter.Size
	if start >= total {
		return []PIIViolation{}, total, nil
	}
	if end > total {
		end = total
	}
	return all[start:end], total, nil
}

// GetPIIStats returns PII statistics
func (sc *StatsCollector) GetPIIStats(ctx context.Context) (*PIIStatsResponse, error) {
	logs, _, err := sc.logReader.ListLogs(ctx, &AuditLogFilter{Page: 1, Size: 100000})
	if err != nil {
		return nil, err
	}

	stats := &PIIStatsResponse{ByAction: []ActionCount{}}
	actionCounts := make(map[string]int64)
	for _, log := range logs {
		if !log.PIIDetected {
			continue
		}
		stats.TotalViolations++
		actionCounts[log.PIIAction]++
		for _, piiType := range log.PIITypes {
			switch piiType {
			case "phone_number":
				stats.PhoneNumberCount++
			case "id_card":
				stats.IDCardCount++
			case "bank_card_number":
				stats.BankCardCount++
			}
		}
	}
	for action, count := range actionCounts {
		stats.ByAction = append(stats.ByAction, ActionCount{Action: action, Count: count})
	}

	return stats, nil
}

// GetContentSafetyViolations returns paginated content safety violations
func (sc *StatsCollector) GetContentSafetyViolations(ctx context.Context, filter *ContentSafetyViolationFilter) ([]interface{}, int, error) {
	// TODO: Implement content safety violation filtering and pagination
	return []interface{}{}, 0, nil
}

// GetContentSafetyStats returns content safety statistics
func (sc *StatsCollector) GetContentSafetyStats(ctx context.Context) (*ContentSummary, error) {
	// TODO: Implement detailed content safety statistics
	return &ContentSummary{
		ByCategory: make(map[string]int64),
		ByAction:   make(map[string]int64),
	}, nil
}

// GetAlerts returns paginated alerts
func (sc *StatsCollector) GetAlerts(ctx context.Context, filter *AlertFilter) ([]interface{}, int, error) {
	// TODO: Implement alert filtering and pagination
	return []interface{}{}, 0, nil
}

// GetAlertStats returns alert statistics
func (sc *StatsCollector) GetAlertStats(ctx context.Context) (*AlertSummary, error) {
	// TODO: Implement detailed alert statistics
	return &AlertSummary{
		ByChannel: make(map[string]int64),
		ByStatus:  make(map[string]int64),
	}, nil
}
