package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/bifrostx"
)

// budgetTestEnv 是每个预算场景独立的上游、模型服务和 API Key。
type budgetTestEnv struct {
	upstream  *httptest.Server
	admin     *http.Client
	key       string
	keyID     uuid.UUID
	projectID string
	serviceID uuid.UUID
	budgetID  uuid.UUID
}

func setupBudgetTestEnv(t *testing.T, name string, limit string, mode string, failOpen bool) *budgetTestEnv {
	t.Helper()
	env := setupIntegrationWithBudgetFailOpen(t, failOpen)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "fail-nonstream" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "upstream unavailable"}})
			return
		}
		if mode == "stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			first, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-budget-stream", "object": "chat.completion.chunk", "created": 1,
				"model":   name + "-model",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "partial"}, "finish_reason": "stop"}},
			})
			fmt.Fprintf(w, "data: %s\n\n", first)
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
			usage, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-budget-stream", "object": "chat.completion.chunk", "created": 1,
				"model":   name + "-model",
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150},
			})
			fmt.Fprintf(w, "data: %s\n\n", usage)
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/embeddings" || r.URL.Path == "/v1/embeddings" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list", "model": name + "-model",
				"data":  []any{map[string]any{"object": "embedding", "index": 0, "embedding": []float64{0.1, 0.2}}},
				"usage": map[string]any{"prompt_tokens": 0, "total_tokens": 0},
			})
			return
		}
		if mode == "concurrent-chat" {
			// 短暂保持在途请求，确保其余并发请求同时进入 reserveBudgets 检验预占互斥；
			// 返回 2000 tokens（真实成本 0.002），使单限额 0.005 下无论是否已结算最多仅放行 2 笔。
			time.Sleep(50 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chatcmpl-budget", "object": "chat.completion", "created": 1, "model": name + "-model",
				"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 1000, "completion_tokens": 1000, "total_tokens": 2000},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-budget", "object": "chat.completion", "created": 1, "model": name + "-model",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150},
		})
	}))
	t.Cleanup(upstream.Close)

	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/departments", map[string]any{"name": name + " Department"})
	assertAssetStatus(t, code, body, http.StatusOK)
	departmentID := assetDataMap(t, body)["id"].(string)
	projectID := createAssetTestProject(t, admin, departmentID, name+" Project")
	apiKey := createAssetTestKey(t, admin, projectID, name+" App", name+" Key")

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "openai_compatible", "name": name + "-upstream", "base_url": upstream.URL,
		"api_key": "sk-budget-test-0123456789",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	accountID := assetDataMap(t, body)["id"].(string)
	if err := env.engine.Reload(t.Context(), []bifrostx.ProviderSpec{{
		Provider: "openai_compatible", AccountID: accountID, Name: name + "-upstream",
		APIKey: "sk-budget-test-0123456789", BaseURL: upstream.URL,
	}}); err != nil {
		t.Fatal(err)
	}

	cost := 1.0
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": name + "-service", "candidates": []any{map[string]any{
			"provider_account_id": accountID, "upstream_model": name + "-model", "priority": 1, "weight": 1,
			"input_cost_per_million": cost, "output_cost_per_million": cost, "quality_score": 0.8,
		}},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	serviceID, err := uuid.Parse(assetDataMap(t, body)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}

	var keyID uuid.UUID
	if err := env.pool.QueryRow(t.Context(),
		`SELECT id FROM api_keys WHERE name = $1 AND deleted_at IS NULL`, name+" Key").Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	var budgetID uuid.UUID
	if err := env.pool.QueryRow(t.Context(), `
		INSERT INTO budget_windows(organization_id, scope_type, scope_id, window_start, window_end,
			limit_amount, spent_amount, reserved_amount, currency)
		SELECT organization_id, 'api_key', $1, now(), now() + interval '1 hour', $2, 0, 0, 'USD'
		FROM api_keys WHERE id = $1
		RETURNING id
	`, keyID, limit).Scan(&budgetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM budget_windows WHERE id = $1`, budgetID)
	})
	return &budgetTestEnv{
		upstream: upstream, admin: admin, key: apiKey,
		keyID: keyID, projectID: projectID, serviceID: serviceID, budgetID: budgetID,
	}
}

func budgetDiscardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// keyCtxOrganizationID 返回集成种子组织的 ID,仅用于测试插入预算窗口。
func keyCtxOrganizationID(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := itEnv.pool.QueryRow(t.Context(), `SELECT id FROM organizations LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func budgetWindowAmounts(t *testing.T, id uuid.UUID) (string, string, string) {
	t.Helper()
	var limit, spent, reserved string
	if err := itEnv.pool.QueryRow(t.Context(),
		`SELECT limit_amount::text, spent_amount::text, reserved_amount::text FROM budget_windows WHERE id = $1`,
		id).Scan(&limit, &spent, &reserved); err != nil {
		t.Fatal(err)
	}
	return limit, spent, reserved
}

// streamDelayDoneWriter 模拟客户端在收到最终 usage chunk 后立即断开:
// 代理先放行 usage,再等客户端关闭后让 [DONE] 写入失败。
type streamDelayDoneWriter struct {
	http.ResponseWriter
}

func (w *streamDelayDoneWriter) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("data: [DONE]")) {
		for i := 0; i < 100; i++ {
			if notifier, ok := w.ResponseWriter.(http.CloseNotifier); ok && notifier.CloseNotify() != nil {
				select {
				case <-notifier.CloseNotify():
					return 0, http.ErrAbortHandler
				case <-time.After(10 * time.Millisecond):
				}
			} else {
				time.Sleep(10 * time.Millisecond)
			}
		}
		return 0, fmt.Errorf("client disconnected before stream done")
	}
	return w.ResponseWriter.Write(data)
}

