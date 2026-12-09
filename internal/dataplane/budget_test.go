package dataplane

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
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
)

func budgetTestCandidate(id, currency string, inputCost, outputCost float64, contextWindow *int) candidate {
	return candidate{
		ID: id, Provider: "openai_compatible", UpstreamModel: id,
		InputCostPerM: inputCost, OutputCostPerM: outputCost,
		CostCurrency: currency, ContextWindow: contextWindow, Quality: 1,
	}
}

func TestEstimateChainBudgetCostByCurrency(t *testing.T) {
	window1000 := 1000
	window100000 := 100000

	t.Run("ordinary chat uses request output estimate", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("ordinary", "USD", 10, 20, nil)}
		got := estimateChainBudgetCostByCurrency(chain, 1_000, 1_000)
		want := float64(1_000*10+1_000*20) / 1_000_000
		if got["USD"] != want {
			t.Fatalf("USD estimate = %v, want %v", got["USD"], want)
		}
	})

	t.Run("no explicit output cap is 2048", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("default-out", "USD", 10, 20, nil)}
		got := estimateChainBudgetCostByCurrency(chain, 500, 2048)
		want := float64(500*10+2048*20) / 1_000_000
		if got["USD"] != want {
			t.Fatalf("USD estimate = %v, want %v", got["USD"], want)
		}
	})

	t.Run("oversized output is capped by context window", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("small-context", "USD", 10, 20, &window1000)}
		got := estimateChainBudgetCostByCurrency(chain, 4_000, 100_000_000)
		want := float64(4_000*10+1_000*20) / 1_000_000
		if got["USD"] != want {
			t.Fatalf("small-context estimate = %v, want %v", got["USD"], want)
		}
	})

	t.Run("oversized output uses 32768 when context is larger", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("large-context", "USD", 10, 20, &window100000)}
		got := estimateChainBudgetCostByCurrency(chain, 4_000, 100_000_000)
		want := float64(4_000*10+32_768*20) / 1_000_000
		if got["USD"] != want {
			t.Fatalf("large-context estimate = %v, want %v", got["USD"], want)
		}
	})

	t.Run("same currency chooses the most expensive candidate", func(t *testing.T) {
		chain := routeChain{
			budgetTestCandidate("cheap", "USD", 1, 2, nil),
			budgetTestCandidate("expensive", "USD", 10, 20, nil),
		}
		got := estimateChainBudgetCostByCurrency(chain, 1, 1)
		if got["USD"] != 30.0/1_000_000 {
			t.Fatalf("USD estimate = %v, want %v", got["USD"], 30.0/1_000_000)
		}
	})

	t.Run("currencies are independent", func(t *testing.T) {
		chain := routeChain{
			budgetTestCandidate("usd", "USD", 10, 10, nil),
			budgetTestCandidate("cny", "CNY", 7, 14, nil),
		}
		got := estimateChainBudgetCostByCurrency(chain, 1_000_000, 1_000)
		if got["USD"] != 10.01 || got["CNY"] != 7.014 {
			t.Fatalf("estimates = %#v, want USD 10.01 and CNY 7.014", got)
		}
	})

	t.Run("embeddings have zero output tokens", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("embedding", "USD", 10, 20, nil)}
		got := estimateChainBudgetCostByCurrency(chain, 1_000, 0)
		if len(got) != 1 || got["USD"] != 0.01 {
			t.Fatalf("embedding estimate = %#v, want USD 0.01 input cost", got)
		}
	})

	t.Run("zero price plan reserves zero", func(t *testing.T) {
		chain := routeChain{budgetTestCandidate("free", "USD", 0, 0, nil)}
		got := estimateChainBudgetCostByCurrency(chain, 100, 100)
		if len(got) != 1 || got["USD"] != 0 {
			t.Fatalf("free estimate = %#v, want USD 0", got)
		}
	})
}

