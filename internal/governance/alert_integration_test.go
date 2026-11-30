package governance

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

const governanceDBEnv = "OMNIFLUX_TEST_DATABASE_URL"

type governanceEnv struct {
	pool   *pgxpool.Pool
	orgID  uuid.UUID
	userID uuid.UUID
	alerts *alerts.Service
}

func newGovernanceEnv(t *testing.T) *governanceEnv {
	t.Helper()
	dbURL := os.Getenv(governanceDBEnv)
	if dbURL == "" {
		t.Skipf("集成测试被跳过: %s not set", governanceDBEnv)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect governance db: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatalf("reset governance schema: %v", err)
	}
	mdb, err := infra.NewMigrationDB(dbURL)
	if err != nil {
		t.Fatalf("migration db: %v", err)
	}
	defer mdb.Close()
	logger := slog.New(slog.DiscardHandler)
	if err := app.Migrate(ctx, logger, mdb); err != nil {
		t.Fatalf("migrate governance schema: %v", err)
	}
	cfg := config.Config{
		Env: "development", DatabaseURL: dbURL,
		BootstrapEmail:    "governance-alert-admin@test.local",
		BootstrapPassword: "governance-alert-password-123",
		MasterKey:         []byte(strings.Repeat("c", 32)),
		APIKeyPepper:      "governance-alert-pepper-0123456789abcdef",
	}
	if err := bootstrap.Seed(ctx, logger, pool, cfg); err != nil {
		t.Fatalf("bootstrap governance: %v", err)
	}
	env := &governanceEnv{pool: pool}
	env.alerts = alerts.NewService(pool, &discardGovernanceMailer{}, cfg.MasterKey, logger)
	if err := pool.QueryRow(ctx, `SELECT id FROM organizations ORDER BY created_at LIMIT 1`).Scan(&env.orgID); err != nil {
		t.Fatalf("read org: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM users ORDER BY created_at LIMIT 1`).Scan(&env.userID); err != nil {
		t.Fatalf("read user: %v", err)
	}
	return env
}

type discardGovernanceMailer struct{}

func (m *discardGovernanceMailer) Send(context.Context, mail.Message) error { return nil }
func (m *discardGovernanceMailer) Config(context.Context) (mail.StoredSettings, error) {
	return mail.StoredSettings{}, nil
}

func (e *governanceEnv) insertEmailChannel(t *testing.T) {
	t.Helper()
	_, err := e.pool.Exec(context.Background(), `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Governance alerts','email',true,'alerts@example.com')
	`, uuid.New(), e.orgID)
	if err != nil {
		t.Fatalf("insert governance channel: %v", err)
	}
}

func (e *governanceEnv) outboxCount(t *testing.T, eventType string) int {
	t.Helper()
	var count int
	if err := e.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM alert_outbox WHERE event_type=$1
	`, eventType).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (e *governanceEnv) waitOutbox(t *testing.T, eventType string, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if e.outboxCount(t, eventType) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s outbox count never reached %d (got %d)", eventType, want, e.outboxCount(t, eventType))
}

func TestAccountHealthAlertUsesPersistedUnhealthyStatus(t *testing.T) {
	env := newGovernanceEnv(t)
	env.insertEmailChannel(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	accountID := uuid.New()
	ciphertext, err := vault.Encrypt([]byte(strings.Repeat("c", 32)), []byte("sk-health-account"))
	if err != nil {
		t.Fatalf("encrypt health credential: %v", err)
	}
	if _, err := env.pool.Exec(context.Background(), `
		INSERT INTO provider_accounts(id, organization_id, provider, api_protocol, name, status, base_url)
		VALUES ($1,$2,'openai','openai_chat','Health alert account','active',$3)
	`, accountID, env.orgID, upstream.URL); err != nil {
		t.Fatalf("insert health account: %v", err)
	}
	if _, err := env.pool.Exec(context.Background(), `
		INSERT INTO provider_credentials(provider_account_id, key_id, ciphertext)
		VALUES ($1,'master-v2',$2)
	`, accountID, ciphertext); err != nil {
		t.Fatalf("insert health credential: %v", err)
	}
	if _, err := env.pool.Exec(context.Background(), `
		UPDATE provider_health_check_settings SET failure_threshold=5 WHERE singleton
	`); err != nil {
		t.Fatalf("set health threshold: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	manager := NewManager(env.pool, []byte(strings.Repeat("c", 32)), logger, nil)
	manager.SetAlerts(env.alerts)

	// Alert threshold is 3, but health persistence remains degraded until its own threshold of 5.
	for i := 0; i < 5; i++ {
		result, err := manager.ProbeAccount(context.Background(), env.orgID, accountID, "manual")
		if err != nil {
			t.Fatalf("probe failure %d: %v", i+1, err)
		}
		want := "degraded"
		if i == 4 {
			want = "unhealthy"
		}
		if result.ConsecutiveFailures != i+1 || result.Status != want {
			t.Fatalf("probe %d result=%+v want status=%s", i+1, result, want)
		}
		// 第 5 次探测才会触发告警，且告警是异步入库的；这里只断言前 4 次没有产生告警。
		if i < 4 {
			if got := env.outboxCount(t, "provider.unhealthy"); got != 0 {
				t.Fatalf("probe %d already produced %d unhealthy alerts", i+1, got)
			}
		}
	}
	env.waitOutbox(t, "provider.unhealthy", 1)
	var state string
	if err := env.pool.QueryRow(context.Background(), `
		SELECT status FROM provider_account_health_states WHERE provider_account_id=$1
	`, accountID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "unhealthy" {
		t.Fatalf("persisted state=%s", state)
	}
}

func TestProxyFailoverCASProducesAlert(t *testing.T) {
	env := newGovernanceEnv(t)
	env.insertEmailChannel(t)
	ctx := context.Background()
	fromID, toID := uuid.New(), uuid.New()
	for index, id := range []*uuid.UUID{&fromID, &toID} {
		name := "failover-from"
		if index == 1 {
			name = "failover-to"
		}
		if _, err := env.pool.Exec(ctx, `
			INSERT INTO platform_proxies(id, name, proxy_type, proxy_ciphertext, proxy_key_id)
			VALUES ($1,$2,'http',$3,'master-v1')
		`, *id, name, []byte("http://127.0.0.1:18080")); err != nil {
			t.Fatalf("insert proxy %d: %v", index, err)
		}
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO platform_proxy_providers(provider_key, proxy_id) VALUES ('openai',$1)
	`, fromID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO platform_proxy_providers(provider_key, proxy_id) VALUES ('openai',$1)
	`, toID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO provider_proxy_states(provider_key, active_proxy_id) VALUES ('openai',$1)
	`, fromID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO provider_accounts(id, organization_id, provider, api_protocol, name, status)
		VALUES ($1,$2,'openai','openai_chat','Proxy alert account','active')
	`, uuid.New(), env.orgID); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(env.pool, []byte(strings.Repeat("c", 32)), slog.New(slog.DiscardHandler), nil)
	manager.SetAlerts(env.alerts)
	fromName := "failover-from"
	toName := "failover-to"
	event, _, committed, err := manager.commitSwitchCAS(
		ctx, "openai", &fromID, &fromName, &toID, &toName, "manual", "integration_test", "", 0,
	)
	if err != nil || !committed || event.ID == "" {
		t.Fatalf("CAS committed=%v event=%+v err=%v", committed, event, err)
	}
	env.waitOutbox(t, "proxy.failover", 1)
	var dedupeKey string
	if err := env.pool.QueryRow(ctx, `
		SELECT dedupe_key FROM alert_outbox WHERE event_type='proxy.failover'
	`).Scan(&dedupeKey); err != nil {
		t.Fatal(err)
	}
	if dedupeKey != "proxy_failover:"+event.ID {
		t.Fatalf("dedupe=%s want event=%s", dedupeKey, event.ID)
	}
	var metadataText string
	if err := env.pool.QueryRow(ctx, `
		SELECT metadata::text FROM alert_outbox WHERE event_type='proxy.failover'
	`).Scan(&metadataText); err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"http://127.0.0.1:18080", "proxy_ciphertext"} {
		if strings.Contains(metadataText, sensitive) {
			t.Fatalf("proxy alert metadata leaked %q: %s", sensitive, metadataText)
		}
	}
}
