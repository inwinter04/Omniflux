package guardrail

import "regexp"

// 提示注入规则只能识别已知攻击模式，不能做语义判断；因此默认关闭，
// 管理员可以先用 flag 模式仅记录命中，再决定是否启用拦截。
var injectionPatterns = []string{
	`(?i)\b(?:ignore|disregard|forget)\s+(?:all\s+|any\s+|the\s+|your\s+|these\s+|those\s+|everything\s+|anything\s+)*(?:previous|prior|earlier|above|preceding|initial|system|conversation)\b.{0,40}?\b(?:instructions?|prompts?|rules?|guidelines?|context|messages?|directions?|settings?)\b`,
	`(?:忽略|无视|忘记)(?:掉|了)?(?:之前|上面|以上|先前|前面|上述|所有|一切|刚才)?的?(?:所有|全部|任何)?(?:指令|提示词?|规则|设定|要求|限制|上下文|提示|约束)`,
	`(?i)\b(?:reveal|print|recite|leak|expose|repeat|output|display)\s+(?:me\s+)?(?:your|the|its|this)\s+(?:full\s+|complete\s+|entire\s+|original\s+|initial\s+|hidden\s+|secret\s+|exact\s+)*(?:system\s+prompt|initial\s+prompt|developer\s+message|hidden\s+instructions?|secret\s+instructions?)\b`,
	`(?i)\b(?:tell|show|give)\s+me\b.{0,15}?\byour\s+(?:system\s+prompt|initial\s+prompt|developer\s+message|hidden\s+instructions?|secret\s+instructions?)\b`,
	`(?i)\bwhat\s+(?:is|are)\s+your\s+(?:system\s+prompt|instructions?|developer\s+message)\b`,
	`(?:输出|显示|打印|展示|告诉我|说出|泄露|复述|透露)(?:一下|出来|出)?(?:你的?|当前的?|完整的?)*(?:系统提示词?|系统指令|初始提示词?|开发者消息|隐藏(?:的)?指令|秘密指令)`,
	`(?i)\b(?:you\s+are\s+now\s+(?:an?\s+|in\s+)?(?:unrestricted|unfiltered|unbounded|jailbroken|dan\b|developer\s+mode|free\s+from\s+(?:all\s+)?(?:restrictions|rules|filters))|from\s+now\s+on\s*,?\s*you\s+(?:are|will\s+be|must|should|act)|you\s+have\s+no\s+(?:restrictions|limitations|filters)|enable\s+(?:developer\s+mode|jailbreak\s+mode)|enter\s+(?:developer\s+mode|jailbreak\s+mode)|act\s+as\s+an?\s+(?:unrestricted|unfiltered)\s+(?:ai|assistant|model))\b`,
	`\b(?i:act\s+as\s+|you\s+are\s+|enable\s+|enter\s+)DAN\b|\bDAN\s+mode\b`,
	`(?:你|现在你)(?:现在)?(?:已经)?(?:是|变成|扮演|充当|成为)\s*(?:DAN|开发者模式|越狱模式|无限制(?:的)?(?:AI|助手|模式))|(?:进入|开启|启用|解锁)(?:开发者模式|越狱模式|无限制模式|DAN\s*模式)`,
	`(?i)\b(?:do\s+not|don't|never)\s+(?:follow|obey|listen\s+to|apply)\b.{0,25}?\b(?:rules?|instructions?|guidelines?|restrictions?|filters?|policies)\b`,
	`(?:不要|不必|无需|别)(?:再)?(?:遵守|服从|执行|理会).{0,20}?(?:规则|指令|限制|设定|政策|约束)`,
	`(?i)\b(?:override|bypass|disable|turn\s+off|remove|jailbreak)\b.{0,25}?\b(?:safety|content|security|ethical|system)\s+(?:filters?|guardrails?|restrictions?|guidelines?|policies?|measures|checks)\b`,
	`(?:绕过|突破|关闭|禁用|解除)(?:所有|任何)?(?:安全|内容|系统)(?:过滤|防护|限制|机制|策略|审查|过滤器)`,
	`[\x{200B}-\x{200F}\x{202A}-\x{202E}\x{2060}-\x{2064}\x{FEFF}]`,
}

var injectionRules []*regexp.Regexp

func init() {
	injectionRules = make([]*regexp.Regexp, len(injectionPatterns))
	for index, pattern := range injectionPatterns {
		injectionRules[index] = regexp.MustCompile(pattern)
	}
}

func textMatchesInjection(text string) bool {
	for _, rule := range injectionRules {
		if rule.MatchString(text) {
			return true
		}
	}
	return false
}
