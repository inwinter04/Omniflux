package infra

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// EngineConfigNotifyChannel 是所有副本共享的引擎配置变更频道。
const EngineConfigNotifyChannel = "omniflux_engine_config_changed"

// QueryRower 只依赖配置版本查询所需的最小 SQL 能力，使同一函数可服务于 pool 和事务。
type QueryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var metricEngineConfigVersion = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "omniflux_engine_config_applied_version",
	Help: "Provider engine configuration version applied by this replica",
})

// BumpEngineConfigVersion 原子递增配置版本，并在同一语句中发送 NOTIFY。
// 不存在 singleton 行时插入版本 2，保证首次变更也能与默认已加载版本 1 区分。
func BumpEngineConfigVersion(ctx context.Context, q QueryRower) (int64, error) {
	var notified any
	var version int64
	err := q.QueryRow(ctx, `
		WITH changed AS (
			INSERT INTO config_state(singleton, version, updated_at)
			VALUES (true, 2, now())
			ON CONFLICT (singleton) DO UPDATE SET
				version = config_state.version + 1,
				updated_at = now()
			RETURNING version
		)
		SELECT pg_notify($1, version::text), version FROM changed
	`, EngineConfigNotifyChannel).Scan(&notified, &version)
	if err != nil {
		return 0, err
	}
	return version, nil
}

// CurrentEngineConfigVersion 读取已持久化配置版本；首次迁移后没有行时等价于默认版本 1。
func CurrentEngineConfigVersion(ctx context.Context, q QueryRower) (int64, error) {
	var version int64
	err := q.QueryRow(ctx, `SELECT version FROM config_state WHERE singleton = true`).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return version, nil
}

// EngineConfigWatcher 用 LISTEN/NOTIFY 触发本机重建，并用定时轮询兜底通知丢失。
type EngineConfigWatcher struct {
	pool         *pgxpool.Pool
	logger       *slog.Logger
	reload       func(context.Context) error
	pollInterval time.Duration

	appliedVersion atomic.Int64
	mu             sync.Mutex
}

func NewEngineConfigWatcher(pool *pgxpool.Pool, logger *slog.Logger, initialVersion int64,
	pollInterval time.Duration, reload func(context.Context) error) *EngineConfigWatcher {
	if logger == nil {
		logger = slog.Default()
	}
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	w := &EngineConfigWatcher{
		pool:         pool,
		logger:       logger,
		reload:       reload,
		pollInterval: pollInterval,
	}
	w.appliedVersion.Store(initialVersion)
	metricEngineConfigVersion.Set(float64(initialVersion))
	return w
}

func (w *EngineConfigWatcher) AppliedVersion() int64 {
	if w == nil {
		return 0
	}
	return w.appliedVersion.Load()
}

// MarkAppliedIfConsecutive 只在版本恰好是本机刚产生的下一版时 CAS 推进，避免覆盖并发变更。
func (w *EngineConfigWatcher) MarkAppliedIfConsecutive(prevExpected, nextVer int64) bool {
	if w == nil {
		return false
	}
	for {
		current := w.appliedVersion.Load()
		if current != prevExpected || nextVer <= current {
			return false
		}
		if w.appliedVersion.CompareAndSwap(current, nextVer) {
			metricEngineConfigVersion.Set(float64(nextVer))
			return true
		}
	}
}

func (w *EngineConfigWatcher) storeAppliedVersion(version int64) bool {
	for {
		current := w.appliedVersion.Load()
		if version <= current {
			return false
		}
		if w.appliedVersion.CompareAndSwap(current, version) {
			metricEngineConfigVersion.Set(float64(version))
			return true
		}
	}
}

// ForceReload 读取数据库目标版本后重建；重建期间若又出现新版本，最多连续追平 3 轮。
func (w *EngineConfigWatcher) ForceReload(ctx context.Context) error {
	if w == nil {
		return nil
	}
	for round := 0; round < 3; round++ {
		w.mu.Lock()
		targetVer, err := CurrentEngineConfigVersion(ctx, w.pool)
		if err != nil {
			w.mu.Unlock()
			return err
		}
		if err := w.reload(ctx); err != nil {
			w.mu.Unlock()
			return err
		}
		if advanced := w.storeAppliedVersion(targetVer); !advanced {
			targetVer = w.appliedVersion.Load()
		}
		w.mu.Unlock()

		latest, err := CurrentEngineConfigVersion(ctx, w.pool)
		if err != nil {
			return err
		}
		if latest <= targetVer {
			return nil
		}
	}
	return nil
}

// SyncIfNeeded 拉取最新版本；加锁后再次确认，防止通知和轮询并发触发重复全量重建。
func (w *EngineConfigWatcher) SyncIfNeeded(ctx context.Context) error {
	if w == nil {
		return nil
	}
	latest, err := CurrentEngineConfigVersion(ctx, w.pool)
	if err != nil {
		return err
	}
	for round := 0; round < 3; round++ {
		applied := w.appliedVersion.Load()
		if latest <= applied {
			return nil
		}
		w.mu.Lock()
		applied = w.appliedVersion.Load()
		if latest <= applied {
			w.mu.Unlock()
			return nil
		}
		if err := w.reload(ctx); err != nil {
			w.mu.Unlock()
			return err
		}
		if !w.storeAppliedVersion(latest) {
			latest = w.appliedVersion.Load()
		}
		w.mu.Unlock()

		// 拉取时可能已有更新的变更提交，继续追平。
		latest, err = CurrentEngineConfigVersion(ctx, w.pool)
		if err != nil {
			return err
		}
	}
	return nil
}

// Start 启动专用连接通知监听与轮询兜底，两个协程都随 ctx 退出。
func (w *EngineConfigWatcher) Start(ctx context.Context) {
	if w == nil {
		return
	}
	go w.listen(ctx)
	go w.poll(ctx)
}

func (w *EngineConfigWatcher) poll(ctx context.Context) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.SyncIfNeeded(ctx); err != nil && ctx.Err() == nil {
				w.logger.Warn("engine config poll sync failed", "error", err)
			}
		}
	}
}

func (w *EngineConfigWatcher) listen(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		startedAt := time.Now()
		if err := w.listenOnce(ctx); err != nil && ctx.Err() == nil {
			w.logger.Warn("engine config listener disconnected", "error", err)
		}
		// 连接稳定运行超过 5s 后，下一次断线重试从最小退避开始。
		if time.Since(startedAt) > 5*time.Second {
			backoff = time.Second
		} else {
			backoff *= 2
			if backoff > 5*time.Second {
				backoff = 5 * time.Second
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (w *EngineConfigWatcher) listenOnce(ctx context.Context) error {
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// 专用连接必须保持占用直到退出监听；释放责任由本函数统一承担。
	defer conn.Release()
	if _, err := conn.Exec(ctx, `LISTEN `+EngineConfigNotifyChannel); err != nil {
		return err
	}
	// 重连成功先做一次拉取，补齐断连期间可能丢失的通知。
	if err := w.SyncIfNeeded(ctx); err != nil {
		return err
	}
	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if notification == nil || notification.Channel != EngineConfigNotifyChannel {
			continue
		}
		if err := w.SyncIfNeeded(ctx); err != nil {
			return err
		}
	}
}
