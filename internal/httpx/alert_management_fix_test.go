package httpx

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func findBudgetByID(t *testing.T, body map[string]any, id string) map[string]any {
	t.Helper()
	for _, item := range body["data"].([]any) {
		candidate := item.(map[string]any)
		if candidate["id"].(string) == id {
			return candidate
		}
	}
	return nil
}

func findChannelByID(t *testing.T, body map[string]any, id string) map[string]any {
	t.Helper()
	for _, item := range body["data"].([]any) {
		candidate := item.(map[string]any)
		if candidate["id"].(string) == id {
			return candidate
		}
	}
	return nil
}

func TestAlertChannelSecretThreeStatesAndHMAC(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	var rawBody []byte
	var signatures []string
	var timestamps []string
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rawBody = raw
		signatures = append(signatures, r.Header.Get("X-Omniflux-Signature"))
		timestamps = append(timestamps, r.Header.Get("X-Omniflux-Timestamp"))
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Secret lifecycle", "channel_type": "webhook", "enabled": true,
		"target": webhook.URL, "secret": "channel-secret-one",
	})
	if code != http.StatusOK {
		t.Fatalf("create status=%d body=%v", code, body)
	}
	channelID := body["data"].(map[string]any)["id"].(string)

	verifySignature := func(secret, label string) {
		t.Helper()
		code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels/"+channelID+"/test", nil)
		if code != http.StatusOK {
			t.Fatalf("%s test status=%d", label, code)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		fmt.Fprintf(mac, "%s.", timestamps[len(timestamps)-1])
		mac.Write(rawBody)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if signatures[len(signatures)-1] != want {
			t.Fatalf("%s signature=%s want=%s", label, signatures[len(signatures)-1], want)
		}
	}
	verifySignature("channel-secret-one", "initial")

	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"name": "Secret kept", "enabled": true,
	})
	if code != http.StatusOK {
		t.Fatalf("omit-secret update status=%d", code)
	}
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/channels", nil)
	channel := findChannelByID(t, body, channelID)
	if channel == nil || channel["has_secret"] != true {
		t.Fatalf("after omit secret channel=%v", channel)
	}
	verifySignature("channel-secret-one", "omitted")

	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"secret": "channel-secret-two",
	})
	if code != http.StatusOK {
		t.Fatalf("replace secret status=%d", code)
	}
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/channels", nil)
	channel = findChannelByID(t, body, channelID)
	if channel == nil || channel["has_secret"] != true {
		t.Fatalf("after replace secret channel=%v", channel)
	}
	verifySignature("channel-secret-two", "replaced")

	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"secret": "",
	})
	if code != http.StatusOK {
		t.Fatalf("clear secret status=%d", code)
	}
	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/channels", nil)
	channel = findChannelByID(t, body, channelID)
	if channel == nil || channel["has_secret"] != false {
		t.Fatalf("after clear secret channel=%v", channel)
	}
	_ = env
}

