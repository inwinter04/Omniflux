package plugin

import (
	"strings"
	"testing"
)

func TestValidateManifest(t *testing.T) {
	valid := Manifest{
		Name:    "go-echo",
		Version: "1.0.0",
		Runtime: Runtime{
			Type:                 RuntimeBinary,
			Entrypoint:           "go-echo.exe",
			StartTimeoutSeconds:  10,
			InvokeTimeoutSeconds: 5,
		},
	}
	if err := ValidateManifest(valid); err != nil {
		t.Fatalf("ValidateManifest: %v", err)
	}
}

func TestValidateManifestRequiredFields(t *testing.T) {
	tests := []struct {
		name     string
		manifest Manifest
		want     string
	}{
		{
			name:     "missing name",
			manifest: Manifest{Version: "1.0.0", Runtime: Runtime{Type: RuntimeBinary, Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1}},
			want:     "name is required",
		},
		{
			name:     "missing version",
			manifest: Manifest{Name: "echo", Runtime: Runtime{Type: RuntimeBinary, Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1}},
			want:     "version is required",
		},
		{
			name:     "invalid runtime",
			manifest: Manifest{Name: "echo", Version: "1.0.0", Runtime: Runtime{Type: "remote", Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1}},
			want:     "runtime.type must be binary or jar",
		},
		{
			name:     "missing entrypoint",
			manifest: Manifest{Name: "echo", Version: "1.0.0", Runtime: Runtime{Type: RuntimeBinary, StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1}},
			want:     "runtime.entrypoint is required",
		},
		{
			name:     "invalid start timeout",
			manifest: Manifest{Name: "echo", Version: "1.0.0", Runtime: Runtime{Type: RuntimeBinary, Entrypoint: "plugin", InvokeTimeoutSeconds: 1}},
			want:     "runtime.start_timeout_seconds must be positive",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateManifest(test.manifest)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ValidateManifest error = %v, want %s", err, test.want)
			}
		})
	}
}

func TestParseManifestRejectsDeveloperID(t *testing.T) {
	data := []byte(`{
		"id":"0f4d31e7-27e3-4f74-a5ee-3f45486a80d8",
		"name":"contract",
		"version":"1.0.0",
		"runtime":{"type":"binary","entrypoint":"plugin","start_timeout_seconds":1,"invoke_timeout_seconds":1}
	}`)
	_, err := ParseManifest(data)
	if err == nil || !strings.Contains(err.Error(), "id must not be declared") {
		t.Fatalf("ParseManifest with developer id error = %v", err)
	}
}

func TestParseManifestExtensionAndUIContract(t *testing.T) {
	data := []byte(`{
		"name":"contract",
		"version":"1.0.0",
		"runtime":{"type":"binary","entrypoint":"plugin","start_timeout_seconds":1,"invoke_timeout_seconds":1},
		"permissions":[{"name":"guardrail.intercept"},{"name":"audit.observe"}],
		"extension_points":["guardrail","audit"],
		"ui_extensions":[
			{"type":"form","slot":"plugin.detail","title":"Settings","component":"builtin-form","props":{"fields":[]},"order":2},
			{"type":"menu","slot":"plugin.detail","title":"Actions","component":"builtin-menu","order":1}
		]
	}`)
	manifest, err := ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(manifest.ExtensionPoints) != 2 || len(manifest.UIExtensions) != 2 {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.UIExtensions[1].Props == nil {
		t.Fatal("missing UI props were not normalized")
	}
}

func TestValidateManifestRequiresExtensionPermission(t *testing.T) {
	manifest := Manifest{
		Name:            "contract",
		Version:         "1.0.0",
		Runtime:         Runtime{Type: RuntimeBinary, Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1},
		ExtensionPoints: []ExtensionPoint{ExtensionPreChat},
	}
	if err := ValidateManifest(manifest); err == nil || !strings.Contains(err.Error(), `requires permission "chat.intercept"`) {
		t.Fatalf("ValidateManifest error = %v", err)
	}
	manifest.Permissions = []Permission{{Name: "chat.intercept"}}
	if err := ValidateManifest(manifest); err != nil {
		t.Fatalf("ValidateManifest with permission: %v", err)
	}
}

func TestParseManifestLocalizedUIContract(t *testing.T) {
	data := []byte(`{
		"name":"contract",
		"version":"1.0.0",
		"runtime":{"type":"binary","entrypoint":"plugin","start_timeout_seconds":1,"invoke_timeout_seconds":1},
		"ui_extensions":[{
			"type":"table",
			"slot":"plugin.detail",
			"title":{"default":"Extension points","zh-CN":"扩展点"},
			"description":{"default":"Declared extension points","zh-CN":"已声明的扩展点"},
			"component":"builtin-table",
			"props":{
				"columns":[{"key":"point","title":{"default":"Point","zh-CN":"扩展点"}}],
				"rows":[{"point":"pre_chat","purpose":{"default":"Observe input","zh-CN":"观察输入"}}]
			},
			"order":1
		}]
	}`)
	manifest, err := ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	extension := manifest.UIExtensions[0]
	if extension.Title.Default != "Extension points" || extension.Title.Values["zh-CN"] != "扩展点" {
		t.Fatalf("localized title = %+v", extension.Title)
	}
	if extension.Description == nil || extension.Description.Values["zh-CN"] != "已声明的扩展点" {
		t.Fatalf("localized description = %+v", extension.Description)
	}
}

func TestValidateManifestRejectsInvalidLocalizedText(t *testing.T) {
	manifest := Manifest{
		Name:    "contract",
		Version: "1.0.0",
		Runtime: Runtime{Type: RuntimeBinary, Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1},
		UIExtensions: []UIExtension{{
			Type: "table", Slot: "plugin.detail", Component: "builtin-table", Order: 1,
			Title: LocalizedText{Default: "Table", Values: map[string]string{"zh-CN": "表格", "zh-cn": "表格重复"}},
		}},
	}
	err := ValidateManifest(manifest)
	if err == nil || !strings.Contains(err.Error(), "duplicated case-insensitively") {
		t.Fatalf("ValidateManifest localized error = %v", err)
	}

	manifest.UIExtensions[0].Title = LocalizedText{Default: "Table"}
	manifest.UIExtensions[0].Props = map[string]any{
		"columns": []any{map[string]any{"key": "point", "title": map[string]any{"default": "Point", "zh-CN": 1}}},
	}
	err = ValidateManifest(manifest)
	if err == nil || !strings.Contains(err.Error(), `locale "zh-CN" must be a non-empty string`) {
		t.Fatalf("ValidateManifest localized props error = %v", err)
	}
}

func TestValidateManifestRejectsUnknownUIType(t *testing.T) {
	manifest := Manifest{
		Name:    "contract",
		Version: "1.0.0",
		Runtime: Runtime{Type: RuntimeBinary, Entrypoint: "plugin", StartTimeoutSeconds: 1, InvokeTimeoutSeconds: 1},
		UIExtensions: []UIExtension{{
			Type: "webview", Slot: "plugin.detail", Title: LocalizedText{Default: "Custom"}, Component: "custom", Order: 1,
		}},
	}
	if err := ValidateManifest(manifest); err == nil || !strings.Contains(err.Error(), "ui_extensions[0].type") {
		t.Fatalf("ValidateManifest error = %v", err)
	}
}
