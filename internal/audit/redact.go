package audit

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// 审计模式与内容策略常量。与 internal/config 中的常量语义一致，
// 这里单独定义以避免 audit 包反向依赖 config。
const (
	ModeOff      = "off"
	ModeMetadata = "metadata"
	ModeSummary  = "summary"
	ModeFull     = "full"

	ContentPolicyNone    = "none"
	ContentPolicyPrefix  = "prefix"
	ContentPolicySummary = "summary"

	DefaultMode             = ModeSummary
	DefaultContentPolicy    = ContentPolicySummary
	DefaultPrefixMaxBytes   = 256
	DefaultMaxEventBytes    = 4096
	FullPreviewMaxBytes     = 1024
	MaxAuditErrorMessageLen = 256
	maxStoredPIIMatches     = 32
	PIIRedactionPlaceholder = "[REDACTED]"
	truncationMarker        = "..."
)

// Summary 是审计事件的结构化摘要；不包含任何原始正文。
type Summary struct {
	MessageCount     int      `json:"message_count,omitempty"`
	ToolNames        []string `json:"tool_names,omitempty"`
	ToolCallCount    int      `json:"tool_call_count,omitempty"`
	PromptTokens     int      `json:"prompt_tokens,omitempty"`
	CompletionTokens int      `json:"completion_tokens,omitempty"`
	TotalTokens      int      `json:"total_tokens,omitempty"`
	RequestBytes     int      `json:"request_bytes,omitempty"`
	ResponseBytes    int      `json:"response_bytes,omitempty"`
	TextChars        int      `json:"text_chars,omitempty"`
	Stream           bool     `json:"stream,omitempty"`
	ChunkCount       int      `json:"chunk_count,omitempty"`
	Model            string   `json:"model,omitempty"`
}