func (w *streamDelayDoneWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func TestBudgetReservationLifecycle(t *testing.T) {
	env := setupIntegration(t)

	t.Run("concurrent hard limit prevents overspend", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetConcurrent", "0.00500000", "concurrent-chat", false)
		requests := 10
		type result struct {
			status int
			code   string
		}
		results := make([]result, requests)
		var wg sync.WaitGroup
		for i := range requests {
			wg.Add(1)
			go func(slot int) {
				defer wg.Done()
				code, raw := doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
					"model":                 "BudgetConcurrent-model",
					"messages":              []any{map[string]any{"role": "user", "content": "budget"}},
					"max_completion_tokens": 1950,
				}, fixture.key)
				decoded := raw.(map[string]any)
				errorCode := ""
				if errObj, ok := decoded["error"].(map[string]any); ok {
					errorCode, _ = errObj["code"].(string)
				}
				results[slot] = result{status: code, code: errorCode}
			}(i)
		}
		wg.Wait()

		allowed, rejected := 0, 0
		for _, item := range results {
			switch item.status {
			case http.StatusOK:
				allowed++
			case http.StatusTooManyRequests:
				rejected++
				if item.code != "budget_exceeded" {
					t.Fatalf("rejected code = %q, want budget_exceeded", item.code)
				}
			default:
				t.Fatalf("unexpected chat status %d", item.status)
			}
		}
		if allowed < 2 || allowed > 3 || rejected != requests-allowed {
			t.Fatalf("chat outcomes allowed=%d rejected=%d, want 2-3 successes", allowed, rejected)
		}
		limit, spent, reserved := budgetWindowAmounts(t, fixture.budgetID)
		if limit != "0.00500000" || reserved != "0.00000000" {
			t.Fatalf("concurrent amounts limit=%s spent=%s reserved=%s", limit, spent, reserved)
		}
		spentValue, _ := strconv.ParseFloat(spent, 64)
		if spentValue <= 0 || spentValue > 0.005 {
			t.Fatalf("spent = %s, want > 0 and <= limit", spent)
		}
		var usageCount int
		if err := env.pool.QueryRow(t.Context(),
			`SELECT count(*) FROM usage_records WHERE model_service_id = $1`, fixture.serviceID).Scan(&usageCount); err != nil {
			t.Fatal(err)
		}
		if usageCount != allowed {
			t.Fatalf("usage records = %d, successful requests = %d", usageCount, allowed)
		}
		var usageCostText, windowSpent string
		if err := env.pool.QueryRow(t.Context(), `
			SELECT COALESCE(sum(cost), 0)::text, (SELECT spent_amount::text FROM budget_windows WHERE id = $2)
			FROM usage_records WHERE model_service_id = $1
		`, fixture.serviceID, fixture.budgetID).Scan(&usageCostText, &windowSpent); err != nil {
			t.Fatal(err)
		}
		if usageCostText != windowSpent {
			t.Fatalf("usage cost sum=%s does not equal budget spent=%s", usageCostText, windowSpent)
		}
	})

	t.Run("budget rejection finalizes agent run", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetAgentBlock", "0", "nonstream", false)
		code, body := doJSON(t, fixture.admin, http.MethodPost, "/api/v1/assets", map[string]any{
			"name": "Budget Agent Prompt", "spec": map[string]any{
				"template": "Say ok", "model_service_id": fixture.serviceID, "variables": []any{},
			},
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		promptID := assetDataMap(t, body)["id"].(string)
		promptVersionID := assetDataMap(t, body)["version_id"].(string)
		code, body = doJSON(t, fixture.admin, http.MethodPost, "/api/v1/assets", map[string]any{
			"asset_type": "agent", "name": "Budget Blocked Agent", "spec": map[string]any{
				"prompt_template_id": promptID, "prompt_version_id": promptVersionID,
				"model_service_id": fixture.serviceID, "max_history_messages": 20,
			},
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		agentID := assetDataMap(t, body)["id"].(string)
		versionID := assetDataMap(t, body)["version_id"].(string)
		code, body = doJSON(t, fixture.admin, http.MethodPost, "/api/v1/assets/"+agentID+"/publish", map[string]any{"version_id": versionID})
		assertAssetStatus(t, code, body, http.StatusOK)
		code, body = doJSON(t, fixture.admin, http.MethodPost, "/api/v1/assets/"+agentID+"/grants", map[string]any{
			"subject_type": "project", "subject_id": fixture.projectID, "actions": []string{"read", "invoke"},
		})
		assertAssetStatus(t, code, body, http.StatusOK)

		code, _, raw := doAgentAPIRequest(t, fixture.key, "Budget Blocked Agent", map[string]any{"message": "blocked"}, false)
		if code != http.StatusTooManyRequests {
			t.Fatalf("agent chat status = %d body = %s", code, raw)
		}
		var status string
		if err := env.pool.QueryRow(t.Context(), `
			SELECT status FROM agent_runs WHERE asset_id = $1 ORDER BY created_at DESC LIMIT 1
		`, agentID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "failed" {
			t.Fatalf("agent run status = %s, want failed", status)
		}
	})

	t.Run("success failure release and settlement idempotence", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetLifecycle", "100", "nonstream", false)
		code, raw := doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
			"model": "BudgetLifecycle-model", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
			"max_completion_tokens": 50,
		}, fixture.key)
		if code != http.StatusOK {
			t.Fatalf("successful chat status = %d body = %#v", code, raw)
		}
		var costText string
		var reservationState string
		if err := env.pool.QueryRow(t.Context(), `
			SELECT u.cost::text, r.state
			FROM usage_records u
			JOIN budget_reservations r ON r.request_id = u.request_id
			WHERE u.model_service_id = $1
			ORDER BY u.created_at DESC LIMIT 1
		`, fixture.serviceID).Scan(&costText, &reservationState); err != nil {
			t.Fatal(err)
		}
		if reservationState != "settled" || costText != "0.00015000" {
			t.Fatalf("settlement state=%s cost=%s, want settled/0.00015000", reservationState, costText)
		}
		_, spent, reserved := budgetWindowAmounts(t, fixture.budgetID)
		if spent != "0.00015000" || reserved != "0.00000000" {
			t.Fatalf("success amounts spent=%s reserved=%s", spent, reserved)
		}

		failed := setupBudgetTestEnv(t, "BudgetFailed", "100", "fail-nonstream", false)
		code, _ = doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
			"model": "BudgetFailed-model", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
			"max_completion_tokens": 50,
		}, failed.key)
		if code != http.StatusBadGateway {
			t.Fatalf("failed chat status = %d, want bad gateway", code)
		}
		_, spent, reserved = budgetWindowAmounts(t, failed.budgetID)
		if spent != "0.00000000" || reserved != "0.00000000" {
			t.Fatalf("failed amounts spent=%s reserved=%s, want zero", spent, reserved)
		}
		var released int
		if err := env.pool.QueryRow(t.Context(),
			`SELECT count(*) FROM budget_reservations WHERE request_id IN (SELECT request_id FROM usage_records WHERE model_service_id = $1) AND state = 'released'`,
			failed.serviceID).Scan(&released); err != nil {
			t.Fatal(err)
		}
		if released != 1 {
			t.Fatalf("released reservations = %d, want 1", released)
		}
	})

	t.Run("embedding usage records use embeddings protocol", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetEmbedding", "100", "nonstream", false)
		code, raw := doDataJSON(t, http.MethodPost, "/v1/embeddings", map[string]any{
			"model": "BudgetEmbedding-model", "input": "embedding request",
		}, fixture.key)
		if code != http.StatusOK {
			t.Fatalf("successful embedding status = %d body = %#v", code, raw)
		}
		body := raw.(map[string]any)
		if body["object"] != "list" || body["model"] != "BudgetEmbedding-model" {
			t.Fatalf("embedding response identity = %#v", body)
		}
		items := body["data"].([]any)
		if len(items) != 1 {
			t.Fatalf("embedding items = %d, want 1", len(items))
		}
		item := items[0].(map[string]any)
		if item["object"] != "embedding" || item["index"].(float64) != 0 {
			t.Fatalf("embedding item = %#v", item)
		}
		vector := item["embedding"].([]any)
		if len(vector) != 2 || vector[0].(float64) != 0.1 || vector[1].(float64) != 0.2 {
			t.Fatalf("embedding vector = %#v", vector)
		}
		usage := body["usage"].(map[string]any)
		if usage["prompt_tokens"].(float64) != 0 || usage["total_tokens"].(float64) != 0 {
			t.Fatalf("embedding usage = %#v", usage)
		}
		var state, protocol string
		if err := env.pool.QueryRow(t.Context(),
			`SELECT state, protocol FROM usage_records WHERE model_service_id = $1 ORDER BY created_at DESC LIMIT 1`,
			fixture.serviceID).Scan(&state, &protocol); err != nil {
			t.Fatal(err)
		}
		if state != "success" {
			t.Fatalf("successful embedding state = %s", state)
		}
		if protocol != "openai_embeddings" {
			t.Fatalf("successful embedding protocol = %s", protocol)
		}

		failed := setupBudgetTestEnv(t, "BudgetEmbeddingFailed", "100", "fail-nonstream", false)
		code, _ = doDataJSON(t, http.MethodPost, "/v1/embeddings", map[string]any{
			"model": "BudgetEmbeddingFailed-model", "input": "embedding request",
		}, failed.key)
		if code != http.StatusBadGateway {
			t.Fatalf("failed embedding status = %d, want bad gateway", code)
		}
		if err := env.pool.QueryRow(t.Context(),
			`SELECT state, protocol FROM usage_records WHERE model_service_id = $1 ORDER BY created_at DESC LIMIT 1`,
			failed.serviceID).Scan(&state, &protocol); err != nil {
			t.Fatal(err)
		}
		if state != "failed" {
			t.Fatalf("failed embedding state = %s", state)
		}
		if protocol != "openai_embeddings" {
			t.Fatalf("failed embedding protocol = %s", protocol)
		}
	})

	t.Run("stream interruption settles observed tokens", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetStream", "100", "stream", false)
		payload, _ := json.Marshal(map[string]any{
			"model": "BudgetStream-model", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
			"max_completion_tokens": 50, "stream": true,
		})
		// 通过测试代理分离 usage 写入与 [DONE] 写入,稳定复现客户端收到 usage 后断开。
		planeHandler := itEnv.srv.Config.Handler
		proxy := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
			planeHandler.ServeHTTP(&streamDelayDoneWriter{ResponseWriter: responseWriter}, request)
		}))
		t.Cleanup(proxy.Close)
		requestCtx, cancelRequest := context.WithCancel(t.Context())
		defer cancelRequest()
		req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, proxy.URL+"/v1/chat/completions", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+fixture.key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(resp.Body)
		sawUsage := false
		for !sawUsage {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				t.Fatalf("read stream before usage: %v", readErr)
			}
			if bytes.Contains([]byte(line), []byte(`"usage"`)) {
				sawUsage = true
			}
		}
		cancelRequest()
		_ = resp.Body.Close()

		deadline := time.Now().Add(3 * time.Second)
		var state string
		var costText string
		for {
			err := env.pool.QueryRow(t.Context(), `
				SELECT u.state, u.cost::text
				FROM usage_records u
				WHERE u.model_service_id = $1
				ORDER BY u.created_at DESC LIMIT 1
			`, fixture.serviceID).Scan(&state, &costText)
			var pollSpent string
			var pollReserved string
			if err == nil {
				_, pollSpent, pollReserved = budgetWindowAmounts(t, fixture.budgetID)
			}
			if err == nil && state == "interrupted" && costText == "0.00015000" &&
				pollSpent == "0.00015000" && pollReserved == "0.00000000" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("interrupted usage state=%s cost=%s err=%v", state, costText, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		_, spent, reserved := budgetWindowAmounts(t, fixture.budgetID)
		if spent != "0.00015000" || reserved != "0.00000000" {
			t.Fatalf("interrupted amounts spent=%s reserved=%s", spent, reserved)
		}
		var settled int
		if err := env.pool.QueryRow(t.Context(), `
			SELECT count(*) FROM budget_reservations
			WHERE request_id IN (SELECT request_id FROM usage_records WHERE model_service_id = $1) AND state = 'settled'
		`, fixture.serviceID).Scan(&settled); err != nil {
			t.Fatal(err)
		}
		if settled != 1 {
			t.Fatalf("settled interrupted reservations = %d, want 1", settled)
		}
	})

	t.Run("stale reservations are reconciled", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetStale", "100", "nonstream", false)
		requestID := uuid.New()
		if _, err := env.pool.Exec(t.Context(), `
			INSERT INTO budget_reservations(budget_window_id, request_id, estimated_amount, state, created_at)
			VALUES ($1, $2, 1.234, 'reserved', now() - interval '2 hours')
		`, fixture.budgetID, requestID); err != nil {
			t.Fatal(err)
		}
		if _, err := env.pool.Exec(t.Context(), `
			UPDATE budget_windows SET reserved_amount = 1.234 WHERE id = $1
		`, fixture.budgetID); err != nil {
			t.Fatal(err)
		}
		released, err := app.ReconcileStaleBudgetReservations(t.Context(), budgetDiscardLogger(), env.pool, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if released != 1 {
			t.Fatalf("released = %d, want 1", released)
		}
		var state string
		if err := env.pool.QueryRow(t.Context(),
			`SELECT state FROM budget_reservations WHERE request_id = $1`, requestID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		_, _, reserved := budgetWindowAmounts(t, fixture.budgetID)
		if state != "released" || reserved != "0.00000000" {
			t.Fatalf("reconciliation state=%s reserved=%s", state, reserved)
		}
	})

	t.Run("admin response exposes reserved and remaining", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetAdmin", "100", "nonstream", false)
		if _, err := env.pool.Exec(t.Context(), `
			UPDATE budget_windows SET spent_amount = 20, reserved_amount = 10 WHERE id = $1
		`, fixture.budgetID); err != nil {
			t.Fatal(err)
		}
		code, body := doJSON(t, fixture.admin, http.MethodGet, "/api/v1/budgets", nil)
		assertAssetStatus(t, code, body, http.StatusOK)
		for _, raw := range body["data"].([]any) {
			item := raw.(map[string]any)
			if item["id"] == fixture.budgetID.String() {
				if item["spent_amount"] != "20.00000000" || item["reserved_amount"] != "10.00000000" ||
					item["remaining_amount"] != "70.00000000" || item["exceeded"] != false {
					t.Fatalf("admin budget = %#v", item)
				}
				return
			}
		}
		t.Fatalf("budget %s missing from admin response", fixture.budgetID)
	})

	t.Run("database failures default closed and fail-open when enabled", func(t *testing.T) {
		fixture := setupBudgetTestEnv(t, "BudgetFailure", "100", "nonstream", false)
		if _, err := env.pool.Exec(t.Context(), `ALTER TABLE budget_windows DROP COLUMN reserved_amount CASCADE`); err != nil {
			t.Fatal(err)
		}
		code, raw := doDataJSON(t, http.MethodPost, "/v1/chat/completions", map[string]any{
			"model": "BudgetFailure-model", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
			"max_completion_tokens": 50,
		}, fixture.key)
		if code != http.StatusServiceUnavailable {
			t.Fatalf("fail-closed status = %d body = %#v", code, raw)
		}
		errObj := raw.(map[string]any)["error"].(map[string]any)
		if errObj["code"] != "budget_unavailable" || errObj["reason"] != "budget_check_failed" {
			t.Fatalf("fail-closed contract = %#v", errObj)
		}
		// 恢复列后用第二个 fail-open 服务实例验证放行路径。
		if _, err := env.pool.Exec(t.Context(), `
			ALTER TABLE budget_windows ADD COLUMN reserved_amount numeric(20,8) NOT NULL DEFAULT 0
		`); err != nil {
			t.Fatal(err)
		}
		if _, err := env.pool.Exec(t.Context(), `
			CREATE INDEX IF NOT EXISTS budget_reservations_reserved_idx ON budget_reservations (created_at) WHERE state = 'reserved'
		`); err != nil {
			t.Fatal(err)
		}
		// 重建 fail-open 环境会重置数据库并创建独立 fixture,验证异常策略确实由配置驱动。
		_ = fixture
		fixtureOpen := setupBudgetTestEnv(t, "BudgetFailOpen", "100", "nonstream", true)
		request, _ := http.NewRequest(http.MethodPost, itEnv.base()+"/v1/chat/completions",
			bytes.NewBufferString(`{"model":"BudgetFailOpen-model","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":50}`))
		request.Header.Set("Authorization", "Bearer "+fixtureOpen.key)
		request.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			t.Fatalf("fail-open status = %d body = %#v", resp.StatusCode, out)
		}
		_, _, reserved := budgetWindowAmounts(t, fixtureOpen.budgetID)
		if reserved != "0.00000000" {
			t.Fatalf("fail-open reserved after success = %s", reserved)
		}
	})
}
