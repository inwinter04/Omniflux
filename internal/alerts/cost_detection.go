package alerts

import (
	"context"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/inwinter04/omniflux/internal/infra"
)

// costDetectionInterval 是成本检测后台循环周期;单轮内跨副本互斥。
const costDetectionInterval = 10 * time.Minute

// forecastWindow 是一条仍在有效期内的预算窗口;金额保留数据库原文以保证精度。
type forecastWindow struct {
	OrganizationID uuid.UUID
	ID             uuid.UUID
	ScopeType      string
	ScopeName      string
	LimitAmount    string
	SpentAmount    string
	ReservedAmount string
	Currency       string
	WindowStart    time.Time
	WindowEnd      time.Time
	Percent        int
}

// budgetAmountRat 解析 numeric(20,8) 数据库原文;解析失败交由调用方暴露真实错误。
func budgetAmountRat(raw string) (*big.Rat, bool) {
	return new(big.Rat).SetString(raw)
}

// multiplierRat 把规则里的 float64 先还原成十进制文本,再转成精确比较用分数。
func multiplierRat(value float64) (*big.Rat, bool) {
	return new(big.Rat).SetString(strconv.FormatFloat(value, 'f', -1, 64))
}

// runCostAlertDetection 执行一轮预计超支与成本异常检测;由后台调用方负责 advisory lease。
func (s *Service) runCostAlertDetection(ctx context.Context) error {
	if err := s.detectBudgetForecasts(ctx); err != nil {
		return fmt.Errorf("detect budget forecasts: %w", err)
	}
	if err := s.detectCostAnomalies(ctx); err != nil {
		return fmt.Errorf("detect cost anomalies: %w", err)
	}
	return nil
}

// StartCostDetection 启动成本检测循环;启动时先跑一轮,之后每 10 分钟执行一次。
func (s *Service) StartCostDetection(ctx context.Context) {
	s.runCostDetectionRound(ctx)
	go func() {
		ticker := time.NewTicker(costDetectionInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runCostDetectionRound(ctx)
			}
		}
	}()
}

// runCostDetectionRound 把整轮检测放进全局 advisory lease,失败只记录 warn 并等下一轮。
func (s *Service) runCostDetectionRound(ctx context.Context) {
	acquired, err := infra.TryWithAdvisoryLock(ctx, s.pool, "alerts:cost-detection", func(leaseCtx context.Context) error {
		return s.runCostAlertDetection(leaseCtx)
	})
	if err != nil {
		s.logger.Warn("cost detection round failed", "error", err)
		return
	}
	if !acquired {
		s.logger.Debug("cost detection round skipped; another replica owns lease")
	}
}

