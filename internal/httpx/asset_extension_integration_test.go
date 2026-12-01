package httpx

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/vault"
)

func extensionDataSourceSpec(baseURL string) map[string]any {
	return map[string]any{
		"type":           "http_api",
		"description":    "extension test data source",
		"mode":           "readonly",
		"connection":     map[string]any{"base_url": baseURL},
		"exposed_tables": []any{},
		"query_policy":   map[string]any{"allow_select_only": true, "max_rows": 100, "timeout_seconds": 5},
		"governance":     map[string]any{"data_classification": "internal", "region": "cn-north-1", "retention_days": 30},
	}
}

func extensionKnowledgeSpec() map[string]any {
	return map[string]any{
		"description":   "extension test knowledge base",
		"backend":       "external",
		"retrieval_url": "https://retrieval.example.local/search",
		"chunking":      map[string]any{"strategy": "semantic", "max_tokens": 512, "overlap_tokens": 64},
		"vector_store":  map[string]any{"type": "pgvector", "collection": "extension-test"},
		"sources":       []any{map[string]any{"type": "markdown", "ref": "handbook"}},
		"governance":    map[string]any{"data_classification": "internal", "region": "cn-north-1", "retention_days": 180},
	}
}

func extensionPluginSpec() map[string]any {
	return map[string]any{
		"type":        "tool",
		"description": "extension test plugin",
		"runtime": map[string]any{
			"type": "external_http", "endpoint": "https://plugins.example.local/invoice", "timeout_seconds": 3,
		},
		"capabilities": []any{"network:plugins.example.local", "secret:invoice:read"},
		"permissions":  map[string]any{"allow_projects": []any{}, "deny_actions": []any{}},
		"security":     map[string]any{"signed_by": "platform", "scan_required": true, "license": "MIT"},
		"metering":     map[string]any{"billable": false, "metric": "", "cost_center": ""},
		"audit":        map[string]any{"log_invocations": true, "log_parameters": false, "log_results": true},
	}
}

func extensionSpec(assetType string, httpURL string) map[string]any {
	switch assetType {
	case "datasource":
		return extensionDataSourceSpec(httpURL)
	case "knowledge_base":
		return extensionKnowledgeSpec()
	case "plugin":
		return extensionPluginSpec()
	default:
		panic("unsupported asset type")
	}
}

func assertAssetNoPlaintext(t *testing.T, body map[string]any, values ...string) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range values {
		if strings.Contains(string(raw), value) {
			t.Fatalf("response contains secret value: %s", string(raw))
		}
	}
}

func extensionAuditCount(t *testing.T, assetID string) int {
	t.Helper()
	var count int
	if err := itEnv.pool.QueryRow(t.Context(), `
		SELECT count(*) FROM audit_events
		WHERE resource_id = $1 AND action IN
		      ('asset.created','asset.draft_created','asset.published','asset.rolled_back','asset.status_changed')
	`, assetID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func runExtensionAssetLifecycle(t *testing.T, admin *http.Client, assetType string, spec map[string]any) string {
	t.Helper()
	name := "Extension " + assetType
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": assetType, "name": name, "description": "extension lifecycle", "spec": spec,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	assetID := assetDataMap(t, body)["id"].(string)
	version1 := assetDataMap(t, body)["version_id"].(string)

	expectedSubtypes := map[string]string{
		"datasource": "http_api", "knowledge_base": "external", "plugin": "tool",
	}
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets?type="+assetType, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	items := body["data"].([]any)
	if len(items) != 1 {
		t.Fatalf("%s list = %#v", assetType, body["data"])
	}
	if listSubtype := items[0].(map[string]any)["subtype"]; listSubtype != expectedSubtypes[assetType] {
		t.Fatalf("%s list subtype = %#v, want %s", assetType, listSubtype, expectedSubtypes[assetType])
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/publish", map[string]any{"version_id": version1})
	assertAssetStatus(t, code, body, http.StatusOK)

	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/assets/"+assetID, map[string]any{
		"name": name, "description": "extension v2", "spec": spec, "expected_version": 1,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	version2 := assetDataMap(t, body)["version_id"].(string)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/publish", map[string]any{"version_id": version2})
	assertAssetStatus(t, code, body, http.StatusOK)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/rollback", map[string]any{
		"version_id": version1, "expected_version": 2,
	})
	assertAssetStatus(t, code, body, http.StatusOK)

	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/assets/"+assetID+"/status", map[string]any{"status": "disabled"})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/assets/"+assetID+"/status", map[string]any{"status": "published"})
	assertAssetStatus(t, code, body, http.StatusOK)

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets/"+assetID+"/versions/diff?from="+version1+"&to="+version2, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if assetDataMap(t, body)["asset_type"] != assetType {
		t.Fatalf("diff asset type = %#v", body["data"])
	}

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets/"+assetID, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	detail := assetDataMap(t, body)
	if len(detail["versions"].([]any)) != 3 {
		t.Fatalf("%s versions = %#v", assetType, detail["versions"])
	}
	if detail["secret_fields"] == nil {
		t.Fatalf("%s secret fields = %#v, want array", assetType, detail["secret_fields"])
	}
	if detail["subtype"] != expectedSubtypes[assetType] {
		t.Fatalf("%s detail subtype = %#v, want %s", assetType, detail["subtype"], expectedSubtypes[assetType])
	}

	if got := extensionAuditCount(t, assetID); got != 7 {
		t.Fatalf("%s lifecycle audits = %d, want 7", assetType, got)
	}
	return assetID
}