func TestBudgetPatchThreeStatesAndDefaultUILoads(t *testing.T) {
	setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	create := func(startOffset time.Duration, fields map[string]any) string {
		t.Helper()
		start := time.Now().Add(startOffset).Truncate(time.Microsecond)
		payload := map[string]any{
			"scope_type": "organization", "scope_id": "",
			"window_start": start.Format(time.RFC3339Nano),
			"window_end":   start.Add(2 * time.Hour).Format(time.RFC3339Nano),
			"limit_amount": "12.00000000", "currency": "USD",
		}
		for key, value := range fields {
			payload[key] = value
		}
		code, body := doJSON(t, admin, http.MethodPost, "/api/v1/budgets", payload)
		if code != http.StatusOK {
			t.Fatalf("create payload=%v status=%d body=%v", payload, code, body)
		}
		return body["data"].(map[string]any)["id"].(string)
	}
	getBudget := func(id string) map[string]any {
		t.Helper()
		code, body := doJSON(t, admin, http.MethodGet, "/api/v1/budgets", nil)
		if code != http.StatusOK {
			t.Fatalf("list budgets status=%d", code)
		}
		budget := findBudgetByID(t, body, id)
		if budget == nil {
			t.Fatalf("budget %s missing", id)
		}
		return budget
	}

	defaultID := create(time.Minute, nil)
	budget := getBudget(defaultID)
	if budget["soft_threshold_percent"] != nil || budget["soft_action"] != "alert" {
		t.Fatalf("default budget=%v", budget)
	}
	code, _ := doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+defaultID, map[string]any{
		"limit_amount": "12.00000000", "soft_threshold_percent": nil,
	})
	if code != http.StatusOK {
		t.Fatalf("explicit null clear status=%d", code)
	}
	budget = getBudget(defaultID)
	if budget["soft_threshold_percent"] != nil || budget["soft_action"] != "alert" {
		t.Fatalf("cleared budget=%v", budget)
	}

	softID := create(2*time.Minute, map[string]any{
		"soft_threshold_percent": 80, "soft_action": "downgrade_cost",
	})
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+softID, map[string]any{
		"limit_amount": "13.00000000",
	})
	if code != http.StatusOK {
		t.Fatalf("limit-only patch status=%d", code)
	}
	budget = getBudget(softID)
	if budget["limit_amount"] != "13.00000000" || budget["soft_threshold_percent"].(float64) != 80 ||
		budget["soft_action"] != "downgrade_cost" {
		t.Fatalf("after limit-only patch budget=%v", budget)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+softID, map[string]any{
		"soft_action": "alert",
	})
	if code != http.StatusOK {
		t.Fatalf("action-only alert patch status=%d", code)
	}
	budget = getBudget(softID)
	if budget["limit_amount"] != "13.00000000" || budget["soft_threshold_percent"].(float64) != 80 ||
		budget["soft_action"] != "alert" {
		t.Fatalf("after action-only alert patch budget=%v", budget)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+softID, map[string]any{
		"soft_action": "downgrade_cost",
	})
	if code != http.StatusOK {
		t.Fatalf("action-only downgrade patch status=%d", code)
	}
	budget = getBudget(softID)
	if budget["limit_amount"] != "13.00000000" || budget["soft_threshold_percent"].(float64) != 80 ||
		budget["soft_action"] != "downgrade_cost" {
		t.Fatalf("after action-only downgrade patch budget=%v", budget)
	}
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/budgets/"+softID, map[string]any{
		"limit_amount": "13.00000000", "soft_threshold_percent": nil,
	})
	if code != http.StatusOK {
		t.Fatalf("UI clear patch status=%d", code)
	}
	budget = getBudget(softID)
	if budget["soft_threshold_percent"] != nil || budget["soft_action"] != "alert" {
		t.Fatalf("after UI clear budget=%v", budget)
	}
}

func TestTestChannelFailureResponseIsSanitized(t *testing.T) {
	setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	target := "http://proxy-user:proxy-password@127.0.0.1:1/hook?api_key=sk-secret-query&token=secret-query-token"
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Sensitive failure", "channel_type": "webhook", "enabled": true, "target": target,
	})
	if code != http.StatusOK {
		t.Fatalf("create sensitive channel status=%d body=%v", code, body)
	}
	channelID := body["data"].(map[string]any)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels/"+channelID+"/test", nil)
	if code != http.StatusBadGateway {
		t.Fatalf("test status=%d body=%v", code, body)
	}
	raw, _ := json.Marshal(body)
	for _, sensitive := range []string{"proxy-user", "proxy-password", "sk-secret-query", "secret-query-token"} {
		if strings.Contains(string(raw), sensitive) {
			t.Fatalf("test response leaked %q: %s", sensitive, string(raw))
		}
	}
	var auditText string
	if err := itEnv.pool.QueryRow(context.Background(), `
		SELECT after_state::text FROM audit_events
		WHERE action='alert.channel_tested' ORDER BY created_at DESC LIMIT 1
	`).Scan(&auditText); err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"proxy-user", "proxy-password", "sk-secret-query", "secret-query-token"} {
		if strings.Contains(auditText, sensitive) {
			t.Fatalf("test audit leaked %q: %s", sensitive, auditText)
		}
	}
}

