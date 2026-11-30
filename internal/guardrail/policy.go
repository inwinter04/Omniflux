package guardrail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 动作取值是稳定标识，管理台按标识渲染当前语言的文案。
const (
	SecretActionOff    = "off"
	SecretActionRedact = "redact"
	SecretActionBlock  = "block"

	InjectionActionOff   = "off"
	InjectionActionFlag  = "flag"
	InjectionActionBlock = "block"

	RuleActionBlock  = "block"
	RuleActionRedact = "redact"

	MaxBlockedKeywords   = 500
	MaxKeywordLength     = 100
	MaxCustomRules       = 100
	MaxRuleNameLength    = 100
	MaxRulePatternLength = 500
)

// CustomRule 是管理员自定义的正则规则：命中后拦截（block）或脱敏（redact）。
type CustomRule struct {
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
}

// Policy 是组织级内容安全策略。没有配置行的组织使用 DefaultPolicy，即全部关闭。
type Policy struct {
	InputEnabled          bool         `json:"input_enabled"`
	OutputEnabled         bool         `json:"output_enabled"`
	PIIRedaction          bool         `json:"pii_redaction"`
	SecretAction          string       `json:"secret_action"`
	PromptInjectionAction string       `json:"prompt_injection_action"`
	BlockedKeywords       []string     `json:"blocked_keywords"`
	CustomRules           []CustomRule `json:"custom_rules"`
	UpdatedBy             *string      `json:"updated_by"`
	UpdatedAt             time.Time    `json:"updated_at"`
}

// DefaultPolicy 返回全部关闭的策略：未配置的组织不受 Guardrails 影响。
func DefaultPolicy() Policy {
	return Policy{
		SecretAction:          SecretActionOff,
		PromptInjectionAction: InjectionActionOff,
		BlockedKeywords:       []string{},
		CustomRules:           []CustomRule{},
	}
}

// LoadPolicy 读取组织的内容安全策略；没有配置行时返回默认值。
func LoadPolicy(ctx context.Context, pool *pgxpool.Pool, organizationID uuid.UUID) (Policy, error) {
	policy := DefaultPolicy()
	var updatedBy *uuid.UUID
	var blockedKeywords, customRules []byte
	err := pool.QueryRow(ctx, `
		SELECT input_enabled, output_enabled, pii_redaction, secret_action, prompt_injection_action,
			blocked_keywords, custom_rules, updated_by, updated_at
		FROM guardrail_policies WHERE organization_id = $1
	`, organizationID).Scan(&policy.InputEnabled, &policy.OutputEnabled, &policy.PIIRedaction, &policy.SecretAction,
		&policy.PromptInjectionAction, &blockedKeywords, &customRules, &updatedBy, &policy.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPolicy(), nil
	}
	if err != nil {
		return DefaultPolicy(), err
	}
	if err := json.Unmarshal(blockedKeywords, &policy.BlockedKeywords); err != nil {
		return DefaultPolicy(), err
	}
	if err := json.Unmarshal(customRules, &policy.CustomRules); err != nil {
		return DefaultPolicy(), err
	}
	if policy.BlockedKeywords == nil {
		policy.BlockedKeywords = []string{}
	}
	if policy.CustomRules == nil {
		policy.CustomRules = []CustomRule{}
	}
	if updatedBy != nil {
		value := updatedBy.String()
		policy.UpdatedBy = &value
	}
	return policy, nil
}

// Normalized 返回去掉首尾空白、空列表补成空切片后的副本；保存策略和生成审计快照都用它。
func (p Policy) Normalized() Policy {
	normalized := p
	normalized.SecretAction = strings.TrimSpace(p.SecretAction)
	normalized.PromptInjectionAction = strings.TrimSpace(p.PromptInjectionAction)
	normalized.BlockedKeywords = make([]string, 0, len(p.BlockedKeywords))
	for _, keyword := range p.BlockedKeywords {
		normalized.BlockedKeywords = append(normalized.BlockedKeywords, strings.TrimSpace(keyword))
	}
	normalized.CustomRules = make([]CustomRule, 0, len(p.CustomRules))
	for _, rule := range p.CustomRules {
		normalized.CustomRules = append(normalized.CustomRules, CustomRule{
			Name:    strings.TrimSpace(rule.Name),
			Pattern: strings.TrimSpace(rule.Pattern),
			Action:  strings.TrimSpace(rule.Action),
		})
	}
	return normalized
}

