package guardrail

import (
	"strings"
	"testing"
)

func TestValidatePolicyErrors(t *testing.T) {
	valid := func() Policy {
		return Policy{
			SecretAction:          SecretActionRedact,
			PromptInjectionAction: InjectionActionFlag,
			BlockedKeywords:       []string{"blocked"},
			CustomRules:           []CustomRule{{Name: "rule", Pattern: "bad", Action: RuleActionBlock}},
		}
	}
	if err := Validate(valid()); err != nil {
		t.Fatalf("valid policy: %v", err)
	}
	tests := []struct {
		name             string
		change           func(policy *Policy)
		wantCode         string
		wantReason       string
		wantRule         string
		wantDetail       bool
		wantDetailSubstr string
	}{
		{name: "secret action", change: func(policy *Policy) { policy.SecretAction = "audit" }, wantCode: "GUARDRAIL_SECRET_ACTION_INVALID", wantReason: "secret-action-must-be-off-redact-or-block", wantRule: "", wantDetailSubstr: ""},
		{name: "injection action", change: func(policy *Policy) { policy.PromptInjectionAction = "warn" }, wantCode: "GUARDRAIL_INJECTION_ACTION_INVALID", wantReason: "prompt-injection-action-must-be-off-flag-or-block", wantRule: "", wantDetailSubstr: ""},
		{name: "too many keywords", change: func(policy *Policy) {
			policy.BlockedKeywords = make([]string, MaxBlockedKeywords+1)
			for index := range policy.BlockedKeywords {
				policy.BlockedKeywords[index] = "word"
			}
		}, wantCode: "GUARDRAIL_KEYWORDS_INVALID", wantReason: "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters", wantRule: "", wantDetailSubstr: ""},
		{name: "empty keyword", change: func(policy *Policy) { policy.BlockedKeywords = []string{""} }, wantCode: "GUARDRAIL_KEYWORDS_INVALID", wantReason: "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters", wantRule: "", wantDetailSubstr: ""},
		{name: "long keyword", change: func(policy *Policy) { policy.BlockedKeywords = []string{strings.Repeat("x", MaxKeywordLength+1)} }, wantCode: "GUARDRAIL_KEYWORDS_INVALID", wantReason: "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters", wantRule: "", wantDetailSubstr: ""},
		{name: "too many rules", change: func(policy *Policy) {
			policy.CustomRules = make([]CustomRule, MaxCustomRules+1)
			for index := range policy.CustomRules {
				policy.CustomRules[index] = CustomRule{Name: "rule", Pattern: "bad", Action: RuleActionBlock}
			}
		}, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "", wantDetail: true, wantDetailSubstr: "at most 100 custom rules are allowed"},
		{name: "empty rule name", change: func(policy *Policy) { policy.CustomRules[0].Name = "" }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "", wantDetail: true, wantDetailSubstr: "rule name must contain 1 to 100 characters"},
		{name: "long rule name", change: func(policy *Policy) { policy.CustomRules[0].Name = strings.Repeat("x", MaxRuleNameLength+1) }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: strings.Repeat("x", MaxRuleNameLength+1), wantDetail: true, wantDetailSubstr: "rule name must contain 1 to 100 characters"},
		{name: "empty rule pattern", change: func(policy *Policy) { policy.CustomRules[0].Pattern = "" }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "rule", wantDetail: true, wantDetailSubstr: "rule pattern must contain 1 to 500 characters"},
		{name: "long rule pattern", change: func(policy *Policy) { policy.CustomRules[0].Pattern = strings.Repeat("x", MaxRulePatternLength+1) }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "rule", wantDetail: true, wantDetailSubstr: "rule pattern must contain 1 to 500 characters"},
		{name: "invalid rule pattern", change: func(policy *Policy) { policy.CustomRules[0].Pattern = "[" }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "rule", wantDetail: true, wantDetailSubstr: "error parsing regexp"},
		{name: "invalid rule action", change: func(policy *Policy) { policy.CustomRules[0].Action = "flag" }, wantCode: "GUARDRAIL_RULES_INVALID", wantReason: "custom-rules-must-have-valid-name-pattern-and-action", wantRule: "rule", wantDetail: true, wantDetailSubstr: "rule action must be \"block\" or \"redact\", got \"flag\""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := valid()
			test.change(&policy)
			err := Validate(policy)
			if err == nil || err.Code != test.wantCode || err.Reason != test.wantReason || err.Rule != test.wantRule {
				t.Fatalf("error=%#v expected code=%s reason=%s rule=%s", err, test.wantCode, test.wantReason, test.wantRule)
			}
			if test.wantDetail && (err.Detail == "" || !strings.Contains(err.Detail, test.wantDetailSubstr)) {
				t.Fatalf("error detail=%q expected to contain %q", err.Detail, test.wantDetailSubstr)
			}
		})
	}
}

func TestNormalizedPolicy(t *testing.T) {
	normalized := Policy{
		InputEnabled:          true,
		OutputEnabled:         true,
		PIIRedaction:          true,
		SecretAction:          " redact ",
		PromptInjectionAction: " flag ",
		BlockedKeywords:       nil,
		CustomRules:           nil,
	}.Normalized()
	if normalized.SecretAction != SecretActionRedact || normalized.PromptInjectionAction != InjectionActionFlag {
		t.Fatalf("unexpected actions=%#v", normalized)
	}
	if normalized.BlockedKeywords == nil || len(normalized.BlockedKeywords) != 0 {
		t.Fatalf("keywords=%#v", normalized.BlockedKeywords)
	}
	if normalized.CustomRules == nil || len(normalized.CustomRules) != 0 {
		t.Fatalf("rules=%#v", normalized.CustomRules)
	}
	normalized = Policy{
		SecretAction:          " off ",
		PromptInjectionAction: " block ",
		BlockedKeywords:       []string{" spam "},
		CustomRules:           []CustomRule{{Name: " mask ", Pattern: " secret ", Action: " redact "}},
	}.Normalized()
	if normalized.SecretAction != SecretActionOff || normalized.PromptInjectionAction != InjectionActionBlock {
		t.Fatalf("unexpected actions=%#v", normalized)
	}
	if normalized.BlockedKeywords[0] != "spam" {
		t.Fatalf("keyword=%q", normalized.BlockedKeywords[0])
	}
	rule := normalized.CustomRules[0]
	if rule.Name != "mask" || rule.Pattern != "secret" || rule.Action != RuleActionRedact {
		t.Fatalf("rule=%#v", rule)
	}
}
