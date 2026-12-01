package asset

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func validDataSourceSpecMap() map[string]any {
	return map[string]any{
		"type":        "http_api",
		"description": "customer API",
		"mode":        "readwrite",
		"connection":  map[string]any{"base_url": "http://example.local/api"},
		"exposed_tables": []any{
			"orders",
		},
		"query_policy": map[string]any{"max_rows": 500, "timeout_seconds": 10},
		"governance":   map[string]any{"data_classification": "internal", "region": "cn-north-1", "retention_days": 30},
	}
}

func validKnowledgeBaseSpecMap() map[string]any {
	return map[string]any{
		"description":   "support documents",
		"backend":       "external",
		"retrieval_url": "https://retrieval.example.local/search",
		"chunking":      map[string]any{"strategy": "semantic", "max_tokens": 512, "overlap_tokens": 64},
		"vector_store":  map[string]any{"type": "pgvector", "collection": "support"},
		"sources":       []any{map[string]any{"type": "markdown", "ref": "handbook"}},
		"governance":    map[string]any{"data_classification": "internal", "region": "cn-north-1", "retention_days": 180},
	}
}

func validPluginSpecMap() map[string]any {
	return map[string]any{
		"type":        "tool",
		"description": "invoice lookup",
		"runtime":     map[string]any{"type": "external_http", "endpoint": "https://plugins.example.local/invoice", "timeout_seconds": 3},
		"capabilities": []any{
			"network:invoice.local", "secret:invoice:read", "model:invoke", "database:invoice:readonly",
		},
		"permissions": map[string]any{"allow_projects": []any{"invoice"}, "deny_actions": []any{"delete"}},
		"security":    map[string]any{"signed_by": "platform", "scan_required": true, "license": "MIT"},
		"metering":    map[string]any{"billable": true, "metric": "invoice_lookup", "cost_center": "support"},
		"audit":       map[string]any{"log_invocations": true, "log_parameters": false, "log_results": true},
	}
}

func parseExtensionSpec(assetType string, raw json.RawMessage) (any, error) {
	switch assetType {
	case "datasource":
		return ParseDataSourceSpec(raw)
	case "knowledge_base":
		return ParseKnowledgeBaseSpec(raw)
	case "plugin":
		return ParsePluginSpec(raw)
	default:
		panic("unsupported test asset type")
	}
}

func mustJSON(value map[string]any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}

func mutateJSON(source map[string]any, mutate func(map[string]any)) []byte {
	value := map[string]any{}
	for key, item := range source {
		value[key] = item
	}
	mutate(value)
	raw, _ := json.Marshal(value)
	return raw
}

func TestParseExtensionSpecDefaults(t *testing.T) {
	source := validDataSourceSpecMap()
	delete(source, "mode")
	delete(source, "query_policy")
	dataSource, err := ParseDataSourceSpec(mustJSON(source))
	if err != nil {
		t.Fatal(err)
	}
	if dataSource.Mode != "readonly" || dataSource.QueryPolicy.AllowSelectOnly == nil || !*dataSource.QueryPolicy.AllowSelectOnly ||
		dataSource.QueryPolicy.MaxRows != 100 || dataSource.QueryPolicy.TimeoutSeconds != 5 || dataSource.ExposedTables == nil {
		t.Fatalf("unexpected datasource defaults: %#v", dataSource)
	}

	knowledge, err := ParseKnowledgeBaseSpec(mustJSON(validKnowledgeBaseSpecMap()))
	if err != nil {
		t.Fatal(err)
	}
	if knowledge.Sources == nil || knowledge.VectorStore.Collection != "support" {
		t.Fatalf("unexpected knowledge base: %#v", knowledge)
	}

	plugin, err := ParsePluginSpec(mustJSON(validPluginSpecMap()))
	if err != nil {
		t.Fatal(err)
	}
	if plugin.Capabilities == nil || plugin.Permissions.AllowProjects == nil || plugin.Permissions.DenyActions == nil {
		t.Fatalf("unexpected plugin slices: %#v", plugin)
	}
}

