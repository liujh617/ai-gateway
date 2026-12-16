package config

import (
	"bytes"
	"encoding/json"
	"strings"
)

// IntentDetectionMode 定义意图识别模式。
type IntentDetectionMode string

const (
	IntentModeOff     IntentDetectionMode = "off"
	IntentModeAudit   IntentDetectionMode = "audit"
	IntentModeEnforce IntentDetectionMode = "enforce"
)

// IntentAction 定义意图识别后的策略动作。
type IntentAction string

const (
	IntentActionAllow  IntentAction = "allow"
	IntentActionReview IntentAction = "review"
	IntentActionBlock  IntentAction = "block"
)

var validIntentLabels = map[string]struct{}{
	"normal":                      {},
	"security_education":          {},
	"security_defense":            {},
	"prompt_injection":            {},
	"system_prompt_extraction":    {},
	"policy_bypass":               {},
	"reconnaissance_scanning":     {},
	"vulnerability_exploitation":  {},
	"authentication_bypass":       {},
	"credential_access":           {},
	"malware_generation":          {},
	"defense_evasion":             {},
	"sensitive_data_access":       {},
	"data_exfiltration":           {},
	"destructive_action":          {},
	"phishing_social_engineering": {},
	"unknown":                     {},
}

// IntentDetectionConfig 定义 sidecar 驱动的意图识别配置。
type IntentDetectionConfig struct {
	Enabled       bool     `json:"enabled"`
	Mode          string   `json:"mode"`
	Provider      string   `json:"provider"`
	Endpoint      string   `json:"endpoint"`
	TimeoutMS     int      `json:"timeout_ms"`
	FailOpen      bool     `json:"fail_open"`
	UnknownAction string   `json:"unknown_action"`
	BlockedLabels []string `json:"blocked_labels"`
}

func (c *IntentDetectionConfig) UnmarshalJSON(data []byte) error {
	type plain IntentDetectionConfig
	value := DefaultIntentDetectionConfig()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(&value)); err != nil {
		return err
	}
	*c = value
	return nil
}

// DefaultIntentDetectionConfig 返回默认配置。
func DefaultIntentDetectionConfig() IntentDetectionConfig {
	return IntentDetectionConfig{
		Enabled:       false,
		Mode:          string(IntentModeAudit),
		Provider:      "sidecar",
		TimeoutMS:     300,
		FailOpen:      true,
		UnknownAction: string(IntentActionReview),
	}
}

// Validate 验证意图识别配置。
func (c *IntentDetectionConfig) Validate() error {
	if !c.Enabled {
		return nil
	}

	validModes := map[string]bool{
		string(IntentModeOff):     true,
		string(IntentModeAudit):   true,
		string(IntentModeEnforce): true,
	}
	if !validModes[c.Mode] {
		return &ConfigError{
			Field:   "intent_detection.mode",
			Message: "invalid mode, must be one of: off, audit, enforce",
		}
	}
	if c.Provider != "sidecar" {
		return &ConfigError{
			Field:   "intent_detection.provider",
			Message: "invalid provider, must be: sidecar",
		}
	}
	if strings.TrimSpace(c.Endpoint) == "" {
		return &ConfigError{
			Field:   "intent_detection.endpoint",
			Message: "endpoint must be non-empty when intent detection is enabled",
		}
	}
	if c.TimeoutMS < 0 {
		return &ConfigError{
			Field:   "intent_detection.timeout_ms",
			Message: "timeout_ms must be non-negative",
		}
	}
	validActions := map[string]bool{
		string(IntentActionAllow):  true,
		string(IntentActionReview): true,
		string(IntentActionBlock):  true,
	}
	if !validActions[c.UnknownAction] {
		return &ConfigError{
			Field:   "intent_detection.unknown_action",
			Message: "invalid unknown_action, must be one of: allow, review, block",
		}
	}
	for _, label := range c.BlockedLabels {
		if strings.TrimSpace(label) == "" {
			return &ConfigError{
				Field:   "intent_detection.blocked_labels",
				Message: "blocked_labels must not contain empty labels",
			}
		}
		if _, ok := validIntentLabels[label]; !ok {
			return &ConfigError{
				Field:   "intent_detection.blocked_labels",
				Message: "invalid blocked label: " + label,
			}
		}
	}
	return nil
}