// ValidationError 是保存策略时的校验错误；Code 与 Reason 属于管理面错误契约，Rule 与 Detail 帮助定位具体自定义规则问题。
type ValidationError struct {
	Code   string
	Reason string
	Rule   string
	Detail string
}

func (e *ValidationError) Error() string {
	message := e.Code + ": " + e.Reason
	if e.Rule != "" {
		message += "; rule=" + e.Rule
	}
	if e.Detail != "" {
		message += "; detail=" + e.Detail
	}
	return message
}

// Validate 检查策略能否保存与编译。入参应当已经过 Normalized。
func Validate(p Policy) *ValidationError {
	switch p.SecretAction {
	case SecretActionOff, SecretActionRedact, SecretActionBlock:
	default:
		return &ValidationError{Code: "GUARDRAIL_SECRET_ACTION_INVALID", Reason: "secret-action-must-be-off-redact-or-block"}
	}
	switch p.PromptInjectionAction {
	case InjectionActionOff, InjectionActionFlag, InjectionActionBlock:
	default:
		return &ValidationError{Code: "GUARDRAIL_INJECTION_ACTION_INVALID", Reason: "prompt-injection-action-must-be-off-flag-or-block"}
	}
	if len(p.BlockedKeywords) > MaxBlockedKeywords {
		return &ValidationError{Code: "GUARDRAIL_KEYWORDS_INVALID", Reason: "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters"}
	}
	for _, keyword := range p.BlockedKeywords {
		if length := utf8.RuneCountInString(keyword); length < 1 || length > MaxKeywordLength {
			return &ValidationError{Code: "GUARDRAIL_KEYWORDS_INVALID", Reason: "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters"}
		}
	}
	if len(p.CustomRules) > MaxCustomRules {
		return &ValidationError{
			Code:   "GUARDRAIL_RULES_INVALID",
			Reason: "custom-rules-must-have-valid-name-pattern-and-action",
			Detail: fmt.Sprintf("at most %d custom rules are allowed", MaxCustomRules),
		}
	}
	for _, rule := range p.CustomRules {
		nameLength := utf8.RuneCountInString(rule.Name)
		patternLength := utf8.RuneCountInString(rule.Pattern)
		if nameLength < 1 || nameLength > MaxRuleNameLength {
			return &ValidationError{
				Code:   "GUARDRAIL_RULES_INVALID",
				Reason: "custom-rules-must-have-valid-name-pattern-and-action",
				Rule:   strings.TrimSpace(rule.Name),
				Detail: fmt.Sprintf("rule name must contain 1 to %d characters", MaxRuleNameLength),
			}
		}
		if patternLength < 1 || patternLength > MaxRulePatternLength {
			return &ValidationError{
				Code:   "GUARDRAIL_RULES_INVALID",
				Reason: "custom-rules-must-have-valid-name-pattern-and-action",
				Rule:   strings.TrimSpace(rule.Name),
				Detail: fmt.Sprintf("rule pattern must contain 1 to %d characters", MaxRulePatternLength),
			}
		}
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return &ValidationError{
				Code:   "GUARDRAIL_RULES_INVALID",
				Reason: "custom-rules-must-have-valid-name-pattern-and-action",
				Rule:   strings.TrimSpace(rule.Name),
				Detail: err.Error(),
			}
		}
		switch rule.Action {
		case RuleActionBlock, RuleActionRedact:
		default:
			return &ValidationError{
				Code:   "GUARDRAIL_RULES_INVALID",
				Reason: "custom-rules-must-have-valid-name-pattern-and-action",
				Rule:   strings.TrimSpace(rule.Name),
				Detail: fmt.Sprintf("rule action must be %q or %q, got %q", RuleActionBlock, RuleActionRedact, rule.Action),
			}
		}
	}
	return nil
}