// detectBudgetForecasts 用预算 enforcement 的 spent + reserved 口径做线性外推。
func (s *Service) detectBudgetForecasts(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		WITH checked_at AS (SELECT now() AS value)
		SELECT w.organization_id, w.id, w.scope_type,
		       COALESCE(CASE w.scope_type
		           WHEN 'organization' THEN (SELECT name FROM organizations WHERE id = w.scope_id)
		           WHEN 'project' THEN (SELECT name FROM projects WHERE id = w.scope_id)
		           WHEN 'application' THEN (SELECT name FROM applications WHERE id = w.scope_id)
		           WHEN 'api_key' THEN (SELECT name FROM api_keys WHERE id = w.scope_id)
		       END, ''),
		       w.limit_amount::text, w.spent_amount::text, w.reserved_amount::text,
		       w.currency, w.window_start, w.window_end,
		       COALESCE(ar.budget_forecast_percent, 100)
		FROM budget_windows w
		LEFT JOIN alert_rules ar ON ar.organization_id = w.organization_id
		CROSS JOIN checked_at
		WHERE COALESCE(ar.budget_forecast_enabled, true)
		  AND checked_at.value >= w.window_start AND checked_at.value < w.window_end
		ORDER BY w.id ASC
	`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var win forecastWindow
		if err := rows.Scan(&win.OrganizationID, &win.ID, &win.ScopeType, &win.ScopeName,
			&win.LimitAmount, &win.SpentAmount, &win.ReservedAmount, &win.Currency,
			&win.WindowStart, &win.WindowEnd, &win.Percent); err != nil {
			return err
		}
		shouldNotify, metadata, err := forecastWindowMetadata(win)
		if err != nil {
			s.logger.Warn("invalid budget data for forecast alert", "window_id", win.ID, "error", err)
			continue
		}
		if !shouldNotify {
			continue
		}
		event := Event{
			OrganizationID: win.OrganizationID,
			EventType:      "budget.forecast_exceeded",
			Severity:       "warning",
			DedupeKey:      fmt.Sprintf("budget.forecast:%s:%s", win.ID, time.Now().UTC().Format("2006-01-02")),
			Title:          fmt.Sprintf("Budget forecast exceeded: %s", win.ScopeType),
			Summary: fmt.Sprintf("The %s budget is projected to reach %s %s before %s.",
				win.ScopeType, metadata["projected"], win.Currency, win.WindowEnd.Format(time.RFC3339)),
			Metadata: metadata,
		}
		if err := s.enqueueCostAlert(ctx, event); err != nil {
			return err
		}
	}
	return rows.Err()
}

// forecastWindowMetadata 判定 elapsed >= 10% 后 projected 是否达到预算百分比阈值。
func forecastWindowMetadata(win forecastWindow) (bool, map[string]any, error) {
	used, usedOK := budgetAmountRat(win.SpentAmount)
	reserved, reservedOK := budgetAmountRat(win.ReservedAmount)
	limit, limitOK := budgetAmountRat(win.LimitAmount)
	if !usedOK || !reservedOK || !limitOK {
		return false, nil, fmt.Errorf("invalid budget amount for window %s", win.ID)
	}
	used.Add(used, reserved)
	// 当前时间已在查询里过滤到窗口内;读取行后仅做同一时间点的边界复核。
	now := time.Now()
	if now.Before(win.WindowStart) || !now.Before(win.WindowEnd) {
		return false, nil, nil
	}
	elapsed := now.Sub(win.WindowStart)
	windowDuration := win.WindowEnd.Sub(win.WindowStart)
	if windowDuration <= 0 || used.Sign() <= 0 {
		return false, nil, nil
	}
	elapsedRatio := new(big.Rat).SetFrac64(int64(elapsed), int64(windowDuration))
	if elapsedRatio.Cmp(new(big.Rat).SetFrac64(1, 10)) < 0 {
		return false, nil, nil
	}
	projected := new(big.Rat).Quo(used, elapsedRatio)
	threshold := new(big.Rat).Mul(limit, new(big.Rat).SetFrac64(int64(win.Percent), 100))
	if projected.Cmp(threshold) < 0 {
		return false, nil, nil
	}
	return true, map[string]any{
		"scope_type": win.ScopeType,
		"scope_name": win.ScopeName,
		"limit":      win.LimitAmount,
		"spent":      used.FloatString(8),
		"projected":  projected.FloatString(8),
		"percent":    win.Percent,
		"currency":   win.Currency,
		"window_end": win.WindowEnd.UTC().Format(time.RFC3339),
	}, nil
}

// detectCostAnomalies 按组织与币种分别比较今日成本和前 7 个完整 UTC 日均值。
func (s *Service) detectCostAnomalies(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT organization_id, cost_anomaly_multiplier::float8, cost_anomaly_min_amount::float8
		FROM alert_rules
		WHERE cost_anomaly_enabled
		ORDER BY organization_id ASC
	`)
	if err != nil {
		return err
	}
	rules := []costAnomalyRule{}
	for rows.Next() {
		var rule costAnomalyRule
		if err := rows.Scan(&rule.orgID, &rule.multiplier, &rule.minAmount); err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	todayStart := time.Now().UTC().Truncate(24 * time.Hour)
	todayEnd := todayStart.AddDate(0, 0, 1)
	for _, rule := range rules {
		currencies, err := s.orgCostCurrencies(ctx, rule.orgID, todayStart, todayEnd)
		if err != nil {
			return err
		}
		for _, currency := range currencies {
			if err := s.detectCurrencyCostAnomaly(ctx, rule, currency, todayStart, todayEnd); err != nil {
				return err
			}
		}
	}
	return nil
}

