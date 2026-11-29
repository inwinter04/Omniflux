package dataplane

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/alerts"

	"github.com/jackc/pgx/v5"
)

// budgetScopeRow 是当前请求命中的预算窗口。
type budgetScopeRow struct {
	ID                   uuid.UUID
	ScopeType            string
	ScopeID              uuid.UUID
	LimitAmount          string
	SpentAmount          string
	ReservedAmount       string
	Currency             string
	WindowEnd            time.Time
	SoftThresholdPercent *int
	SoftAction           string
}

// loadActiveBudgets 查当前请求命中的活跃预算窗口(组织/项目/应用/Key 四类)。
func (d Deps) loadActiveBudgets(ctx context.Context, keyCtx apiKeyContext) ([]budgetScopeRow, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT id, scope_type, scope_id, limit_amount::text, spent_amount::text,
		       reserved_amount::text, currency, window_end,
		       soft_threshold_percent, soft_action
		FROM budget_windows
		WHERE organization_id = $1
		  AND now() >= window_start AND now() < window_end
		  AND (
		    scope_type = 'organization'
		    OR (scope_type = 'project' AND scope_id = $2)
		    OR (scope_type = 'application' AND scope_id = $3)
		    OR (scope_type = 'api_key' AND scope_id = $4)
		  )
	`, keyCtx.OrganizationID, keyCtx.ProjectID, keyCtx.ApplicationID, keyCtx.KeyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := []budgetScopeRow{}
	for rows.Next() {
		var w budgetScopeRow
		if err := rows.Scan(&w.ID, &w.ScopeType, &w.ScopeID, &w.LimitAmount, &w.SpentAmount,
			&w.ReservedAmount, &w.Currency, &w.WindowEnd,
			&w.SoftThresholdPercent, &w.SoftAction); err != nil {
			return nil, err
		}
		windows = append(windows, w)
	}
	return windows, rows.Err()
}

// estimateChainBudgetCostByCurrency 按同币种候选中最贵单价预估前置预扣金额。
// estOut=0 表示不计输出费用;Embeddings 仍按输入 token 预扣。
func estimateChainBudgetCostByCurrency(chain routeChain, estInputTokens, estOutputTokens int) map[string]float64 {
	estIn := max(estInputTokens, 1)
	estOut := max(estOutputTokens, 0)
	estimated := map[string]float64{}
	if len(chain) == 0 {
		return estimated
	}

	for _, cand := range chain {
		candidateOut := estOut
		// 未显式传入时调用方给 2048;显式超大值按候选上下文窗口封顶,避免误锁整份预算。
		if candidateOut > 2048 {
			cap := 32768
			if cand.ContextWindow != nil && *cand.ContextWindow > 0 && *cand.ContextWindow < cap {
				cap = *cand.ContextWindow
			}
			candidateOut = min(candidateOut, cap)
		}
		currency := currencyOf(cand)
		cost := cand.costForUsage(usageSnapshot{InputTokens: int64(estIn), OutputTokens: int64(candidateOut)})
		if current, ok := estimated[currency]; !ok || cost > current {
			estimated[currency] = cost
		}
	}
	for currency, cost := range estimated {
		estimated[currency] = roundBudgetCost(cost)
	}
	return estimated
}

func roundBudgetCost(value float64) float64 {
	return math.Round(value*100_000_000) / 100_000_000
}

// parseEstimatedDecimal 将 float64 预估金额规范为与 numeric(20,8) 一致的精确小数，避免 float64 二进制误差触发边界误拒。
func parseEstimatedDecimal(estimated float64) (*big.Rat, string, bool) {
	if math.IsNaN(estimated) || math.IsInf(estimated, 0) || estimated <= 0 {
		return nil, "", false
	}
	text := strconv.FormatFloat(roundBudgetCost(estimated), 'f', 8, 64)
	rat, ok := parseBudgetDecimal(text)
	if !ok || rat.Sign() <= 0 {
		return nil, "", false
	}
	return rat, text, true
}

// parseBudgetDecimal 把 numeric::text 转成精确小数;数据库约束保证来源合法。
func parseBudgetDecimal(raw string) (*big.Rat, bool) {
	value, ok := new(big.Rat).SetString(raw)
	return value, ok
}

// decimalRat 汇总两个金额;任一来源非法时返回 false,交由 fail-closed 处理。
func decimalRat(values ...string) (*big.Rat, bool) {
	total := new(big.Rat)
	for _, raw := range values {
		value, ok := parseBudgetDecimal(raw)
		if !ok {
			return nil, false
		}
		total.Add(total, value)
	}
	return total, true
}

func decimalText(value *big.Rat) string {
	// numeric(20,8) 的展示口径与数据库精度一致。
	return value.FloatString(8)
}

// writeBudgetUnavailable 将数据库预算故障默认暴露为 503,避免绕过限额。
func (d Deps) writeBudgetUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	d.Logger.Error("budget check failed", "error", err)
	writeProtocolError(w, r, http.StatusServiceUnavailable, "budget_unavailable",
		"Budget service is temporarily unavailable.",
		apiErrorOptions{Reason: "budget_check_failed"})
}

// budgetCheckOutcome 标记窗口超限类型:0 未超限,1 已用+预占触及上限,2 加上预估后超限。
type budgetCheckOutcome int

const (
	budgetNotExceeded budgetCheckOutcome = iota
	budgetUsedExceeded
	budgetEstimateExceeded
)

// checkBudgetWindow 用 math/big.Rat 精确比较 spent + reserved (+ estimated) 与 limit。
func checkBudgetWindow(win budgetScopeRow, estimated float64) (budgetCheckOutcome, bool, string, error) {
	used, usedOK := decimalRat(win.SpentAmount, win.ReservedAmount)
	limit, limitOK := parseBudgetDecimal(win.LimitAmount)
	if !usedOK || !limitOK {
		return budgetNotExceeded, false, "", fmt.Errorf("invalid budget amount for window %s", win.ID)
	}
	remaining := decimalText(new(big.Rat).Sub(limit, used))
	if used.Cmp(limit) >= 0 {
		return budgetUsedExceeded, false, remaining, nil
	}
	estRat, _, ok := parseEstimatedDecimal(estimated)
	if !ok {
		return budgetNotExceeded, false, remaining, nil
	}
	next := new(big.Rat).Add(used, estRat)
	if next.Cmp(limit) > 0 {
		return budgetEstimateExceeded, true, remaining, nil
	}
	return budgetNotExceeded, false, remaining, nil
}

// softThresholdReached 按 hard limit 相同口径比较 spent + reserved 与 limit * threshold_percent。
func softThresholdReached(win budgetScopeRow) bool {
	if win.SoftThresholdPercent == nil {
		return false
	}
	used, usedOK := decimalRat(win.SpentAmount, win.ReservedAmount)
	limit, limitOK := parseBudgetDecimal(win.LimitAmount)
	if !usedOK || !limitOK || limit.Sign() <= 0 {
		return false
	}
	threshold := new(big.Rat).Mul(limit, new(big.Rat).SetFrac64(int64(*win.SoftThresholdPercent), 100))
	return used.Cmp(threshold) >= 0
}

// softBudgetDowngrade 只在路由选择前读取水位,不预占、不加锁,用于让本次请求直接按低成本优选。
func (d Deps) softBudgetDowngrade(ctx context.Context, keyCtx apiKeyContext) bool {
	windows, err := d.loadActiveBudgets(ctx, keyCtx)
	if err != nil {
		return false
	}
	for _, win := range windows {
		if win.SoftAction == "downgrade_cost" && softThresholdReached(win) {
			return true
		}
	}
	return false
}

// enqueueBudgetAlert 在响应链外入队预算事件;预算失败只记日志,不影响已确定的请求结果。
func (d Deps) enqueueBudgetAlert(parent context.Context, event alerts.Event) {
	if d.Alerts == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	go func() {
		defer cancel()
		if err := d.Alerts.Enqueue(ctx, event); err != nil {
			d.Logger.Warn("enqueue budget alert failed", "event_type", event.EventType, "error", err)
		}
	}()
}

func budgetEventMetadata(win budgetScopeRow) map[string]any {
	metadata := map[string]any{
		"scope_type": win.ScopeType, "limit": win.LimitAmount,
		"spent": win.SpentAmount, "reserved": win.ReservedAmount,
		"currency": win.Currency,
	}
	if win.SoftThresholdPercent != nil {
		metadata["threshold_percent"] = *win.SoftThresholdPercent
		metadata["soft_action"] = win.SoftAction
	}
	return metadata
}

func budgetEventTitle(eventType string, win budgetScopeRow) string {
	if eventType == "budget.soft_threshold" {
		return fmt.Sprintf("Budget soft threshold reached: %s", win.ScopeType)
	}
	return fmt.Sprintf("Budget exceeded: %s", win.ScopeType)
}

func budgetEventSummary(eventType string, win budgetScopeRow) string {
	if eventType == "budget.soft_threshold" {
		return fmt.Sprintf("%s budget reached %d%% of %s %s (spent %s, reserved %s).",
			win.ScopeType, *win.SoftThresholdPercent, win.LimitAmount, win.Currency,
			win.SpentAmount, win.ReservedAmount)
	}
	return fmt.Sprintf("%s budget exceeded its %s %s limit (spent %s, reserved %s).",
		win.ScopeType, win.LimitAmount, win.Currency, win.SpentAmount, win.ReservedAmount)
}

func budgetAlertEvent(eventType string, orgID uuid.UUID, win budgetScopeRow) alerts.Event {
	severity := "warning"
	if eventType == "budget.hard_exceeded" {
		severity = "critical"
	}
	dedupeKey := fmt.Sprintf("budget_hard:%s", win.ID)
	if eventType == "budget.soft_threshold" {
		dedupeKey = fmt.Sprintf("budget_soft:%s:%d", win.ID, *win.SoftThresholdPercent)
	}
	return alerts.Event{
		OrganizationID: orgID, EventType: eventType, Severity: severity, DedupeKey: dedupeKey,
		Title: budgetEventTitle(eventType, win), Summary: budgetEventSummary(eventType, win),
		Metadata: budgetEventMetadata(win),
	}
}

// applyBudgetSoftDowngrade 在路由选择前检查当前水位,把软预算降级标记写入本次路由上下文。
func (d Deps) applyBudgetSoftDowngrade(ctx context.Context, keyCtx apiKeyContext, reqCtx *RouteContext) {
	if reqCtx.BudgetSoftDowngrade {
		return
	}
	reqCtx.BudgetSoftDowngrade = d.softBudgetDowngrade(ctx, keyCtx)
}

// reserveBudgets 在同一事务内锁定并校验预算窗口,成功后写入事务性预占。
// 返回 false 时响应已经写回;调用方必须停止处理请求。
func (d Deps) reserveBudgets(w http.ResponseWriter, r *http.Request, keyCtx apiKeyContext,
	requestID uuid.UUID, estimatedByCurrency map[string]float64) bool {
	var exceedErr error
	var exceededWin budgetScopeRow
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `
			SELECT id, scope_type, scope_id, limit_amount::text, spent_amount::text,
			       reserved_amount::text, currency, window_end,
		       soft_threshold_percent, soft_action
			FROM budget_windows
			WHERE organization_id = $1
			  AND now() >= window_start AND now() < window_end
			  AND (
			    scope_type = 'organization'
			    OR (scope_type = 'project' AND scope_id = $2)
			    OR (scope_type = 'application' AND scope_id = $3)
			    OR (scope_type = 'api_key' AND scope_id = $4)
			  )
			ORDER BY id ASC
			FOR UPDATE
		`, keyCtx.OrganizationID, keyCtx.ProjectID, keyCtx.ApplicationID, keyCtx.KeyID)
		if err != nil {
			return err
		}

		windows := []budgetScopeRow{}
		for rows.Next() {
			var win budgetScopeRow
			if err := rows.Scan(&win.ID, &win.ScopeType, &win.ScopeID, &win.LimitAmount,
				&win.SpentAmount, &win.ReservedAmount, &win.Currency, &win.WindowEnd,
				&win.SoftThresholdPercent, &win.SoftAction); err != nil {
				return err
			}
			windows = append(windows, win)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		for _, win := range windows {
			estimated, hasEstimated := estimatedByCurrency[win.Currency]
			if !hasEstimated || estimated <= 0 {
				estimated = 0
			}
			outcome, estimatedExceeded, remaining, err := checkBudgetWindow(win, estimated)
			if err != nil {
				return err
			}
			if outcome == budgetNotExceeded {
				continue
			}
			exceededWin = win
			estimatedText := ""
			if estimatedExceeded {
				_, estimatedText, _ = parseEstimatedDecimal(estimated)
			}
			if estimatedExceeded {
				exceedErr = fmt.Errorf("estimated budget exceeds %s window", win.ScopeType)
			} else {
				exceedErr = fmt.Errorf("budget exceeded for %s window", win.ScopeType)
			}
			estimatedParam := estimatedText
			if estimatedExceeded {
				writeBudgetExceeded(w, r, win, &estimatedParam, remaining)
			} else {
				writeBudgetExceeded(w, r, win, nil, remaining)
			}
			return exceedErr
		}

		for _, win := range windows {
			estimated, ok := estimatedByCurrency[win.Currency]
			if !ok || estimated <= 0 {
				continue
			}
			_, estimatedText, ok := parseEstimatedDecimal(estimated)
			if !ok {
				continue
			}
			tag, err := tx.Exec(r.Context(), `
				INSERT INTO budget_reservations(budget_window_id, request_id, estimated_amount, state)
				VALUES ($1, $2, $3, 'reserved')
				ON CONFLICT (budget_window_id, request_id) DO NOTHING
			`, win.ID, requestID, estimatedText)
			if err != nil {
				return err
			}
			// 冲突说明同一请求已预占该窗口,不能重复累加 reserved_amount。
			if tag.RowsAffected() != 1 {
				continue
			}
			if _, err := tx.Exec(r.Context(), `
				UPDATE budget_windows
				SET reserved_amount = reserved_amount + $1, updated_at = now()
				WHERE id = $2
			`, estimatedText, win.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		d.checkSoftThresholdsAfterReserve(r.Context(), keyCtx)
		return true
	}
	if exceedErr != nil && err == exceedErr {
		d.enqueueBudgetAlert(r.Context(), budgetAlertEvent("budget.hard_exceeded", keyCtx.OrganizationID, exceededWin))
		return false
	}
	if d.BudgetFailOpen {
		d.Logger.Warn("budget check failed; request allowed by fail-open", "request_id", requestID, "error", err)
		return true
	}
	d.writeBudgetUnavailable(w, r, err)
	return false
}

// checkSoftThresholdsAfterReserve 读取预扣后的最终水位,命中软阈值时入队一次预警。
func (d Deps) checkSoftThresholdsAfterReserve(ctx context.Context, keyCtx apiKeyContext) {
	windows, err := d.loadActiveBudgets(ctx, keyCtx)
	if err != nil {
		d.Logger.Warn("read budgets for soft alert failed", "error", err)
		return
	}
	for _, win := range windows {
		if win.SoftThresholdPercent == nil || !softThresholdReached(win) {
			continue
		}
		d.enqueueBudgetAlert(ctx, budgetAlertEvent("budget.soft_threshold", keyCtx.OrganizationID, win))
	}
}

func writeBudgetExceeded(w http.ResponseWriter, r *http.Request, win budgetScopeRow, estimated *string, remaining string) {
	params := map[string]any{
		"scope_type": win.ScopeType,
		"limit":      win.LimitAmount,
		"spent":      win.SpentAmount,
		"reserved":   win.ReservedAmount,
		"remaining":  remaining,
		"currency":   win.Currency,
	}
	if estimated != nil {
		params["estimated"] = *estimated
	}
	writeProtocolError(w, r, http.StatusTooManyRequests, "budget_exceeded",
		fmt.Sprintf("Budget exceeded for %s window (limit %s %s). Contact an administrator to adjust it.",
			win.ScopeType, win.LimitAmount, win.Currency),
		apiErrorOptions{Reason: "budget_exceeded", Params: params})
}

// budgetReservationLock 记录事务内锁定的预占及其扣回窗口金额。
type budgetReservationLock struct {
	ID        uuid.UUID
	WindowID  uuid.UUID
	Estimated string
	Settled   bool
}

// settleBudget 幂等结算实际成本:预占转入 spent,重复调用依赖唯一约束防止二次扣费。
// 跨表锁序固定为 budget_windows(id ASC) -> budget_reservations(window_id,id ASC)。
func (d Deps) settleBudget(ctx context.Context, keyCtx apiKeyContext, requestID uuid.UUID, cost float64, currency string) {
	if currency == "" {
		currency = "USD"
	}
	err := pgx.BeginFunc(context.WithoutCancel(ctx), d.Pool, func(tx pgx.Tx) error {
		// 第一阶段一次性锁定已有预占窗口和本次同币种活跃窗口的并集。
		rows, err := tx.Query(ctx, `
			WITH reservation_window_ids AS (
				SELECT budget_window_id
				FROM budget_reservations
				WHERE request_id = $1 AND state = 'reserved'
			), active_window_ids AS (
				SELECT id
				FROM budget_windows
				WHERE organization_id = $2 AND currency = $6
				  AND now() >= window_start AND now() < window_end
				  AND (
				    scope_type = 'organization'
				    OR (scope_type = 'project' AND scope_id = $3)
				    OR (scope_type = 'application' AND scope_id = $4)
				    OR (scope_type = 'api_key' AND scope_id = $5)
				  )
			)
			SELECT w.id, w.currency
			FROM budget_windows w
			WHERE w.id IN (
				SELECT budget_window_id FROM reservation_window_ids
				UNION
				SELECT id FROM active_window_ids
			)
			ORDER BY w.id ASC
			FOR UPDATE
		`, requestID, keyCtx.OrganizationID, keyCtx.ProjectID, keyCtx.ApplicationID,
			keyCtx.KeyID, currency)
		if err != nil {
			return err
		}

		activeWindowIDs := map[string][]uuid.UUID{}
		for rows.Next() {
			var windowID uuid.UUID
			var windowCurrency string
			if err := rows.Scan(&windowID, &windowCurrency); err != nil {
				return err
			}
			if windowCurrency == currency {
				activeWindowIDs[currency] = append(activeWindowIDs[currency], windowID)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		// 第二阶段只锁定 reservation 行本身;窗口已在上一步按稳定顺序锁定。
		rows, err = tx.Query(ctx, `
			SELECT r.id, r.budget_window_id, w.currency, r.estimated_amount::text
			FROM budget_reservations r
			JOIN budget_windows w ON w.id = r.budget_window_id
			WHERE r.request_id = $1 AND r.state = 'reserved'
			ORDER BY r.budget_window_id ASC, r.id ASC
			FOR UPDATE OF r
		`, requestID)
		if err != nil {
			return err
		}
		reservations := []budgetReservationLock{}
		for rows.Next() {
			var item budgetReservationLock
			var windowCurrency string
			if err := rows.Scan(&item.ID, &item.WindowID, &windowCurrency, &item.Estimated); err != nil {
				return err
			}
			// 币种不一致的预占仍会加入 released 列表;同币种且实际成本为正才进入 settled 列表。
			if windowCurrency == currency && cost > 0 {
				item.Settled = true
			}
			reservations = append(reservations, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		// rows 完全关闭后再执行 UPDATE,避免同一事务连接处于 busy 状态。
		for _, item := range reservations {
			if item.Settled {
				if _, err := tx.Exec(ctx, `
					UPDATE budget_reservations
					SET state = 'settled', final_amount = $2, settled_at = now()
					WHERE id = $1
				`, item.ID, cost); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `
					UPDATE budget_windows
					SET spent_amount = spent_amount + $2,
					    reserved_amount = GREATEST(0, reserved_amount - $3),
					    updated_at = now()
					WHERE id = $1
				`, item.WindowID, cost, item.Estimated); err != nil {
					return err
				}
			}
		}
		for _, item := range reservations {
			if item.Settled {
				continue
			}
			if err := releaseReservedRows(ctx, tx, []budgetReservationLock{item}); err != nil {
				return err
			}
		}
		if cost <= 0 {
			return nil
		}

		reservationWindowIDs := make(map[uuid.UUID]bool, len(reservations))
		for _, item := range reservations {
			reservationWindowIDs[item.WindowID] = true
		}

		// 结算时新建的窗口已在第一阶段锁定;只对真正插入成功的窗口扣费,保证幂等。
		for _, windowID := range activeWindowIDs[currency] {
			if reservationWindowIDs[windowID] {
				continue
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO budget_reservations
					(budget_window_id, request_id, estimated_amount, final_amount, state, settled_at)
				VALUES ($1, $2, 0, $3, 'settled', now())
				ON CONFLICT (budget_window_id, request_id) DO NOTHING
			`, windowID, requestID, cost)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				continue
			}
			if _, err := tx.Exec(ctx, `
				UPDATE budget_windows
				SET spent_amount = spent_amount + $2, updated_at = now()
				WHERE id = $1
			`, windowID, cost); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// 结算失败不影响响应,记日志保留真实错误;deferred release 仍会释放预占。
		d.Logger.Warn("settle budget failed", "request_id", requestID, "error", err)
	}
}

