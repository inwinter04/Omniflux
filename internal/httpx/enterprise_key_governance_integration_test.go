package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestIntegrationAPIKeyGovernance(t *testing.T) {
	setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "Governance Project")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/applications", map[string]any{"name": "Governance App", "project_id": projectID})
	assertAssetStatus(t, code, body, http.StatusOK)
	applicationID := assetDataMap(t, body)["id"].(string)
	code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "Invalid RPM", "project_id": projectID, "application_id": applicationID,
		"expires_at": time.Now().Add(time.Hour).Format(time.RFC3339), "rate_limit_per_min": 0,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("non-positive RPM with valid expiration status=%d, want 400", code)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "Governed Key", "project_id": projectID, "application_id": applicationID,
		"allowed_cidrs": []string{"203.0.113.8", "2001:db8::/32"}, "max_concurrency": 1,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	key := assetDataMap(t, body)["key"].(string)
	keyID := assetDataMap(t, body)["id"].(string)
	status, response := doDataJSONWithClientIP(t, "/v1/models", key, "198.51.100.9")
	if status != http.StatusForbidden {
		t.Fatalf("denied IP status=%d body=%#v", status, response)
	}
	status, response = doDataJSONWithClientIP(t, "/v1/models", key, "203.0.113.8")
	if status != http.StatusOK {
		t.Fatalf("allowed IP status=%d body=%#v", status, response)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/api-keys/"+keyID, map[string]any{"max_concurrency": 0})
	if code != http.StatusBadRequest {
		t.Fatalf("zero concurrency status=%d, want 400", code)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/api-keys/"+keyID, map[string]any{"allowed_cidrs": []string{"invalid"}})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid CIDR status=%d, want 400", code)
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/api-keys/"+keyID, map[string]any{"max_concurrency": nil, "allowed_cidrs": nil})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/api-keys", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	keys := body["data"].([]any)
	if len(keys) != 1 {
		t.Fatalf("key list=%#v", keys)
	}
	item := keys[0].(map[string]any)
	if item["max_concurrency"] != nil || len(item["allowed_cidrs"].([]any)) != 0 {
		t.Fatalf("tri-state clear failed: %#v", item)
	}
}

func doDataJSONWithClientIP(t *testing.T, path, key, ip string) (int, any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, itEnv.base()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Forwarded-For", ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func TestIntegrationAPIKeyTrustedProxy(t *testing.T) {
	allowedIP := "203.0.113.8"

	// 直连地址不在可信列表时，请求头里的允许 IP 不能影响 API Key 白名单。
	outerOnly := []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	setupIntegrationWithTrustedProxies(t, outerOnly)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "Trusted Proxy Project")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/applications", map[string]any{"name": "Trusted Proxy App", "project_id": projectID})
	assertAssetStatus(t, code, body, http.StatusOK)
	applicationID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "Trusted Proxy Direct Key", "project_id": projectID, "application_id": applicationID,
		"allowed_cidrs": []string{allowedIP},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	key := assetDataMap(t, body)["key"].(string)
	status, response := doDataJSONWithClientIP(t, "/v1/models", key, allowedIP)
	if status != http.StatusForbidden {
		t.Fatalf("forged direct header status=%d body=%#v", status, response)
	}

	// 管理面审计也必须使用直连地址，而不是可伪造的 XFF 最左项。
	code, _ = doJSONWithForwardedFor(t, &http.Client{}, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"email": "it-admin@test.local", "password": "it-admin-password-123456"}, allowedIP)
	if code != http.StatusOK {
		t.Fatalf("login with forged forwarded IP status=%d", code)
	}
	if got := latestLoginIP(t, "it-admin@test.local"); got != "127.0.0.1" {
		t.Fatalf("untrusted login audit IP=%q, want 127.0.0.1", got)
	}

	// 最外层直连可信时，XFF 的最后一项可以归因为真实客户端。
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	setupIntegrationWithTrustedProxies(t, loopback)
	admin = sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID = createAssetTestDepartment(t, admin)
	projectID = createAssetTestProject(t, admin, departmentID, "Trusted Proxy Project")
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/applications", map[string]any{"name": "Trusted Proxy App", "project_id": projectID})
	assertAssetStatus(t, code, body, http.StatusOK)
	applicationID = assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "Trusted Proxy Forwarded Key", "project_id": projectID, "application_id": applicationID,
		"allowed_cidrs": []string{allowedIP},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	key = assetDataMap(t, body)["key"].(string)
	status, response = doDataJSONWithClientIP(t, "/v1/models", key, allowedIP)
	if status != http.StatusOK {
		t.Fatalf("trusted proxy forwarded IP status=%d body=%#v", status, response)
	}
	code, _ = doJSONWithForwardedFor(t, &http.Client{}, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"email": "it-admin@test.local", "password": "it-admin-password-123456"}, allowedIP)
	if code != http.StatusOK {
		t.Fatalf("login through trusted proxy status=%d", code)
	}
	if got := latestLoginIP(t, "it-admin@test.local"); got != allowedIP {
		t.Fatalf("trusted login audit IP=%q, want %q", got, allowedIP)
	}

	// 右往左跳过链内可信代理，最左侧伪造项必须被首个不可信项截断。
	multiProxy := []netip.Prefix{
		netip.MustParsePrefix("127.0.0.1/32"),
		netip.MustParsePrefix("198.51.100.10/32"),
	}
	setupIntegrationWithTrustedProxies(t, multiProxy)
	admin = sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID = createAssetTestDepartment(t, admin)
	projectID = createAssetTestProject(t, admin, departmentID, "Trusted Proxy Project")
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/applications", map[string]any{"name": "Trusted Proxy App", "project_id": projectID})
	assertAssetStatus(t, code, body, http.StatusOK)
	applicationID = assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "Trusted Proxy Chain Key", "project_id": projectID, "application_id": applicationID,
		"allowed_cidrs": []string{allowedIP},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	key = assetDataMap(t, body)["key"].(string)
	forwarded := "203.0.113.7," + allowedIP + ",198.51.100.10"
	status, response = doDataJSONWithClientIP(t, "/v1/models", key, forwarded)
	if status != http.StatusOK {
		t.Fatalf("multi-proxy forwarded IP status=%d body=%#v", status, response)
	}
}

func doJSONWithForwardedFor(t *testing.T, client *http.Client, method, path string, payload any, ip string) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req, err := http.NewRequest(method, itEnv.base()+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", ip)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	envelope := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("%s %s decode: %v", method, path, err)
	}
	return resp.StatusCode, envelope
}

func latestLoginIP(t *testing.T, email string) string {
	t.Helper()
	var ip string
	err := itEnv.pool.QueryRow(context.Background(), `
		SELECT host(a.ip_address)
		FROM audit_events a
		JOIN users u ON u.id = a.actor_user_id
		WHERE a.action = 'auth.login' AND u.email = $1
		ORDER BY a.created_at DESC
		LIMIT 1
	`, email).Scan(&ip)
	if err != nil {
		t.Fatalf("latest login audit IP: %v", err)
	}
	return ip
}
