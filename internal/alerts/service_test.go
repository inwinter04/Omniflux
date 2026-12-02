package alerts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/bootstrap"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/infra"
	"github.com/inwinter04/omniflux/internal/mail"
	"github.com/inwinter04/omniflux/internal/vault"
)

const testDBEnv = "OMNIFLUX_TEST_DATABASE_URL"

type testMailer struct {
	mu       sync.Mutex
	messages []mail.Message
	fail     error
}

func (m *testMailer) Send(_ context.Context, message mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.messages = append(m.messages, message)
	return nil
}

func (m *testMailer) Config(_ context.Context) (mail.StoredSettings, error) {
	return mail.StoredSettings{Settings: mail.Settings{Enabled: true}}, nil
}

type alertTestEnv struct {
	pool    *pgxpool.Pool
	service *Service
	mailer  *testMailer
	orgID   uuid.UUID
	userID  uuid.UUID
}

func newAlertTestEnv(t *testing.T) *alertTestEnv {
	t.Helper()
	dbURL := os.Getenv(testDBEnv)
	if dbURL == "" {
		t.Skipf("集成测试被跳过: %s not set", testDBEnv)
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect alert test db: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatalf("reset alert test schema: %v", err)
	}
	mdb, err := infra.NewMigrationDB(dbURL)
	if err != nil {
		t.Fatalf("migration db: %v", err)
	}
	defer mdb.Close()
	logger := slog.New(slog.DiscardHandler)
	if err := app.Migrate(ctx, logger, mdb); err != nil {
		t.Fatalf("migrate alert schema: %v", err)
	}
	cfg := config.Config{
		Env:               "development",
		DatabaseURL:       dbURL,
		BootstrapEmail:    "alerts-admin@test.local",
		BootstrapPassword: "alerts-admin-password-123",
		MasterKey:         []byte(strings.Repeat("a", 32)),
		APIKeyPepper:      "alerts-test-pepper-0123456789abcdef",
	}
	if err := bootstrap.Seed(ctx, logger, pool, cfg); err != nil {
		t.Fatalf("bootstrap alert test: %v", err)
	}
	env := &alertTestEnv{pool: pool, mailer: &testMailer{}}
	env.service = NewService(pool, env.mailer, cfg.MasterKey, logger)
	if err := pool.QueryRow(ctx, `SELECT id FROM organizations ORDER BY created_at LIMIT 1`).Scan(&env.orgID); err != nil {
		t.Fatalf("read seeded organization: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM users ORDER BY created_at LIMIT 1`).Scan(&env.userID); err != nil {
		t.Fatalf("read seeded user: %v", err)
	}
	return env
}

func createWebhookChannel(t *testing.T, env *alertTestEnv, target string, withSecret bool) uuid.UUID {
	t.Helper()
	channelID := uuid.New()
	var ciphertext []byte
	if withSecret {
		encrypted, err := vault.Encrypt([]byte(strings.Repeat("a", 32)), []byte("webhook-signing-secret"))
		if err != nil {
			t.Fatalf("encrypt secret: %v", err)
		}
		ciphertext = encrypted
	}
	if _, err := env.pool.Exec(context.Background(), `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target, secret_ciphertext)
		VALUES ($1,$2,'Webhook','webhook',true,$3,$4)
	`, channelID, env.orgID, target, ciphertext); err != nil {
		t.Fatalf("insert webhook channel: %v", err)
	}
	return channelID
}

func createAlertChannel(t *testing.T, env *alertTestEnv, channelType, target, secret string) uuid.UUID {
	t.Helper()
	channelID := uuid.New()
	var ciphertext []byte
	if secret != "" {
		encrypted, err := vault.Encrypt([]byte(strings.Repeat("a", 32)), []byte(secret))
		if err != nil {
			t.Fatalf("encrypt alert channel secret: %v", err)
		}
		ciphertext = encrypted
	}
	if _, err := env.pool.Exec(context.Background(), `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target, secret_ciphertext)
		VALUES ($1,$2,$3,$4,true,$5,$6)
	`, channelID, env.orgID, channelType+" alert", channelType, target, ciphertext); err != nil {
		t.Fatalf("insert %s channel: %v", channelType, err)
	}
	return channelID
}

type capturedIMRequest struct {
	URL  *url.URL
	Body []byte
}

func TestIMChannelDeliveriesUseOfficialProtocols(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	var mu sync.Mutex
	captures := map[string][]capturedIMRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		captures[r.URL.Path] = append(captures[r.URL.Path], capturedIMRequest{URL: r.URL, Body: raw})
		mu.Unlock()
		switch r.URL.Path {
		case "/dingtalk":
			w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case "/feishu":
			w.Write([]byte(`{"StatusCode":0,"StatusMessage":"success","code":0,"data":{},"msg":"success"}`))
		case "/wecom":
			w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	secret := "im-signing-secret"
	createAlertChannel(t, env, "dingtalk", server.URL+"/dingtalk", secret)
	createAlertChannel(t, env, "feishu", server.URL+"/feishu", secret)
	createAlertChannel(t, env, "wecom", server.URL+"/wecom", "")
	createAlertChannel(t, env, "slack", server.URL+"/slack", "")
	event := Event{
		OrganizationID: env.orgID, EventType: "provider.unhealthy", Severity: "critical",
		DedupeKey: "im-protocol:test", Title: "Provider unhealthy",
		Summary: "credentials rejected", Metadata: map[string]any{"reason": "credentials_rejected"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	acquired, sent, failed, err := env.service.DispatchPending(ctx, 20)
	if err != nil || !acquired || sent != 4 || failed != 0 {
		t.Fatalf("dispatch acquired=%v sent=%d failed=%d err=%v", acquired, sent, failed, err)
	}
	take := func(path string) capturedIMRequest {
		mu.Lock()
		defer mu.Unlock()
		if len(captures[path]) != 1 {
			t.Fatalf("requests for %s = %d, want 1", path, len(captures[path]))
		}
		request := captures[path][0]
		captures[path] = nil
		return request
	}
	contentParts := []string{
		"**Provider unhealthy**", "severity: critical", "event_type: provider.unhealthy",
		"occurred_at:", "credentials rejected",
	}

	dingtalk := take("/dingtalk")
	query := dingtalk.URL.Query()
	timestamp := query.Get("timestamp")
	receivedSign := query.Get("sign")
	if timestamp == "" || receivedSign == "" {
		t.Fatalf("dingtalk query=%v", query)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmtTimestamp := timestamp + "\n" + secret
	mac.Write([]byte(fmtTimestamp))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if receivedSign != wantSign {
		t.Fatalf("dingtalk sign=%s want=%s", receivedSign, wantSign)
	}
	var dingtalkPayload struct {
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
	}
	if err := json.Unmarshal(dingtalk.Body, &dingtalkPayload); err != nil {
		t.Fatal(err)
	}
	if dingtalkPayload.Markdown.Title != "Provider unhealthy" {
		t.Fatalf("dingtalk title=%q", dingtalkPayload.Markdown.Title)
	}
	for _, part := range contentParts {
		if !strings.Contains(dingtalkPayload.Markdown.Text, part) {
			t.Fatalf("dingtalk text=%q missing %q", dingtalkPayload.Markdown.Text, part)
		}
	}

	feishu := take("/feishu")
	var feishuPayload struct {
		Timestamp string `json:"timestamp"`
		Sign      string `json:"sign"`
		MsgType   string `json:"msg_type"`
		Content   struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(feishu.Body, &feishuPayload); err != nil {
		t.Fatal(err)
	}
	if feishuPayload.Timestamp == "" || feishuPayload.Sign == "" || feishuPayload.MsgType != "text" {
		t.Fatalf("feishu payload=%+v", feishuPayload)
	}
	feishuSignInput := feishuPayload.Timestamp + "\n" + secret
	feishuMAC := hmac.New(sha256.New, []byte(feishuSignInput))
	feishuMAC.Write(nil)
	if feishuPayload.Sign != base64.StdEncoding.EncodeToString(feishuMAC.Sum(nil)) {
		t.Fatalf("feishu sign=%s", feishuPayload.Sign)
	}
	for _, part := range contentParts {
		if !strings.Contains(feishuPayload.Content.Text, part) {
			t.Fatalf("feishu text=%q missing %q", feishuPayload.Content.Text, part)
		}
	}

	wecom := take("/wecom")
	var wecomPayload struct {
		Markdown struct {
			Content string `json:"content"`
		} `json:"markdown"`
	}
	if err := json.Unmarshal(wecom.Body, &wecomPayload); err != nil {
		t.Fatal(err)
	}
	if len(wecomPayload.Markdown.Content) > 4096 {
		t.Fatalf("wecom content bytes=%d", len(wecomPayload.Markdown.Content))
	}
	for _, part := range contentParts {
		if !strings.Contains(wecomPayload.Markdown.Content, part) {
			t.Fatalf("wecom content=%q missing %q", wecomPayload.Markdown.Content, part)
		}
	}

	slack := take("/slack")
	var slackPayload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(slack.Body, &slackPayload); err != nil {
		t.Fatal(err)
	}
	for _, part := range contentParts {
		if !strings.Contains(slackPayload.Text, part) {
			t.Fatalf("slack text=%q missing %q", slackPayload.Text, part)
		}
	}
}

func TestIMChannelBusinessErrorsUseRetryPath(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dingtalk":
			w.Write([]byte(`{"errcode":310000,"errmsg":"sign not match"}`))
		case "/feishu":
			w.Write([]byte(`{"code":19021,"msg":"sign match fail"}`))
		case "/wecom":
			w.Write([]byte(`{"errcode":93200,"errmsg":"markdown content is invalid"}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	createAlertChannel(t, env, "dingtalk", server.URL+"/dingtalk", "im-signing-secret")
	createAlertChannel(t, env, "feishu", server.URL+"/feishu", "im-signing-secret")
	createAlertChannel(t, env, "wecom", server.URL+"/wecom", "")
	event := Event{
		OrganizationID: env.orgID, EventType: "circuit_breaker.open", Severity: "critical",
		DedupeKey: "im-business-error:test", Title: "Circuit open", Summary: "all failures",
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET max_attempts=2`); err != nil {
		t.Fatal(err)
	}
	acquired, sent, failed, err := env.service.DispatchPending(ctx, 20)
	if err != nil || !acquired || sent != 0 || failed != 3 {
		t.Fatalf("first dispatch acquired=%v sent=%d failed=%d err=%v", acquired, sent, failed, err)
	}
	var state string
	var attempts int
	if err := env.pool.QueryRow(ctx, `SELECT state,attempts FROM alert_outbox LIMIT 1`).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || attempts != 1 {
		t.Fatalf("retry state=%s attempts=%d", state, attempts)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET next_retry_at=now()`); err != nil {
		t.Fatal(err)
	}
	acquired, sent, failed, err = env.service.DispatchPending(ctx, 20)
	if err != nil || !acquired || sent != 0 || failed != 3 {
		t.Fatalf("final dispatch acquired=%v sent=%d failed=%d err=%v", acquired, sent, failed, err)
	}
	var failedCount int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM alert_outbox WHERE state='failed' AND attempts=2`).Scan(&failedCount); err != nil {
		t.Fatal(err)
	}
	if failedCount != 3 {
		t.Fatalf("failed rows=%d want=3", failedCount)
	}
	for channelType, expected := range map[string]string{
		"dingtalk": "errcode=310000", "feishu": "code=19021", "wecom": "errcode=93200",
	} {
		var lastError string
		if err := env.pool.QueryRow(ctx, `
			SELECT o.last_error FROM alert_outbox o
			JOIN alert_channels c ON c.id=o.channel_id WHERE c.channel_type=$1
		`, channelType).Scan(&lastError); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(lastError, expected) {
			t.Fatalf("%s last error=%q missing %q", channelType, lastError, expected)
		}
	}
}
func outboxCount(t *testing.T, env *alertTestEnv, where string, args ...any) int {
	t.Helper()
	var count int
	if err := env.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM alert_outbox WHERE `+where, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAlertRulesUseDefaultsAndUpsert(t *testing.T) {
	env := newAlertTestEnv(t)
	rules, err := env.service.GetRules(context.Background(), env.orgID)
	if err != nil {
		t.Fatalf("default rules: %v", err)
	}
	if !rules.BudgetSoftEnabled || !rules.BudgetHardEnabled || rules.ProviderUnhealthyConsecutive != 3 ||
		rules.UpstreamLowBalanceEnabled || rules.UpstreamLowBalanceThreshold != "10.00000000" {
		t.Fatalf("unexpected defaults: %+v", rules)
	}
	rules.ProviderUnhealthyConsecutive = 5
	rules.UpstreamLowBalanceEnabled = true
	rules.UpstreamLowBalanceThreshold = "3.50000000"
	saved, err := env.service.UpdateRules(context.Background(), env.orgID, rules, env.userID)
	if err != nil {
		t.Fatalf("update rules: %v", err)
	}
	if saved.ProviderUnhealthyConsecutive != 5 || saved.UpstreamLowBalanceThreshold != "3.50000000" {
		t.Fatalf("saved rules mismatch: %+v", saved)
	}
}

func TestEnqueueDeduplicatesSameEventPerChannel(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	target := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	target = server.URL
	createWebhookChannel(t, env, target, false)
	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}
	event := Event{
		OrganizationID: env.orgID, EventType: "provider.low_balance", Severity: "warning",
		DedupeKey: "low_balance:one:2026-01-01", Title: "low", Summary: "balance is low",
		Metadata: map[string]any{"account_id": "one"},
	}
	const workers = 6
	start := make(chan struct{})
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			errs[slot] = env.service.Enqueue(ctx, event)
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("concurrent enqueue: %v", err)
		}
	}
	if got := outboxCount(t, env, `dedupe_key=$1`, event.DedupeKey); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}
}

func TestEnqueueWithTwoConnsHandlesConcurrentCalls(t *testing.T) {
	env := newAlertTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	createWebhookChannel(t, env, server.URL, false)
	rules, err := env.service.GetRules(context.Background(), env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	if _, err := env.service.UpdateRules(context.Background(), env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}

	dbURL := os.Getenv(testDBEnv)
	poolConfig, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Fatalf("parse alert test db config: %v", err)
	}
	poolConfig.MaxConns = 2
	limitedPool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		t.Fatalf("connect limited alert test db: %v", err)
	}
	t.Cleanup(limitedPool.Close)
	env.pool.Close()
	env.pool = limitedPool
	env.service = NewService(limitedPool, env.mailer, []byte(strings.Repeat("a", 32)), slog.New(slog.DiscardHandler))

	event := Event{
		OrganizationID: env.orgID, EventType: "provider.low_balance", Severity: "warning",
		DedupeKey: "low_balance:pool-limit:2026-01-01", Title: "low", Summary: "balance is low",
		Metadata: map[string]any{"account_id": "pool-limit"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const workers = 6
	start := make(chan struct{})
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			errs[slot] = env.service.Enqueue(ctx, event)
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("concurrent enqueue with two connections: %v", err)
		}
	}
	if got := outboxCount(t, env, `dedupe_key=$1`, event.DedupeKey); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}
}

func TestDispatchConcurrentReplicasSendsWebhookOnce(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	var mu sync.Mutex
	deliveries := []http.Header{}
	rawBodies := [][]byte{}
	secret := "webhook-signing-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		deliveries = append(deliveries, r.Header.Clone())
		rawBodies = append(rawBodies, raw)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	createWebhookChannel(t, env, server.URL, true)
	event := Event{
		OrganizationID: env.orgID, EventType: "provider.unhealthy", Severity: "critical",
		DedupeKey: "provider_unhealthy:test:2026-01-01", Title: "Provider unhealthy",
		Summary: "account failed", Metadata: map[string]any{"reason": "credentials_rejected"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	const replicas = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < replicas; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, _, _ = env.service.DispatchPending(ctx, 20)
		}()
	}
	close(start)
	wg.Wait()
	mu.Lock()
	count := len(deliveries)
	mu.Unlock()
	if count != 1 {
		t.Fatalf("webhook deliveries = %d, want 1", count)
	}
	header := deliveries[0]
	timestamp := header.Get("X-Omniflux-Timestamp")
	signature := header.Get("X-Omniflux-Signature")
	if timestamp == "" || !strings.HasPrefix(signature, "sha256=") {
		t.Fatalf("missing timestamp/signature: %v", header)
	}
	body := rawBodies[0]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(signature), []byte(want)) {
		t.Fatalf("signature = %s, want %s", signature, want)
	}
	var state string
	if err := env.pool.QueryRow(ctx, `SELECT state FROM alert_outbox`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "sent" {
		t.Fatalf("outbox state = %s, want sent", state)
	}
	var auditCount int
	if err := env.pool.QueryRow(ctx,
		`SELECT count(*) FROM audit_events WHERE action='alert.sent' AND result='success'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("sent audits = %d, want 1", auditCount)
	}
	if bodyText := string(body); strings.Contains(bodyText, secret) {
		t.Fatal("webhook payload must not contain signing secret")
	}
}

func TestEmailDispatchReusesSenderAndRedactsSecret(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Email','email',true,'alerts@example.com,ops@example.com')
	`, uuid.New(), env.orgID); err != nil {
		t.Fatal(err)
	}
	event := Event{
		OrganizationID: env.orgID, EventType: "budget.soft_threshold", Severity: "warning",
		DedupeKey: "budget_soft:email:80", Title: "Soft threshold",
		Summary:  "Budget reached 80%; smtp password=must-not-leak api_key=must-not-leak",
		Metadata: map[string]any{"prompt": "do-not-send-prompt"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatal(err)
	}
	acquired, sent, failed, err := env.service.DispatchPending(ctx, 20)
	if err != nil || !acquired || sent != 1 || failed != 0 {
		t.Fatalf("dispatch acquired=%v sent=%d failed=%d err=%v", acquired, sent, failed, err)
	}
	env.mailer.mu.Lock()
	count := len(env.mailer.messages)
	bodies := make([]string, 0, count)
	for _, item := range env.mailer.messages {
		bodies = append(bodies, item.Subject+"\n"+item.Text+"\n"+item.HTML)
	}
	env.mailer.mu.Unlock()
	if count != 2 {
		t.Fatalf("mail messages = %d, want 2", count)
	}
	for _, body := range bodies {
		if strings.Contains(body, "must-not-leak") || strings.Contains(body, "do-not-send-prompt") {
			t.Fatalf("mail body leaked sensitive material: %s", body)
		}
	}
	var state, lastError string
	if err := env.pool.QueryRow(ctx, `SELECT state, COALESCE(last_error,'') FROM alert_outbox`).Scan(&state, &lastError); err != nil {
		t.Fatal(err)
	}
	if state != "sent" || lastError != "" {
		t.Fatalf("outbox state=%s error=%q", state, lastError)
	}
}

func TestWebhookFailureBackoffAndFinalAudit(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	createWebhookChannel(t, env, server.URL, false)
	event := Event{
		OrganizationID: env.orgID, EventType: "circuit_breaker.open", Severity: "critical",
		DedupeKey: "cb_open:test", Title: "Circuit open", Summary: "all failures",
		Metadata: map[string]any{"candidate_id": "candidate"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET max_attempts=2`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.service.DispatchPending(ctx, 20); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	var attempts int
	var nextRetry time.Time
	var state string
	if err := env.pool.QueryRow(ctx, `SELECT attempts,next_retry_at,state FROM alert_outbox`).Scan(&attempts, &nextRetry, &state); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || state != "pending" || time.Until(nextRetry) < 25*time.Second {
		t.Fatalf("first retry attempts=%d state=%s next=%v", attempts, state, nextRetry)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET next_retry_at=now()`); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.service.DispatchPending(ctx, 20); err != nil {
		t.Fatalf("second dispatch: %v", err)
	}
	var lastError string
	if err := env.pool.QueryRow(ctx, `SELECT state,attempts,last_error FROM alert_outbox`).Scan(&state, &attempts, &lastError); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastError, "http 500") {
		t.Fatalf("last error=%q", lastError)
	}
	if state != "failed" || attempts != 2 {
		t.Fatalf("final state=%s attempts=%d", state, attempts)
	}
	var auditCount int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='alert.failed' AND result='failure'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("failure audits=%d", auditCount)
	}
	if delay := retryDelay(5); delay != 8*time.Minute {
		t.Fatalf("retryDelay(5)=%v", delay)
	}
}

func TestMailNotConfiguredFailsInsteadOfFakeSuccess(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	env.mailer.fail = mail.ErrNotConfigured
	env.service.mailer = env.mailer
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'No SMTP','email',true,'alerts@example.com')
	`, uuid.New(), env.orgID); err != nil {
		t.Fatal(err)
	}
	event := Event{
		OrganizationID: env.orgID, EventType: "budget.hard_exceeded", Severity: "critical",
		DedupeKey: "budget_hard:no-smtp", Title: "Budget exceeded", Summary: "hard limit reached",
		Metadata: map[string]any{"currency": "USD"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.service.DispatchPending(ctx, 20); err != nil {
		t.Fatal(err)
	}
	var state, lastError string
	if err := env.pool.QueryRow(ctx, `SELECT state,last_error FROM alert_outbox`).Scan(&state, &lastError); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || !strings.Contains(lastError, "email service is not configured") {
		t.Fatalf("state=%s error=%q", state, lastError)
	}
}

func TestBusinessEventsDedupeOnce(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer server.Close()
	createWebhookChannel(t, env, server.URL, false)
	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}

	events := []Event{
		{
			OrganizationID: env.orgID, EventType: "budget.soft_threshold", Severity: "warning",
			DedupeKey: "budget_soft:window:80", Title: "soft", Summary: "80%",
			Metadata: map[string]any{"scope_type": "organization"},
		},
		{
			OrganizationID: env.orgID, EventType: "budget.hard_exceeded", Severity: "critical",
			DedupeKey: "budget_hard:window", Title: "hard", Summary: "100%",
			Metadata: map[string]any{"scope_type": "organization"},
		},
		{
			OrganizationID: env.orgID, EventType: "provider.low_balance", Severity: "warning",
			DedupeKey: "low_balance:account:2026-01-01", Title: "low", Summary: "5 USD",
			Metadata: map[string]any{"account_id": "account"},
		},
		{
			OrganizationID: env.orgID, EventType: "provider.unhealthy", Severity: "critical",
			DedupeKey: "provider_unhealthy:account:2026-01-01", Title: "unhealthy", Summary: "3 failures",
			Metadata: map[string]any{"consecutive_failures": 3},
		},
		{
			OrganizationID: env.orgID, EventType: "proxy.failover", Severity: "warning",
			DedupeKey: "proxy_failover:event", Title: "proxy", Summary: "switched",
			Metadata: map[string]any{"event_id": "event"},
		},
		{
			OrganizationID: env.orgID, EventType: "circuit_breaker.open", Severity: "critical",
			DedupeKey: "cb_open:candidate:123", Title: "circuit", Summary: "opened",
			Metadata: map[string]any{"candidate_id": "candidate"},
		},
	}
	for _, event := range events {
		for i := 0; i < 3; i++ {
			if err := env.service.Enqueue(ctx, event); err != nil {
				t.Fatalf("enqueue %s: %v", event.EventType, err)
			}
		}
		if got := outboxCount(t, env, `event_type=$1 AND dedupe_key=$2`, event.EventType, event.DedupeKey); got != 1 {
			t.Fatalf("%s rows=%d, want 1", event.EventType, got)
		}
	}
	// Disabled rules must not enqueue.
	rules, err = env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}
	rules.ProviderUnhealthyEnabled = false
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}
	disabled := events[3]
	disabled.DedupeKey = "provider_unhealthy:disabled"
	if err := env.service.Enqueue(ctx, disabled); err != nil {
		t.Fatal(err)
	}
	if got := outboxCount(t, env, `dedupe_key=$1`, disabled.DedupeKey); got != 0 {
		t.Fatalf("disabled rule rows=%d", got)
	}
}

func TestSendTestChannelAuditsAndValidatesTarget(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Omniflux-Event") != "alert.test" {
			t.Errorf("event header = %s", r.Header.Get("X-Omniflux-Event"))
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	channelID := createWebhookChannel(t, env, server.URL, false)
	if err := env.service.SendTestChannel(ctx, env.orgID, channelID, env.userID); err != nil {
		t.Fatalf("test delivery: %v", err)
	}
	var auditCount, resultCount int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='alert.channel_tested' AND result='success'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM alert_outbox WHERE event_type='alert.test' AND state='sent' AND attempts=1 AND sent_at IS NOT NULL`).Scan(&resultCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 || resultCount != 1 {
		t.Fatalf("test audit=%d delivery=%d", auditCount, resultCount)
	}

	invalidID := uuid.New()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Invalid','webhook',true,'ftp://example.com')
	`, invalidID, env.orgID); err != nil {
		t.Fatal(err)
	}
	if err := env.service.SendTestChannel(ctx, env.orgID, invalidID, env.userID); err == nil {
		t.Fatal("invalid webhook target accepted")
	}
}

func TestStartReturnsImmediatelyAndRunExitsOnCancel(t *testing.T) {
	env := newAlertTestEnv(t)
	started := time.Now()
	env.service.Start(context.Background())
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("Start blocked for %v", elapsed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		env.service.run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("dispatch loop did not exit after context cancellation")
	}
}

func TestPrivacyWhitelistProtectsOutboxWebhookAndAudit(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	var rawBody []byte
	var receivedAuthorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ = io.ReadAll(r.Body)
		receivedAuthorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	// userinfo 会被 Go HTTP 自动转为 Basic 认证;目标 URL 本身不应进入持久化载荷。
	target := strings.Replace(server.URL, "http://", "http://proxy-user:proxy-password@", 1) +
		"/hook?token=url-query-token&safe=kept"
	createWebhookChannel(t, env, target, true)
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
		VALUES ($1,$2,'Privacy email','email',true,'privacy@example.com')
	`, uuid.New(), env.orgID); err != nil {
		t.Fatal(err)
	}
	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.UpstreamLowBalanceEnabled = true
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}

	prompt := "confidential full text"
	response := "internal secret answer"
	apiKey := "sk-confidential-api-key-value"
	secret := "confidential-webhook-secret"
	event := Event{
		OrganizationID: env.orgID, EventType: "provider.low_balance", Severity: "warning",
		DedupeKey: "privacy:low-balance", Title: "Low balance prompt=" + prompt,
		Summary: "Balance low api_key=" + apiKey + " response: " + response +
			"; URL http://user:pass@example.test/web?token=secret-token-value",
		Metadata: map[string]any{
			"account_id": "account-safe", "provider": "openai", "remaining": 1.0,
			"unit": "USD", "threshold": "10.00000000",
			"prompt": prompt, "response": response, "content": response,
			"api_key": apiKey, "secret": secret, "password": "proxy-password",
			"nested": map[string]string{"api_key": apiKey},
		},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatal(err)
	}
	for dispatched := 0; dispatched < 2; dispatched++ {
		acquired, _, failures, err := env.service.DispatchPending(ctx, 1)
		if err != nil || !acquired || failures != 0 {
			t.Fatalf("dispatch %d acquired=%v failures=%d err=%v", dispatched, acquired, failures, err)
		}
	}

	sensitivePhrases := []string{
		prompt, response, "confidential", "full text", "internal secret answer",
		apiKey, secret, "proxy-password", "url-query-token",
	}
	for _, sensitive := range sensitivePhrases {
		if strings.Contains(string(rawBody), sensitive) {
			t.Fatalf("webhook raw body leaked %q: %s", sensitive, string(rawBody))
		}
		if receivedAuthorization != "" && strings.Contains(receivedAuthorization, "proxy-password") {
			t.Fatalf("request authorization leaked proxy password: %s", receivedAuthorization)
		}
	}
	var metadataText, titleText, summaryText string
	if err := env.pool.QueryRow(ctx,
		`SELECT metadata::text,title,summary FROM alert_outbox WHERE dedupe_key='privacy:low-balance'`,
	).Scan(&metadataText, &titleText, &summaryText); err != nil {
		t.Fatal(err)
	}
	env.mailer.mu.Lock()
	mailBodies := make([]string, 0, len(env.mailer.messages))
	for _, message := range env.mailer.messages {
		mailBodies = append(mailBodies, message.Subject+"\n"+message.Text+"\n"+message.HTML)
	}
	env.mailer.mu.Unlock()
	if len(mailBodies) == 0 {
		t.Fatal("privacy test did not exercise email delivery")
	}
	for _, body := range mailBodies {
		for _, sensitive := range sensitivePhrases {
			if strings.Contains(body, sensitive) {
				t.Fatalf("alert email leaked %q: %s", sensitive, body)
			}
		}
	}
	for _, sensitive := range sensitivePhrases {
		if strings.Contains(metadataText, sensitive) || strings.Contains(titleText, sensitive) ||
			strings.Contains(summaryText, sensitive) {
			t.Fatalf("outbox leaked %q; metadata=%s title=%s summary=%s", sensitive, metadataText, titleText, summaryText)
		}
	}
	var auditText string
	if err := env.pool.QueryRow(ctx, `
		SELECT after_state::text FROM audit_events
		WHERE action='alert.sent' AND resource_type='alert_outbox'
	`).Scan(&auditText); err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range append(sensitivePhrases, "full text", "internal secret answer") {
		if strings.Contains(auditText, sensitive) {
			t.Fatalf("audit leaked sensitive content %q: %s", sensitive, auditText)
		}
	}
}

func TestTestChannelFailureSanitizesAuditAndError(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	target := "http://proxy-user:proxy-password@127.0.0.1:1/hook?api_key=sk-secret-query&normal=value"
	channelID := createWebhookChannel(t, env, target, false)
	err := env.service.SendTestChannel(ctx, env.orgID, channelID, env.userID)
	if err == nil {
		t.Fatal("unreachable webhook unexpectedly succeeded")
	}
	sanitized := SanitizeDetail(err.Error())
	for _, sensitive := range []string{"proxy-user", "proxy-password", "sk-secret-query"} {
		if strings.Contains(sanitized, sensitive) {
			t.Fatalf("sanitized error leaked %q: %s", sensitive, sanitized)
		}
	}
	var auditText string
	if err := env.pool.QueryRow(ctx, `
		SELECT after_state::text FROM audit_events WHERE action='alert.channel_tested'
	`).Scan(&auditText); err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"proxy-user", "proxy-password", "sk-secret-query"} {
		if strings.Contains(auditText, sensitive) {
			t.Fatalf("test audit leaked %q: %s", sensitive, auditText)
		}
	}
}

func TestRetryableFailuresCountAndAtomicFinalAudit(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	createWebhookChannel(t, env, server.URL, false)
	event := Event{
		OrganizationID: env.orgID, EventType: "circuit_breaker.open", Severity: "critical",
		DedupeKey: "retry-count", Title: "Circuit", Summary: "failed",
		Metadata: map[string]any{"candidate_id": "candidate"},
	}
	if err := env.service.Enqueue(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET max_attempts=2`); err != nil {
		t.Fatal(err)
	}
	acquired, success, failures, err := env.service.DispatchPending(ctx, 1)
	if err != nil || !acquired || success != 0 || failures != 1 {
		t.Fatalf("retry dispatch acquired=%v success=%d failures=%d err=%v", acquired, success, failures, err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE alert_outbox SET next_retry_at=now()`); err != nil {
		t.Fatal(err)
	}
	acquired, success, failures, err = env.service.DispatchPending(ctx, 1)
	if err != nil || !acquired || success != 0 || failures != 1 {
		t.Fatalf("terminal dispatch acquired=%v success=%d failures=%d err=%v", acquired, success, failures, err)
	}
	var state, auditCount string
	if err := env.pool.QueryRow(ctx, `SELECT state FROM alert_outbox`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "failed" {
		t.Fatalf("state=%s", state)
	}
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='alert.failed'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != "1" {
		t.Fatalf("failed audit count=%s", auditCount)
	}
}

func TestRulesUpdateAuditIsAtomicAndComplete(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.BudgetSoftEnabled = false
	rules.BudgetHardEnabled = false
	rules.ProviderUnhealthyEnabled = false
	rules.ProviderUnhealthyConsecutive = 4
	rules.ProxyFailoverEnabled = false
	rules.CircuitBreakerEnabled = false
	rules.UpstreamLowBalanceEnabled = true
	rules.UpstreamLowBalanceThreshold = "2.50000000"
	saved, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.UpstreamLowBalanceEnabled || saved.ProviderUnhealthyConsecutive != 4 {
		t.Fatalf("saved=%+v", saved)
	}
	var beforeText, afterText string
	if err := env.pool.QueryRow(ctx, `
		SELECT before_state::text, after_state::text
		FROM audit_events WHERE action='alert.rules_updated'
	`).Scan(&beforeText, &afterText); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"budget_soft_enabled", "budget_hard_enabled", "provider_unhealthy_enabled",
		"provider_unhealthy_consecutive", "proxy_failover_enabled", "circuit_breaker_enabled",
		"upstream_low_balance_enabled", "upstream_low_balance_threshold",
	} {
		if !strings.Contains(beforeText, key) || !strings.Contains(afterText, key) {
			t.Fatalf("rule audit missing %s; before=%s after=%s", key, beforeText, afterText)
		}
	}
}

func TestParseEmailTargetsRejectsInvalidAndEmptyTargets(t *testing.T) {
	targets, err := parseEmailTargets("one@example.com,bad@@example.com")
	if err == nil || targets != nil {
		t.Fatalf("mixed invalid target returned %v err=%v", targets, err)
	}
	if !strings.Contains(SanitizeSensitiveText(err.Error()), "bad@@example.com") {
		t.Fatalf("unexpected error: %v", err)
	}
	if targets, err := parseEmailTargets("all-bad@@example.com"); err == nil || targets != nil {
		t.Fatalf("all invalid target returned %v err=%v", targets, err)
	}
	if targets, err := parseEmailTargets(""); err == nil || targets != nil {
		t.Fatalf("empty target returned %v err=%v", targets, err)
	}
	targets, err = parseEmailTargets("one@example.com,two@example.com")
	if err != nil || len(targets) != 2 {
		t.Fatalf("valid targets=%v err=%v", targets, err)
	}
}

func TestSanitizeURLUserinfoAndSensitiveQueries(t *testing.T) {
	input := "failed http://user:pass@api.example.com/hook?key=abc&token=xyz&keep=plain and prompt=secret-value"
	got := SanitizeDetail(input)
	for _, sensitive := range []string{"user:pass", "abc", "xyz", "secret-value"} {
		if strings.Contains(got, sensitive) {
			t.Fatalf("sanitized detail leaked %q: %s", sensitive, got)
		}
	}
	if !strings.Contains(got, "keep=plain") {
		t.Fatalf("safe query was removed: %s", got)
	}
}