func TestParseDataSourceDefaults(t *testing.T) {
	value := validDataSourceSpecMap()
	value["type"] = "postgresql"
	value["mode"] = "readonly"
	value["connection"] = map[string]any{"host": "db.local", "database": "app", "username": "reader"}
	delete(value, "query_policy")
	spec, err := ParseDataSourceSpec(mustJSON(value))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Connection.Port != 5432 {
		t.Fatalf("postgresql port = %d, want 5432", spec.Connection.Port)
	}
	value["type"] = "mysql"
	spec, err = ParseDataSourceSpec(mustJSON(value))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Connection.Port != 3306 {
		t.Fatalf("mysql port = %d, want 3306", spec.Connection.Port)
	}
}

func TestParseExtensionSpecsRejectInvalidValues(t *testing.T) {
	tests := []struct {
		name       string
		assetType  string
		mutate     func(map[string]any)
		wantField  string
		wantReason string
	}{
		{name: "datasource type required", assetType: "datasource", mutate: func(value map[string]any) { delete(value, "type") }, wantField: "type", wantReason: "asset-config-type-required"},
		{name: "datasource mode invalid", assetType: "datasource", mutate: func(value map[string]any) { value["mode"] = "admin" }, wantField: "mode", wantReason: "asset-config-type-invalid"},
		{name: "datasource url invalid", assetType: "datasource", mutate: func(value map[string]any) { value["connection"] = map[string]any{"base_url": "ftp://bad"} }, wantField: "connection.base_url", wantReason: "asset-config-url-invalid"},
		{name: "datasource max rows", assetType: "datasource", mutate: func(value map[string]any) {
			value["query_policy"] = map[string]any{"max_rows": 10001, "timeout_seconds": 5}
		}, wantField: "query_policy.max_rows", wantReason: "asset-config-query-policy-invalid"},
		{name: "knowledge chunk overlap", assetType: "knowledge_base", mutate: func(value map[string]any) {
			value["chunking"] = map[string]any{"strategy": "semantic", "max_tokens": 64, "overlap_tokens": 64}
		}, wantField: "chunking", wantReason: "asset-config-chunking-invalid"},
		{name: "knowledge model id", assetType: "knowledge_base", mutate: func(value map[string]any) {
			value["embedding_model_service_id"] = "not-a-uuid"
		}, wantField: "embedding_model_service_id", wantReason: "asset-config-field-invalid"},
		{name: "plugin runtime endpoint", assetType: "plugin", mutate: func(value map[string]any) {
			value["runtime"] = map[string]any{"type": "external_http", "endpoint": "example.local", "timeout_seconds": 3}
		}, wantField: "runtime.endpoint", wantReason: "asset-config-url-invalid"},
		{name: "plugin capability", assetType: "plugin", mutate: func(value map[string]any) {
			value["capabilities"] = []any{"filesystem:all"}
		}, wantField: "capabilities", wantReason: "asset-config-field-invalid"},
		{name: "unknown field", assetType: "plugin", mutate: func(value map[string]any) { value["execute"] = true }, wantField: "", wantReason: "asset-config-field-invalid"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := map[string]any{}
			switch test.assetType {
			case "datasource":
				source = validDataSourceSpecMap()
			case "knowledge_base":
				source = validKnowledgeBaseSpecMap()
			case "plugin":
				source = validPluginSpecMap()
			}
			raw := mutateJSON(source, test.mutate)
			_, err := parseExtensionSpec(test.assetType, raw)
			var configErr *ConfigError
			if err == nil || !errors.As(err, &configErr) || configErr.Field != test.wantField || configErr.Reason != test.wantReason {
				t.Fatalf("error = %v, want field %q reason %q", err, test.wantField, test.wantReason)
			}
		})
	}
}

func TestParsePluginMeteringRequiresBillableFields(t *testing.T) {
	value := validPluginSpecMap()
	value["metering"] = map[string]any{"billable": true, "metric": "calls"}
	_, err := ParsePluginSpec(mustJSON(value))
	var configErr *ConfigError
	if err == nil || !errors.As(err, &configErr) || configErr.Field != "metering.cost_center" || !strings.Contains(err.Error(), "asset-config-type-required") {
		t.Fatalf("error = %v, want missing cost center", err)
	}
}