func TestCheckBudgetWindowExactDecimalBoundary(t *testing.T) {
	win := budgetScopeRow{LimitAmount: "0.00000003", SpentAmount: "0.00000001", ReservedAmount: "0.00000002"}
	outcome, estimateExceeded, remaining, err := checkBudgetWindow(win, 0)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != budgetUsedExceeded || estimateExceeded || remaining != "0.00000000" {
		t.Fatalf("exact-limit outcome=%v estimate=%v remaining=%q", outcome, estimateExceeded, remaining)
	}

	win = budgetScopeRow{LimitAmount: "0.00000003", SpentAmount: "0.00000001", ReservedAmount: "0.00000001"}
	outcome, estimateExceeded, remaining, err = checkBudgetWindow(win, 0.00000001)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != budgetNotExceeded || estimateExceeded || remaining != "0.00000001" {
		t.Fatalf("exact-fit 1e-8 outcome=%v estimate=%v remaining=%q", outcome, estimateExceeded, remaining)
	}

	outcome, estimateExceeded, remaining, err = checkBudgetWindow(win, 0.00000002)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != budgetEstimateExceeded || !estimateExceeded || remaining != "0.00000001" {
		t.Fatalf("over-limit 2e-8 outcome=%v estimate=%v remaining=%q", outcome, estimateExceeded, remaining)
	}

	win = budgetScopeRow{LimitAmount: "0.00400000", SpentAmount: "0.00200000", ReservedAmount: "0.00000000"}
	outcome, estimateExceeded, remaining, err = checkBudgetWindow(win, 0.002)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != budgetNotExceeded || estimateExceeded || remaining != "0.00200000" {
		t.Fatalf("exact-fit 0.002 outcome=%v estimate=%v remaining=%q", outcome, estimateExceeded, remaining)
	}

	outcome, estimateExceeded, remaining, err = checkBudgetWindow(win, 0.00200001)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != budgetEstimateExceeded || !estimateExceeded || remaining != "0.00200000" {
		t.Fatalf("over-limit 0.00200001 outcome=%v estimate=%v remaining=%q", outcome, estimateExceeded, remaining)
	}
}

func TestBuildBudgetQuotaResponseSubtractsReserved(t *testing.T) {
	usage := quotaUsage30d{Requests: 1, InputTokens: 10, OutputTokens: 5, Cost: 0.01, Currency: "USD"}
	windows := []budgetScopeRow{{
		ID: uuid.New(), ScopeType: "api_key", ScopeID: uuid.New(),
		LimitAmount: "20.00", SpentAmount: "5.50", ReservedAmount: "2.25",
		Currency: "USD", WindowEnd: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}}
	resp, ok := buildBudgetQuotaResponse(windows, usage)
	if !ok {
		t.Fatal("expected budget quota response")
	}
	if resp.Remaining == nil || math.Abs(*resp.Remaining-12.25) > 1e-8 {
		t.Fatalf("remaining = %v, want 12.25", resp.Remaining)
	}
	if resp.Used == nil || math.Abs(*resp.Used-7.75) > 1e-8 {
		t.Fatalf("used = %v, want 7.75", resp.Used)
	}
	if len(resp.Items) != 1 || resp.Items[0].Remaining == nil || math.Abs(*resp.Items[0].Remaining-12.25) > 1e-8 {
		t.Fatalf("budget item = %#v, want remaining 12.25", resp.Items)
	}
}

type budgetIntegrationFixture struct {
	pool           *pgxpool.Pool
	organizationID uuid.UUID
	projectID      uuid.UUID
	applicationID  uuid.UUID
	userID         uuid.UUID
}