// TextPreview 是经过脱敏与 UTF-8 安全截断后的文本开头。
type TextPreview struct {
	Text      string `json:"text,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Encrypted bool   `json:"encrypted,omitempty"`
}

// PrepareOptions 控制事件在写入前如何裁剪、脱敏与摘要。
type PrepareOptions struct {
	Mode           string
	ContentPolicy  string
	PrefixMaxBytes int
	// Detector 用于 PII 检测与脱敏；为 nil 时只做凭证模式脱敏。
	Detector Detector
	// PIIAction 仅用于在事件中标记动作，不改变门禁判定。
	PIIAction PIIDetectionAction
	// ContentSafetyDetector / ContentSafetyAction 用于记录结构化安全结果。
	ContentSafetyDetector ContentSafetyDetector
	ContentSafetyAction   ContentSafetyAction
}

func (o PrepareOptions) mode() string {
	if o.Mode == "" {
		return DefaultMode
	}
	return o.Mode
}

func (o PrepareOptions) contentPolicy() string {
	if o.ContentPolicy == "" {
		return DefaultContentPolicy
	}
	return o.ContentPolicy
}

func (o PrepareOptions) prefixMaxBytes() int {
	switch {
	case o.PrefixMaxBytes > 0:
		return o.PrefixMaxBytes
	case o.PrefixMaxBytes == 0 && o.ContentPolicy == ContentPolicyPrefix:
		return DefaultPrefixMaxBytes
	default:
		return DefaultPrefixMaxBytes
	}
}

// isNilDetector 判断检测器 interface 是否不可用：既包括 nil interface，
// 也包括“持有 typed nil 指针的 interface”。后者 != nil 为 true，但调用方法会 panic。
func isNilDetector(detector any) bool {
	if detector == nil {
		return true
	}
	v := reflect.ValueOf(detector)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// PrepareEvent 在内存中完成模式裁剪、脱敏与摘要，避免 handler 或 Recorder
// 将原始 Body 透传到持久层。返回 false 表示事件应被丢弃（off 模式）。
func PrepareEvent(ctx context.Context, event *Event, opts PrepareOptions) bool {
	if event == nil {
		return false
	}
	mode := opts.mode()
	if mode == ModeOff {
		return false
	}
	ctx = context.WithoutCancel(ctx)
	rawBody := []byte(event.Body)
	summary, latestText, responseText, stream, _ := buildSummary(rawBody, event.Event)
	event.Mode = mode
	event.Error = RedactCredentials(event.Error)

	// PII 与内容安全检测必须在清理 Body 之前完成。
	// 选项来自 interface，必须用 isNilDetector 判断：直接写 != nil 对
	// “持有 typed nil 指针的 interface” 仍为 true，会在调用时 panic。
	if !isNilDetector(opts.Detector) && len(rawBody) > 0 {
		if result, err := opts.Detector.Detect(ctx, string(rawBody)); err == nil && result.HasPII {
			event.PIIHasDetected = true
			event.PIIAction = string(opts.PIIAction)
			event.PIIMatches = sanitizePIIMatches(result.Matches)
		}
	}
	if !isNilDetector(opts.ContentSafetyDetector) && len(rawBody) > 0 {
		if result, err := opts.ContentSafetyDetector.Detect(ctx, string(rawBody)); err == nil && result.HasViolation {
			event.ContentSafetyHasViolation = true
			event.ContentSafetyAction = string(opts.ContentSafetyAction)
			for category := range result.ByCategory {
				event.ContentSafetyCategories = append(event.ContentSafetyCategories, category)
			}
			sort.Slice(event.ContentSafetyCategories, func(i, j int) bool {
				return event.ContentSafetyCategories[i] < event.ContentSafetyCategories[j]
			})
		}
	}

	if summary != nil {
		summary.Stream = summary.Stream || stream
		event.Summary = summary
	}

	// 所有模式都不持久化 Body 原文。
	event.Body = nil

	if mode != ModeFull {
		event.Preview = nil
		if mode == ModeMetadata {
			// metadata 只保留既有默认字段，不做额外摘要。
			event.Summary = nil
		}
		return true
	}
	policy := opts.contentPolicy()
	if policy == ContentPolicyNone {
		event.Preview = nil
		return true
	}
	text := latestText
	if text == "" {
		text = responseText
	}
	if text == "" {
		event.Preview = nil
		return true
	}
	maxBytes := FullPreviewMaxBytes
	if policy == ContentPolicyPrefix {
		maxBytes = opts.prefixMaxBytes()
	}
	preview, ok := redactAndTruncate(ctx, text, maxBytes, opts.Detector)
	if !ok {
		// 无法可靠脱敏时弃存文本预览。
		event.Preview = nil
		return true
	}
	event.Preview = preview
	return true
}

func sanitizePIIMatches(matches []PIIMatch) []PIIMatch {
	if len(matches) == 0 {
		return nil
	}
	limit := len(matches)
	if limit > maxStoredPIIMatches {
		limit = maxStoredPIIMatches
	}
	out := make([]PIIMatch, limit)
	for i := 0; i < limit; i++ {
		match := matches[i]
		// Q5：值只保留在内存用于脱敏，永不落盘。
		match.Value = ""
		out[i] = match
	}
	return out
}

// redactAndTruncate 先脱敏再按 UTF-8 边界截断；无法脱敏时返回 ok=false。
func redactAndTruncate(ctx context.Context, text string, maxBytes int, detector Detector) (*TextPreview, bool) {
	if text == "" {
		return nil, true
	}
	redacted, ok := redactText(ctx, text, detector)
	if !ok {
		return nil, false
	}
	originalBytes := len(redacted)
	truncated, wasTruncated := TruncateUTF8Safe(redacted, maxBytes)
	return &TextPreview{
		Text:      truncated,
		Bytes:     originalBytes,
		Truncated: wasTruncated || redacted != text,
	}, true
}

// redactText 对文本执行 PII 与凭证脱敏。PII 检测失败时返回 ok=false。
func redactText(ctx context.Context, text string, detector Detector) (string, bool) {
	if detector != nil {
		result, err := detector.Detect(ctx, text)
		if err != nil {
			return "", false
		}
		if result != nil && len(result.Matches) > 0 {
			text = RedactPII(text, result.Matches, PIIRedactionPlaceholder)
		}
	}
	return RedactCredentials(text), true
}

var credentialPatterns = []struct {
	re          *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(?:bearer\s+)?[A-Za-z0-9._~+/=-]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`), "Bearer [REDACTED]"},
	{regexp.MustCompile(`(?i)(x-api-key\s*[:=]\s*)[A-Za-z0-9._~+/=-]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)(cookie\s*[:=]\s*)[^\s"',}]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)(set-cookie\s*[:=]\s*)[^\r\n"]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)(password\s*[:=]\s*)"?[^\s"',}]{6,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`), "[REDACTED]"},
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`), "[REDACTED]"},
}

var sensitiveJSONKeys = map[string]bool{
	"authorization": true,
	"api_key":       true,
	"apikey":        true,
	"api-key":       true,
	"x-api-key":     true,
	"access_token":  true,
	"refresh_token": true,
	"token":         true,
	"password":      true,
	"secret":        true,
	"client_secret": true,
	"cookie":        true,
	"set-cookie":    true,
	"private_key":   true,
	"credential":    true,
	"credentials":   true,
	"session":       true,
	"session_token": true,
}

// MarshalJSON 确保 PIIMatch 永远不会把命中明文写入 JSONL（Q5）。
func (m PIIMatch) MarshalJSON() ([]byte, error) {
	type wire struct {
		Type       PIIPatternType `json:"type"`
		Name       string         `json:"name"`
		StartIndex int            `json:"start_index"`
		EndIndex   int            `json:"end_index"`
		Confidence float64        `json:"confidence"`
	}
	return json.Marshal(wire{
		Type:       m.Type,
		Name:       m.Name,
		StartIndex: m.StartIndex,
		EndIndex:   m.EndIndex,
		Confidence: m.Confidence,
	})
}

// RedactCredentials 脱敏常见凭证模式。返回值绝不含原始凭证。
func RedactCredentials(text string) string {
	if text == "" {
		return text
	}
	for _, pattern := range credentialPatterns {
		text = pattern.re.ReplaceAllString(text, pattern.replacement)
	}
	return text
}

// RedactJSONSecrets 递归脱敏 JSON 对象中的敏感字段。
func RedactJSONSecrets(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveJSONKeys[strings.ToLower(strings.TrimSpace(key))] {
				out[key] = PIIRedactionPlaceholder
				continue
			}
			out[key] = RedactJSONSecrets(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = RedactJSONSecrets(item)
		}
		return out
	case string:
		return RedactCredentials(typed)
	default:
		return value
	}
}

// TruncateUTF8Safe 按 UTF-8 字符边界截断，并保证结果不超过 maxBytes。
// 发生截断时追加 "..." 标记（标记计入 maxBytes）。
func TruncateUTF8Safe(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		return "", text != ""
	}
	if len(text) <= maxBytes {
		return text, false
	}
	limit := maxBytes - len(truncationMarker)
	if limit < 0 {
		limit = 0
	}
	for limit > 0 && !utf8.ValidString(text[:limit]) {
		limit--
	}
	// 再向前退到完整 rune 边界，避免截出无效字节。
	for limit > 0 {
		if r, size := utf8.DecodeLastRuneInString(text[:limit]); r != utf8.RuneError || size > 1 {
			break
		}
		limit--
	}
	return text[:limit] + truncationMarker, true
}

// buildSummary 从 JSON Body 中提取结构化事实与（未脱敏的）文本片段。
// 文本片段只在 PrepareEvent 内用于生成脱敏 preview，不会直接落盘。
func buildSummary(body []byte, eventType string) (*Summary, string, string, bool, bool) {
	if len(body) == 0 {
		return nil, "", "", false, false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, "", "", false, false
	}
	summary := &Summary{}
	if value := rawString(raw["model"]); value != "" {
		summary.Model = value
	}
	if value := rawBool(raw["stream"]); value {
		summary.Stream = true
	}
	switch eventType {
	case EventRequest:
		summary.RequestBytes = len(body)
	default:
		summary.ResponseBytes = len(body)
	}

	var latestUser, responseText string
	if messages := raw["messages"]; len(messages) > 0 {
		var list []struct {
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(messages, &list) == nil {
			summary.MessageCount = len(list)
			for _, message := range list {
				if text := extractText(message.Content); text != "" {
					if message.Role == "user" {
						latestUser = text
					} else if message.Role == "assistant" && responseText == "" {
						responseText = text
					}
				}
				for _, call := range message.ToolCalls {
					if call.Function.Name != "" {
						summary.ToolNames = appendUnique(summary.ToolNames, call.Function.Name)
						summary.ToolCallCount++
					}
				}
			}
		}
	}
	if input := raw["input"]; len(input) > 0 {
		if text := extractText(input); text != "" {
			latestUser = text
		}
	}
	if prompt := raw["prompt"]; len(prompt) > 0 {
		if text := extractText(prompt); text != "" {
			latestUser = text
			summary.MessageCount = maxInt(summary.MessageCount, 1)
		}
	}
	if text := rawString(raw["text"]); text != "" && latestUser == "" {
		latestUser = text
	}

	if tools := raw["tools"]; len(tools) > 0 {
		var list []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
			Name string `json:"name"`
		}
		if json.Unmarshal(tools, &list) == nil {
			for _, tool := range list {
				name := tool.Name
				if name == "" {
					name = tool.Function.Name
				}
				if name != "" {
					summary.ToolNames = appendUnique(summary.ToolNames, name)
				}
			}
		}
	}

	if usage := raw["usage"]; len(usage) > 0 {
		var parsed struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
			InputTokens      int `json:"input_tokens"`
			OutputTokens     int `json:"output_tokens"`
		}
		if json.Unmarshal(usage, &parsed) == nil {
			summary.PromptTokens = maxInt(parsed.PromptTokens, parsed.InputTokens)
			summary.CompletionTokens = maxInt(parsed.CompletionTokens, parsed.OutputTokens)
			summary.TotalTokens = maxInt(parsed.TotalTokens, summary.PromptTokens+summary.CompletionTokens)
		}
	}

	if choices := raw["choices"]; len(choices) > 0 {
		var list []struct {
			Text    string `json:"text"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Delta struct {
				Content json.RawMessage `json:"content"`
			} `json:"delta"`
		}
		if json.Unmarshal(choices, &list) == nil && len(list) > 0 {
			if text := extractText(list[0].Message.Content); text != "" {
				responseText = text
			} else if text := extractText(list[0].Delta.Content); text != "" {
				responseText = text
			} else if list[0].Text != "" {
				responseText = list[0].Text
			}
		}
	}
	if outputText := rawString(raw["output_text"]); outputText != "" {
		responseText = outputText
	}
	if output := raw["output"]; len(output) > 0 {
		var list []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(output, &list) == nil {
			for _, item := range list {
				for _, part := range item.Content {
					if part.Text != "" {
						responseText = part.Text
					}
				}
			}
		}
	}

	textChars := len(latestUser)
	if responseText != "" {
		textChars = maxInt(textChars, len(responseText))
	}
	summary.TextChars = textChars
	return summary, latestUser, responseText, summary.Stream, true
}

func extractText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var texts []string
	if json.Unmarshal(raw, &texts) == nil {
		parts := make([]string, 0, len(texts))
		for _, item := range texts {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	var parts []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		collected := make([]string, 0, len(parts))
		for _, part := range parts {
			if strings.TrimSpace(part.Text) != "" {
				collected = append(collected, strings.TrimSpace(part.Text))
			} else if nested := extractText(part.Content); nested != "" {
				collected = append(collected, nested)
			}
		}
		return strings.TrimSpace(strings.Join(collected, "\n"))
	}
	var object struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &object) == nil {
		if strings.TrimSpace(object.Text) != "" {
			return strings.TrimSpace(object.Text)
		}
		return extractText(object.Content)
	}
	return ""
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return ""
}

func rawBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var value bool
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return false
}

func appendUnique(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
