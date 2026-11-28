package infra

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const configSyncDBEnv = "OMNIFLUX_TEST_DATABASE_URL"

func newConfigSyncPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv(configSyncDBEnv)
	if dbURL == "" {
		t.Skipf("%s not set; skip PostgreSQL integration", configSyncDBEnv)
	}
	pool, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS config_state (singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton), version bigint NOT NULL DEFAULT 1, updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatalf("ensure config state: %v", err)
	}
	if _, err := pool.Exec(context.Background(), `DELETE FROM config_state WHERE singleton = true`); err != nil {
		t.Fatalf("reset config state: %v", err)
	}
	return pool
}

func TestCurrentEngineConfigVersionDefaultsToOne(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx := context.Background()
	version, err := CurrentEngineConfigVersion(ctx, pool)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 1 {
		t.Fatalf("default version = %d, want 1", version)
	}
}

func TestBumpEngineConfigVersionIsAtomicAndNotifies(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx := context.Background()

	first, err := BumpEngineConfigVersion(ctx, pool)
	if err != nil {
		t.Fatalf("first bump: %v", err)
	}
	if first != 2 {
		t.Fatalf("first version = %d, want 2", first)
	}
	second, err := BumpEngineConfigVersion(ctx, pool)
	if err != nil {
		t.Fatalf("second bump: %v", err)
	}
	if second != first+1 {
		t.Fatalf("second version = %d, want %d", second, first+1)
	}
	stored, err := CurrentEngineConfigVersion(ctx, pool)
	if err != nil {
		t.Fatalf("stored version: %v", err)
	}
	if stored != second {
		t.Fatalf("stored = %d, want %d", stored, second)
	}
}