// orgCostCurrencies 只读取当天有成功用量的币种;没有用量的币种不可能触发异常。
func (s *Service) orgCostCurrencies(ctx context.Context, orgID uuid.UUID,
	todayStart, todayEnd time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT cost_currency
		FROM usage_records
		WHERE organization_id = $1 AND state = 'success'
		  AND created_at >= $2 AND created_at < $3
		ORDER BY cost_currency ASC
	`, orgID, todayStart, todayEnd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	currencies := []string{}
	for rows.Next() {
		var currency string
		if err := rows.Scan(&currency); err != nil {
			return nil, err
		}
		currencies = append(currencies, currency)
	}
	return currencies, rows.Err()
}

// detectCurrencyCostAnomaly 计算基线、榜单并在条件同时满足时通过 Enqueue 去重入队。
func (s *Service) detectCurrencyCostAnomaly(ctx context.Context,
	rule costAnomalyRule, currency string, todayStart, todayEnd time.Time) error {
	var baselineSumText, todayCostText string
	var positiveDays int
	err := s.pool.QueryRow(ctx, `
		WITH daily AS (
		    SELECT date_trunc('day', created_at AT TIME ZONE 'UTC') AS day,
		           sum(cost) AS cost
		    FROM usage_records
		    WHERE organization_id = $1 AND cost_currency = $2 AND state = 'success'
		      AND created_at >= $3 AND created_at < $4
		    GROUP BY day
		)
		SELECT COALESCE(sum(cost) FILTER (WHERE cost > 0), 0)::text,
		       count(*) FILTER (WHERE cost > 0)::int,
		       (
		           SELECT COALESCE(sum(cost), 0)::text
		           FROM usage_records
		           WHERE organization_id = $1 AND cost_currency = $2 AND state = 'success'
		             AND created_at >= $4 AND created_at < $5
		       )
		FROM daily
	`, rule.orgID, currency, todayStart.AddDate(0, 0, -7), todayStart, todayEnd).Scan(
		&baselineSumText, &positiveDays, &todayCostText,
	)
	if err != nil {
		return err
	}
	baselineSum, ok := budgetAmountRat(baselineSumText)
	todayCost, todayOK := budgetAmountRat(todayCostText)
	minAmount, minOK := multiplierRat(rule.minAmount)
	multiplier, multiplierOK := multiplierRat(rule.multiplier)
	if !ok || !todayOK || !minOK || !multiplierOK {
		return fmt.Errorf("invalid cost anomaly data for organization %s currency %s", rule.orgID, currency)
	}
	// 基线只统计成本大于零的完整 UTC 日;有效日不足时按规格不告警。
	if positiveDays < 3 {
		return nil
	}
	baselineAvg := new(big.Rat).Quo(baselineSum, new(big.Rat).SetInt64(int64(positiveDays)))
	baselineThreshold := new(big.Rat).Mul(baselineAvg, multiplier)
	if todayCost.Cmp(minAmount) < 0 || todayCost.Cmp(baselineThreshold) < 0 {
		return nil
	}

	topProjects, err := s.costTopItems(ctx, rule.orgID, currency, todayStart, todayEnd, "project")
	if err != nil {
		return err
	}
	topModelServices, err := s.costTopItems(ctx, rule.orgID, currency, todayStart, todayEnd, "model_service")
	if err != nil {
		return err
	}
	event := Event{
		OrganizationID: rule.orgID,
		EventType:      "cost.anomaly_detected",
		Severity:       "warning",
		DedupeKey: fmt.Sprintf("cost.anomaly:%s:%s:%s", rule.orgID, currency,
			todayStart.Format("2006-01-02")),
		Title:   fmt.Sprintf("Cost anomaly detected: %s", currency),
		Summary: fmt.Sprintf("Today's %s cost is %s, at least %.1f times the 7-day positive-day average.", currency, todayCostText, rule.multiplier),
		Metadata: map[string]any{
			"currency":           currency,
			"today_cost":         todayCostText,
			"baseline_avg":       baselineAvg.FloatString(8),
			"multiplier":         rule.multiplier,
			"top_projects":       topProjects,
			"top_model_services": topModelServices,
		},
	}
	return s.enqueueCostAlert(ctx, event)
}

// costTopItems 返回当天成本最高的前三个项目或模型服务;榜单只带 id 和名称。
func (s *Service) costTopItems(ctx context.Context, orgID uuid.UUID, currency string,
	todayStart, todayEnd time.Time, kind string) ([]map[string]any, error) {
	joinTable := "projects"
	joinID := "u.project_id"
	if kind == "model_service" {
		joinTable = "model_services"
		joinID = "u.model_service_id"
	}
	query := fmt.Sprintf(`
		SELECT %s::text, target.name
		FROM usage_records u
		JOIN %s target ON target.id = %s
		WHERE u.organization_id = $1 AND u.cost_currency = $2 AND u.state = 'success'
		  AND u.created_at >= $3 AND u.created_at < $4
		GROUP BY %s, target.name
		ORDER BY sum(u.cost) DESC, target.name ASC
		LIMIT 3
	`, joinID, joinTable, joinID, joinID)
	rows, err := s.pool.Query(ctx, query, orgID, currency, todayStart, todayEnd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"id": id, "name": name})
	}
	return items, rows.Err()
}

// costAnomalyRule 是成本异常检测读取的组织规则参数。
type costAnomalyRule struct {
	orgID      uuid.UUID
	multiplier float64
	minAmount  float64
}

// enqueueCostAlert 复用同一个告警服务实例,让 eventEnabled、渠道选择和 outbox 唯一键保持同一入口。
func (s *Service) enqueueCostAlert(ctx context.Context, event Event) error {
	if err := s.Enqueue(ctx, event); err != nil {
		return fmt.Errorf("enqueue %s: %w", event.EventType, err)
	}
	return nil
}
