package httpx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

func createResponseCacheProvider(t *testing.T, admin *http.Client, upstreamURL, name string) string {
	t.Helper()
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "openai_compatible", "name": name, "base_url": upstreamURL,
		"api_key": "sk-response-cache-0123456789abcdef",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	accountID := assetDataMap(t, body)["id"].(string)
	if err := itEnv.engine.Reload(t.Context(), []bifrostx.ProviderSpec{{
		Provider: "openai_compatible", AccountID: accountID, Name: name,
		APIKey: "sk-response-cache-0123456789abcdef", BaseURL: upstreamURL,
	}}); err != nil {
		t.Fatal(err)
	}
	return accountID
}

func createResponseCacheService(t *testing.T, admin *http.Client, accountID, name, routerModel string, enabled bool, ttl int) string {
	t.Helper()
	payload := map[string]any{
		"name": name, "expose_router": true, "router_model_id": routerModel,
		"response_cache": map[string]any{"enabled": enabled, "ttl_seconds": ttl},
		"candidates": []any{map[string]any{
			"provider_account_id": accountID, "upstream_model": "cache-mock",
			"priority": 1, "weight": 1, "input_cost_per_million": 0, "output_cost_per_million": 0,
		}},
	}
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/model-services", payload)
	assertAssetStatus(t, code, body, http.StatusOK)
	return assetDataMap(t, body)["id"].(string)
}