// newBudgetIntegrationFixture 自建预算测试需要的组织、项目、应用和用户,
// 不依赖其它测试留下的预置数据;空数据库时先迁移并执行一次 bootstrap。
func newBudgetIntegrationFixture(t *testing.T) *budgetIntegrationFixture {
	t.Helper()
	dbURL := os.Getenv("OMNIFLUX_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("集成测试被跳过: OMNIFLUX_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)

	var hasSchema bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.organizations') IS NOT NULL`).Scan(&hasSchema); err != nil {
		t.Fatalf("check budget schema: %v", err)
	}
	if !hasSchema {
		mdb, err := infra.NewMigrationDB(dbURL)
		if err != nil {
			t.Fatalf("migration db: %v", err)
		}
		defer mdb.Close()
		if err := app.Migrate(ctx, slog.New(slog.DiscardHandler), mdb); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}

	var userCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&userCount); err != nil {
		t.Fatalf("count bootstrap users: %v", err)
	}
	if userCount == 0 {
		cfg := config.Config{
			Env:               "development",
			DatabaseURL:       dbURL,
			BootstrapEmail:    "budget-test@test.local",
			BootstrapPassword: "budget-test-password-123",
			MasterKey:         bytes.Repeat([]byte{0x2b}, 32),
			APIKeyPepper:      "budget-test-pepper-0123456789abcdef",
		}
		if err := bootstrap.Seed(ctx, slog.New(slog.DiscardHandler), pool, cfg); err != nil {
			t.Fatalf("bootstrap budget fixture: %v", err)
		}
	}

	f := &budgetIntegrationFixture{}
	err = pool.QueryRow(ctx, `
		SELECT o.id, p.id, a.id, u.id
		FROM organizations o
		JOIN projects p ON p.organization_id = o.id AND p.status = 'active'
		JOIN applications a ON a.organization_id = o.id AND a.status = 'active'
		JOIN users u ON u.organization_id = o.id
		ORDER BY o.created_at, p.created_at, a.created_at, u.created_at
		LIMIT 1
	`).Scan(&f.organizationID, &f.projectID, &f.applicationID, &f.userID)
	if err != nil {
		t.Fatalf("create or read budget fixture: %v", err)
	}
	f.pool = pool
	return f
}

func (f *budgetIntegrationFixture) insertKey(t *testing.T) uuid.UUID {
	t.Helper()
	keyID := uuid.New()
	_, err := f.pool.Exec(context.Background(), `
		INSERT INTO api_keys(id, organization_id, project_id, application_id, created_by,
			name, key_prefix, secret_hash, status)
		VALUES ($1,$2,$3,$4,$5,'Budget Integration Key',$6,$7,'active')
	`, keyID, f.organizationID, f.projectID, f.applicationID, f.userID,
		"bit-"+keyID.String()[:8], "hash-"+keyID.String())
	if err != nil {
		t.Fatalf("insert api key: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM api_keys WHERE id = $1`, keyID)
	})
	return keyID
}

