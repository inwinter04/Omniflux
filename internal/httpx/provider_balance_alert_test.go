package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/alerts"
	"github.com/inwinter04/omniflux/internal/mail"
)

func TestUpstreamLowBalanceCoversEmptyKindAndRejectsQuota(t *testing.T) {
	env := setupIntegration(t)
	var payloads []string
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		payloads = append(payloads, string(buf[:n]))
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()
	if _, err := env.pool.Exec(context.Background(), `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Low balance webhook','webhook',true,$3)
	`, uuid.New(), itEnvPoolOrganizationID(t), webhook.URL); err != nil {
		t.Fatalf("insert balance channel: %v", err)
	}
	service := alerts.NewService(env.pool, &testHandlerMailer{}, []byte(strings.Repeat("d", 32)), slog.New(slog.DiscardHandler))
	rules, err := service.GetRules(context.Background(), itEnvPoolOrganizationID(t))
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	rules.UpstreamLowBalanceThreshold = "10.00000000"
	if _, err := service.UpdateRules(context.Background(), itEnvPoolOrganizationID(t), rules, integrationUserID(t)); err != nil {
		t.Fatal(err)
	}
	deps := ServerDeps{Pool: env.pool, Logger: slog.New(slog.DiscardHandler), Alerts: service}
	orgID := itEnvPoolOrganizationID(t)
	entries := []balanceEntry{
		{LabelKey: "zhipu_credit", Kind: "", Remaining: floatPtr(5), Unit: "CNY"},
		{LabelKey: "deepseek_balance", Kind: "balance", Remaining: floatPtr(3), Unit: "USD"},
		{LabelKey: "percent_quota", Kind: "quota", Remaining: floatPtr(5), Unit: "%"},
		{LabelKey: "credit_quota", Kind: "quota", Remaining: floatPtr(5), Unit: "credits"},
	}
	deps.checkUpstreamLowBalanceAlerts(context.Background(), orgID, uuid.New(), "openai", entries[:1])
	deps.checkUpstreamLowBalanceAlerts(context.Background(), orgID, uuid.New(), "openai", entries[1:2])
	var count int
	if err := env.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM alert_outbox WHERE event_type='provider.low_balance'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("low balance alerts=%d, want 2", count)
	}
	var metadataText string
	if err := env.pool.QueryRow(context.Background(), `
		SELECT string_agg(metadata::text, ' | ') FROM alert_outbox WHERE event_type='provider.low_balance'
	`).Scan(&metadataText); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(metadataText, "percent_quota") || strings.Contains(metadataText, "credit_quota") {
		t.Fatalf("quota entries incorrectly alerted: %s", metadataText)
	}
}

func integrationUserID(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := itEnv.pool.QueryRow(context.Background(),
		`SELECT id FROM users ORDER BY created_at LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("read integration user: %v", err)
	}
	return id
}

func floatPtr(value float64) *float64 { return &value }

func itEnvPoolOrganizationID(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := itEnv.pool.QueryRow(context.Background(),
		`SELECT id FROM organizations ORDER BY created_at LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("read integration organization: %v", err)
	}
	return id
}

type testHandlerMailer struct{}

func (m *testHandlerMailer) Send(context.Context, mail.Message) error { return nil }
func (m *testHandlerMailer) Config(context.Context) (mail.StoredSettings, error) {
	return mail.StoredSettings{}, nil
}
