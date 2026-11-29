package dataplane

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/alerts"
	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/bootstrap"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/infra"
	"github.com/inwinter04/omniflux/internal/mail"
	"github.com/inwinter04/omniflux/internal/vault"
)

const softBudgetDBEnv = "OMNIFLUX_TEST_DATABASE_URL"

type softBudgetFixture struct {
	logger    *capturedLogHandler
	pool      *pgxpool.Pool
	deps      Deps
	alerts    *alerts.Service
	mailer    *memoryAlertMailer
	orgID     string
	userID    string
	serviceID uuid.UUID
	expensive uuid.UUID
	cheap     uuid.UUID
}

type memoryAlertMailer struct {
	mu       sync.Mutex
	messages []mail.Message
}

func (m *memoryAlertMailer) Send(_ context.Context, message mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, message)
	return nil
}

func (m *memoryAlertMailer) Config(_ context.Context) (mail.StoredSettings, error) {
	return mail.StoredSettings{Settings: mail.Settings{Enabled: true}}, nil
}

func newSoftBudgetFixture(t *testing.T) *softBudgetFixture {
	t.Helper()
	dbURL := os.Getenv(softBudgetDBEnv)
	if dbURL == "" {
		t.Skipf("%s not set; skip soft budget integration", softBudgetDBEnv)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect soft budget db: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatalf("reset soft budget schema: %v", err)
	}
	mdb, err := infra.NewMigrationDB(dbURL)
	if err != nil {
		t.Fatalf("migration db: %v", err)
	}
	defer mdb.Close()
	logger := slog.New(slog.DiscardHandler)
	if err := app.Migrate(ctx, logger, mdb); err != nil {
		t.Fatalf("migrate soft budget schema: %v", err)
	}
	cfg := config.Config{
		Env: "development", DatabaseURL: dbURL,
		BootstrapEmail:    "soft-budget-admin@test.local",
		BootstrapPassword: "soft-budget-password-123",
		MasterKey:         []byte(strings.Repeat("b", 32)),
		APIKeyPepper:      "soft-budget-pepper-0123456789abcdef",
	}
	if err := bootstrap.Seed(ctx, logger, pool, cfg); err != nil {
		t.Fatalf("bootstrap soft budget: %v", err)
	}
	fixture := &softBudgetFixture{logger: &capturedLogHandler{}, pool: pool, mailer: &memoryAlertMailer{}}
	fixture.alerts = alerts.NewService(pool, fixture.mailer, cfg.MasterKey, logger)
	fixture.deps = Deps{Logger: slog.New(fixture.logger), Pool: pool, Alerts: fixture.alerts}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM organizations ORDER BY created_at LIMIT 1`).Scan(&fixture.orgID); err != nil {
		t.Fatalf("read organization: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM users ORDER BY created_at LIMIT 1`).Scan(&fixture.userID); err != nil {
		t.Fatalf("read user: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO model_services(organization_id, name) VALUES ($1,'Soft Budget Service') RETURNING id
	`, fixture.orgID).Scan(&fixture.serviceID); err != nil {
		t.Fatalf("insert service: %v", err)
	}
	fixture.expensive = fixture.insertCandidate(t, "Expensive", "expensive-model", 0.010000, 0.020000, 0.92)
	fixture.cheap = fixture.insertCandidate(t, "Cheap", "cheap-model", 0.001000, 0.002000, 0.55)
	return fixture
}

func (f *softBudgetFixture) insertCandidate(t *testing.T, name, model string, input, output, quality float64) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	accountID := uuid.New()
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO provider_accounts(id, organization_id, provider, api_protocol, name, status)
		VALUES ($1,$2,'openai','openai_chat',$3,'active')
	`, accountID, f.orgID, name); err != nil {
		t.Fatalf("insert account %s: %v", name, err)
	}
	ciphertext, err := vault.Encrypt([]byte(strings.Repeat("b", 32)), []byte("sk-"+accountID.String()))
	if err != nil {
		t.Fatalf("encrypt credential: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO provider_credentials(provider_account_id, key_id, ciphertext) VALUES ($1,$2,$3)
	`, accountID, "master-v1", ciphertext); err != nil {
		t.Fatalf("insert credential: %v", err)
	}
	candidateID := uuid.New()
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO model_candidates(id, model_service_id, provider_account_id, upstream_model,
			input_cost_per_million, output_cost_per_million, cost_currency, quality_score)
		VALUES ($1,$2,$3,$4,$5,$6,'USD',$7)
	`, candidateID, f.serviceID, accountID, model, input, output, quality); err != nil {
		t.Fatalf("insert candidate %s: %v", name, err)
	}
	return candidateID
}

func (f *softBudgetFixture) insertBudget(t *testing.T, spent string, threshold *int, action string) uuid.UUID {
	t.Helper()
	orgID := uuid.MustParse(f.orgID)
	windowID := uuid.New()
	start := time.Now().Add(-time.Minute)
	end := start.Add(time.Hour)
	if _, err := f.pool.Exec(context.Background(), `
		INSERT INTO budget_windows(id, organization_id, scope_type, scope_id, window_start,
			window_end, limit_amount, spent_amount, reserved_amount, currency,
			soft_threshold_percent, soft_action)
		VALUES ($1,$2,'organization',$3,$4,$5,10.00000000,$6,0,'USD',$7,$8)
	`, windowID, orgID, orgID, start, end, spent, threshold, action); err != nil {
		t.Fatalf("insert budget: %v", err)
	}
	return windowID
}

func (f *softBudgetFixture) waitForOutbox(t *testing.T, dedupeKey string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var count int
		if err := f.pool.QueryRow(context.Background(),
			`SELECT count(*) FROM alert_outbox WHERE dedupe_key=$1`, dedupeKey).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("alert %s was not enqueued; logs=%#v", dedupeKey, f.logger.records)
}

func TestSoftBudgetDowngradeRoutesToCheapCandidateAndAlerts(t *testing.T) {
	f := newSoftBudgetFixture(t)
	ctx := context.Background()
	threshold := 80
	windowID := f.insertBudget(t, "8.00000000", &threshold, "downgrade_cost")
	// 一条邮件渠道足够验证入队,避免测试依赖真实 SMTP。
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Soft budget email','email',true,'alerts@example.com')
	`, uuid.New(), f.orgID); err != nil {
		t.Fatal(err)
	}

	svc, found, err := f.deps.loadService(ctx, uuid.MustParse(f.orgID), "Soft Budget Service")
	if err != nil || !found {
		t.Fatalf("load service found=%v err=%v", found, err)
	}
	reqCtx := RouteContext{EstimatedInputTokens: 1000, EstimatedOutputTokens: 100}
	f.deps.applyBudgetSoftDowngrade(ctx, apiKeyContext{OrganizationID: uuid.MustParse(f.orgID)}, &reqCtx)
	if !reqCtx.BudgetSoftDowngrade {
		t.Fatal("soft budget downgrade was not detected")
	}
	policy := svc.Policy
	policy.Strategy = StrategyQualityFirst
	policy.Weights = PresetWeights(StrategyQualityFirst)
	decision := EvaluateRoute(svc.Candidates, policy, reqCtx, nil, f.deps.fxRatesSnapshot(), 0)
	if decision.EffectiveStrategy != StrategyCostFirst || decision.Reason != "budget_soft_downgrade" {
		t.Fatalf("strategy=%s reason=%s", decision.EffectiveStrategy, decision.Reason)
	}
	if len(decision.Chain) == 0 || decision.Chain[0].ID != f.cheap.String() {
		t.Fatalf("selected chain=%#v, want cheap candidate first", decision.ChainIDs)
	}

	keyCtx := apiKeyContext{OrganizationID: uuid.MustParse(f.orgID)}
	requestID := uuid.New()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/v1/test", nil).WithContext(ctx)
	if !f.deps.reserveBudgets(recorder, request, keyCtx, requestID, map[string]float64{"USD": 0.10000000}) {
		t.Fatalf("reserve rejected with status %d", recorder.Code)
	}
	f.waitForOutbox(t, "budget_soft:"+windowID.String()+":80")
}

func TestBudgetHardLimitRejectsAndEnqueues(t *testing.T) {
	f := newSoftBudgetFixture(t)
	if _, err := f.pool.Exec(context.Background(), `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Hard budget email','email',true,'alerts@example.com')
	`, uuid.New(), f.orgID); err != nil {
		t.Fatal(err)
	}
	windowID := f.insertBudget(t, "10.00000000", nil, "alert")
	keyCtx := apiKeyContext{OrganizationID: uuid.MustParse(f.orgID)}
	requestID := uuid.New()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/v1/test", nil)
	if f.deps.reserveBudgets(recorder, request, keyCtx, requestID, map[string]float64{"USD": 0.10000000}) {
		t.Fatal("hard budget did not reject request")
	}
	if recorder.Code != 429 {
		t.Fatalf("status=%d, want 429", recorder.Code)
	}
	f.waitForOutbox(t, "budget_hard:"+windowID.String())
}
