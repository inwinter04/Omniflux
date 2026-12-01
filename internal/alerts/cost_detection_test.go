package alerts

import (
	"context"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// costUsageFixture 保存异常检测用量所需的最小外键上下文。
type costUsageFixture struct {
	projectID      uuid.UUID
	modelServiceID uuid.UUID
	apiKeyID       uuid.UUID
	appID          uuid.UUID
}

func createCostUsageFixture(t *testing.T, env *alertTestEnv, label string) costUsageFixture {
	t.Helper()
	ctx := context.Background()
	var departmentID uuid.UUID
	if err := env.pool.QueryRow(ctx, `SELECT id FROM departments WHERE organization_id=$1 LIMIT 1`, env.orgID).Scan(&departmentID); err != nil {
		t.Fatalf("read department: %v", err)
	}
	fixture := costUsageFixture{
		projectID:      uuid.New(),
		modelServiceID: uuid.New(),
		apiKeyID:       uuid.New(),
	}
	if err := env.pool.QueryRow(ctx, `SELECT id FROM applications WHERE organization_id=$1 LIMIT 1`, env.orgID).Scan(&fixture.appID); err != nil {
		t.Fatalf("read application: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO projects(id, organization_id, department_id, name)
		VALUES ($1,$2,$3,$4)
	`, fixture.projectID, env.orgID, departmentID, label+" project"); err != nil {
		t.Fatalf("insert cost project: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO model_services(id, organization_id, name)
		VALUES ($1,$2,$3)
	`, fixture.modelServiceID, env.orgID, label+" service"); err != nil {
		t.Fatalf("insert cost model service: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO api_keys(id, organization_id, project_id, application_id, created_by,
		                       name, key_prefix, secret_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
	`, fixture.apiKeyID, env.orgID, fixture.projectID, fixture.appID, env.userID,
		label+" key", "cost"+strings.ReplaceAll(uuid.NewString(), "-", "")[:16],
		"hash-"+uuid.NewString()); err != nil {
		t.Fatalf("insert cost api key: %v", err)
	}
	return fixture
}

func insertCostUsage(t *testing.T, env *alertTestEnv, fixture costUsageFixture,
	createdAt time.Time, cost string, currency string) {
	t.Helper()
	_, err := env.pool.Exec(context.Background(), `
		INSERT INTO usage_records(
			id, request_id, organization_id, project_id, application_id, api_key_id,
			model_service_id, state, cost, cost_currency, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,'success',$8,$9,$10)
	`, uuid.New(), uuid.New(), env.orgID, fixture.projectID, fixture.appID, fixture.apiKeyID,
		fixture.modelServiceID, cost, currency, createdAt)
	if err != nil {
		t.Fatalf("insert cost usage: %v", err)
	}
}

func insertForecastWindow(t *testing.T, env *alertTestEnv, start, end time.Time,
	spent, reserved, limit string) uuid.UUID {
	t.Helper()
	windowID := uuid.New()
	_, err := env.pool.Exec(context.Background(), `
		INSERT INTO budget_windows(
			id, organization_id, scope_type, scope_id, window_start, window_end,
			spent_amount, reserved_amount, limit_amount, currency
		) VALUES ($1,$2,'organization',$3,$4,$5,$6,$7,$8,'USD')
	`, windowID, env.orgID, env.orgID, start, end, spent, reserved, limit)
	if err != nil {
		t.Fatalf("insert forecast window: %v", err)
	}
	return windowID
}

func TestBudgetForecastDetectionTriggersNonTriggersAndDedupes(t *testing.T) {
	env := newAlertTestEnv(t)
	createWebhookChannel(t, env, "https://alerts.example.com/hook", false)
	now := time.Now()

	// elapsed=20%, used=2.4, projected=12 >= limit*100%。
	insertForecastWindow(t, env, now.Add(-30*time.Minute), now.Add(90*time.Minute),
		"2.00000000", "2.00000000", "10.00000000")
	// elapsed 不足 10%;即使外推值很大也不能告警。
	insertForecastWindow(t, env, now.Add(-5*time.Minute), now.Add(175*time.Minute),
		"10.00000000", "0.00000000", "10.00000000")
	// elapsed 足够,但 projected=5 < limit*100%。
	insertForecastWindow(t, env, now.Add(-20*time.Minute), now.Add(80*time.Minute),
		"1.00000000", "0.00000000", "10.00000000")

	if err := env.service.runCostAlertDetection(context.Background()); err != nil {
		t.Fatalf("forecast detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='budget.forecast_exceeded'"); count != 1 {
		t.Fatalf("forecast outbox count=%d, want 1", count)
	}
	var metadataText string
	if err := env.pool.QueryRow(context.Background(), `
		SELECT metadata::text FROM alert_outbox WHERE event_type='budget.forecast_exceeded'
	`).Scan(&metadataText); err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(metadataText), &metadata); err != nil {
		t.Fatal(err)
	}
	projected, ok := budgetAmountRat(metadata["projected"].(string))
	if metadata["scope_type"] != "organization" || metadata["scope_name"] != "Omniflux" ||
		metadata["limit"] != "10.00000000" || metadata["spent"] != "4.00000000" ||
		!ok || projected.Cmp(new(big.Rat).SetInt64(10)) < 0 || metadata["currency"] != "USD" {
		t.Fatalf("forecast metadata=%v projected_ok=%v", metadata, ok)
	}
	if _, ok := metadata["window_end"]; !ok {
		t.Fatal("forecast metadata missing window_end")
	}
	// 同一窗口同一 UTC 日期重复探测依赖 outbox 唯一键只保留一条。
	if err := env.service.runCostAlertDetection(context.Background()); err != nil {
		t.Fatalf("repeat forecast detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='budget.forecast_exceeded'"); count != 1 {
		t.Fatalf("repeat forecast count=%d, want 1", count)
	}

	// 新开关关闭时,即使后续窗口满足公式也不入队。
	rules, err := env.service.GetRules(context.Background(), env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.BudgetForecastEnabled = false
	if _, err := env.service.UpdateRules(context.Background(), env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}
	insertForecastWindow(t, env, time.Now().Add(-30*time.Minute), time.Now().Add(90*time.Minute),
		"3.00000000", "0.00000000", "10.00000000")
	if err := env.service.runCostAlertDetection(context.Background()); err != nil {
		t.Fatalf("disabled forecast detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='budget.forecast_exceeded'"); count != 1 {
		t.Fatalf("disabled forecast count=%d, want 1", count)
	}
}

func TestCostAnomalyDetectionTriggersAndDedupes(t *testing.T) {
	env := newAlertTestEnv(t)
	createWebhookChannel(t, env, "https://alerts.example.com/anomaly", false)
	fixture := createCostUsageFixture(t, env, "anomaly")
	ctx := context.Background()
	todayStart := time.Now().UTC().Truncate(24 * time.Hour)
	for daysAgo := 1; daysAgo <= 3; daysAgo++ {
		insertCostUsage(t, env, fixture, todayStart.AddDate(0, 0, -daysAgo).Add(time.Hour), "1.00000000", "USD")
	}
	insertCostUsage(t, env, fixture, todayStart.Add(time.Hour), "3.00000000", "USD")

	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.CostAnomalyEnabled = true
	rules.CostAnomalyMultiplier = 2
	rules.CostAnomalyMinAmount = 1
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatalf("enable anomaly: %v", err)
	}
	if err := env.service.runCostAlertDetection(ctx); err != nil {
		t.Fatalf("anomaly detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='cost.anomaly_detected'"); count != 1 {
		t.Fatalf("anomaly outbox count=%d, want 1", count)
	}
	var metadataText string
	if err := env.pool.QueryRow(ctx, `
		SELECT metadata::text FROM alert_outbox WHERE event_type='cost.anomaly_detected'
	`).Scan(&metadataText); err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(metadataText), &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["currency"] != "USD" || metadata["today_cost"] != "3.00000000" ||
		metadata["baseline_avg"] != "1.00000000" || metadata["multiplier"] != float64(2) {
		t.Fatalf("anomaly metadata=%v", metadata)
	}
	projects, ok := metadata["top_projects"].([]any)
	if !ok || len(projects) != 1 || projects[0].(map[string]any)["name"] != "anomaly project" {
		t.Fatalf("anomaly top projects=%v", metadata["top_projects"])
	}
	services, ok := metadata["top_model_services"].([]any)
	if !ok || len(services) != 1 || services[0].(map[string]any)["name"] != "anomaly service" {
		t.Fatalf("anomaly top services=%v", metadata["top_model_services"])
	}

	// 投递时 JSONB 先解码成 []any,再过白名单;回归断言保证榜单字段不会在这里丢失。
	decodedMetadata := map[string]any{}
	if err := json.Unmarshal([]byte(metadataText), &decodedMetadata); err != nil {
		t.Fatal(err)
	}
	deliveryMetadata := metadataWhitelist("cost.anomaly_detected", decodedMetadata)
	deliveryProjects, ok := deliveryMetadata["top_projects"].([]map[string]any)
	if !ok || len(deliveryProjects) != 1 || deliveryProjects[0]["id"] != fixture.projectID.String() ||
		deliveryProjects[0]["name"] != "anomaly project" {
		t.Fatalf("decoded delivery projects=%v", deliveryMetadata["top_projects"])
	}
	deliveryServices, ok := deliveryMetadata["top_model_services"].([]map[string]any)
	if !ok || len(deliveryServices) != 1 || deliveryServices[0]["id"] != fixture.modelServiceID.String() ||
		deliveryServices[0]["name"] != "anomaly service" {
		t.Fatalf("decoded delivery services=%v", deliveryMetadata["top_model_services"])
	}
	if err := env.service.runCostAlertDetection(ctx); err != nil {
		t.Fatalf("repeat anomaly detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='cost.anomaly_detected'"); count != 1 {
		t.Fatalf("repeat anomaly count=%d, want 1", count)
	}

	// 新开关关闭时检测查询直接跳过,Enqueue 的 eventEnabled 也会兜住同一口径。
	rules, err = env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	rules.CostAnomalyEnabled = false
	if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
		t.Fatal(err)
	}
	if err := env.service.runCostAlertDetection(ctx); err != nil {
		t.Fatalf("disabled anomaly detection: %v", err)
	}
	if count := outboxCount(t, env, "event_type='cost.anomaly_detected'"); count != 1 {
		t.Fatalf("disabled anomaly count=%d, want 1", count)
	}
}

func TestCostAnomalyDetectionSkipsBelowThresholds(t *testing.T) {
	cases := []struct {
		name         string
		baselineDays int
		minAmount    float64
		multiplier   float64
	}{
		{name: "insufficient positive baseline days", baselineDays: 2, minAmount: 1, multiplier: 2},
		{name: "below minimum amount", baselineDays: 3, minAmount: 4, multiplier: 2},
		{name: "below multiplier", baselineDays: 3, minAmount: 1, multiplier: 4},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			env := newAlertTestEnv(t)
			createWebhookChannel(t, env, "https://alerts.example.com/no-anomaly", false)
			fixture := createCostUsageFixture(t, env, "skip")
			ctx := context.Background()
			todayStart := time.Now().UTC().Truncate(24 * time.Hour)
			for daysAgo := 1; daysAgo <= test.baselineDays; daysAgo++ {
				insertCostUsage(t, env, fixture, todayStart.AddDate(0, 0, -daysAgo).Add(time.Hour), "1.00000000", "USD")
			}
			insertCostUsage(t, env, fixture, todayStart.Add(time.Hour), "3.00000000", "USD")
			rules, err := env.service.GetRules(ctx, env.orgID)
			if err != nil {
				t.Fatal(err)
			}
			rules.CostAnomalyEnabled = true
			rules.CostAnomalyMultiplier = test.multiplier
			rules.CostAnomalyMinAmount = test.minAmount
			if _, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID); err != nil {
				t.Fatal(err)
			}
			if err := env.service.runCostAlertDetection(ctx); err != nil {
				t.Fatalf("anomaly detection: %v", err)
			}
			if count := outboxCount(t, env, "event_type='cost.anomaly_detected'"); count != 0 {
				t.Fatalf("anomaly count=%d, want 0", count)
			}
		})
	}
}

func TestCostAlertRulesDefaultsAndValidation(t *testing.T) {
	env := newAlertTestEnv(t)
	ctx := context.Background()
	rules, err := env.service.GetRules(ctx, env.orgID)
	if err != nil {
		t.Fatal(err)
	}
	if rules.CostAnomalyEnabled || rules.CostAnomalyMultiplier != 3 ||
		rules.CostAnomalyMinAmount != 1 || !rules.BudgetForecastEnabled ||
		rules.BudgetForecastPercent != 100 {
		t.Fatalf("cost rule defaults=%+v", rules)
	}
	for _, test := range []struct {
		name   string
		mutate func(*Rules)
	}{
		{name: "multiplier too low", mutate: func(r *Rules) { r.CostAnomalyMultiplier = 1.09 }},
		{name: "multiplier too high", mutate: func(r *Rules) { r.CostAnomalyMultiplier = 100.01 }},
		{name: "minimum amount negative", mutate: func(r *Rules) { r.CostAnomalyMinAmount = -0.01 }},
		{name: "forecast percent too low", mutate: func(r *Rules) { r.BudgetForecastPercent = 49 }},
		{name: "forecast percent too high", mutate: func(r *Rules) { r.BudgetForecastPercent = 201 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := rules
			invalid.CostAnomalyEnabled = true
			test.mutate(&invalid)
			if _, err := env.service.UpdateRules(ctx, env.orgID, invalid, env.userID); err == nil {
				t.Fatalf("%s expected validation error", test.name)
			}
		})
	}
	rules.CostAnomalyEnabled = true
	rules.CostAnomalyMultiplier = 1.1
	rules.CostAnomalyMinAmount = 0
	rules.BudgetForecastPercent = 50
	saved, err := env.service.UpdateRules(ctx, env.orgID, rules, env.userID)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.CostAnomalyEnabled || saved.CostAnomalyMultiplier != 1.1 ||
		saved.CostAnomalyMinAmount != 0 || saved.BudgetForecastPercent != 50 {
		t.Fatalf("saved cost rules=%+v", saved)
	}
}