func TestAlertAndBudgetWriteEndpointsRequireManage(t *testing.T) {
	setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/users", map[string]any{
		"email": "write-viewer@test.local", "generate_password": true, "role": "viewer",
	})
	if code != http.StatusOK {
		t.Fatalf("create viewer status=%d body=%v", code, body)
	}
	password := body["data"].(map[string]any)["generated_password"].(string)
	viewer := sessionClient(t, "write-viewer@test.local", password)

	rulesPayload := map[string]any{
		"budget_soft_enabled": true, "budget_hard_enabled": true,
		"provider_unhealthy_enabled": true, "provider_unhealthy_consecutive": 3,
		"proxy_failover_enabled": true, "circuit_breaker_enabled": true,
		"upstream_low_balance_enabled": false, "upstream_low_balance_threshold": "10",
	}
	channelPayload := map[string]any{
		"name": "Forbidden", "channel_type": "webhook", "enabled": true,
		"target": "https://example.com/hook",
	}
	start := time.Now().Add(3 * time.Minute).Truncate(time.Microsecond)
	budgetPayload := map[string]any{
		"scope_type": "organization", "scope_id": "",
		"window_start": start.Format(time.RFC3339Nano),
		"window_end":   start.Add(time.Hour).Format(time.RFC3339Nano),
		"limit_amount": "1.00000000",
	}
	requests := []struct {
		method string
		path   string
		body   map[string]any
	}{
		{http.MethodPatch, "/api/v1/alerts/rules", rulesPayload},
		{http.MethodPost, "/api/v1/alerts/channels", channelPayload},
		{http.MethodPatch, "/api/v1/alerts/channels/" + uuid.NewString(), map[string]any{"name": "x"}},
		{http.MethodDelete, "/api/v1/alerts/channels/" + uuid.NewString(), nil},
		{http.MethodPost, "/api/v1/alerts/channels/" + uuid.NewString() + "/test", nil},
		{http.MethodPost, "/api/v1/budgets", budgetPayload},
		{http.MethodPatch, "/api/v1/budgets/" + uuid.NewString(), map[string]any{"limit_amount": "1.00000000"}},
	}
	for _, request := range requests {
		code, _ := doJSON(t, viewer, request.method, request.path, request.body)
		if code != http.StatusForbidden {
			t.Fatalf("%s %s status=%d, want 403", request.method, request.path, code)
		}
	}
}

func TestAlertChannelTargetRoundTripPreservesSensitiveOriginal(t *testing.T) {
	env := setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")

	var delivered bool
	var deliveredPath, deliveredQuery, authorization string
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered = true
		deliveredPath = r.URL.Path
		deliveredQuery = r.URL.RawQuery
		authorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	rawTarget := strings.Replace(webhook.URL, "http://", "http://delivery-user:delivery-pass@", 1) +
		"/alert?token=secret123"
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels", map[string]any{
		"name": "Sensitive target round trip", "channel_type": "webhook",
		"enabled": true, "target": rawTarget, "secret": "round-trip-secret",
	})
	if code != http.StatusOK {
		t.Fatalf("create sensitive target channel status=%d body=%v", code, body)
	}
	channelID := body["data"].(map[string]any)["id"].(string)

	code, body = doJSON(t, admin, http.MethodGet, "/api/v1/alerts/channels", nil)
	if code != http.StatusOK {
		t.Fatalf("list channels status=%d", code)
	}
	channel := findChannelByID(t, body, channelID)
	if channel == nil {
		t.Fatal("created channel missing from list")
	}
	listTarget := channel["target"].(string)
	if strings.Contains(listTarget, "delivery-pass") || strings.Contains(listTarget, "secret123") {
		t.Fatalf("sanitized list target leaked credentials: %s", listTarget)
	}
	if !strings.Contains(listTarget, "token=[REDACTED]") {
		t.Fatalf("unexpected sanitized list target=%s", listTarget)
	}

	// Name-only PATCH must preserve the raw URL.
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"name": "Sensitive target renamed",
	})
	if code != http.StatusOK {
		t.Fatalf("name-only patch status=%d", code)
	}
	var storedTarget string
	if err := env.pool.QueryRow(context.Background(),
		`SELECT target FROM alert_channels WHERE id=$1`, channelID).Scan(&storedTarget); err != nil {
		t.Fatal(err)
	}
	if storedTarget != rawTarget {
		t.Fatalf("name-only patch changed target: got=%s want=%s", storedTarget, rawTarget)
	}

	// Sending the sanitized list value back is still interpreted as unchanged.
	code, _ = doJSON(t, admin, http.MethodPatch, "/api/v1/alerts/channels/"+channelID, map[string]any{
		"name": "Sensitive target sanitized echo", "target": listTarget,
	})
	if code != http.StatusOK {
		t.Fatalf("sanitized target echo patch status=%d", code)
	}
	if err := env.pool.QueryRow(context.Background(),
		`SELECT target FROM alert_channels WHERE id=$1`, channelID).Scan(&storedTarget); err != nil {
		t.Fatal(err)
	}
	if storedTarget != rawTarget {
		t.Fatalf("sanitized echo changed target: got=%s want=%s", storedTarget, rawTarget)
	}

	code, _ = doJSON(t, admin, http.MethodPost, "/api/v1/alerts/channels/"+channelID+"/test", nil)
	if code != http.StatusOK || !delivered {
		t.Fatalf("test delivery status=%d delivered=%v", code, delivered)
	}
	if deliveredPath != "/alert" || deliveredQuery != "token=secret123" {
		t.Fatalf("delivery path=%s query=%s", deliveredPath, deliveredQuery)
	}
	if authorization == "" {
		t.Fatal("userinfo was not delivered as Basic authorization")
	}
}