func TestEngineConfigWatcherNotifyWakesBeforePoll(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var reloads atomic.Int64
	// 3 秒轮询远大于断言窗口；500ms 内收敛只能来自 LISTEN/NOTIFY。
	watcher := NewEngineConfigWatcher(pool, slog.New(slog.DiscardHandler), 1, 3*time.Second, func(context.Context) error {
		reloads.Add(1)
		return nil
	})
	if err := watcher.SyncIfNeeded(ctx); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if got := watcher.AppliedVersion(); got != 1 {
		t.Fatalf("initial applied = %d, want 1", got)
	}
	watcher.Start(ctx)
	time.Sleep(50 * time.Millisecond)

	if _, err := BumpEngineConfigVersion(ctx, pool); err != nil {
		t.Fatalf("notify bump: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && watcher.AppliedVersion() == 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if watcher.AppliedVersion() != 2 {
		t.Fatalf("NOTIFY did not converge within 500ms: applied=%d reloads=%d", watcher.AppliedVersion(), reloads.Load())
	}
	if reloads.Load() == 0 {
		t.Fatalf("reload was not called")
	}
}

func TestEngineConfigWatcherPollCatchesMissedNotify(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var reloads atomic.Int64
	// 只启动 poll 协程，不启动 LISTEN 协程，模拟通知丢失后的兜底路径。
	watcher := NewEngineConfigWatcher(pool, slog.New(slog.DiscardHandler), 1, 20*time.Millisecond, func(context.Context) error {
		reloads.Add(1)
		return nil
	})
	go watcher.poll(ctx)
	time.Sleep(30 * time.Millisecond)

	if _, err := BumpEngineConfigVersion(ctx, pool); err != nil {
		t.Fatalf("poll bump: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && watcher.AppliedVersion() == 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if watcher.AppliedVersion() != 2 {
		t.Fatalf("poll fallback did not converge: applied=%d reloads=%d", watcher.AppliedVersion(), reloads.Load())
	}
	if reloads.Load() == 0 {
		t.Fatalf("poll reload was not called")
	}
}
func TestMarkAppliedIfConsecutive(t *testing.T) {
	pool := newConfigSyncPool(t)
	var reloads atomic.Int64
	watcher := NewEngineConfigWatcher(pool, slog.New(slog.DiscardHandler), 4, time.Second, func(context.Context) error {
		reloads.Add(1)
		return nil
	})
	if watcher.MarkAppliedIfConsecutive(3, 4) {
		t.Fatalf("unexpected CAS from 3 to 4")
	}
	if !watcher.MarkAppliedIfConsecutive(4, 5) {
		t.Fatalf("expected CAS from 4 to 5")
	}
	if watcher.MarkAppliedIfConsecutive(4, 6) {
		t.Fatalf("unexpected second CAS from 4")
	}
	if got := watcher.AppliedVersion(); got != 5 {
		t.Fatalf("applied = %d, want 5", got)
	}
	if reloads.Load() != 0 {
		t.Fatalf("marking applied must not rebuild engine, got %d", reloads.Load())
	}
}

func TestEngineConfigWatcherSerializesReload(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO config_state(singleton, version) VALUES (true, 1) ON CONFLICT (singleton) DO UPDATE SET version = 1`); err != nil {
		t.Fatalf("set version: %v", err)
	}

	var active, maxActive, reloads atomic.Int64
	watcher := NewEngineConfigWatcher(pool, slog.New(slog.DiscardHandler), 0, time.Second, func(context.Context) error {
		now := active.Add(1)
		for {
			old := maxActive.Load()
			if now <= old || maxActive.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		active.Add(-1)
		reloads.Add(1)
		return nil
	})

	const count = 8
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- watcher.SyncIfNeeded(ctx)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("parallel sync: %v", err)
		}
	}
	if maxActive.Load() != 1 {
		t.Fatalf("max concurrent reload = %d, want 1", maxActive.Load())
	}
	if reloads.Load() != 1 {
		t.Fatalf("reload count = %d, want 1", reloads.Load())
	}
}

func TestTryWithAdvisoryLockMutualExclusionAndRelease(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx := context.Background()
	lockName := fmt.Sprintf("test:mutex:%d", time.Now().UnixNano())
	firstEntered := make(chan struct{})
	release := make(chan struct{})

	go func() {
		acquired, err := TryWithAdvisoryLock(ctx, pool, lockName, func(workCtx context.Context) error {
			close(firstEntered)
			select {
			case <-release:
				return nil
			case <-workCtx.Done():
				return workCtx.Err()
			}
		})
		if err != nil || !acquired {
			t.Errorf("first lock acquired=%v err=%v", acquired, err)
		}
	}()

	<-firstEntered
	secondDone := make(chan bool, 1)
	go func() {
		for {
			ok, err := TryWithAdvisoryLock(ctx, pool, lockName, func(context.Context) error { return nil })
			if err != nil {
				secondDone <- false
				return
			}
			if ok {
				secondDone <- true
				return
			}
			select {
			case <-release:
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	select {
	case ok := <-secondDone:
		t.Fatalf("second lock unexpectedly acquired=%v before release", ok)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case ok := <-secondDone:
		if !ok {
			t.Fatal("lock was not released")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second lock timed out")
	}
}

func TestForceReloadCatchesConcurrentBump(t *testing.T) {
	pool := newConfigSyncPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO config_state(singleton, version) VALUES (true, 1) ON CONFLICT (singleton) DO UPDATE SET version = 1`); err != nil {
		t.Fatalf("set version: %v", err)
	}
	var reloads atomic.Int64
	watcher := NewEngineConfigWatcher(pool, slog.New(slog.DiscardHandler), 1, time.Second, func(reloadCtx context.Context) error {
		if reloads.Add(1) == 1 {
			if _, err := BumpEngineConfigVersion(reloadCtx, pool); err != nil {
				return err
			}
		}
		return nil
	})
	if err := watcher.ForceReload(ctx); err != nil {
		t.Fatalf("force reload: %v", err)
	}
	if watcher.AppliedVersion() != 2 {
		t.Fatalf("applied = %d, want 2", watcher.AppliedVersion())
	}
	if reloads.Load() != 2 {
		t.Fatalf("reload count = %d, want 2", reloads.Load())
	}
}
