package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/infra"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	// maintenanceInterval 是维护循环周期;pendingTTL 是判定请求被中断遗弃的时限。
	// 服务端最长写超时 300s、上游超时默认 60s,1 小时远大于正常请求生命周期。
	maintenanceInterval = 10 * time.Minute
	pendingTTL          = "1 hour"
)

// providerAccountSuccessRate 按 provider 账号输出近 24 小时成功率(0~1)。
// 无流量的账号不产出样本,避免空账号刷屏。
var providerAccountSuccessRate = promauto.NewGaugeVec(prometheus.GaugeOpts{
	Name: "omniflux_provider_account_success_rate_24h",
	Help: "Success rate of each provider account over the last 24 hours (passive, from usage records)",
}, []string{"account_id", "provider"})

// StartMaintenance 启动后台维护循环:对账被中断遗弃的 pending 用量、刷新账号健康指标。
// 循环随 ctx 取消退出;单轮失败记日志,下一轮自动重试。
func StartMaintenance(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) {
	knownAccounts := map[string]bool{}
	runOnce(ctx, logger, pool, knownAccounts)
	go func() {
		ticker := time.NewTicker(maintenanceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce(ctx, logger, pool, knownAccounts)
			}
		}
	}()
}

func runOnce(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, knownAccounts map[string]bool) {
	// 对账和清理是全局数据操作，必须跨副本互斥；指标刷新是本机视图，每个副本仍各自执行。
	acquired, err := infra.TryWithAdvisoryLock(ctx, pool, "app:maintenance", func(leaseCtx context.Context) error {
		reconcilePending(leaseCtx, logger, pool)
		if _, err := ReconcileStaleBudgetReservations(leaseCtx, logger, pool, time.Hour); err != nil {
			logger.Warn("reconcile stale budget reservations failed", "error", err)
		}
		pruneHealthHistory(leaseCtx, logger, pool)
		PruneExpiredComplianceData(leaseCtx, logger, pool)
		return nil
	})
	if err != nil {
		logger.Warn("maintenance lease round failed", "error", err)
	} else if !acquired {
		logger.Debug("maintenance round skipped; another replica owns lease")
	}
	refreshProviderHealth(ctx, logger, pool, knownAccounts)
}

