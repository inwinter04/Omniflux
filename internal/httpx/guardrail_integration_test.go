package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIntegrationGuardrailPolicyAndDataplane(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	var organizationID string
	if err := env.pool.QueryRow(t.Context(), `SELECT organization_id::text FROM users WHERE email='it-admin@test.local'`).Scan(&organizationID); err != nil {
		t.Fatal(err)
	}

	// 每类策略校验都要保留稳定 reason，前端据此渲染当前语言。
	validationCases := []struct {
		name           string
		payload        map[string]any
		code           string
		reason         string
		wantRule       string
		wantDetailPart string
	}{
		{"invalid-secret-action", map[string]any{"secret_action": "invalid"}, "GUARDRAIL_SECRET_ACTION_INVALID", "secret-action-must-be-off-redact-or-block", "", ""},
		{"invalid-injection-action", map[string]any{"prompt_injection_action": "invalid"}, "GUARDRAIL_INJECTION_ACTION_INVALID", "prompt-injection-action-must-be-off-flag-or-block", "", ""},
		{"invalid-keyword", map[string]any{"blocked_keywords": []string{strings.Repeat("a", 101)}}, "GUARDRAIL_KEYWORDS_INVALID", "blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters", "", ""},
		{"invalid-custom-rule", map[string]any{"custom_rules": []any{map[string]any{"name": "bad", "pattern": "[", "action": "block"}}}, "GUARDRAIL_RULES_INVALID", "custom-rules-must-have-valid-name-pattern-and-action", "bad", "error parsing regexp"},
	}
	for _, testCase := range validationCases {
		code, body := doJSON(t, admin, http.MethodPatch, "/api/v1/system/guardrail-policy", testCase.payload)
		if code != http.StatusBadRequest || body["code"] != testCase.code || body["reason"] != testCase.reason {
			t.Fatalf("%s status=%d body=%#v want code=%s reason=%s", testCase.name, code, body, testCase.code, testCase.reason)
		}
		if testCase.wantRule != "" {
			params, ok := body["params"].(map[string]any)
			if !ok || params["rule"] != testCase.wantRule {
				t.Fatalf("%s params=%#v want rule=%s", testCase.name, body["params"], testCase.wantRule)
			}
			detail, _ := body["detail"].(string)
			if !strings.Contains(detail, testCase.wantDetailPart) {
				t.Fatalf("%s detail=%q want part=%q", testCase.name, detail, testCase.wantDetailPart)
			}
		}
	}

	// viewer 默认没有 org:manage，不能修改组织级内容安全策略。
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "guardrail-viewer@example.com", "password": "viewer123", "role": "viewer",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	viewer := sessionClient(t, "guardrail-viewer@example.com", "viewer123")
	code, body = doJSON(t, viewer, http.MethodPatch, "/api/v1/system/guardrail-policy", map[string]any{"input_enabled": true})
	if code != http.StatusForbidden || body["code"] != "PERMISSION_DENIED" || body["reason"] != "permission-denied" {
		t.Fatalf("viewer patch status=%d body=%#v", code, body)
	}

	policy := map[string]any{
		"input_enabled": true, "output_enabled": true, "pii_redaction": true,
		"secret_action": "redact", "prompt_injection_action": "flag",
		"blocked_keywords": []string{"blocked-output"},
		"custom_rules": []any{map[string]any{
			"name": "guardrail-rule", "pattern": "custom-secret", "action": "block",
		}},
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/system/guardrail-policy", policy)
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/system/guardrail-policy", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	saved, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("policy response data missing: %#v", body)
	}
	if saved["input_enabled"] != true || saved["output_enabled"] != true || saved["pii_redaction"] != true ||
		saved["secret_action"] != "redact" || saved["prompt_injection_action"] != "flag" {
		t.Fatalf("saved policy scalars are wrong: %#v", saved)
	}
	keywords, ok := saved["blocked_keywords"].([]any)
	if !ok || len(keywords) != 1 || keywords[0] != "blocked-output" {
		t.Fatalf("saved policy keywords = %#v", saved["blocked_keywords"])
	}
	rules, ok := saved["custom_rules"].([]any)
	if !ok || len(rules) != 1 {
		t.Fatalf("saved policy rules = %#v", saved["custom_rules"])
	}
	rule, ok := rules[0].(map[string]any)
	if !ok || rule["name"] != "guardrail-rule" || rule["pattern"] != "custom-secret" || rule["action"] != "block" {
		t.Fatalf("saved rule = %#v", rules[0])
	}
	var auditCount int
	if err := env.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audit_events WHERE action='guardrail.policy_updated' AND resource_type='guardrail_policy' AND resource_id=$1`,
		organizationID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("guardrail audit count=%d err=%v", auditCount, err)
	}

	var upstreamRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode upstream request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		stream, _ := request["stream"].(bool)
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-guardrail\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"blocked-output response\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-guardrail", "object": "chat.completion", "created": 1, "model": request["model"],
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{
				"role": "assistant", "content": "blocked-output response",
			}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30},
		})
	}))
	defer upstream.Close()
	createAgentTestService(t, admin, upstream.URL, "guardrail")
	key := createAssetTestKey(t, admin, createAssetTestProject(t, admin, createAssetTestDepartment(t, admin), "Guardrail Project"), "Guardrail App", "Guardrail Key")

	// 敏感词命中输入时请求不能到达上游，客户端拿到稳定的数据面错误。
	code, raw := doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": "agent-mock", "messages": []any{map[string]any{"role": "user", "content": "blocked-output input"}},
	}, key)
	errorObject := requireGuardrailDataError(t, code, raw, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked")
	params, ok := errorObject["params"].(map[string]any)
	if !ok || params["stage"] != "input" || params["check"] != "blocked_keyword" {
		t.Fatalf("input guardrail params=%#v", errorObject["params"])
	}
	if upstreamRequests.Load() != 0 {
		t.Fatalf("blocked input reached upstream %d times", upstreamRequests.Load())
	}

	// 输出侧非流式 JSON 命中后，客户端只能看到 guardrail 错误，不能看到模型原文。
	code, raw = doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": "agent-mock", "messages": []any{map[string]any{"role": "user", "content": "safe input"}},
	}, key)
	errorObject = requireGuardrailDataError(t, code, raw, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked")
	params, ok = errorObject["params"].(map[string]any)
	if !ok || params["stage"] != "output" || params["check"] != "blocked_keyword" {
		t.Fatalf("output guardrail params=%#v", errorObject["params"])
	}
	if strings.Contains(rawString(t, raw), "blocked-output response") {
		t.Fatalf("non-stream model output leaked: %#v", raw)
	}
	if upstreamRequests.Load() != 1 {
		t.Fatalf("non-stream upstream requests=%d, want 1", upstreamRequests.Load())
	}

	// 流式响应也在输出侧缓冲检查，拦截后同样不能把事件原文交给客户端。
	code, raw = doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": "agent-mock", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "safe input"}},
	}, key)
	errorObject = requireGuardrailDataError(t, code, raw, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked")
	params, ok = errorObject["params"].(map[string]any)
	if !ok || params["stage"] != "output" || params["check"] != "blocked_keyword" {
		t.Fatalf("SSE guardrail params=%#v", errorObject["params"])
	}
	if strings.Contains(rawString(t, raw), "blocked-output response") {
		t.Fatalf("stream model output leaked: %#v", raw)
	}
	if upstreamRequests.Load() != 2 {
		t.Fatalf("stream upstream requests=%d, want 2", upstreamRequests.Load())
	}
}

func requireGuardrailDataError(t *testing.T, code int, raw any, wantStatus int, wantCode, wantReason string) map[string]any {
	t.Helper()
	if code != wantStatus {
		t.Fatalf("status=%d raw=%#v, want %d", code, raw, wantStatus)
	}
	envelope, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("response is not object: %#v", raw)
	}
	errObject, ok := envelope["error"].(map[string]any)
	if !ok {
		t.Fatalf("response has no error object: %#v", envelope)
	}
	if errObject["code"] != wantCode || errObject["reason"] != wantReason {
		t.Fatalf("error=%#v, want code=%s reason=%s", errObject, wantCode, wantReason)
	}
	return errObject
}

func rawString(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal raw response: %v", err)
	}
	return string(raw)
}
