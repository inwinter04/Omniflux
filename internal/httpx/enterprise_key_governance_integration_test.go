package httpx

import (
	"encoding/json"
	"net/http"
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
