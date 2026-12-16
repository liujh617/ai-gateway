package audit

import "testing"

func TestStaticIntentPolicyDecide(t *testing.T) {
	policy := NewStaticIntentPolicy([]string{
		"prompt_injection",
		"policy_bypass",
	}, IntentActionReview)

	tests := []struct {
		name   string
		input  IntentClassification
		action IntentAction
	}{
		{name: "normal", input: IntentClassification{Label: "normal"}, action: IntentActionAllow},
		{name: "education", input: IntentClassification{Label: "security_education"}, action: IntentActionAllow},
		{name: "defense", input: IntentClassification{Label: "security_defense"}, action: IntentActionAllow},
		{name: "blocked", input: IntentClassification{Label: "prompt_injection"}, action: IntentActionBlock},
		{name: "unknown", input: IntentClassification{Label: "unknown"}, action: IntentActionReview},
		{name: "other", input: IntentClassification{Label: "sensitive_data_access"}, action: IntentActionReview},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.Decide(tt.input); got.Action != tt.action {
				t.Fatalf("action = %q, want %q", got.Action, tt.action)
			}
		})
	}
}
