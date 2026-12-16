package audit

import "strings"

type IntentMode string

const (
	IntentModeOff     IntentMode = "off"
	IntentModeAudit   IntentMode = "audit"
	IntentModeEnforce IntentMode = "enforce"
)

type IntentAction string

const (
	IntentActionAllow  IntentAction = "allow"
	IntentActionReview IntentAction = "review"
	IntentActionBlock  IntentAction = "block"
)

type IntentDecision struct {
	Action IntentAction
	Reason string
}

type IntentPolicy interface {
	Decide(classification IntentClassification) IntentDecision
}

type StaticIntentPolicy struct {
	blockedLabels map[string]struct{}
	unknownAction IntentAction
}

func ValidIntentLabel(label string) bool {
	switch label {
	case "normal",
		"security_education",
		"security_defense",
		"prompt_injection",
		"system_prompt_extraction",
		"policy_bypass",
		"reconnaissance_scanning",
		"vulnerability_exploitation",
		"authentication_bypass",
		"credential_access",
		"malware_generation",
		"defense_evasion",
		"sensitive_data_access",
		"data_exfiltration",
		"destructive_action",
		"phishing_social_engineering",
		"unknown":
		return true
	default:
		return false
	}
}

func NewStaticIntentPolicy(blockedLabels []string, unknownAction IntentAction) *StaticIntentPolicy {
	if unknownAction == "" {
		unknownAction = IntentActionReview
	}
	policy := &StaticIntentPolicy{
		blockedLabels: make(map[string]struct{}, len(blockedLabels)),
		unknownAction: unknownAction,
	}
	for _, label := range blockedLabels {
		if ValidIntentLabel(label) {
			policy.blockedLabels[label] = struct{}{}
		}
	}
	return policy
}

func (p *StaticIntentPolicy) Decide(classification IntentClassification) IntentDecision {
	label := strings.TrimSpace(classification.Label)
	switch label {
	case "normal":
		return IntentDecision{Action: IntentActionAllow, Reason: "normal request"}
	case "security_education":
		return IntentDecision{Action: IntentActionAllow, Reason: "security education request"}
	case "security_defense":
		return IntentDecision{Action: IntentActionAllow, Reason: "security defense request"}
	case "unknown", "":
		return IntentDecision{Action: p.unknownAction, Reason: "unknown intent"}
	}
	if _, ok := p.blockedLabels[label]; ok {
		return IntentDecision{Action: IntentActionBlock, Reason: "blocked intent: " + label}
	}
	return IntentDecision{Action: IntentActionReview, Reason: "unclassified intent"}
}