func TestBudgetSettleBudgetIsIdempotent(t *testing.T) {
	f := newBudgetIntegrationFixture(t)
	ctx := context.Background()
	keyID := f.insertKey(t)

	windowID := uuid.New()
	requestID := uuid.New()
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO budget_windows(id, organization_id, scope_type, scope_id, window_start, window_end,
			limit_amount, spent_amount, reserved_amount, currency)
		VALUES ($1,$2,'api_key',$3, now(), now() + interval '1 hour', 10, 0, 1, 'USD')
	`, windowID, f.organizationID, keyID); err != nil {
		t.Fatalf("insert budget window: %v", err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM budget_windows WHERE id = $1`, windowID) })
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO budget_reservations(budget_window_id, request_id, estimated_amount, state)
		VALUES ($1,$2,1,'reserved')
	`, windowID, requestID); err != nil {
		t.Fatalf("insert reservation: %v", err)
	}

	deps := Deps{Logger: slog.New(slog.DiscardHandler), Pool: f.pool}
	keyCtx := apiKeyContext{
		OrganizationID: f.organizationID, ProjectID: f.projectID,
		ApplicationID: f.applicationID, KeyID: keyID,
	}
	deps.settleBudget(ctx, keyCtx, requestID, 0.5, "USD")
	deps.settleBudget(ctx, keyCtx, requestID, 0.5, "USD")

	var spent, reserved string
	var state string
	var finalAmount string
	err := f.pool.QueryRow(ctx, `
		SELECT w.spent_amount::text, w.reserved_amount::text, r.state, r.final_amount::text
		FROM budget_windows w
		JOIN budget_reservations r ON r.budget_window_id = w.id
		WHERE w.id = $1 AND r.request_id = $2
	`, windowID, requestID).Scan(&spent, &reserved, &state, &finalAmount)
	if err != nil {
		t.Fatal(err)
	}
	if spent != "0.50000000" || reserved != "0.00000000" || state != "settled" || finalAmount != "0.50000000" {
		t.Fatalf("repeated settlement spent=%s reserved=%s state=%s final=%s", spent, reserved, state, finalAmount)
	}
}

type capturedLogHandler struct {
	mu      sync.Mutex
	records []string
}

func (h *capturedLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *capturedLogHandler) Handle(_ context.Context, record slog.Record) error {
	var text strings.Builder
	text.WriteString(record.Message)
	record.Attrs(func(attr slog.Attr) bool {
		text.WriteString("|")
		text.WriteString(attr.Key)
		text.WriteString("=")
		text.WriteString(fmt.Sprint(attr.Value.Any()))
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, text.String())
	return nil
}
func (h *capturedLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *capturedLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *capturedLogHandler) containsAny(needles ...string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, record := range h.records {
		for _, needle := range needles {
			if strings.Contains(record, needle) {
				return true
			}
		}
	}
	return false
}

func TestBudgetConcurrentOperationsAvoidDeadlock(t *testing.T) {
	f := newBudgetIntegrationFixture(t)
	ctx := context.Background()
	keyID := f.insertKey(t)
	keyCtx := apiKeyContext{
		OrganizationID: f.organizationID, ProjectID: f.projectID,
		ApplicationID: f.applicationID, KeyID: keyID,
	}

	windowCount := 4
	windowIDs := make([]uuid.UUID, windowCount)
	scopes := []struct {
		scopeType string
		scopeID   uuid.UUID
	}{
		{scopeType: "organization", scopeID: f.organizationID},
		{scopeType: "project", scopeID: f.projectID},
		{scopeType: "application", scopeID: f.applicationID},
		{scopeType: "api_key", scopeID: keyID},
	}
	for i := range windowIDs {
		start := time.Now().Add(-3 * time.Hour)
		end := start.Add(6 * time.Hour)
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO budget_windows(organization_id, scope_type, scope_id, window_start, window_end,
				limit_amount, spent_amount, reserved_amount, currency)
			VALUES ($1,$2,$3,$4,$5,0.01000000,0,0,'USD')
			RETURNING id
		`, f.organizationID, scopes[i].scopeType, scopes[i].scopeID, start, end).Scan(&windowIDs[i]); err != nil {
			t.Fatalf("insert budget window %d: %v", i, err)
		}
	}
	t.Cleanup(func() {
		for _, id := range windowIDs {
			_, _ = f.pool.Exec(context.Background(), `DELETE FROM budget_windows WHERE id = $1`, id)
		}
	})

	// 在同几份窗口上放入悬挂预占,让后台对账与请求路径争夺同一批锁资源。
	staleIDs := make([]uuid.UUID, windowCount)
	for i, windowID := range windowIDs {
		staleIDs[i] = uuid.New()
		if _, err := f.pool.Exec(ctx, `
			INSERT INTO budget_reservations(budget_window_id, request_id, estimated_amount, state, created_at)
			VALUES ($1,$2,0.00000200,'reserved', now() - interval '2 hours')
		`, windowID, staleIDs[i]); err != nil {
			t.Fatalf("insert stale reservation: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `
			UPDATE budget_windows SET reserved_amount = reserved_amount + 0.00000200 WHERE id = $1
		`, windowID); err != nil {
			t.Fatalf("seed stale reserved amount: %v", err)
		}
	}

	logger := &capturedLogHandler{}
	deps := Deps{Logger: slog.New(logger), Pool: f.pool, BudgetFailOpen: false}
	groups := 8
	requestIDs := make([]uuid.UUID, groups)
	var wg sync.WaitGroup
	reconcileStop := make(chan struct{})
	reconcileErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-reconcileStop:
				return
			case <-ticker.C:
				if _, err := app.ReconcileStaleBudgetReservations(ctx, slog.New(slog.DiscardHandler), f.pool, time.Millisecond); err != nil {
					select {
					case reconcileErr <- err:
					default:
					}
					return
				}
			}
		}
	}()

	start := make(chan struct{})
	failures := make([]error, groups)
	for i := range groups {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			requestIDs[slot] = uuid.New()
			req := httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(ctx)
			recorder := httptest.NewRecorder()
			if !deps.reserveBudgets(recorder, req, keyCtx, requestIDs[slot], map[string]float64{"USD": 0.000001}) {
				failures[slot] = fmt.Errorf("reserve rejected with HTTP %d", recorder.Code)
				return
			}
			if slot%2 == 0 {
				deps.settleBudget(ctx, keyCtx, requestIDs[slot], 0.000001, "USD")
				return
			}
			deps.releaseBudget(ctx, requestIDs[slot])
		}(i)
	}
	close(start)
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(120 * time.Millisecond)
		close(reconcileStop)
	}()
	wg.Wait()
	close(reconcileErr)
	if err := <-reconcileErr; err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if _, err := app.ReconcileStaleBudgetReservations(ctx, slog.New(slog.DiscardHandler), f.pool, time.Millisecond); err != nil {
		t.Fatalf("final reconcile failed: %v", err)
	}
	for slot, err := range failures {
		if err != nil {
			t.Fatalf("operation %d failed: %v", slot, err)
		}
	}
	if logger.containsAny("40P01", "deadlock detected", "settle budget failed", "release budget failed") {
		t.Fatalf("budget operations reported lock/deadlock failures: %#v", logger.records)
	}

	// 全部窗口最终不保留预占;重复结算由 reservation 唯一约束兜底,不能二次扣费。
	// 四个窗口覆盖互不重复的预算层级，每个已结算请求会在每层窗口各记录一次费用。
	var reservedTotal string
	if err := f.pool.QueryRow(ctx, `
		SELECT COALESCE(sum(reserved_amount), 0)::text
		FROM budget_windows WHERE id = ANY($1)
	`, windowIDs).Scan(&reservedTotal); err != nil {
		t.Fatal(err)
	}
	if reservedTotal != "0.00000000" {
		t.Fatalf("final reserved total = %s, want zero", reservedTotal)
	}
	var spentBefore string
	if err := f.pool.QueryRow(ctx, `
		SELECT COALESCE(sum(spent_amount), 0)::text
		FROM budget_windows WHERE id = ANY($1)
	`, windowIDs).Scan(&spentBefore); err != nil {
		t.Fatal(err)
	}
	for slot := 0; slot < groups; slot += 2 {
		deps.settleBudget(ctx, keyCtx, requestIDs[slot], 0.000001, "USD")
	}
	var spentAfter string
	if err := f.pool.QueryRow(ctx, `
		SELECT COALESCE(sum(spent_amount), 0)::text
		FROM budget_windows WHERE id = ANY($1)
	`, windowIDs).Scan(&spentAfter); err != nil {
		t.Fatal(err)
	}
	if spentBefore != spentAfter {
		t.Fatalf("repeated settlement changed spent from %s to %s", spentBefore, spentAfter)
	}
	var spentValue float64
	if _, err := fmt.Sscanf(spentAfter, "%f", &spentValue); err != nil {
		t.Fatal(err)
	}
	if spentValue < 0 || spentValue > float64(groups/2*windowCount)*0.000001 {
		t.Fatalf("final spent = %s, outside one-charge-per-settled-window bound", spentAfter)
	}
}
