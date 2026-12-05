package plugin

import "testing"

func TestParseManifestDeclaration(t *testing.T) {
	data := []byte(`{
		"name":"typescript-like",
		"version":"1.0.0",
		"runtime":{"type":"binary","entrypoint":"plugin","start_timeout_seconds":1,"invoke_timeout_seconds":1},
		"extension_points":["pre_chat"],
		"ui_extensions":[{"type":"page","slot":"plugin.page","title":"Demo","component":"builtin-page","order":1}]
	}`)
	manifest, err := ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(manifest.ExtensionPoints) != 1 || manifest.ExtensionPoints[0] != ExtensionPreChat {
		t.Fatalf("extension points = %+v", manifest.ExtensionPoints)
	}
	if len(manifest.UIExtensions) != 1 || manifest.UIExtensions[0].Type != UIExtensionPage {
		t.Fatalf("ui extensions = %+v", manifest.UIExtensions)
	}
}

func TestParseManifestLocalizedUIText(t *testing.T) {
	data := []byte(`{
		"name":"localized",
		"version":"1.0.0",
		"runtime":{"type":"binary","entrypoint":"plugin","start_timeout_seconds":1,"invoke_timeout_seconds":1},
		"ui_extensions":[{
			"type":"table","slot":"plugin.detail","component":"builtin-table",
			"title":{"default":"Extension points","zh-CN":"扩展点"},
			"props":{"columns":[{"key":"point","title":{"default":"Point","zh-CN":"扩展点"}}]},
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
}
