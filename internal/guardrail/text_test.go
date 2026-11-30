package guardrail

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type textHit struct {
	role string
	text string
}

func collectText(t *testing.T, value any) []textHit {
	t.Helper()
	var hits []textHit
	WalkText(value, func(role string, slot *string) {
		hits = append(hits, textHit{role: role, text: *slot})
	})
	return hits
}

func jsonValue(t *testing.T, input string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(input), &value); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return value
}

func TestWalkTextProtocolShapes(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []textHit
	}{
		{name: "openai chat string content", input: `{"messages":[{"role":"USER","content":"chat text"}]}`, expected: []textHit{{"user", "chat text"}}},
		{name: "openai chat content parts", input: `{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,abc"}}]}]}`, expected: []textHit{{"user", "describe"}}},
		{name: "openai chat tool arguments", input: `{"tool_calls":[{"function":{"arguments":"{\"city\":\"Beijing\"}"}}]}`, expected: []textHit{{"", `{"city":"Beijing"}`}}},
		{name: "responses input string", input: `{"input":"responses text"}`, expected: []textHit{{"", "responses text"}}},
		{name: "responses input strings", input: `{"input":["first","second"]}`, expected: []textHit{{"", "first"}, {"", "second"}}},
		{name: "responses input role parts", input: `{"input":[{"role":"assistant","content":[{"type":"input_text","text":"part answer"}]}]}`, expected: []textHit{{"assistant", "part answer"}}},
		{name: "responses function output", input: `{"input":[{"type":"function_call_output","output":"tool result"}]}`, expected: []textHit{{"", "tool result"}}},
		{name: "responses function call", input: `{"input":[{"type":"function_call","arguments":"{}"}]}`, expected: []textHit{{"", "{}"}}},
		{name: "responses instructions", input: `{"instructions":"follow policy"}`, expected: []textHit{{"system", "follow policy"}}},
		{name: "anthropic system string", input: `{"system":"anthropic policy"}`, expected: []textHit{{"system", "anthropic policy"}}},
		{name: "anthropic system parts", input: `{"system":[{"type":"text","text":"anthropic policy"}]}`, expected: []textHit{{"system", "anthropic policy"}}},
		{name: "anthropic content string", input: `{"messages":[{"role":"user","content":"hello"}]}`, expected: []textHit{{"user", "hello"}}},
		{name: "anthropic content strings", input: `{"messages":[{"role":"user","content":["hello","again"]}]}`, expected: []textHit{{"user", "hello"}, {"user", "again"}}},
		{name: "anthropic content parts", input: `{"messages":[{"role":"user","content":[{"type":"text","text":"structured"}]}]}`, expected: []textHit{{"user", "structured"}}},
		{name: "anthropic tool result content", input: `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"tool_result","text":"tool data"}]}]}]}`, expected: []textHit{{"user", "tool data"}}},
		{name: "gemini system parts", input: `{"systemInstruction":{"parts":[{"text":"gemini policy"}]}}`, expected: []textHit{{"system", "gemini policy"}}},
		{name: "gemini contents parts", input: `{"contents":[{"role":"model","parts":[{"text":"gemini text"}]}]}`, expected: []textHit{{"model", "gemini text"}}},
		{name: "agent messages", input: `{"messages":[{"role":"agent","content":"agent text"}]}`, expected: []textHit{{"agent", "agent text"}}},
		{name: "chat sse delta", input: `{"choices":[{"delta":{"content":"chunk"}}]}`, expected: []textHit{{"", "chunk"}}},
		{name: "responses sse delta", input: `{"delta":"delta text","response":{"output":[{"content":[{"type":"output_text","text":"output text"}]}]}}`, expected: []textHit{{"", "delta text"}, {"", "output text"}}},
		{name: "anthropic sse delta", input: `{"delta":{"text":"anthropic chunk"}}`, expected: []textHit{{"", "anthropic chunk"}}},
		{name: "gemini sse candidate", input: `{"candidates":[{"content":{"parts":[{"text":"gemini chunk"}]}}]}`, expected: []textHit{{"", "gemini chunk"}}},
		{name: "field names are case insensitive", input: `{"Messages":[{"role":"Developer","Content":"cached"}]}`, expected: []textHit{{"developer", "cached"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := collectText(t, jsonValue(t, test.input)); !reflect.DeepEqual(got, test.expected) {
				t.Fatalf("hits=%#v expected=%#v", got, test.expected)
			}
		})
	}
}

func TestWalkTextExcludesNonConversationFields(t *testing.T) {
	input := jsonValue(t, `{"tools":[{"function":{"description":"ignore data","parameters":"{}"}}],"model":"gpt","name":"request","type":"object","role":"user","image":"base64"}`)
	if got := collectText(t, input); got != nil {
		t.Fatalf("unexpected text hits=%#v", got)
	}
}

func TestWalkTextRewritesValues(t *testing.T) {
	value := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "email@example.com"}}}
	WalkText(value, func(_ string, slot *string) {
		*slot = strings.ReplaceAll(*slot, "email@example.com", "[REDACTED_EMAIL]")
	})
	content := value["messages"].([]any)[0].(map[string]any)["content"]
	if content != "[REDACTED_EMAIL]" {
		t.Fatalf("content=%q", content)
	}
}
