package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

// TestIntegrationMultimodalBatchAPIs covers a successful call on every new endpoint group,
// plus auth/model-not-found/fallback/budget/guardrail paths required by feature f5.
func TestIntegrationMultimodalBatchAPIs(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	var rerankHits, speechHits, transcriptionHits, imageHits, fileHits, batchHits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !strings.HasPrefix(path, "/v1/") && (strings.HasPrefix(path, "/files") || strings.HasPrefix(path, "/batches")) {
			path = "/v1" + path
		}
		switch path {
		case "/v1/rerank":
			rerankHits++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["query"] == "forbidden" {
				t.Errorf("guardrail-blocked rerank reached upstream")
			}
			writeMockJSON(w, map[string]any{
				"id": "rerank_1", "model": body["model"],
				"results": []any{map[string]any{"index": 1, "relevance_score": 0.9}},
				"usage":   map[string]any{"prompt_tokens": 6, "completion_tokens": 2},
			})
		case "/v1/audio/speech":
			speechHits++
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("fake-audio"))
		case "/v1/audio/transcriptions":
			transcriptionHits++
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				t.Errorf("invalid transcription multipart: %v", err)
			}
			if r.FormValue("response_format") == "text" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = w.Write([]byte("hello transcript"))
				return
			}
			writeMockJSON(w, map[string]any{
				"text": "hello transcript", "language": "english", "duration": 1.2,
				"usage": map[string]any{"input_tokens": 4, "output_tokens": 2},
			})
		case "/v1/images/generations":
			imageHits++
			writeMockJSON(w, map[string]any{
				"created": 1700000000, "model": "image-model",
				"data":  []any{map[string]any{"b64_json": "aW1hZ2U="}},
				"usage": map[string]any{"input_tokens": 5, "output_tokens": 8, "total_tokens": 13},
			})
		case "/v1/files":
			fileHits++
			switch r.Method {
			case http.MethodPost:
				if err := r.ParseMultipartForm(64 << 20); err != nil {
					t.Errorf("invalid upload multipart: %v", err)
					http.Error(w, "bad multipart", http.StatusBadRequest)
					return
				}
				writeMockJSON(w, map[string]any{"id": "file_1", "object": "file", "bytes": 4, "created_at": 1700000000, "filename": "batch.jsonl", "purpose": "batch", "status": "uploaded"})
			case http.MethodGet:
				if strings.HasSuffix(r.URL.RawQuery, "purpose=batch") || strings.Contains(r.URL.RawQuery, "purpose=batch") {
					writeMockJSON(w, map[string]any{"object": "list", "data": []any{map[string]any{"id": "file_1", "object": "file"}}})
					return
				}
				writeMockJSON(w, map[string]any{"id": "file_1", "object": "file", "bytes": 4, "created_at": 1700000000, "filename": "batch.jsonl", "purpose": "batch", "status": "processed"})
			case http.MethodDelete:
				writeMockJSON(w, map[string]any{"id": "file_1", "object": "file", "deleted": true})
			}
		case "/v1/files/file_1":
			fileHits++
			writeMockJSON(w, map[string]any{"id": "file_1", "object": "file", "bytes": 4, "created_at": 1700000000, "filename": "batch.jsonl", "purpose": "batch", "status": "processed"})
		case "/v1/files/file_1/content":
			fileHits++
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`{"custom_id":"a","response":{"status_code":200,"body":{"ok":true}}}` + "\n"))
		case "/v1/batches":
			batchHits++
			if r.Method == http.MethodPost {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["model"] == "" {
					http.Error(w, "missing model", http.StatusBadRequest)
					return
				}
				writeMockJSON(w, map[string]any{"id": "batch_1", "object": "batch", "status": "validating", "created_at": 1700000000})
				return
			}
			writeMockJSON(w, map[string]any{"object": "list", "data": []any{map[string]any{"id": "batch_1", "object": "batch", "status": "completed", "output_file_id": "file_1"}}})
		case "/v1/batches/batch_1":
			if r.Method == http.MethodDelete {
				batchHits++
				writeMockJSON(w, map[string]any{"id": "batch_1", "object": "batch", "status": "deleted"})
				return
			}
			batchHits++
			writeMockJSON(w, map[string]any{"id": "batch_1", "object": "batch", "status": "completed", "output_file_id": "file_1"})
		case "/v1/batches/batch_1/delete":
			batchHits++
			writeMockJSON(w, map[string]any{"id": "batch_1", "object": "batch", "status": "deleted"})
		case "/v1/batches/batch_1/cancel":
			batchHits++
			writeMockJSON(w, map[string]any{"id": "batch_1", "object": "batch", "status": "cancelling"})
		case "/v1/batches/batch_1/results":
			batchHits++
			writeMockJSON(w, map[string]any{"batch_id": "batch_1", "results": []any{
				map[string]any{"custom_id": "a", "response": map[string]any{"status_code": 200, "body": map[string]any{"ok": true}}},
			}})
		default:
			t.Logf("unexpected upstream %s %s query=%q", r.Method, r.URL.Path, r.URL.RawQuery)
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	failUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"message":"primary failed"}}`, http.StatusInternalServerError)
	}))
	defer failUpstream.Close()

	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/departments", map[string]any{"name": "Multimodal Department"})
	assertAssetStatus(t, code, body, http.StatusOK)
	departmentID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/projects", map[string]any{"name": "multimodal-project", "department_id": departmentID})
	assertAssetStatus(t, code, body, http.StatusOK)
	projectIDString := assetDataMap(t, body)["id"].(string)
	projectID := uuid.MustParse(projectIDString)
	apiKey := createAssetTestKey(t, admin, projectIDString, "multimodal-app", "multimodal-key")
	if _, err := env.pool.Exec(t.Context(), `UPDATE api_keys SET rate_limit_per_min=500 WHERE name=$1 AND deleted_at IS NULL`, "multimodal-key"); err != nil {
		t.Fatal(err)
	}

	createAccount := func(name, baseURL string) string {
		code, body := doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
			"provider": "openai_compatible", "api_protocol": "openai_chat", "name": name,
			"base_url": baseURL, "api_key": "sk-test-" + name,
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		return assetDataMap(t, body)["id"].(string)
	}
	accountID := createAccount("multimodal-primary", upstream.URL)
	capabilities := []string{"image_generation", "speech", "transcription", "rerank"}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": "multimodal-router", "expose_router": true, "router_model_id": "multimodal-router",
		"candidates": []any{map[string]any{
			"provider_account_id": accountID, "upstream_model": "multimodal-model", "priority": 1, "weight": 1,
			"input_cost_per_million": 10, "output_cost_per_million": 20, "capabilities": capabilities,
		}},
	})
	assertAssetStatus(t, code, body, http.StatusOK)

	// fallback 服务单独建模,避免影响前面的确定性主候选。
	failAccountID := createAccount("multimodal-fail", failUpstream.URL)
	successAccountID := createAccount("multimodal-success", upstream.URL)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": "rerank-fallback", "expose_router": true, "router_model_id": "rerank-fallback",
		"candidates": []any{
			map[string]any{"provider_account_id": failAccountID, "upstream_model": "rerank-fail", "priority": 1, "weight": 1, "input_cost_per_million": 1, "output_cost_per_million": 1, "capabilities": capabilities},
			map[string]any{"provider_account_id": successAccountID, "upstream_model": "rerank-success", "priority": 2, "weight": 1, "input_cost_per_million": 1, "output_cost_per_million": 1, "capabilities": capabilities},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	if err := env.engine.Reload(t.Context(), []bifrostx.ProviderSpec{
		{Provider: "openai_compatible", APIProtocol: "openai_chat", AccountID: accountID, Name: "multimodal-primary", APIKey: "sk-primary", BaseURL: upstream.URL},
		{Provider: "openai_compatible", APIProtocol: "openai_chat", AccountID: failAccountID, Name: "multimodal-fail", APIKey: "sk-fail", BaseURL: failUpstream.URL},
		{Provider: "openai_compatible", APIProtocol: "openai_chat", AccountID: successAccountID, Name: "multimodal-success", APIKey: "sk-success", BaseURL: upstream.URL},
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("authentication and missing model", func(t *testing.T) {
		raw := strings.NewReader(`{"model":"multimodal-router","query":"q","documents":["a"]}`)
		req, _ := http.NewRequest(http.MethodPost, env.base()+"/v1/rerank", raw)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated rerank status = %d", resp.StatusCode)
		}
		code, body := doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{"query": "q", "documents": []string{"a"}}, apiKey)
		if code != http.StatusBadRequest || body.(map[string]any)["error"].(map[string]any)["reason"] != "missing_model" {
			t.Fatalf("missing rerank model status = %d body = %#v", code, body)
		}
		code, _ = doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{"model": "missing", "query": "q", "documents": []string{"a"}}, apiKey)
		if code != http.StatusNotFound {
			t.Fatalf("unknown model status = %d, want 404", code)
		}
	})

	t.Run("rerank and usage attribution", func(t *testing.T) {
		code, body := doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{
			"model": "multimodal-router", "query": "gateway", "documents": []string{"first", "second"}, "top_n": 1, "return_documents": true,
		}, apiKey)
		if code != http.StatusOK {
			t.Fatalf("rerank status = %d body = %#v", code, body)
		}
		data := body.(map[string]any)
		results := data["results"].([]any)
		if len(results) != 1 || data["model"] != "multimodal-model" {
			t.Fatalf("unexpected rerank response %#v", data)
		}
		var usageCount int
		if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM usage_records WHERE project_id=$1`, projectID).Scan(&usageCount); err != nil {
			t.Fatal(err)
		}
		t.Logf("rerank usage rows=%d", usageCount)
		usage := waitMultimodalUsage(t, env, projectID, "openai_rerank")
		if usage["input_tokens"].(float64) != 6 || usage["output_tokens"].(float64) != 2 || usage["cost"].(float64) != 0.0001 {
			t.Fatalf("unexpected rerank usage %#v", usage)
		}
	})

	t.Run("audio image and binary content types", func(t *testing.T) {
		resp := doDataRequest(t, http.MethodPost, "/v1/audio/speech", map[string]any{
			"model": "multimodal-router", "input": "hello", "voice": "alloy", "response_format": "mp3",
		}, apiKey)
		defer resp.Body.Close()
		audio, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/mpeg" || string(audio) != "fake-audio" {
			t.Fatalf("speech status=%d type=%s audio=%q", resp.StatusCode, resp.Header.Get("Content-Type"), audio)
		}
		waitMultimodalUsage(t, env, projectID, "openai_speech")

		resp = doDataRequest(t, http.MethodPost, "/v1/audio/transcriptions", nil, apiKey, func(w *multipart.Writer) {
			_ = w.WriteField("model", "multimodal-router")
			_ = w.WriteField("response_format", "text")
			part, _ := w.CreateFormFile("file", "audio.wav")
			_, _ = part.Write([]byte("wav"))
			w.Close()
		})
		text, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(text) != "hello transcript" {
			t.Fatalf("transcription status=%d text=%q", resp.StatusCode, text)
		}
		waitMultimodalUsage(t, env, projectID, "openai_transcriptions")

		code, body := doDataJSON(t, http.MethodPost, "/v1/images/generations", map[string]any{
			"model": "multimodal-router", "prompt": "a gateway", "n": 1, "size": "1024x1024", "quality": "high", "response_format": "b64_json",
		}, apiKey)
		if code != http.StatusOK || body.(map[string]any)["data"].([]any)[0].(map[string]any)["b64_json"] != "aW1hZ2U=" {
			t.Fatalf("image status = %d body = %#v", code, body)
		}
		waitMultimodalUsage(t, env, projectID, "openai_images")
	})

	t.Run("files and batches", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("model", "multimodal-router")
		_ = w.WriteField("purpose", "batch")
		part, _ := w.CreateFormFile("file", "batch.jsonl")
		_, _ = part.Write([]byte("line"))
		w.Close()
		req, _ := http.NewRequest(http.MethodPost, env.base()+"/v1/files", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var uploaded map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&uploaded)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || uploaded["id"] != "file_1" {
			t.Fatalf("upload status=%d body=%#v", resp.StatusCode, uploaded)
		}

		code, body := doDataJSON(t, http.MethodGet, "/v1/files?model=multimodal-router&purpose=batch&limit=10", nil, apiKey)
		if code != http.StatusOK || body.(map[string]any)["data"].([]any)[0].(map[string]any)["id"] != "file_1" {
			t.Fatalf("file list status = %d body = %#v", code, body)
		}
		code, _ = doDataJSON(t, http.MethodGet, "/v1/files/file_1?model=multimodal-router", nil, apiKey)
		if code != http.StatusOK {
			t.Fatalf("file retrieve status = %d", code)
		}
		resp = doDataRequest(t, http.MethodGet, "/v1/files/file_1/content?model=multimodal-router", nil, apiKey)
		content, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(content) != `{"custom_id":"a","response":{"status_code":200,"body":{"ok":true}}}`+"\n" {
			t.Fatalf("file content status=%d body=%q", resp.StatusCode, content)
		}
		code, _ = doDataJSON(t, http.MethodDelete, "/v1/files/file_1?model=multimodal-router", nil, apiKey)
		if code != http.StatusOK {
			t.Fatalf("file delete status = %d", code)
		}

		code, body = doDataJSON(t, http.MethodPost, "/v1/batches", map[string]any{
			"model": "multimodal-router", "input_file_id": "file_1", "endpoint": "/v1/chat/completions", "completion_window": "24h",
		}, apiKey)
		if code != http.StatusOK || body.(map[string]any)["id"] != "batch_1" {
			t.Fatalf("batch create status = %d body = %#v", code, body)
		}
		code, _ = doDataJSON(t, http.MethodGet, "/v1/batches?model=multimodal-router", nil, apiKey)
		if code != http.StatusOK {
			t.Fatalf("batch list status = %d", code)
		}
		code, _ = doDataJSON(t, http.MethodGet, "/v1/batches/batch_1?model=multimodal-router", nil, apiKey)
		if code != http.StatusOK {
			t.Fatalf("batch retrieve status = %d", code)
		}
		code, _ = doDataJSON(t, http.MethodPost, "/v1/batches/batch_1/cancel?model=multimodal-router", nil, apiKey)
		if code != http.StatusOK {
			t.Fatalf("batch cancel status = %d", code)
		}
		resp = doDataRequest(t, http.MethodGet, "/v1/batches/batch_1/results?model=multimodal-router", nil, apiKey)
		results, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(results), `"custom_id":"a"`) || strings.Contains(string(results), "\n\n") {
			t.Fatalf("batch results status=%d body=%q", resp.StatusCode, results)
		}
		code, batchDeleteBody := doDataJSON(t, http.MethodDelete, "/v1/batches/batch_1?model=multimodal-router", nil, apiKey)
		// Bifrost 的 OpenAI provider 当前不支持 batch delete;网关明确返回 501,不伪装成上游故障。
		errObj := batchDeleteBody.(map[string]any)["error"].(map[string]any)
		if code != http.StatusNotImplemented || errObj["code"] != "unsupported_operation" || errObj["reason"] != "unsupported_operation" || errObj["type"] != "invalid_request_error" {
			t.Fatalf("batch delete status = %d body = %#v", code, batchDeleteBody)
		}
		waitMultimodalUsage(t, env, projectID, "openai_files")
		waitMultimodalUsage(t, env, projectID, "openai_batches")
	})

	t.Run("fallback", func(t *testing.T) {
		code, body := doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{
			"model": "rerank-fallback", "query": "fallback", "documents": []string{"doc"},
		}, apiKey)
		if code != http.StatusOK || body.(map[string]any)["model"] != "rerank-success" {
			t.Fatalf("fallback status = %d body = %#v", code, body)
		}
	})

	t.Run("budget and guardrail", func(t *testing.T) {
		var orgID uuid.UUID
		if err := env.pool.QueryRow(t.Context(), `SELECT id FROM organizations LIMIT 1`).Scan(&orgID); err != nil {
			t.Fatal(err)
		}
		budgetID := uuid.Must(uuid.NewV7())
		_, err := env.pool.Exec(t.Context(), `
			INSERT INTO budget_windows(id, organization_id, scope_type, scope_id, window_start, window_end, limit_amount, spent_amount, reserved_amount, currency)
			VALUES ($1,$2,'project',$3,now(),now()+interval '1 hour',0,0,0,'USD')
		`, budgetID, orgID, projectID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = env.pool.Exec(context.Background(), `DELETE FROM budget_windows WHERE id=$1`, budgetID) })
		code, bodyAny := doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{"model": "multimodal-router", "query": "budget", "documents": []string{"doc"}}, apiKey)
		if code != http.StatusConflict && code != http.StatusTooManyRequests {
			t.Fatalf("budget status = %d body = %#v", code, bodyAny)
		}
		if _, err := env.pool.Exec(t.Context(), `DELETE FROM budget_windows WHERE id=$1`, budgetID); err != nil {
			t.Fatal(err)
		}

		code, policyBody := doJSON(t, admin, http.MethodPatch, "/api/v1/system/guardrail-policy", map[string]any{
			"input_enabled": true, "output_enabled": false, "blocked_keywords": []string{"forbidden"},
		})
		if code != http.StatusOK {
			t.Fatalf("guardrail policy status = %d body = %#v", code, policyBody)
		}
		var policyInput bool
		var policyKeywords []byte
		if err := env.pool.QueryRow(t.Context(),
			`SELECT input_enabled, blocked_keywords FROM guardrail_policies WHERE organization_id=$1`, orgID,
		).Scan(&policyInput, &policyKeywords); err != nil || !policyInput || string(policyKeywords) != `["forbidden"]` {
			t.Fatalf("guardrail policy persisted input=%v keywords=%q err=%v body=%#v", policyInput, policyKeywords, err, policyBody)
		}
		t.Cleanup(func() {
			_, _ = env.pool.Exec(context.Background(), `DELETE FROM guardrail_policies WHERE organization_id=$1`, orgID)
		})
		code, bodyAny = doDataJSON(t, http.MethodPost, "/v1/rerank", map[string]any{"model": "multimodal-router", "query": "forbidden", "documents": []string{"doc"}}, apiKey)
		if code != http.StatusBadRequest || bodyAny.(map[string]any)["error"].(map[string]any)["reason"] != "guardrail_blocked" {
			t.Fatalf("guardrail status = %d body = %#v", code, bodyAny)
		}
	})
}

func writeMockJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func doDataRequest(t *testing.T, method, path string, payload any, apiKey string, multipartFn ...func(*multipart.Writer)) *http.Response {
	t.Helper()
	var reader io.Reader
	contentType := "application/json"
	if len(multipartFn) > 0 {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		multipartFn[0](w)
		reader = bytes.NewReader(buf.Bytes())
		contentType = w.FormDataContentType()
	} else if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, itEnv.base()+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func waitMultimodalUsage(t *testing.T, env *integrationEnv, projectID uuid.UUID, protocol string) map[string]any {
	t.Helper()
	for range 60 {
		var state, protocolValue, costText string
		var statusCode, inputTokens, outputTokens int64
		err := env.pool.QueryRow(t.Context(), `
			SELECT state, COALESCE(status_code, 0), COALESCE(protocol, ''), input_tokens, output_tokens, cost::text
			FROM usage_records WHERE project_id=$1 AND protocol=$2 ORDER BY created_at DESC LIMIT 1
		`, projectID, protocol).Scan(&state, &statusCode, &protocolValue, &inputTokens, &outputTokens, &costText)
		if err == nil && protocolValue == protocol {
			cost, _ := strconv.ParseFloat(costText, 64)
			return map[string]any{
				"state": state, "status_code": float64(statusCode), "protocol": protocolValue,
				"input_tokens": float64(inputTokens), "output_tokens": float64(outputTokens), "cost": cost,
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("usage record for %s was not finalized", protocol)
	return nil
}
