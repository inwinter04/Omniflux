package httpx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

func TestIntegrationPromptWorkbench(t *testing.T) {
	env := setupIntegration(t)
	var requests int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		responseContent := `{"name":"Ada","age":36}`
		if messages, ok := request["messages"].([]any); ok && len(messages) > 0 {
			if first, ok := messages[0].(map[string]any); ok && first["role"] == "system" {
				switch request["model"] {
				case "judge-good":
					responseContent = `{"score":5,"reason":"excellent"}`
				case "judge-bad":
					responseContent = "not-json"
				}
			}
		}
		if request["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			parts := []string{`{"name":`, `"Ada",`, `"age":36}`}
			for index, part := range parts {
				chunk := map[string]any{
					"id": "chatcmpl-stream", "object": "chat.completion.chunk", "created": 1, "model": request["model"],
					"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": part}}},
				}
				if index == len(parts)-1 {
					chunk["usage"] = map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
				}
				raw, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", raw)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-mock", "object": "chat.completion", "created": 1, "model": request["model"],
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": responseContent}, "finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	reverseProxy := httputil.NewSingleHostReverseProxy(upstreamURL)
	var proxyRequests int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&proxyRequests, 1)
		if r.Method == http.MethodConnect {
			tunnelProxyConnection(w, r)
			return
		}
		reverseProxy.ServeHTTP(w, r)
	}))
	defer proxy.Close()

	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "llama-cpp", "name": "workbench-upstream", "base_url": upstream.URL, "api_key": "sk-workbench-test-0123456789",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	accountID := assetDataMap(t, body)["id"].(string)
	if err := env.engine.Reload(t.Context(), []bifrostx.ProviderSpec{{
		Provider: "llama-cpp", AccountID: accountID, Name: "workbench-upstream",
		APIKey: "sk-workbench-test-0123456789", BaseURL: upstream.URL,
		ProxyType: "http", ProxyURL: proxy.URL,
	}}); err != nil {
		t.Fatal(err)
	}
	serviceIDs := []string{}
	for index, name := range []string{"workbench-a", "workbench-b"} {
		code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
			"name": name,
			"candidates": []any{map[string]any{
				"provider_account_id": accountID, "upstream_model": fmt.Sprintf("mock-%d", index),
				"priority": 1, "weight": 1, "input_cost_per_million": 10, "output_cost_per_million": 20, "quality_score": 0.8,
			}},
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		serviceIDs = append(serviceIDs, assetDataMap(t, body)["id"].(string))
	}
	judgeServices := map[string]string{
		"judge-good": "judge-good",
		"judge-bad":  "judge-bad",
	}
	for name, upstreamModel := range judgeServices {
		code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
			"name": name,
			"candidates": []any{map[string]any{
				"provider_account_id": accountID, "upstream_model": upstreamModel,
				"priority": 1, "weight": 1, "input_cost_per_million": 10, "output_cost_per_million": 20, "quality_score": 0.8,
			}},
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		judgeServices[name] = assetDataMap(t, body)["id"].(string)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets", map[string]any{
		"name": "Workbench Prompt", "description": "real model test",
		"spec": map[string]any{
			"template": "Generate {{ .name }}", "model_service_id": serviceIDs[0],
			"variables": []any{map[string]any{"name": "name", "type": "string", "required": true}},
			"output_schema": map[string]any{
				"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "age": map[string]any{"type": "integer"}},
				"required": []string{"name", "age"}, "additionalProperties": false,
			},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	assetID := assetDataMap(t, body)["id"].(string)
	versionID := assetDataMap(t, body)["version_id"].(string)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/run", map[string]any{
		"version_id": versionID, "variables": map[string]any{"name": "Ada"}, "model_service_ids": serviceIDs[:1],
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	run := assetDataMap(t, body)["runs"].([]any)[0].(map[string]any)
	if run["status"] != "success" || run["schema_valid"] != true || run["input_tokens"].(float64) != 10 || run["cost"].(float64) <= 0 {
		t.Fatalf("single run = %#v", run)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/run", map[string]any{
		"version_id": versionID, "variables": map[string]any{"name": "Ada"}, "model_service_ids": serviceIDs,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	if got := len(assetDataMap(t, body)["runs"].([]any)); got != 2 {
		t.Fatalf("compare runs = %d, want 2", got)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluation-sets", map[string]any{
		"name": "Basic quality", "description": "deterministic checks",
		"cases": []any{
			map[string]any{"input": map[string]any{"name": "Ada"}, "match_type": "contains", "expected": `"Ada"`},
			map[string]any{"input": map[string]any{"name": "Ada"}, "match_type": "regex", "expected": `"age":36`},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	setID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluate", map[string]any{
		"version_id": versionID, "evaluation_set_id": setID, "model_service_ids": serviceIDs[:1],
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	summary := assetDataMap(t, body)["summary"].(map[string]any)
	if summary["matched"].(float64) != 2 || summary["accuracy"].(float64) != 1 {
		t.Fatalf("evaluation summary = %#v", summary)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluation-sets", map[string]any{
		"name": "AI review quality", "description": "LLM as judge",
		"cases": []any{map[string]any{"input": map[string]any{"name": "Ada"}, "match_type": "judge", "expected": "给包含 Ada 和 36 的 JSON 输出满分"}},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	judgeSetID := assetDataMap(t, body)["id"].(string)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluate", map[string]any{
		"version_id": versionID, "evaluation_set_id": judgeSetID, "model_service_ids": serviceIDs[:1],
	})
	if code != http.StatusBadRequest || body["code"] != "EVALUATION_JUDGE_MODEL_REQUIRED" ||
		body["reason"] != "judge-model-service-is-required-for-ai-review-cases" {
		t.Fatalf("missing judge model response = %d %#v", code, body)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluate", map[string]any{
		"version_id": versionID, "evaluation_set_id": judgeSetID, "model_service_ids": serviceIDs[:1],
		"judge_model_service_id": judgeServices["judge-good"],
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	evaluation := assetDataMap(t, body)
	goodGroupID := evaluation["group_id"].(string)
	summary = evaluation["summary"].(map[string]any)
	if summary["average_score"].(float64) != 5 || summary["judge_count"].(float64) != 1 || summary["judge_failed_count"].(float64) != 0 {
		t.Fatalf("judge summary = %#v", summary)
	}
	serviceScores := evaluation["model_service_scores"].([]any)
	if len(serviceScores) != 1 || serviceScores[0].(map[string]any)["average_score"].(float64) != 5 {
		t.Fatalf("service scores = %#v", serviceScores)
	}
	judgeRun := evaluation["runs"].([]any)[0].(map[string]any)
	if judgeRun["score"].(float64) != 5 || judgeRun["judge_reason"] != "excellent" || judgeRun["judge_error"] != nil ||
		judgeRun["matched"] != true || judgeRun["judge_run_id"] == nil {
		t.Fatalf("judge run = %#v", judgeRun)
	}
	judgeRunID := judgeRun["judge_run_id"].(string)
	var storedScore float64
	var storedReason, storedError *string
	if err := env.pool.QueryRow(t.Context(), `SELECT score::float8, judge_reason, judge_error, judge_run_id FROM prompt_runs WHERE id = $1`, judgeRun["id"].(string)).
		Scan(&storedScore, &storedReason, &storedError, &judgeRunID); err != nil {
		t.Fatal(err)
	}
	if storedScore != 5 || storedReason == nil || *storedReason != "excellent" || storedError != nil || judgeRunID == "" {
		t.Fatalf("stored judge result = %v %v %v %q", storedScore, storedReason, storedError, judgeRunID)
	}
	var judgeCost float64
	if err := env.pool.QueryRow(t.Context(), `SELECT cost FROM prompt_runs WHERE id = $1`, judgeRunID).Scan(&judgeCost); err != nil {
		t.Fatal(err)
	}
	if judgeCost <= 0 || summary["total_cost"].(float64) <= judgeRun["cost"].(float64) {
		t.Fatalf("judge cost = %v summary = %#v run = %#v", judgeCost, summary, judgeRun)
	}

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluate", map[string]any{
		"version_id": versionID, "evaluation_set_id": judgeSetID, "model_service_ids": serviceIDs[:1],
		"judge_model_service_id": judgeServices["judge-bad"],
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	evaluation = assetDataMap(t, body)
	summary = evaluation["summary"].(map[string]any)
	if summary["average_score"] != nil || summary["judge_count"].(float64) != 1 || summary["judge_failed_count"].(float64) != 1 {
		t.Fatalf("invalid judge summary = %#v", summary)
	}
	judgeRun = evaluation["runs"].([]any)[0].(map[string]any)
	if judgeRun["score"] != nil || judgeRun["judge_reason"] != nil || judgeRun["judge_error"] == nil || judgeRun["matched"] != false {
		t.Fatalf("invalid judge run = %#v", judgeRun)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluation-runs/"+evaluation["group_id"].(string)+"/quality-score", map[string]any{
		"model_service_id": serviceIDs[0],
	})
	if code != http.StatusBadRequest || body["code"] != "EVALUATION_JUDGE_RUNS_NOT_FOUND" ||
		body["reason"] != "no-ai-review-runs-found-for-this-model-service" {
		t.Fatalf("no judge runs response = %d %#v", code, body)
	}

	var candidateID string
	var qualityScore float64
	if err := env.pool.QueryRow(t.Context(), `
		SELECT id, quality_score::float8 FROM model_candidates
		WHERE model_service_id = $1 AND upstream_model = 'mock-0' AND retired_at IS NULL
	`, serviceIDs[0]).Scan(&candidateID, &qualityScore); err != nil {
		t.Fatal(err)
	}
	if qualityScore != 0.8 {
		t.Fatalf("quality score before apply = %v", qualityScore)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/assets/"+assetID+"/evaluation-runs/"+goodGroupID+"/quality-score", map[string]any{
		"model_service_id": serviceIDs[0],
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	applyResult := assetDataMap(t, body)
	if applyResult["updated_candidates"].(float64) != 1 || applyResult["unresolved_runs"].(float64) != 0 {
		t.Fatalf("quality score apply = %#v", applyResult)
	}
	if err := env.pool.QueryRow(t.Context(), `SELECT quality_score::float8 FROM model_candidates WHERE id = $1`, candidateID).Scan(&qualityScore); err != nil {
		t.Fatal(err)
	}
	if qualityScore != 1 {
		t.Fatalf("quality score after apply = %v", qualityScore)
	}
	var auditCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action = 'model_candidate.quality_score_updated' AND resource_id = $1`, candidateID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("quality score audits = %d, want 1", auditCount)
	}

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/evaluation-sets", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	overviews := body["data"].([]any)
	if len(overviews) != 2 {
		t.Fatalf("evaluation overviews = %#v", overviews)
	}
	var basicOverview map[string]any
	for _, item := range overviews {
		if item.(map[string]any)["id"] == setID {
			basicOverview = item.(map[string]any)
		}
	}
	if basicOverview == nil || basicOverview["case_count"].(float64) != 2 || basicOverview["accuracy"].(float64) != 1 {
		t.Fatalf("basic evaluation overview = %#v", basicOverview)
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/assets/"+assetID+"/evaluation-sets/"+setID, map[string]any{
		"name": "Basic quality updated", "description": "governance edit",
		"cases": []any{map[string]any{"input": map[string]any{"name": "Ada"}, "match_type": "contains", "expected": `"Ada"`}},
	})
	assertAssetStatus(t, code, body, http.StatusOK)

	requestBody := []byte(`{"version_id":"` + versionID + `","variables":{"name":"Ada"},"stream":true}`)
	req, _ := http.NewRequest(http.MethodPost, env.base()+"/api/v1/assets/"+assetID+"/run", bytes.NewReader(requestBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream status=%d headers=%v", resp.StatusCode, resp.Header)
	}
	var streamText strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		streamText.WriteString(scanner.Text() + "\n")
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(streamText.String(), "event: delta") || !strings.Contains(streamText.String(), `"schema_valid":true`) {
		t.Fatalf("stream response = %s", streamText.String())
	}

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/assets/"+assetID+"/runs", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	if got := len(body["data"].([]any)); got < 6 {
		t.Fatalf("run history count = %d, want at least 6", got)
	}
	if atomic.LoadInt32(&requests) < 6 {
		t.Fatalf("upstream requests = %d, want at least 6", requests)
	}
	if atomic.LoadInt32(&proxyRequests) < 1 {
		t.Fatalf("proxy connections = %d, want at least 1", proxyRequests)
	}
}

func tunnelProxyConnection(w http.ResponseWriter, r *http.Request) {
	upstreamConn, err := net.DialTimeout("tcp", r.URL.Host, 5*time.Second)
	if err != nil {
		http.Error(w, "proxy connect failed", http.StatusBadGateway)
		return
	}
	defer upstreamConn.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy hijacking unsupported", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()
	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(upstreamConn, clientBuf)
		_ = upstreamConn.Close()
	}()
	_, _ = io.Copy(clientConn, upstreamConn)
}
