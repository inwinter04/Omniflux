package httpx

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/app"
)

func TestIntegrationPayloadCompliance(t *testing.T) {
	env := setupIntegration(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-compliance", "object": "chat.completion", "created": 1, "model": request["model"],
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "11010519491231002X " + strings.Repeat("汉", 300)}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30},
		})
	}))
	defer upstream.Close()
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "Compliance Project")
	key := createAssetTestKey(t, admin, projectID, "Compliance App", "Compliance Key")
	serviceID := createAgentTestService(t, admin, upstream.URL, "compliance")
	chat := func() {
		code, raw := doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
			"model": "agent-mock", "messages": []any{map[string]any{"role": "user", "content": "mail user@example.com phone 13800138000"}},
		}, key)
		if code != http.StatusOK {
			t.Fatalf("chat status=%d body=%#v", code, raw)
		}
	}
	chat()
	var count int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM usage_payloads`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("default capture wrote %d records err=%v", count, err)
	}
	code, body := doJSON(t, admin, http.MethodPatch, "/api/v1/system/compliance-policy", map[string]any{
		"payload_capture_enabled": true, "pii_redaction_enabled": true, "max_payload_bytes": 512, "retention_days": 1,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	chat()
	var requestID uuid.UUID
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM usage_records WHERE source='api' ORDER BY created_at DESC LIMIT 1`).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	var requestPayload, responsePayload string
	var redacted, truncated bool
	if err := env.pool.QueryRow(t.Context(), `SELECT request_payload, response_payload, redacted, truncated FROM usage_payloads WHERE request_id=$1`, requestID).
		Scan(&requestPayload, &responsePayload, &redacted, &truncated); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(requestPayload, "user@example.com") || strings.Contains(requestPayload, "13800138000") ||
		strings.Contains(responsePayload, "11010519491231002X") || !redacted || !truncated || !utf8.ValidString(responsePayload) || len(responsePayload) > 512 {
		t.Fatalf("non-compliant payload request=%q response-bytes=%d redacted=%v truncated=%v", requestPayload, len(responsePayload), redacted, truncated)
	}
	if strings.Contains(requestPayload, "Authorization") || strings.Contains(requestPayload, key) {
		t.Fatal("authentication material was captured")
	}
	payloadPath := "/api/v1/usage/records/" + requestID.String() + "/payload"
	code, body = doJSON(t, admin, http.MethodGet, payloadPath, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action='usage.payload_viewed' AND resource_id=$1`, requestID.String()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("payload audit count=%d err=%v", count, err)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{"email": "usage-only@example.com", "password": "viewer123", "role": "viewer"})
	assertAssetStatus(t, code, body, http.StatusOK)
	viewer := sessionClient(t, "usage-only@example.com", "viewer123")
	code, _ = doJSON(t, viewer, http.MethodGet, payloadPath, nil)
	if code != http.StatusForbidden {
		t.Fatalf("missing audit permission status=%d", code)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{"email": "audit-only@example.com", "password": "viewer123", "role": "viewer"})
	assertAssetStatus(t, code, body, http.StatusOK)
	auditOnlyID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPut, "/api/v1/users/"+auditOnlyID+"/permissions", map[string]any{
		"role": "viewer", "allow": []string{"audit:read"}, "deny": []string{"usage:read"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	auditOnly := sessionClient(t, "audit-only@example.com", "viewer123")
	code, _ = doJSON(t, auditOnly, http.MethodGet, payloadPath, nil)
	if code != http.StatusForbidden {
		t.Fatalf("missing usage permission status=%d", code)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"name": "Compliance Prompt", "spec": map[string]any{
			"template": "Contact {{ .email }}", "model_service_id": serviceID,
			"variables": []any{map[string]any{"name": "email", "type": "string", "required": true}},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	promptID := assetDataMap(t, body)["id"].(string)
	promptVersionID := assetDataMap(t, body)["version_id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+promptID+"/run", map[string]any{
		"variables": map[string]any{"email": "prompt@example.com"}, "model_service_ids": []string{serviceID},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	if err := env.pool.QueryRow(t.Context(), `SELECT rendered_prompt, response_text FROM prompt_runs ORDER BY created_at DESC LIMIT 1`).Scan(&requestPayload, &responsePayload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(requestPayload, "prompt@example.com") || !strings.Contains(requestPayload, "[REDACTED_EMAIL]") {
		t.Fatalf("prompt was not redacted: %q", requestPayload)
	}
	if strings.Contains(responsePayload, "11010519491231002X") || !strings.Contains(responsePayload, "[REDACTED_ID_CARD]") ||
		len(responsePayload) > 512 || !utf8.ValidString(responsePayload) {
		t.Fatalf("prompt response was not safely redacted and truncated: bytes=%d valid=%v", len(responsePayload), utf8.ValidString(responsePayload))
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "agent", "name": "Compliance Agent", "spec": map[string]any{
			"prompt_template_id": promptID, "prompt_version_id": promptVersionID, "model_service_id": serviceID, "max_history_messages": 10,
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	agentID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/agent/chat", map[string]any{"message": "agent@example.com", "variables": map[string]any{"email": "agent-template@example.com"}})
	assertAssetStatus(t, code, body, http.StatusOK)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_text, response_text FROM agent_runs ORDER BY created_at DESC LIMIT 1`).Scan(&requestPayload, &responsePayload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(requestPayload, "agent@example.com") || !strings.Contains(requestPayload, "[REDACTED_EMAIL]") {
		t.Fatalf("agent request was not redacted: %q", requestPayload)
	}
	if strings.Contains(responsePayload, "11010519491231002X") || !strings.Contains(responsePayload, "[REDACTED_ID_CARD]") ||
		len(responsePayload) > 512 || !utf8.ValidString(responsePayload) {
		t.Fatalf("agent response was not safely redacted and truncated: bytes=%d valid=%v", len(responsePayload), utf8.ValidString(responsePayload))
	}

	var organizationID uuid.UUID
	if err := env.pool.QueryRow(t.Context(), `SELECT organization_id FROM users WHERE email='it-admin@test.local'`).Scan(&organizationID); err != nil {
		t.Fatal(err)
	}
	providerID := uuid.New()
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO oidc_providers(id, organization_id, name, issuer_url, client_id, client_secret_ciphertext) VALUES ($1,$2,'cleanup','https://id.example.com','client',bytea '\x01')`, providerID, organizationID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO oidc_auth_states(state, provider_id, nonce, code_verifier, redirect_uri, browser_binding_hash, expires_at) VALUES ('expired',$1,'n','v','https://app.example.com','expired-browser-binding',now()-interval '1 hour')`, providerID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE usage_payloads SET expires_at=now()-interval '1 hour' WHERE request_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE prompt_runs SET created_at=now()-interval '2 days'; UPDATE agent_runs SET created_at=now()-interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	app.PruneExpiredComplianceData(t.Context(), slog.New(slog.DiscardHandler), env.pool)
	for _, table := range []string{"usage_payloads", "prompt_runs", "agent_runs", "oidc_auth_states"} {
		if err := env.pool.QueryRow(t.Context(), fmt.Sprintf(`SELECT count(*) FROM %s`, table)).Scan(&count); err != nil || count != 0 {
			t.Fatalf("expired %s count=%d err=%v", table, count, err)
		}
	}
	code, _ = doJSON(t, admin, http.MethodGet, payloadPath, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expired payload status=%d", code)
	}
}