func doCacheDataRequest(t *testing.T, method, path string, payload any, key string) (int, http.Header, []byte) {
	t.Helper()
	var reader *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, itEnv.base()+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

func TestIntegrationResponseCache(t *testing.T) {
	env := setupIntegration(t)
	var calls atomic.Int32
	var failNext atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failNext.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream failed"}}`))
			return
		}
		call := calls.Add(1)
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode upstream request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		content := fmt.Sprintf("cache-answer-%d", call)
		if request["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			first, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-cache", "object": "chat.completion.chunk", "created": 1,
				"model":   request["model"],
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": content}}},
			})
			finish, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-cache", "object": "chat.completion.chunk", "created": 1,
				"model":   request["model"],
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			})
			usage, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-cache", "object": "chat.completion.chunk", "created": 1,
				"model": request["model"], "choices": []any{},
				"usage": map[string]any{"prompt_tokens": 21, "completion_tokens": 7, "total_tokens": 28},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: %s\n\ndata: [DONE]\n\n", first, finish, usage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-cache", "object": "chat.completion", "created": 1, "model": request["model"],
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 21, "completion_tokens": 7, "total_tokens": 28},
		})
	}))
	defer upstream.Close()

	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	departmentID := createAssetTestDepartment(t, admin)
	projectID := createAssetTestProject(t, admin, departmentID, "Response Cache Project")
	apiKey := createAssetTestKey(t, admin, projectID, "Response Cache App", "Response Cache Key")
	accountID := createResponseCacheProvider(t, admin, upstream.URL, "Response Cache Upstream")
	_ = createResponseCacheService(t, admin, accountID, "Cache Off Service", "cache-off-model", false, 600)
	serviceA := createResponseCacheService(t, admin, accountID, "Cache Service A", "cache-router-a", true, 86400)
	serviceB := createResponseCacheService(t, admin, accountID, "Cache Service B", "cache-router-b", true, 86400)

	code, body := doJSON(t, admin, http.MethodGet, "/api/v1/model-services", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	services := body["data"].([]any)
	var sawCache bool
	for _, raw := range services {
		service := raw.(map[string]any)
		if service["id"] == serviceA {
			cache := service["response_cache"].(map[string]any)
			if cache["enabled"] != true || cache["ttl_seconds"].(float64) != 86400 {
				t.Fatalf("service response_cache = %#v", cache)
			}
			sawCache = true
		}
	}
	if !sawCache {
		t.Fatal("created cache service missing from list")
	}

	// 未开启缓存的服务不添加响应头,也不会写缓存。
	status, header, raw := doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model": "cache-off-model", "messages": []any{map[string]any{"role": "user", "content": "same"}},
	}, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "" || !bytes.Contains(raw, []byte("cache-answer-1")) {
		t.Fatalf("disabled cache response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// 非流式 MISS 后第二次 HIT,上游不再被调用。
	request := map[string]any{
		"model": "cache-router-a", "temperature": 0.1,
		"messages": []any{map[string]any{"role": "user", "content": "same"}},
	}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", request, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "MISS" || !bytes.Contains(raw, []byte("cache-answer-2")) {
		t.Fatalf("first cached response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", request, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "HIT" || !bytes.Contains(raw, []byte("cache-answer-2")) {
		t.Fatalf("second cached response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// 缓存可跨 stream 标志复用。
	streamRequest := map[string]any{"model": "cache-router-a", "temperature": 0.1, "stream": true,
		"messages": request["messages"]}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", streamRequest, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "HIT" ||
		!bytes.Contains(raw, []byte("cache-answer-2")) || !bytes.Contains(raw, []byte("data: [DONE]")) {
		t.Fatalf("stream hit response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// cache:false 绕过且不覆盖已有缓存。
	bypassRequest := map[string]any{"model": "cache-router-a", "temperature": 0.1, "cache": false,
		"messages": request["messages"]}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", bypassRequest, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "BYPASS" || !bytes.Contains(raw, []byte("cache-answer-3")) {
		t.Fatalf("bypass response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", streamRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "HIT" || !bytes.Contains(raw, []byte("cache-answer-2")) {
		t.Fatalf("bypass changed cache: header=%q body=%s", header.Get("X-Omniflux-Cache"), raw)
	}

	// 不同模型服务互不命中。
	otherRequest := map[string]any{"model": "cache-router-b", "temperature": 0.1,
		"messages": request["messages"]}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", otherRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "MISS" || !bytes.Contains(raw, []byte("cache-answer-4")) {
		t.Fatalf("other service response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// 非流式成功写入后,流式反向命中。
	nonStreamWrite := map[string]any{"model": "cache-router-b", "temperature": 0.2,
		"messages": request["messages"]}
	status, header, _ = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", nonStreamWrite, apiKey)
	if header.Get("X-Omniflux-Cache") != "MISS" {
		t.Fatalf("non-stream write header=%q", header.Get("X-Omniflux-Cache"))
	}
	otherStream := map[string]any{"model": "cache-router-b", "temperature": 0.2, "stream": true,
		"messages": request["messages"]}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", otherStream, apiKey)
	if header.Get("X-Omniflux-Cache") != "HIT" || !bytes.Contains(raw, []byte("cache-answer-5")) {
		t.Fatalf("reverse stream hit status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// 上游失败保持 BYPASS 且不写缓存。
	failRequest := map[string]any{"model": "cache-router-a", "temperature": 0.3,
		"messages": request["messages"]}
	failNext.Store(true)
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", failRequest, apiKey)
	if status != http.StatusInternalServerError || header.Get("X-Omniflux-Cache") != "BYPASS" {
		t.Fatalf("failed upstream response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", failRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "MISS" || !bytes.Contains(raw, []byte("cache-answer-6")) {
		t.Fatalf("failed response was cached: status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

	// TTL 过期后重新调用上游。
	ttlRequest := map[string]any{"model": "cache-router-b", "temperature": 0.6, "cache": map[string]any{"ttl": 1},
		"messages": request["messages"]}
	status, header, _ = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", ttlRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "MISS" {
		t.Fatalf("TTL prewrite header=%q", header.Get("X-Omniflux-Cache"))
	}
	time.Sleep(1100 * time.Millisecond)
	ttlRequest["cache"] = map[string]any{"ttl": 1}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", ttlRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "MISS" || !bytes.Contains(raw, []byte("cache-answer-8")) {
		t.Fatalf("TTL expired response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}
	status, header, _ = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", ttlRequest, apiKey)
	if header.Get("X-Omniflux-Cache") != "HIT" {
		t.Fatalf("request TTL hit header=%q", header.Get("X-Omniflux-Cache"))
	}

	// 请求 TTL 非法返回 400。
	invalid := map[string]any{"model": "cache-router-b", "cache": map[string]any{"ttl": 0},
		"messages": request["messages"]}
	status, _, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", invalid, apiKey)
	if status != http.StatusBadRequest || !bytes.Contains(raw, []byte("invalid_cache_ttl")) {
		t.Fatalf("invalid TTL status=%d body=%s", status, raw)
	}

	// 命中用量 cost=0、cache_hit=true。
	var cachedCount int
	for range 20 {
		if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM usage_records WHERE cache_hit AND cost = 0`).Scan(&cachedCount); err != nil {
			t.Fatal(err)
		}
		if cachedCount > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if cachedCount == 0 {
		t.Fatal("no cache_hit usage recorded")
	}

	// 等待命中定稿后验证汇总列序:该服务 6 次请求、2 次命中,均成功且无失败。
	var summary map[string]any
	for range 20 {
		code, body = doJSON(t, admin, http.MethodGet, "/api/v1/usage/summary?model_service_id="+serviceB+"&days=7", nil)
		assertAssetStatus(t, code, body, http.StatusOK)
		summary = body["data"].(map[string]any)
		if summary["total_requests"].(float64) == 6 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if summary["total_requests"].(float64) != 6 || summary["cache_hits"].(float64) != 2 ||
		summary["success_requests"].(float64) != 6 || summary["failed_requests"].(float64) != 0 {
		t.Fatalf("usage summary = %#v, want requests/cache/success/failed 6/2/6/0", summary)
	}

	// 清空接口同步删除缓存并写审计。
	code, body = doJSON(t, admin, http.MethodDelete, "/api/v1/model-services/"+serviceB+"/response-cache", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	deleted, ok := body["data"].(map[string]any)["deleted"].(float64)
	if !ok || deleted < 1 {
		t.Fatalf("purge response=%#v", body)
	}
	var auditCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action = 'model_service.response_cache_purged' AND resource_id = $1`, serviceB).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("purge audit count = %d, want 1", auditCount)
	}

	// Redis 不可用不影响请求成功,并标记 BYPASS。
	_ = env.redis.Close()
	redisRequest := map[string]any{"model": "cache-router-b", "temperature": 0.4,
		"messages": request["messages"]}
	status, header, raw = doCacheDataRequest(t, http.MethodPost, "/v1/chat/completions", redisRequest, apiKey)
	if status != http.StatusOK || header.Get("X-Omniflux-Cache") != "BYPASS" || !bytes.Contains(raw, []byte("cache-answer-9")) {
		t.Fatalf("redis unavailable response status=%d header=%q body=%s", status, header.Get("X-Omniflux-Cache"), raw)
	}

}
