package guardrail

import (
	"regexp"
	"strings"

	"github.com/inwinter04/omniflux/internal/compliance"
)

// 阶段与检查类型是数据面返回给客户端的稳定标识。
const (
	StageInput  = "input"
	StageOutput = "output"

	CheckBlockedKeyword  = "blocked_keyword"
	CheckSecret          = "secret"
	CheckCustomRule      = "custom_rule"
	CheckPromptInjection = "prompt_injection"
)

// Hit 是一次命中；不含命中的原文。
type Hit struct {
	Check        string
	Rule         string
	KeywordIndex int
}

// RequestDecision 是输入侧的检查结果。
type RequestDecision struct {
	Blocked  *Hit
	Flagged  bool
	Redacted bool
}

type compiledRule struct {
	name       string
	action     string
	expression *regexp.Regexp
}

// Engine 保存一次编译后的策略，请求检查时不再重复编译正则。
type Engine struct {
	policy            Policy
	keywordExpression *regexp.Regexp
	customRules       []compiledRule
	piiChain          compliance.Chain
	secretDetector    compliance.Detector
}

func NewEngine(policy Policy) (*Engine, error) {
	engine := &Engine{policy: policy}
	if len(policy.BlockedKeywords) > 0 {
		quoted := make([]string, len(policy.BlockedKeywords))
		for index, keyword := range policy.BlockedKeywords {
			quoted[index] = "(" + regexp.QuoteMeta(keyword) + ")"
		}
		expression, err := regexp.Compile("(?i)" + strings.Join(quoted, "|"))
		if err != nil {
			return nil, err
		}
		engine.keywordExpression = expression
	}
	for _, rule := range policy.CustomRules {
		expression, err := regexp.Compile(rule.Pattern)
		if err != nil {
			return nil, err
		}
		engine.customRules = append(engine.customRules, compiledRule{
			name:       rule.Name,
			action:     rule.Action,
			expression: expression,
		})
	}
	engine.piiChain = compliance.Chain{Detectors: compliance.PIIDetectors()}
	engine.secretDetector = compliance.SecretDetector()
	return engine, nil
}

func (e *Engine) InputActive() bool {
	return e.policy.InputEnabled
}

func (e *Engine) OutputActive() bool {
	if !e.policy.OutputEnabled {
		return false
	}
	return len(e.policy.BlockedKeywords) > 0 || e.hasCustomRule(RuleActionBlock) || e.policy.SecretAction == SecretActionBlock
}

// InspectRequest 先按文本顺序做拦截和记录判断，确认没有拦截后再做输入脱敏。
func (e *Engine) InspectRequest(value any) RequestDecision {
	if !e.InputActive() {
		return RequestDecision{}
	}
	decision := RequestDecision{}
	WalkText(value, func(role string, slot *string) {
		if decision.Blocked != nil {
			return
		}
		text := *slot
		if e.policy.SecretAction == SecretActionBlock {
			if _, changed := e.secretDetector.Redact(text); changed {
				decision.Blocked = &Hit{Check: CheckSecret}
				return
			}
		}
		// 提示注入动作为“不处理”，或文本属于系统、助手角色时，不执行规则匹配。
		if e.policy.PromptInjectionAction != InjectionActionOff && !injectionRoleSkipped(role) && textMatchesInjection(text) {
			if e.policy.PromptInjectionAction == InjectionActionBlock {
				decision.Blocked = &Hit{Check: CheckPromptInjection}
				return
			}
			decision.Flagged = true
		}
		if hit := e.keywordHit(text); hit != nil {
			decision.Blocked = hit
			return
		}
		if hit := e.customRuleHit(text, RuleActionBlock); hit != nil {
			decision.Blocked = hit
		}
	})
	if decision.Blocked != nil {
		return decision
	}
	shouldRedact := e.policy.PIIRedaction || e.policy.SecretAction == SecretActionRedact || e.hasCustomRule(RuleActionRedact)
	if !shouldRedact {
		return decision
	}
	WalkText(value, func(_ string, slot *string) {
		if e.policy.PIIRedaction {
			redactedText, changed := e.piiChain.Redact(*slot)
			if changed {
				*slot = redactedText
				decision.Redacted = true
			}
		}
		if e.policy.SecretAction == SecretActionRedact {
			redactedText, changed := e.secretDetector.Redact(*slot)
			if changed {
				*slot = redactedText
				decision.Redacted = true
			}
		}
		for _, rule := range e.customRules {
			if rule.action != RuleActionRedact {
				continue
			}
			if rule.expression.MatchString(*slot) {
				*slot = rule.expression.ReplaceAllString(*slot, "[REDACTED]")
				decision.Redacted = true
			}
		}
	})
	return decision
}

// InspectOutput 只判断返回给客户端的完整文本是否需要拦截，不做输出脱敏。
func (e *Engine) InspectOutput(text string) *Hit {
	if !e.OutputActive() {
		return nil
	}
	if e.policy.SecretAction == SecretActionBlock {
		if _, changed := e.secretDetector.Redact(text); changed {
			return &Hit{Check: CheckSecret}
		}
	}
	if hit := e.keywordHit(text); hit != nil {
		return hit
	}
	return e.customRuleHit(text, RuleActionBlock)
}

func (e *Engine) keywordHit(text string) *Hit {
	if e.keywordExpression == nil {
		return nil
	}
	matches := e.keywordExpression.FindStringSubmatch(text)
	if matches == nil {
		return nil
	}
	for index := 0; index < len(e.policy.BlockedKeywords); index++ {
		if matches[index+1] != "" {
			return &Hit{Check: CheckBlockedKeyword, KeywordIndex: index}
		}
	}
	return nil
}

func (e *Engine) customRuleHit(text string, action string) *Hit {
	for _, rule := range e.customRules {
		if rule.action == action && rule.expression.MatchString(text) {
			return &Hit{Check: CheckCustomRule, Rule: rule.name}
		}
	}
	return nil
}

func (e *Engine) hasCustomRule(action string) bool {
	for _, rule := range e.customRules {
		if rule.action == action {
			return true
		}
	}
	return false
}

// 系统提示词和助手输出常包含防护说明，提示注入规则只针对用户输入判断。
func injectionRoleSkipped(role string) bool {
	switch role {
	case "system", "developer", "assistant":
		return true
	default:
		return false
	}
}
