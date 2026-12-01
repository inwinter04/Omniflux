package httpx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSoftBudgetAndAlertManagementAPI(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	webhookCalled := false
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookCalled = true
		if r.Header.Get("Content-Type") == "application/json" && strings.Contains(r.URL.RawQuery, "timestamp=") && strings.Contains(r.URL.RawQuery, "sign=") {
			w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	// 管理端创建软预算,并校验响应状态与策略字段。
	windowStart := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	windowEnd := windowStart.Add(2 * time.Hour)
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/budgets", map[string]any{
		"scope_type": "organization", "scope_id": "",
		"window_start": windowStart.Format(time.RFC3339Nano),
		"window_end":   windowEnd.Format(time.RFC3339Nano),
		"limit_amount": "10.00000000", "currency": "USD",
		"soft_threshold_percent": 80, "soft_action": "downgrade_cost",
	})
	if code != http.StatusOK {
		t.Fatalf("create budget status=%d body=%v", code, body)
	}
	budgetID := body["data"].(map[string]any)["id"].(string)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/budgets", nil)
	if code != http.StatusOK {
		t.Fatalf("list budgets status=%d", code)
	}
	var budget map[string]any
	for _, item := range body["data"].([]any) {
		candidate := item.(map[string]any)
		if candidate["id"].(string) == budgetID {
			budget = candidate
			break
		}
	}
	if budget == nil || budget["soft_threshold_percent"].(float64) != 80 ||
		budget["soft_action"].(string) != "downgrade_cost" || budget["soft_threshold_reached"] != false {
		t.Fatalf("soft budget response=%v", budget)
	}

	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+budgetID, map[string]any{
		"limit_amount": "10.00000000", "soft_threshold_percent": 0, "soft_action": "alert",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid soft threshold status=%d, want 400", code)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+budgetID, map[string]any{
		"limit_amount": "10.00000000", "soft_threshold_percent": 90, "soft_action": "alert",
	})
	if code != http.StatusOK {
		t.Fatalf("valid soft policy update status=%d", code)
	}

	// 规则 CRUD:非法连续次数返回 400,合法保存返回新值。
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/rules", nil)
	rules := body["data"].(map[string]any)
	if code != http.StatusOK || rules["provider_unhealthy_consecutive"].(float64) != 3 ||
		rules["cost_anomaly_enabled"] != false || rules["cost_anomaly_multiplier"].(float64) != 3 ||
		rules["cost_anomaly_min_amount"].(float64) != 1 ||
		rules["budget_forecast_enabled"] != true || rules["budget_forecast_percent"].(float64) != 100 {
		t.Fatalf("default rules status=%d body=%v", code, body)
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/rules", map[string]any{
		"budget_soft_enabled": true, "budget_hard_enabled": true,
		"provider_unhealthy_enabled": true, "provider_unhealthy_consecutive": 0,
		"proxy_failover_enabled": true, "circuit_breaker_enabled": true,
		"upstream_low_balance_enabled": true, "upstream_low_balance_threshold": "5",
	})
	if code != http.StatusBadRequest || body["reason"] != "provider-unhealthy-consecutive-must-be-at-least-1" {
		t.Fatalf("invalid rules status=%d body=%v", code, body)
	}
	for _, test := range []struct {
		payload map[string]any
		reason  string
	}{
		{
			payload: map[string]any{"cost_anomaly_multiplier": 1.09},
			reason:  "cost-anomaly-multiplier-must-be-between-1.1-and-100",
		},
		{
			payload: map[string]any{"cost_anomaly_min_amount": -1},
			reason:  "cost-anomaly-min-amount-must-be-non-negative",
		},
		{
			payload: map[string]any{"budget_forecast_percent": 49},
			reason:  "budget-forecast-percent-must-be-between-50-and-200",
		},
	} {
		code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/rules", test.payload)
		if code != http.StatusBadRequest || body["reason"] != test.reason {
			t.Fatalf("invalid rule payload=%v status=%d body=%v", test.payload, code, body)
		}
	}
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/rules", map[string]any{
		"budget_soft_enabled": true, "budget_hard_enabled": true,
		"provider_unhealthy_enabled": true, "provider_unhealthy_consecutive": 4,
		"proxy_failover_enabled": true, "circuit_breaker_enabled": true,
		"upstream_low_balance_enabled": true, "upstream_low_balance_threshold": "5.00000000",
		"cost_anomaly_enabled": true, "cost_anomaly_multiplier": 2.5,
		"cost_anomaly_min_amount": 0.5, "budget_forecast_enabled": true,
		"budget_forecast_percent": 150,
	})
	rules = body["data"].(map[string]any)
	if code != http.StatusOK || rules["provider_unhealthy_consecutive"].(float64) != 4 ||
		rules["cost_anomaly_enabled"] != true || rules["cost_anomaly_multiplier"].(float64) != 2.5 ||
		rules["cost_anomaly_min_amount"].(float64) != 0.5 ||
		rules["budget_forecast_enabled"] != true || rules["budget_forecast_percent"].(float64) != 150 {
		t.Fatalf("save rules status=%d body=%v", code, body)
	}

	// 省略新字段时保存保持原值,与既有 PATCH 三态语义一致。
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/rules", map[string]any{
		"provider_unhealthy_consecutive": 5,
	})
	rules = body["data"].(map[string]any)
	if code != http.StatusOK || rules["cost_anomaly_enabled"] != true ||
		rules["cost_anomaly_multiplier"].(float64) != 2.5 ||
		rules["cost_anomaly_min_amount"].(float64) != 0.5 ||
		rules["budget_forecast_percent"].(float64) != 150 {
		t.Fatalf("partial rule save status=%d body=%v", code, body)
	}

	// 渠道 CRUD 与真实 webhook 测试;API 只能回传 has_secret。
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Integration webhook", "channel_type": "webhook",
		"enabled": true, "target": webhook.URL, "secret": "test-webhook-secret-value",
	})
	if code != http.StatusOK {
		t.Fatalf("create channel status=%d body=%v", code, body)
	}
	channelID := body["data"].(map[string]any)["id"].(string)
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/channels", nil)
	if code != http.StatusOK {
		t.Fatalf("list channels status=%d", code)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "test-webhook-secret-value") || strings.Contains(string(raw), "secret_ciphertext") {
		t.Fatalf("channel response leaked secret: %s", string(raw))
	}
	var channel map[string]any
	for _, item := range body["data"].([]any) {
		candidate := item.(map[string]any)
		if candidate["id"].(string) == channelID {
			channel = candidate
			break
		}
	}
	if channel == nil || channel["has_secret"] != true {
		t.Fatalf("channel response=%v", channel)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"name": "Renamed webhook", "enabled": true,
	})
	if code != http.StatusOK {
		t.Fatalf("update channel status=%d", code)
	}
	code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels/"+channelID+"/test", nil)
	if code != http.StatusOK || !webhookCalled {
		t.Fatalf("test channel status=%d called=%v", code, webhookCalled)
	}
	code, _ = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/deliveries", nil)
	if code != http.StatusOK {
		t.Fatalf("deliveries status=%d", code)
	}

	// 渠道非法目标必须 400;secret 不入库时 ciphertext 为空。
	code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Bad channel", "channel_type": "webhook", "enabled": true, "target": "ftp://example.com",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid target status=%d, want 400", code)
	}

	// 四种 IM 渠道沿用同一 URL 校验;钉钉/飞书允许加签,企业微信和 Slack 明确拒绝 secret。
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "DingTalk channel", "channel_type": "dingtalk",
		"enabled": true, "target": webhook.URL, "secret": "dingtalk-signing-secret",
	})
	if code != http.StatusOK {
		t.Fatalf("create dingtalk status=%d body=%v", code, body)
	}
	dingTalkID := body["data"].(map[string]any)["id"].(string)
	code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels/"+dingTalkID+"/test", nil)
	if code != http.StatusOK || !webhookCalled {
		t.Fatalf("test dingtalk status=%d called=%v", code, webhookCalled)
	}

	for _, channelType := range []string{"feishu", "wecom", "slack"} {
		code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
			"name": channelType + " channel", "channel_type": channelType,
			"enabled": true, "target": webhook.URL,
		})
		if code != http.StatusOK {
			t.Fatalf("create %s status=%d", channelType, code)
		}
	}

	for _, channelType := range []string{"wecom", "slack"} {
		code, body = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
			"name": channelType + " signed", "channel_type": channelType,
			"enabled": true, "target": webhook.URL, "secret": "unsupported-secret",
		})
		if code != http.StatusBadRequest {
			t.Fatalf("create %s with secret status=%d body=%v", channelType, code, body)
		}
		if body["code"] != "ALERT_CHANNEL_SECRET_UNSUPPORTED" ||
			body["reason"] != "secret-is-not-supported-for-this-channel-type" {
			t.Fatalf("%s unsupported secret body=%v", channelType, body)
		}
	}

	// 更新已有不支持加签的渠道时,非空 secret 同样返回 400。
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Slack unsigned", "channel_type": "slack",
		"enabled": true, "target": webhook.URL,
	})
	if code != http.StatusOK {
		t.Fatalf("create unsigned slack status=%d body=%v", code, body)
	}
	slackID := body["data"].(map[string]any)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+slackID, map[string]any{
		"name": "Slack signed", "secret": "unsupported-secret",
	})
	if code != http.StatusBadRequest || body["reason"] != "secret-is-not-supported-for-this-channel-type" {
		t.Fatalf("update slack with secret status=%d body=%v", code, body)
	}

	// viewer 具备读权限但没有 org:manage。
	var generatedPassword string
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "alert-viewer@test.local", "generate_password": true, "role": "viewer",
	})
	if code != http.StatusOK {
		t.Fatalf("create viewer status=%d body=%v", code, body)
	}
	generatedPassword = body["data"].(map[string]any)["generated_password"].(string)
	viewer := sessionClient(t, "alert-viewer@test.local", generatedPassword)
	code, _ = doJSON(t, viewer, http.MethodGet, "/api/v1/alerts/channels", nil)
	if code != http.StatusOK {
		t.Fatalf("viewer read channels status=%d, want 200", code)
	}
	code, _ = doJSON(t, viewer, http.MethodPatch, "/api/v1/alerts/rules", map[string]any{
		"budget_soft_enabled": true, "budget_hard_enabled": true,
		"provider_unhealthy_enabled": true, "provider_unhealthy_consecutive": 4,
		"proxy_failover_enabled": true, "circuit_breaker_enabled": true,
		"upstream_low_balance_enabled": false, "upstream_low_balance_threshold": "10",
	})
	if code != http.StatusForbidden {
		t.Fatalf("viewer update rules status=%d, want 403", code)
	}

	// 审计记录存在,并且不含明文 secret。
	var auditCount int
	if err := env.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_events WHERE action IN ('alert.channel_created','alert.channel_updated','alert.rules_updated')`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 3 {
		t.Fatalf("management audits=%d, want at least 3", auditCount)
	}
	var auditText string
	if err := env.pool.QueryRow(context.Background(), `
		SELECT string_agg(before_state::text || after_state::text, ' | ')
		FROM audit_events WHERE resource_type='alert_channel'
	`).Scan(&auditText); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(auditText, "test-webhook-secret-value") {
		t.Fatal("alert audit leaked channel secret")
	}
}