// releaseReservedRows 把已锁定的 reserved 预占置为 released,并扣回预占金额。
func releaseReservedRows(ctx context.Context, tx pgx.Tx, reservations []budgetReservationLock) error {
	for _, item := range reservations {
		if _, err := tx.Exec(ctx, `
			UPDATE budget_reservations
			SET state = 'released', final_amount = 0, settled_at = now()
			WHERE id = $1
		`, item.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE budget_windows
			SET reserved_amount = GREATEST(0, reserved_amount - $2), updated_at = now()
			WHERE id = $1
		`, item.WindowID, item.Estimated); err != nil {
			return err
		}
	}
	return nil
}

// releaseBudget 幂等释放请求仍处于 reserved 的全部预占,兜底处理失败/取消/崩溃残留。
// 锁序与 settleBudget 保持一致:先全部窗口,再全部 reservation 行。
func (d Deps) releaseBudget(ctx context.Context, requestID uuid.UUID) {
	err := pgx.BeginFunc(context.WithoutCancel(ctx), d.Pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id
			FROM budget_windows
			WHERE id IN (
				SELECT budget_window_id
				FROM budget_reservations
				WHERE request_id = $1 AND state = 'reserved'
			)
			ORDER BY id ASC
			FOR UPDATE
		`, requestID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var windowID uuid.UUID
			if err := rows.Scan(&windowID); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		rows, err = tx.Query(ctx, `
			SELECT id, budget_window_id, estimated_amount::text
			FROM budget_reservations
			WHERE request_id = $1 AND state = 'reserved'
			ORDER BY budget_window_id ASC, id ASC
			FOR UPDATE
		`, requestID)
		if err != nil {
			return err
		}
		reservations := []budgetReservationLock{}
		for rows.Next() {
			var item budgetReservationLock
			if err := rows.Scan(&item.ID, &item.WindowID, &item.Estimated); err != nil {
				return err
			}
			reservations = append(reservations, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return releaseReservedRows(ctx, tx, reservations)
	})
	if err != nil {
		d.Logger.Warn("release budget failed", "request_id", requestID, "error", err)
	}
}

// spentExceeded 保留给旧口径调用;预算控制现在以 spent + reserved 为准。
func spentExceeded(spent, limit string) bool {
	spentN, okS := parseBudgetDecimal(spent)
	limitN, okL := parseBudgetDecimal(limit)
	if !okS || !okL {
		return false
	}
	return spentN.Cmp(limitN) >= 0
}

// keyFromContextOrEmpty 从请求上下文取调用方信息,缺失时返回零值。
func keyFromContextOrEmpty(r *http.Request) apiKeyContext {
	ctx, _ := keyFromContext(r.Context())
	return ctx
}
