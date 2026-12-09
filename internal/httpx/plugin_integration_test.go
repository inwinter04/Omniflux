package httpx

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/plugin"
)

func goEchoBinaryName() string {
	if runtime.GOOS == "windows" {
		return "go-echo.exe"
	}
	return "go-echo"
}

func TestIntegrationPlatformPlugins(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	binaryName := goEchoBinaryName()
	binary := filepath.Join(t.TempDir(), binaryName)
	build := exec.Command("go", "build", "-o", binary, "../../plugins/examples/go-echo")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go echo: %v; output: %s", err, output)
	}

	manifest := map[string]any{
		"name":    "go-echo",
		"version": "1.0.0",
		"runtime": map[string]any{
			"type":                   "binary",
			"entrypoint":             binaryName,
			"start_timeout_seconds":  10,
			"invoke_timeout_seconds": 5,
		},
	}
	packageData := createOfpPackage(t, manifest, binaryName, binary)

	// 非插件包必须返回明确错误。
	code, body := doMultipartPluginUpload(t, admin, "bad.zip", []byte("not a plugin"))
	if code != http.StatusBadRequest || body["code"] != "PLUGIN_PACKAGE_INVALID" || body["reason"] != "plugin-package-invalid" {
		t.Fatalf("invalid package status=%d body=%#v", code, body)
	}

	code, body = doMultipartPluginUpload(t, admin, "go-echo.ofp", packageData)
	if code != http.StatusOK {
		t.Fatalf("install status=%d body=%#v", code, body)
	}
	data, ok := body["data"].(map[string]any)
	if !ok || data["id"] == "" || data["status"] != "stopped" || data["runtime_type"] != "binary" {
		t.Fatalf("installed plugin=%#v body=%#v", data, body)
	}
	id, _ := data["id"].(string)
	t.Cleanup(func() {
		_, _ = doJSON(t, admin, http.MethodPost, "/api/v1/plugins/"+id+"/stop", nil)
	})

	code, body = doMultipartPluginUpload(t, admin, "go-echo.ofp", packageData)
	if code != http.StatusConflict || body["code"] != "PLUGIN_ALREADY_EXISTS" || body["reason"] != "plugin-already-exists" {
		t.Fatalf("duplicate install status=%d body=%#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "platform-plugin-viewer@example.com", "password": "viewer123", "role": "viewer",
	})
	if code != http.StatusOK {
		t.Fatalf("create viewer status=%d body=%#v", code, body)
	}
	viewer := sessionClient(t, "platform-plugin-viewer@example.com", "viewer123")
	code, body = doJSON(t, viewer, http.MethodPost, "/api/v1/plugins/"+id+"/start", nil)
	if code != http.StatusForbidden || body["code"] != "PERMISSION_DENIED" || body["reason"] != "permission-denied" {
		t.Fatalf("viewer start status=%d body=%#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/plugins/"+id+"/start", nil)
	if code != http.StatusOK {
		t.Fatalf("start status=%d body=%#v", code, body)
	}
	if data, _ = body["data"].(map[string]any); data == nil || data["status"] != "running" {
		t.Fatalf("started plugin body=%#v", body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/plugins/"+id+"/invoke", map[string]any{"input": "platform-ping"})
	if code != http.StatusOK {
		t.Fatalf("invoke status=%d body=%#v", code, body)
	}
	invokeData, ok := body["data"].(map[string]any)
	if !ok || invokeData["output"] != "InBsYXRmb3JtLXBpbmci" {
		t.Fatalf("invoke response body=%#v", body)
	}

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/plugins/"+id+"/status", nil)
	if code != http.StatusOK {
		t.Fatalf("status status=%d body=%#v", code, body)
	}
	statusData, ok := body["data"].(map[string]any)
	if !ok || statusData["health"] != "ok" {
		t.Fatalf("plugin status body=%#v", body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/plugins/"+id+"/stop", nil)
	if code != http.StatusOK {
		t.Fatalf("stop status=%d body=%#v", code, body)
	}
	if data, _ = body["data"].(map[string]any); data == nil || data["status"] != "stopped" {
		t.Fatalf("stopped plugin body=%#v", body)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/plugins/"+id+"/invoke", map[string]any{"input": "platform-ping"})
	if code != http.StatusConflict || body["code"] != "PLUGIN_NOT_RUNNING" || body["reason"] != "plugin-not-running" {
		t.Fatalf("stopped invoke status=%d body=%#v", code, body)
	}

	code, body = doJSON(t, viewer, http.MethodGet, "/api/v1/plugins", nil)
	if code != http.StatusOK {
		t.Fatalf("viewer list status=%d body=%#v", code, body)
	}

	var auditCount int
	if err := env.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audit_events WHERE action='platform_plugin.invoked' AND resource_id=$1`, id,
	).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("plugin invocation audits = %d, want 1", auditCount)
	}
}

func createOfpPackage(t *testing.T, manifest map[string]any, binaryName, binaryPath string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	manifestFile, err := writer.Create("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifestFile.Write(manifestData); err != nil {
		t.Fatal(err)
	}
	binaryHeader := &zip.FileHeader{Name: binaryName, Method: zip.Deflate}
	binaryHeader.SetMode(0o755)
	binaryFile, err := writer.CreateHeader(binaryHeader)
	if err != nil {
		t.Fatal(err)
	}
	binaryData, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := binaryFile.Write(binaryData); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func doMultipartPluginUpload(t *testing.T, client *http.Client, filename string, data []byte) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("package", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequest(http.MethodPost, itEnv.base()+"/api/v1/plugins", &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode plugin response: %v\n%s", err, raw)
	}
	return response.StatusCode, result
}

func TestIntegrationPlatformPluginExtensionLifecycle(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	binaryName := goEchoBinaryName()
	binary := filepath.Join(t.TempDir(), binaryName)
	build := exec.Command("go", "build", "-o", binary, "../../plugins/examples/go-echo")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go echo: %v; output: %s", err, output)
	}

	makeManifest := func(version string) map[string]any {
		return map[string]any{
			"name":    "go-echo-extensions",
			"version": version,
			"runtime": map[string]any{
				"type":                   "binary",
				"entrypoint":             binaryName,
				"start_timeout_seconds":  10,
				"invoke_timeout_seconds": 5,
			},
			"permissions": []map[string]any{
				{"name": "chat.intercept", "description": "Observe chat"},
				{"name": "audit.observe", "description": "Observe audit"},
			},
			"extension_points": []string{"pre_chat", "post_chat", "audit"},
			"ui_extensions": []map[string]any{
				{
					"type": "table", "slot": "plugin.detail", "title": "Echo table",
					"description": "Declared rows", "component": "builtin-table",
					"props": map[string]any{
						"columns": []map[string]any{{"key": "name", "title": "Name"}},
						"rows":    []map[string]any{{"name": "plugin"}},
					},
					"order": 5,
				},
			},
		}
	}

	organizationID := itEnvPoolOrganizationID(t)
	service := plugin.NewService(env.pool, plugin.NewManager())
	t.Cleanup(service.Close)
	ctx := context.Background()
	var actor uuid.UUID
	if err := env.pool.QueryRow(ctx, `SELECT id FROM users WHERE email='it-admin@test.local'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}

	installed, err := service.InstallPackage(ctx, organizationID, actor, "echo-1.ofp", createOfpPackage(t, makeManifest("1.0.0"), binaryName, binary))
	if err != nil {
		t.Fatalf("install extension plugin: %v", err)
	}
	if len(installed.Manifest.ExtensionPoints) != 3 || len(installed.Manifest.UIExtensions) != 1 {
		t.Fatalf("installed manifest = %+v", installed.Manifest)
	}
	if installed.Manifest.UIExtensions[0].Props == nil {
		t.Fatal("ui extension props were not normalized")
	}

	running, err := service.Start(ctx, organizationID, installed.ID)
	if err != nil {
		t.Fatalf("start extension plugin: %v", err)
	}
	if running.Status != plugin.PluginStatusRunning {
		t.Fatalf("running plugin = %+v", running)
	}
	items, err := service.ListByExtensionPoint(ctx, organizationID, "pre_chat")
	if err != nil {
		t.Fatalf("list by extension point: %v", err)
	}
	if len(items) != 1 || items[0].ID != installed.ID {
		t.Fatalf("extension items = %+v", items)
	}

	results, err := service.InvokeExtensionPoint(ctx, organizationID, "pre_chat", &actor, "user", map[string]any{"messages": []string{"hello"}})
	if err != nil {
		t.Fatalf("invoke extension point: %v", err)
	}
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("extension results = %+v", results)
	}
	var decision map[string]any
	if err := json.Unmarshal(results[0].Output, &decision); err != nil || decision["action"] != "continue" {
		t.Fatalf("extension decision = %s, %v", results[0].Output, err)
	}

	upgraded, err := service.UpgradePackage(ctx, organizationID, actor, installed.ID, "echo-2.ofp", createOfpPackage(t, makeManifest("2.0.0"), binaryName, binary))
	if err != nil {
		t.Fatalf("upgrade plugin: %v", err)
	}
	if upgraded.Version != "2.0.0" || upgraded.Status != plugin.PluginStatusRunning {
		t.Fatalf("upgraded plugin = %+v", upgraded)
	}

	disabled, err := service.Disable(ctx, organizationID, actor, installed.ID)
	if err != nil || disabled.Status != plugin.PluginStatusDisabled {
		t.Fatalf("disable plugin = %+v, %v", disabled, err)
	}
	if _, err = service.Start(ctx, organizationID, installed.ID); !errors.Is(err, plugin.ErrPluginDisabled) {
		t.Fatalf("start disabled plugin error = %v", err)
	}
	enabled, err := service.Enable(ctx, organizationID, actor, installed.ID)
	if err != nil || enabled.Status != plugin.PluginStatusStopped {
		t.Fatalf("enable plugin = %+v, %v", enabled, err)
	}
	rolledBack, err := service.Rollback(ctx, organizationID, actor, installed.ID, "1.0.0")
	if err != nil || rolledBack.Version != "1.0.0" {
		t.Fatalf("rollback version = %q, %v", rolledBack.Version, err)
	}
	versions, err := service.Versions(ctx, organizationID, installed.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v, %v", versions, err)
	}

	if _, err = service.Start(ctx, organizationID, installed.ID); err != nil {
		t.Fatalf("restart rolled back plugin: %v", err)
	}
	if _, err = service.Invoke(ctx, organizationID, installed.ID, actor, []byte("ping")); err != nil {
		t.Fatalf("invoke plugin: %v", err)
	}
	if err = service.Uninstall(ctx, organizationID, actor, installed.ID); err != nil {
		t.Fatalf("uninstall plugin: %v", err)
	}
	if _, err = service.Get(ctx, organizationID, installed.ID); !errors.Is(err, plugin.ErrPluginNotFound) {
		t.Fatalf("uninstalled get error = %v", err)
	}

	var auditCount int
	if err := env.pool.QueryRow(ctx, `
		SELECT count(*) FROM audit_events
		WHERE action IN ('platform_plugin.extension_invoked','platform_plugin.upgraded','platform_plugin.disabled',
		                 'platform_plugin.enabled','platform_plugin.rolled_back','platform_plugin.uninstalled')
		      AND resource_id=$1
	`, installed.ID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 6 {
		t.Fatalf("lifecycle and extension audits = %d, want at least 6", auditCount)
	}

	// 保持管理接口权限检查覆盖：启停操作也不能被 viewer 调用。
	if code, body := doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "plugin-lifecycle-viewer@example.com", "password": "viewer123", "role": "viewer",
	}); code != http.StatusOK {
		t.Fatalf("create lifecycle viewer status=%d body=%#v", code, body)
	}
	viewer := sessionClient(t, "plugin-lifecycle-viewer@example.com", "viewer123")
	code, body := doJSON(t, viewer, http.MethodPost, "/api/v1/plugins/"+installed.ID.String()+"/enable", nil)
	if code != http.StatusForbidden || body["reason"] != "permission-denied" {
		t.Fatalf("viewer enable status=%d body=%#v", code, body)
	}
}
