package audit

import (
	"context"
	"encoding/json"
	"testing"
)

// 回归：检测器 interface 持有 typed nil 指针时，PrepareEvent 不得 panic。
// 背景：内容安全默认关闭时，nil *KeywordDetector 被装入 interface，
// `opts.ContentSafetyDetector != nil` 仍为 true，导致 Detect 在 nil 接收者上解引用。
// 见 knowledge/troubleshooting/ 与任务修复记录。
func TestPrepareEventTypedNilDetectorsDoNotPanic(t *testing.T) {
	var pii *RegexDetector // typed nil
	var contentSafety *KeywordDetector

	event := Event{
		Event: EventRequest,
		Path:  "/v1/chat/completions",
		Body:  json.RawMessage(`{"model":"test-model","messages":[{"role":"user","content":"hello"}]}`),
	}

	opts := PrepareOptions{
		Mode:                  ModeSummary,
		Detector:              pii,
		ContentSafetyDetector: contentSafety,
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("PrepareEvent panicked on typed nil detector: %v", r)
		}
	}()

	if !PrepareEvent(context.Background(), &event, opts) {
		t.Fatal("expected PrepareEvent to keep event in summary mode")
	}
	if event.PIIHasDetected || event.ContentSafetyHasViolation {
		t.Fatalf("typed nil detector must not report detections: pii=%v safety=%v", event.PIIHasDetected, event.ContentSafetyHasViolation)
	}
}