// ReconcileStaleBudgetReservations 释放进程崩溃后遗留的超期预占,避免长期占用预算。
// 返回值是本次释放的 reservation 行数。跨表锁序与请求路径保持一致。
func ReconcileStaleBudgetReservations(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool,
	olderThan time.Duration) (int64, error) {
	var count int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// 第一阶段按稳定 id 顺序一次性锁定全部受影响窗口,并记录锁定窗口集合。
		rows, err := tx.Query(ctx, `
			SELECT id
			FROM budget_windows
			WHERE id IN (
				SELECT budget_window_id
				FROM budget_reservations
				WHERE state = 'reserved' AND created_at < now() - $1::interval
			)
			ORDER BY id ASC
			FOR UPDATE
		`, olderThan)
		if err != nil {
			return err
		}
		lockedWindowIDs := make([]uuid.UUID, 0)
		for rows.Next() {
			var windowID uuid.UUID
			if err := rows.Scan(&windowID); err != nil {
				rows.Close()
				return err
			}
			lockedWindowIDs = append(lockedWindowIDs, windowID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(lockedWindowIDs) == 0 {
			return nil
		}

		// 第二阶段仅锁定已持有窗口锁集合内的超期 reservation 行,防止锁序反转。
		rows, err = tx.Query(ctx, `
			SELECT id, budget_window_id, estimated_amount::text
			FROM budget_reservations
			WHERE state = 'reserved'
			  AND created_at < now() - $1::interval
			  AND budget_window_id = ANY($2)
			ORDER BY budget_window_id ASC, id ASC
			FOR UPDATE
		`, olderThan, lockedWindowIDs)
		if err != nil {
			return err
		}
		releases := map[uuid.UUID]string{}
		for rows.Next() {
			var id, windowID uuid.UUID
			var estimated string
			if err := rows.Scan(&id, &windowID, &estimated); err != nil {
				rows.Close()
				return err
			}
			value, ok := new(big.Rat).SetString(estimated)
			if !ok {
				rows.Close()
				return fmt.Errorf("invalid reservation amount %q", estimated)
			}
			if current, ok := releases[windowID]; ok {
				currentN, _ := new(big.Rat).SetString(current)
				value.Add(currentN, value)
			}
			releases[windowID] = value.FloatString(8)
			count++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		// rows 完全关闭后更新;锁定集合在事务内保持不变。
		for _, windowID := range slices.SortedFunc(maps.Keys(releases), func(a, b uuid.UUID) int {
			return bytes.Compare(a[:], b[:])
		}) {
			if _, err := tx.Exec(ctx, `
				UPDATE budget_reservations
				SET state = 'released', final_amount = 0, settled_at = now()
				WHERE budget_window_id = $1 AND state = 'reserved'
				  AND created_at < now() - $2::interval
			`, windowID, olderThan); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE budget_windows
				SET reserved_amount = GREATEST(0, reserved_amount - $2), updated_at = now()
				WHERE id = $1
			`, windowID, releases[windowID]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if count > 0 {
		logger.Info("reconciled stale budget reservations", "count", count)
	}
	return count, nil
}

func PruneExpiredComplianceData(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) {
	queries := []struct {
		name string
		sql  string
	}{
		{"usage_payloads", `DELETE FROM usage_payloads WHERE expires_at < now()`},
		{"prompt_runs", `DELETE FROM prompt_runs p USING organizations o
			LEFT JOIN compliance_policies c ON c.organization_id = o.id
			WHERE p.organization_id = o.id AND p.created_at < now() - COALESCE(c.retention_days, 30) * interval '1 day'`},
		{"agent_runs", `DELETE FROM agent_runs a USING organizations o
			LEFT JOIN compliance_policies c ON c.organization_id = o.id
			WHERE a.organization_id = o.id AND a.created_at < now() - COALESCE(c.retention_days, 30) * interval '1 day'`},
		{"oidc_auth_states", `DELETE FROM oidc_auth_states WHERE expires_at < now()`},
	}
	for _, query := range queries {
		tag, err := pool.Exec(ctx, query.sql)
		if err != nil {
			logger.Warn("prune compliance data failed", "table", query.name, "error", err)
			continue
		}
		if tag.RowsAffected() > 0 {
			logger.Info("pruned compliance data", "table", query.name, "count", tag.RowsAffected())
		}
	}
}

func pruneHealthHistory(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) {
	queries := []struct {
		name string
		sql  string
	}{
		{"proxy_probe_checks", `DELETE FROM proxy_probe_checks WHERE checked_at < now() - interval '7 days'`},
		{"provider_account_health_checks", `DELETE FROM provider_account_health_checks WHERE checked_at < now() - interval '7 days'`},
		{"proxy_failover_events", `DELETE FROM proxy_failover_events WHERE created_at < now() - interval '90 days'`},
	}
	for _, q := range queries {
		if _, err := pool.Exec(ctx, q.sql); err != nil {
			logger.Warn("prune health history failed", "table", q.name, "error", err)
		}
	}
}

// reconcilePending 把长时间停留在 pending 的用量定稿为 failed。
// 正常路径一定经过 finalize;只有进程崩溃/重启才会遗留 pending。
func reconcilePending(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool) {
	var count int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
	        UPDATE usage_records
	        SET state = 'failed', status_code = 504,
	            error_type = 'abandoned',
	            error_message = 'server interrupted before completion; usage reconciled as failed',
	            finalized_at = now()
	        WHERE state = 'pending' AND created_at < now() - interval '`+pendingTTL+`'
	    `)
		if err != nil {
			return err
		}
		count = tag.RowsAffected()
		if count == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `
            UPDATE policy_decisions d
            SET decision = 'failed',
                reason = d.reason || '; abandoned: server interrupted before completion'
            WHERE d.decision = 'allowed'
              AND EXISTS (
                SELECT 1 FROM usage_records u
                WHERE u.request_id = d.request_id AND u.state = 'failed'
                      AND u.error_type = 'abandoned'
              )
        `)
		return err
	})
	if err != nil {
		logger.Warn("reconcile pending usage failed", "error", err)
		return
	}
	if count > 0 {
		logger.Info("reconciled abandoned pending usage", "count", count)
	}
}

// refreshProviderHealth 从用量记录计算各账号近 24h 成功率并写入指标;
// 已消失账号的旧标签由调用方清理,避免指标残留。
func refreshProviderHealth(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, knownAccounts map[string]bool) {
	rows, err := pool.Query(ctx, `
        SELECT a.id, a.provider,
               count(u.id),
               avg(CASE WHEN u.state = 'success' THEN 1.0 ELSE 0.0 END) FILTER (WHERE u.id IS NOT NULL)
        FROM provider_accounts a
        LEFT JOIN model_candidates mc ON mc.provider_account_id = a.id
        LEFT JOIN usage_records u ON u.model_candidate_id = mc.id
             AND u.created_at >= now() - interval '24 hours'
             AND u.state <> 'pending'
        GROUP BY a.id, a.provider
    `)
	if err != nil {
		logger.Warn("refresh provider health failed", "error", err)
		return
	}
	defer rows.Close()
	current := map[string]bool{}
	for rows.Next() {
		var id, provider string
		var requests *int64
		var rate *float64
		if err := rows.Scan(&id, &provider, &requests, &rate); err != nil {
			logger.Warn("scan provider health failed", "error", err)
			return
		}
		key := id + "|" + provider
		if requests != nil && *requests > 0 && rate != nil {
			current[key] = true
			knownAccounts[key] = true
			providerAccountSuccessRate.WithLabelValues(id, provider).Set(*rate)
		}
	}
	if err := rows.Err(); err != nil {
		logger.Warn("iterate provider health failed", "error", err)
		return
	}
	for key := range knownAccounts {
		if !current[key] {
			parts := strings.SplitN(key, "|", 2)
			providerAccountSuccessRate.DeleteLabelValues(parts[0], parts[1])
			delete(knownAccounts, key)
		}
	}
}
