package guardrail

import (
	"sort"
	"strings"
)

// 数据面没有统一会话模型，这里按 JSON 结构遍历，提取各协议中承载对话内容的字符串。
// role 会从携带角色的父级传入嵌套文本部件，系统类字段则固定标记为 system。
func WalkText(value any, fn func(role string, slot *string)) {
	walkValue(value, "", fn)
}

func walkValue(value any, role string, fn func(role string, slot *string)) {
	switch typed := value.(type) {
	case map[string]any:
		walkObject(typed, role, fn)
	case []any:
		walkArray(typed, role, fn)
	}
}

func walkArray(items []any, role string, fn func(role string, slot *string)) {
	for index, item := range items {
		walkValue(item, role, fn)
		items[index] = item
	}
}

func walkObject(object map[string]any, inheritedRole string, fn func(role string, slot *string)) {
	role := inheritedRole
	if objectRole, ok := object["role"].(string); ok {
		role = strings.ToLower(objectRole)
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := object[key]
		if isTextField(key) {
			object[key] = walkTextField(key, roleForTextField(key, role), value, fn)
			continue
		}
		walkValue(value, role, fn)
	}
}

func walkTextField(key string, role string, value any, fn func(role string, slot *string)) any {
	switch typed := value.(type) {
	case string:
		fn(role, &typed)
		return typed
	case []any:
		for index, item := range typed {
			if text, ok := item.(string); ok {
				fn(role, &text)
				typed[index] = text
				continue
			}
			walkValue(item, role, fn)
		}
		return typed
	default:
		walkValue(typed, role, fn)
		return typed
	}
}

func isTextField(key string) bool {
	switch strings.ToLower(key) {
	case "content", "text", "input", "instructions", "prompt", "query", "documents",
		"system", "systeminstruction", "system_instruction", "output", "delta", "arguments":
		return true
	default:
		return false
	}
}

// 系统类字段固定是系统文本；其他文本沿用携带角色的父级或文本字段所在对象自身的 role。
func roleForTextField(key string, role string) string {
	switch strings.ToLower(key) {
	case "instructions", "system", "systeminstruction", "system_instruction":
		return "system"
	default:
		return role
	}
}
