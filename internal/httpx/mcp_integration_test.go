package httpx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestIntegrationMCPToolsAndAgentLoop(t *testing.T) {
	env := setupIntegration(t)
	var mcpCalls, modelCalls int32
	mcpUpstream := server.NewMCPServer("integration-mcp", "1.0.0", server.WithToolCapabilities(true))
	mcpUpstream.AddTool(mcpgo.NewTool("search", mcpgo.WithDescription("Search facts")), func(_ context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		atomic.AddInt32(&mcpCalls, 1)
		return mcpgo.NewToolResultText(`{"answer":"mcp-ok"}`), nil
	})
	mcpUpstream.AddTool(mcpgo.NewTool("blocked_search", mcpgo.WithDescription("Must never execute")), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		t.Error("blocked MCP tool executed")
		return mcpgo.NewToolResultText("blocked"), nil
	})
	mcpRaw := server.NewStreamableHTTPServer(mcpUpstream)
	mcpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mcp-secret-value" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpRaw.ServeHTTP(w, r)
	}))
	defer mcpServer.Close()

	openMCPUpstream := server.NewMCPServer("open-integration-mcp", "1.0.0", server.WithToolCapabilities(true))
	openMCPUpstream.AddTool(mcpgo.NewTool("open_search", mcpgo.WithDescription("Open server search")), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		return mcpgo.NewToolResultText("open-ok"), nil
	})
	openMCPServer := httptest.NewServer(server.NewStreamableHTTPServer(openMCPUpstream))
	defer openMCPServer.Close()

	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := int(atomic.AddInt32(&modelCalls, 1))
		var request struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		last := ""
		for _, message := range request.Messages {
			if message.Role == "user" {
				last = message.Content
			}
		}
		mode := "tool"
		if strings.Contains(last, "mcp-limit") {
			mode = "limit"
		} else if strings.Contains(last, "blocked") {
			mode = "blocked"
		}
		toolName := "Test__search"
		if mode == "blocked" {
			toolName = "Test__blocked_search"
		}
		var content string
		if mode == "limit" {
			content = "call again"
		} else if mode == "blocked" {
			if strings.Contains(last, "mcp-ok") || call > 1 {
				content = "blocked rejected"
			}
		} else if call%2 == 0 {
			content = "tool-final-" + fmt.Sprint(call)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if content != "" {
			writeMCPModelChunk(w, map[string]any{
				"id": "chatcmpl-mcp", "object": "chat.completion.chunk", "created": 1, "model": "mcp-mock",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": content}, "finish_reason": nil}},
				"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			})
		}
		if content == "" || mode == "limit" || (mode == "tool" && call%2 == 1) || (mode == "blocked" && call == 1) {
			writeMCPModelChunk(w, map[string]any{
				"id": "chatcmpl-mcp", "object": "chat.completion.chunk", "created": 1, "model": "mcp-mock",
				"choices": []any{map[string]any{
					"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": 0, "id": "call-" + fmt.Sprint(call), "type": "function",
						"function": map[string]any{"name": toolName, "arguments": `{"query":"omniflux"}`},
					}}}, "finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
			})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()

	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name": "Test", "description": "integration server", "transport": "streamable_http", "url": mcpServer.URL,
		"auth": map[string]any{"type": "bearer", "token": "mcp-secret-value"}, "blocked_tools": []string{"blocked_search"},
		"timeout_seconds": 10, "enabled": true,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	data := assetDataMap(t, body)
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "mcp-secret-value") {
		t.Fatalf("credential leaked: %s", raw)
	}
	serverID := data["id"].(string)
	if data["auth_type"] != "bearer" || data["has_credentials"] != true || len(data["credential_names"].([]any)) != 1 {
		t.Fatalf("credential metadata = %#v", data)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name": "Open", "transport": "streamable_http", "url": openMCPServer.URL,
		"timeout_seconds": 10, "enabled": true,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	openData := assetDataMap(t, body)
	openRaw, _ := json.Marshal(openData)
	if openData["has_credentials"] != false || strings.Contains(string(openRaw), `"credential_names":null`) || len(openData["credential_names"].([]any)) != 0 {
		t.Fatalf("no-auth metadata = %s", openRaw)
	}
	openServerID := openData["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers/"+openServerID+"/check", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if len(assetDataMap(t, body)["tools"].([]any)) != 1 {
		t.Fatalf("no-auth check = %#v", body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name": "Stdio", "transport": "stdio", "url": openMCPServer.URL,
	})
	if code != http.StatusBadRequest || body["code"] != "MCP_SERVER_INVALID" || body["reason"] != "mcp-server-request-invalid" {
		t.Fatalf("stdio create status = %d body = %#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name": "Tool Governance", "transport": "streamable_http", "url": openMCPServer.URL,
		"blocked_tools": []string{"danger_tool"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	governance := assetDataMap(t, body)
	governanceID := governance["id"].(string)
	if len(governance["blocked_tools"].([]any)) != 1 || governance["blocked_tools"].([]any)[0] != "danger_tool" {
		t.Fatalf("governance tools = %#v", governance)
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/mcp/servers/"+governanceID, map[string]any{"enabled": false})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/mcp/servers/"+governanceID, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	governance = assetDataMap(t, body)
	if governance["enabled"] != false || len(governance["blocked_tools"].([]any)) != 1 || governance["blocked_tools"].([]any)[0] != "danger_tool" {
		t.Fatalf("tools after omitted patch = %#v", governance)
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/mcp/servers/"+governanceID, map[string]any{"blocked_tools": []string{}})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/mcp/servers/"+governanceID, nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	governance = assetDataMap(t, body)
	if governance["enabled"] != false || len(governance["blocked_tools"].([]any)) != 0 {
		t.Fatalf("tools after empty patch = %#v", governance)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/mcp/servers/"+serverID+"/check", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	tools := assetDataMap(t, body)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "search" {
		t.Fatalf("check tools = %#v", tools)
	}
	if assetDataMap(t, body)["server"].(map[string]any)["last_check_status"] != "success" {
		t.Fatalf("check response = %#v", body)
	}

	modelServiceID := createAgentTestService(t, admin, modelServer.URL, "mcp-model")
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"name": "MCP Prompt", "spec": map[string]any{
			"template": "Use tools", "model_service_id": modelServiceID,
			"variables": []any{},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	promptID := assetDataMap(t, body)["id"].(string)
	promptVersionID := assetDataMap(t, body)["version_id"].(string)
	agentSpec := map[string]any{
		"prompt_template_id": promptID, "prompt_version_id": promptVersionID,
		"model_service_id":     modelServiceID,
		"max_history_messages": 2, "mcp_tools": []any{map[string]any{"server_id": serverID, "tools": []string{"*"}}},
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "agent", "name": "MCP Agent", "spec": agentSpec,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	agentID := assetDataMap(t, body)["id"].(string)
	versionID := assetDataMap(t, body)["version_id"].(string)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"asset_type": "agent", "name": "Open MCP Agent", "spec": map[string]any{
			"prompt_template_id": promptID, "prompt_version_id": promptVersionID,
			"model_service_id": modelServiceID, "max_history_messages": 2,
			"mcp_tools": []any{map[string]any{"server_id": openServerID, "tools": []string{"*"}}},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/agent/chat", map[string]any{"message": "please search"})
	assertAssetStatus(t, code, body, http.StatusOK)
	if assetDataMap(t, body)["response"] == "" || !strings.Contains(assetDataMap(t, body)["response"].(string), "tool-final") {
		t.Fatalf("agent tool response = %#v", assetDataMap(t, body))
	}
	runID := assetDataMap(t, body)["id"].(string)
	sessionID := assetDataMap(t, body)["session_id"].(string)
	if mcpCalls != 1 {
		t.Fatalf("successful MCP calls = %d, want 1", mcpCalls)
	}
	var toolCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_tool_calls WHERE run_id=$1 AND success`, uuid.MustParse(runID)).Scan(&toolCount); err != nil {
		t.Fatal(err)
	}
	if toolCount != 1 {
		t.Fatalf("tool steps = %d, want 1", toolCount)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/agent/chat", map[string]any{
		"session_id": sessionID, "message": "blocked please",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	if !strings.Contains(assetDataMap(t, body)["response"].(string), "blocked rejected") {
		t.Fatalf("blocked agent response = %#v", body)
	}
	if mcpCalls != 1 {
		t.Fatalf("blocked MCP calls = %d, want unchanged", mcpCalls)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/agent/chat", map[string]any{"message": "mcp-limit"})
	if code != http.StatusBadGateway || body["code"] != "AGENT_TOOL_ROUND_LIMIT" || body["reason"] != "agent-tool-round-limit-reached" ||
		!strings.Contains(body["detail"].(string), "at most 8 rounds") {
		t.Fatalf("tool limit status = %d body = %#v", code, body)
	}
	limitRun := body["params"].(map[string]any)["run"].(map[string]any)
	if len(limitRun["tool_calls"].([]any)) != 8 {
		t.Fatalf("limit run tool calls = %#v", limitRun["tool_calls"])
	}

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets/"+agentID+"/agent/runs", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	var historyRun map[string]any
	for _, value := range body["data"].([]any) {
		if value.(map[string]any)["id"] == runID {
			historyRun = value.(map[string]any)
			break
		}
	}
	if historyRun == nil {
		t.Fatalf("run %s missing from history", runID)
	}
	historyCalls := historyRun["tool_calls"].([]any)
	if len(historyCalls) != 1 {
		t.Fatalf("history tool calls = %#v", historyCalls)
	}
	call := historyCalls[0].(map[string]any)
	if call["tool"] != "search" || call["external_tool_name"] != "Test__search" || call["success"] != true ||
		call["result"] != `{"answer":"mcp-ok"}` || call["run_id"] != runID || call["session_id"] != sessionID ||
		call["server_name"] != "Test" {
		t.Fatalf("history tool call = %#v", call)
	}
	if _, ok := call["arguments"].(map[string]any); !ok || call["duration_ms"].(float64) < 0 || call["error_message"] != nil {
		t.Fatalf("history tool call metadata = %#v", call)
	}

	var allToolCount, auditCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_tool_calls WHERE organization_id=(SELECT organization_id FROM users WHERE email='it-admin@test.local')`).Scan(&allToolCount); err != nil {
		t.Fatal(err)
	}
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action='agent.tool_called'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if allToolCount != int(mcpCalls) || auditCount != int(mcpCalls) {
		t.Fatalf("steps = %d audits = %d mcp calls = %d", allToolCount, auditCount, mcpCalls)
	}

	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "MCP Project")
	apiKey := createAssetTestKey(t, admin, projectID, "MCP App", "MCP Key")
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/grants", map[string]any{
		"subject_type": "project", "subject_id": projectID, "actions": []string{"read", "invoke"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+agentID+"/publish", map[string]any{"version_id": versionID})
	assertAssetStatus(t, code, body, http.StatusOK)
	status, _, rawAPI := doAgentAPIRequest(t, apiKey, "MCP Agent", map[string]any{"message": "api search"}, false)
	if status != http.StatusOK || !strings.Contains(string(rawAPI), "tool-final") {
		t.Fatalf("MCP API chat status = %d body = %s", status, rawAPI)
	}

	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/mcp/servers/"+openServerID, map[string]any{
		"transport": "stdio",
	})
	if code != http.StatusBadRequest || body["code"] != "MCP_SERVER_INVALID" || body["reason"] != "mcp-server-request-invalid" {
		t.Fatalf("stdio update status = %d body = %#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/mcp/servers/"+serverID, map[string]any{
		"auth": map[string]any{"type": "none"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	data = assetDataMap(t, body)
	raw, _ = json.Marshal(data)
	if data["auth_type"] != "none" || data["has_credentials"] != false || strings.Contains(string(raw), `"credential_names":null`) || len(data["credential_names"].([]any)) != 0 {
		t.Fatalf("patched no-auth metadata = %s", raw)
	}
}

func writeMCPModelChunk(w http.ResponseWriter, payload map[string]any) {
	raw, _ := json.Marshal(payload)
	fmt.Fprintf(w, "data: %s\n\n", raw)
}
