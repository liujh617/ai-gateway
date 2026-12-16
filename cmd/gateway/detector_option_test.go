package main

import (
	"testing"

	"open-ai-gateway/internal/config"
)

// 回归：nil 检测器不得被包装成“非 nil 的 interface 值”，否则下游判空失效。
// 对应故障：默认配置下 ContentSafety 关闭时，`opts.ContentSafetyDetector != nil`
// 仍为 true，PrepareEvent 在 nil *KeywordDetector 上调用 Detect 触发 panic。
func TestContentSafetyDetectorOptionReturnsNilInterfaceForNilDetector(t *testing.T) {
	if got := contentSafetyDetectorOption(nil); got != nil {
		t.Fatalf("contentSafetyDetectorOption(nil) = %#v, want nil interface", got)
	}
}

func TestBuildDetectorsDefaultsAreSafeInterfaces(t *testing.T) {
	cfg := config.Default()
	pii, safety, err := buildDetectors(cfg)
	if err != nil {
		t.Fatalf("buildDetectors: %v", err)
	}
	if pii != nil {
		t.Fatalf("default PII detector should be nil interface, got %#v", pii)
	}
	if op := contentSafetyDetectorOption(safety); op != nil {
		t.Fatalf("default content safety option should be nil interface, got %#v", op)
	}
}