func TestIntegrationAssetExtension(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	reachableServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(reachableServer.Close)
	unreachableServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	unreachableURL := unreachableServer.URL
	unreachableServer.Close()

	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "Asset Extension Project")

	assetIDs := map[string]string{}
	for _, assetType := range []string{"datasource", "knowledge_base", "plugin"} {
		assetIDs[assetType] = runExtensionAssetLifecycle(t, admin, assetType, extensionSpec(assetType, reachableServer.URL))
		code, body := doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetIDs[assetType]+"/grants", map[string]any{
			"subject_type": "project", "subject_id": projectID, "actions": []string{"read", "invoke"},
		})
		assertAssetStatus(t, code, body, http.StatusOK)
	}

	// 配置校验覆盖必填、枚举、URL 和不存在的模型服务。
	dsType := extensionDataSourceSpec(reachableServer.URL)
	dsType["type"] = ""
	dsMode := extensionDataSourceSpec(reachableServer.URL)
	dsMode["mode"] = "admin"
	kbURL := extensionKnowledgeSpec()
	kbURL["retrieval_url"] = "ftp://retrieval"
	kbModel := extensionKnowledgeSpec()
	kbModel["embedding_model_service_id"] = uuid.NewString()
	invalidCases := []struct {
		name       string
		assetType  string
		spec       map[string]any
		wantReason string
	}{
		{name: "datasource type required", assetType: "datasource", spec: dsType, wantReason: "asset-config-type-required"},
		{name: "datasource mode invalid", assetType: "datasource", spec: dsMode, wantReason: "asset-config-type-invalid"},
		{name: "knowledge retrieval URL", assetType: "knowledge_base", spec: kbURL, wantReason: "asset-config-url-invalid"},
		{name: "knowledge model missing", assetType: "knowledge_base", spec: kbModel, wantReason: "asset-config-model-service-not-found"},
	}
	for _, test := range invalidCases {
		t.Run(test.name, func(t *testing.T) {
			code, body := doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
				"asset_type": test.assetType, "name": "Invalid " + test.name, "spec": test.spec,
			})
			if code != http.StatusBadRequest || body["code"] != "ASSET_CONFIG_INVALID" || body["reason"] != test.wantReason {
				t.Fatalf("invalid config status = %d body = %#v, want %s", code, body, test.wantReason)
			}
		})
	}

	// 密钥按资产保存当前值,只在响应中返回字段名;省略保留、空串删除。
	dataSourceID := assetIDs["datasource"]
	code, body := doJSON(t, admin, http.MethodPut, "/api/v1/assets/"+dataSourceID+"/secrets", map[string]any{
		"secrets": map[string]any{"password": "datasource-password", "token": "extension-test-token"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	fields := body["data"].(map[string]any)["secret_fields"].([]any)
	if len(fields) != 2 || fields[0] != "password" || fields[1] != "token" {
		t.Fatalf("secret fields = %#v", fields)
	}
	code, body = doJSON(t, admin, http.MethodPut, "/api/v1/assets/"+dataSourceID+"/secrets", map[string]any{
		"secrets": map[string]any{"token": ""},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	if fields = body["data"].(map[string]any)["secret_fields"].([]any); len(fields) != 1 || fields[0] != "password" {
		t.Fatalf("secret fields after clear = %#v", fields)
	}
	var keyID string
	var ciphertext []byte
	if err := env.pool.QueryRow(t.Context(), `
		SELECT key_id, ciphertext FROM asset_secrets WHERE asset_id = $1 AND field_name = 'password'
	`, uuid.MustParse(dataSourceID)).Scan(&keyID, &ciphertext); err != nil {
		t.Fatal(err)
	}
	if keyID != vault.KeyID {
		t.Fatalf("secret key id = %s", keyID)
	}
	plaintext, err := vault.Decrypt(bytes.Repeat([]byte{0x2a}, 32), ciphertext)
	if err != nil || string(plaintext) != "datasource-password" {
		t.Fatalf("secret decrypt = %q, err = %v", plaintext, err)
	}
	var count int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM asset_secrets WHERE asset_id = $1`, uuid.MustParse(dataSourceID)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("secret rows = %d, want 1", count)
	}
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets/"+dataSourceID, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	assertAssetNoPlaintext(t, body, "datasource-password", "extension-test-token")

	code, body = doJSON(t, admin, http.MethodPut, "/api/v1/assets/"+dataSourceID+"/secrets", map[string]any{
		"secrets": map[string]any{"unknown": "value"},
	})
	if code != http.StatusBadRequest || body["code"] != "ASSET_SECRET_FIELD_INVALID" {
		t.Fatalf("unknown secret status = %d body = %#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+dataSourceID+"/test-connection", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	result := assetDataMap(t, body)
	if result["supported"] != true || result["reachable"] != true || result["status_code"].(float64) != 204 {
		t.Fatalf("http connection result = %#v", result)
	}

	// PostgreSQL 用真实测试库连接;MySQL 明确返回不支持;不可达 HTTP 不作为接口错误。
	pgConfig, err := pgx.ParseConfig(os.Getenv(integrationDBEnv))
	if err != nil {
		t.Fatalf("parse integration database config: %v", err)
	}
	pgSpec := extensionDataSourceSpec("")
	pgSpec["type"] = "postgresql"
	pgSpec["connection"] = map[string]any{
		"host": pgConfig.Host, "port": int(pgConfig.Port), "database": pgConfig.Database, "username": pgConfig.User,
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "datasource", "name": "Extension PostgreSQL", "spec": pgSpec,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	pgID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPut, "/api/v1/assets/"+pgID+"/secrets", map[string]any{
		"secrets": map[string]any{"password": pgConfig.Password},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+pgID+"/test-connection", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if result = assetDataMap(t, body); result["supported"] != true || result["reachable"] != true {
		t.Fatalf("postgresql connection result = %#v", result)
	}

	mysqlSpec := extensionDataSourceSpec("")
	mysqlSpec["type"] = "mysql"
	mysqlSpec["connection"] = map[string]any{"host": "localhost", "port": 3306, "database": "app", "username": "reader"}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "datasource", "name": "Extension MySQL", "spec": mysqlSpec,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	mysqlID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+mysqlID+"/test-connection", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if result = assetDataMap(t, body); result["supported"] != false || result["reachable"] != false {
		t.Fatalf("mysql connection result = %#v", result)
	}

	unreachableSpec := extensionDataSourceSpec(unreachableURL)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "datasource", "name": "Extension Unreachable", "spec": unreachableSpec,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	unreachableID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+unreachableID+"/test-connection", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if result = assetDataMap(t, body); result["supported"] != true || result["reachable"] != false {
		t.Fatalf("unreachable connection result = %#v", result)
	}

	// pending 用户没有任何资产权限,读取、创建、密钥和连通性操作都必须 403。
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "asset-extension-pending@test.local", "password": "extension-user-password-123", "role": "pending",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	pending := sessionClient(t, "asset-extension-pending@test.local", "extension-user-password-123")
	code, _ = doJSON(t, pending, http.MethodGet, "/api/v1/assets?type=datasource", nil)
	if code != http.StatusForbidden {
		t.Fatalf("pending filtered list status = %d, want 403", code)
	}
	code, _ = doJSON(t, pending, http.MethodGet, "/api/v1/assets/"+dataSourceID, nil)
	if code != http.StatusForbidden {
		t.Fatalf("pending detail status = %d, want 403", code)
	}
	code, _ = doJSON(t, pending, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "datasource", "name": "Denied", "spec": extensionDataSourceSpec(reachableServer.URL),
	})
	if code != http.StatusForbidden {
		t.Fatalf("pending create status = %d, want 403", code)
	}
	code, _ = doJSON(t, pending, http.MethodPut, "/api/v1/assets/"+dataSourceID+"/secrets", map[string]any{
		"secrets": map[string]any{"token": "denied"},
	})
	if code != http.StatusForbidden {
		t.Fatalf("pending secret status = %d, want 403", code)
	}
	code, _ = doJSON(t, pending, http.MethodPost, "/api/v1/assets/"+dataSourceID+"/test-connection", nil)
	if code != http.StatusForbidden {
		t.Fatalf("pending connection status = %d, want 403", code)
	}

	if err := env.pool.QueryRow(t.Context(), `
		SELECT count(*) FROM audit_events WHERE action = 'asset.connection_tested'
	`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 4 {
		t.Fatalf("connection audits = %d, want 4", count)
	}
}
