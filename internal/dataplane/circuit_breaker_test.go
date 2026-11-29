package dataplane

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
)

// newRedisForTest 统一读取注入地址;显式配置必须可用,未配置时保留本机回退行为。
func newRedisForTest(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("OMNIFLUX_TEST_REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	pingCtx, pingCancel := context.WithTimeout(context.Background(), time.Second)
	err := client.Ping(pingCtx).Err()
	pingCancel()
	if err != nil {
		_ = client.Close()
		if addr := os.Getenv("OMNIFLUX_TEST_REDIS_ADDR"); addr != "" {
			t.Fatalf("connect OMNIFLUX_TEST_REDIS_ADDR %s: %v", addr, err)
		}
		t.Skipf("集成测试被跳过: Redis unavailable at %s: %v", addr, err)
	}
	return client
}

func breakerTestPolicy(threshold int) CircuitBreakerPolicy {
	cfg := DefaultCircuitBreakerPolicy()
	cfg.FailureThreshold = threshold
	cfg.CooldownSeconds = 5
	cfg.HalfOpenMaxCalls = 2
	return cfg
}

func flushBreakerKeys(t *testing.T, client *redis.Client, ids ...uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	for _, id := range ids {
		if err := client.Del(ctx, breakerKey(id.String())).Err(); err != nil {
			t.Fatalf("reset breaker key: %v", err)
		}
	}
}

func newBreakerRedis(t *testing.T) (*redis.Client, context.CancelFunc) {
	t.Helper()
	client := newRedisForTest(t)
	return client, func() { _ = client.Close() }
}

func TestRedisRecordFailureConcurrentDoesNotLoseCounts(t *testing.T) {
	client, closeRedis := newBreakerRedis(t)
	defer closeRedis()
	id := uuid.New()
	flushBreakerKeys(t, client, id)
	breaker := NewCandidateBreaker(client)
	cfg := breakerTestPolicy(5)
	ctx := context.Background()
	rp := DefaultRetryPolicy()

	const failures = 20
	var wg sync.WaitGroup
	for i := 0; i < failures; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			breaker.RecordFailure(ctx, id.String(), 500, "upstream_error", "", rp, cfg)
		}()
	}
	wg.Wait()

	fields, err := client.HGetAll(ctx, breakerKey(id.String())).Result()
	if err != nil {
		t.Fatalf("read hash: %v", err)
	}
	if fields["state"] != breakerStateOpen {
		t.Fatalf("state = %q, want open", fields["state"])
	}
	if fields["failures"] != fmt.Sprint(failures) {
		t.Fatalf("failures = %q, want %d", fields["failures"], failures)
	}
	allowed, halfOpen := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
	if allowed || halfOpen {
		t.Fatalf("open circuit allowed=%v halfOpen=%v", allowed, halfOpen)
	}
	breaker.RecordSuccess(ctx, id.String())
	if exists, _ := client.Exists(ctx, breakerKey(id.String())).Result(); exists != 0 {
		t.Fatalf("success did not delete Redis key")
	}
}

func TestRedisHalfOpenMaxCallsAndFailureReopen(t *testing.T) {
	client, closeRedis := newBreakerRedis(t)
	defer closeRedis()
	id := uuid.New()
	flushBreakerKeys(t, client, id)
	ctx := context.Background()
	breaker := NewCandidateBreaker(client)
	cfg := breakerTestPolicy(1)
	rp := DefaultRetryPolicy()

	breaker.RecordFailure(ctx, id.String(), 500, "upstream_error", "", rp, cfg)
	// 测试直接把冷却时间移到过去，避免验收等待 5 秒默认冷却。
	if err := client.HSet(ctx, breakerKey(id.String()), "cooldown_until_ms", time.Now().Add(-time.Millisecond).UnixMilli()).Err(); err != nil {
		t.Fatalf("expire cooldown: %v", err)
	}

	states := breaker.States(ctx, []uuid.UUID{id}, cfg)
	st := states[id]
	if st.Open || !st.HalfOpen {
		t.Fatalf("expired circuit state=%+v, want open+half_open", st)
	}

	// 用真实信号持住前 max 个许可，并确定性等待第 max+1 个请求被拒绝。
	start := make(chan struct{})
	releaseHeld := make(chan struct{})
	type acquireResult struct {
		allowed bool
		isHalf  bool
	}
	results := make(chan acquireResult, cfg.HalfOpenMaxCalls+2)
	var acquireWg sync.WaitGroup
	for i := 0; i < cfg.HalfOpenMaxCalls+1; i++ {
		acquireWg.Add(1)
		go func() {
			defer acquireWg.Done()
			<-start
			allowed, isHalf := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
			results <- acquireResult{allowed: allowed, isHalf: isHalf}
			if allowed {
				<-releaseHeld
				breaker.ReleaseHalfOpen(context.WithoutCancel(ctx), id.String())
			}
		}()
	}
	close(start)

	allowedCount := 0
	deniedCount := 0
	for allowedCount < cfg.HalfOpenMaxCalls || deniedCount == 0 {
		result := <-results
		switch {
		case result.allowed:
			allowedCount++
			if !result.isHalf {
				t.Fatalf("acquired probe %d returned isHalf=false", allowedCount)
			}
		case result.isHalf:
			deniedCount++
		default:
			t.Fatalf("saturated probe returned allowed=false isHalf=false")
		}
	}
	if allowedCount != cfg.HalfOpenMaxCalls {
		t.Fatalf("allowed=%d, want exactly %d", allowedCount, cfg.HalfOpenMaxCalls)
	}
	close(releaseHeld)
	acquireWg.Wait()

	// 上面的请求已经释放，下面重新占用一个名额后触发半开失败重开。
	allowed, isHalf := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
	if !allowed || !isHalf {
		t.Fatalf("first half-open acquire allowed=%v half=%v", allowed, isHalf)
	}
	breaker.RecordFailure(ctx, id.String(), 500, "upstream_error", "", rp, cfg)
	fields, err := client.HGetAll(ctx, breakerKey(id.String())).Result()
	if err != nil {
		t.Fatalf("read reopened hash: %v", err)
	}
	if fields["state"] != breakerStateOpen || fields["half_open_inflight"] != "0" {
		t.Fatalf("reopen fields=%+v", fields)
	}
	secondAllowed, _ := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
	if secondAllowed {
		t.Fatalf("reopened circuit allowed another probe")
	}
	breaker.RecordSuccess(ctx, id.String())
}

func TestReleaseHalfOpenRestoresRedisSlot(t *testing.T) {
	client, closeRedis := newBreakerRedis(t)
	defer closeRedis()
	id := uuid.New()
	flushBreakerKeys(t, client, id)
	ctx := context.Background()
	breaker := NewCandidateBreaker(client)
	cfg := breakerTestPolicy(1)
	if err := client.HSet(ctx, breakerKey(id.String()), map[string]any{
		"state":               breakerStateOpen,
		"failures":            1,
		"cooldown_until_ms":   time.Now().Add(-time.Millisecond).UnixMilli(),
		"half_open_inflight":  0,
		"half_open_expire_ms": 0,
	}).Err(); err != nil {
		t.Fatalf("seed open: %v", err)
	}

	firstAllowed, _ := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
	if !firstAllowed {
		t.Fatal("expected first half-open probe")
	}
	breaker.ReleaseHalfOpen(ctx, id.String())
	fields, err := client.HGetAll(ctx, breakerKey(id.String())).Result()
	if err != nil {
		t.Fatalf("read released hash: %v", err)
	}
	if fields["half_open_inflight"] != "0" {
		t.Fatalf("released inflight=%q, want 0", fields["half_open_inflight"])
	}
	secondAllowed, _ := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
	if !secondAllowed {
		t.Fatal("released slot did not allow next probe")
	}
	breaker.RecordSuccess(ctx, id.String())
}

func TestRedisUnavailableFallsBackToLocalEquivalent(t *testing.T) {
	id := uuid.New()
	closedClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	// 关闭客户端使每次调用真实失败，从而覆盖 Redis 故障分支。
	if err := closedClient.Close(); err != nil {
		t.Fatalf("close fallback redis client: %v", err)
	}
	breaker := NewCandidateBreaker(closedClient)
	cfg := breakerTestPolicy(2)
	rp := DefaultRetryPolicy()
	ctx := context.Background()

	fallbackBefore := testutil.ToFloat64(metricBreakerRedisFallback.WithLabelValues("failure"))
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			breaker.RecordFailure(ctx, id.String(), 500, "upstream_error", "", rp, cfg)
		}()
	}
	wg.Wait()

	fallbackAfter := testutil.ToFloat64(metricBreakerRedisFallback.WithLabelValues("failure"))
	if fallbackAfter <= fallbackBefore {
		t.Fatalf("redis fallback counter did not increase: before=%f after=%f", fallbackBefore, fallbackAfter)
	}
	breaker.mu.RLock()
	entry := breaker.local[id.String()]
	breaker.mu.RUnlock()
	if entry.failures != 10 || entry.state != breakerStateOpen {
		t.Fatalf("local fallback entry=%+v", entry)
	}

	allowedCount := 0
	breaker.mu.Lock()
	entry = breaker.local[id.String()]
	entry.cooldownUntil = time.Now().Add(-time.Millisecond)
	breaker.local[id.String()] = entry
	breaker.mu.Unlock()

	for i := 0; i < cfg.HalfOpenMaxCalls+2; i++ {
		allowed, isHalf := breaker.TryAcquireAttempt(ctx, id.String(), cfg)
		if i < cfg.HalfOpenMaxCalls {
			if !allowed || !isHalf {
				t.Fatalf("probe %d allowed=%v half=%v", i, allowed, isHalf)
			}
			allowedCount++
		} else if allowed {
			t.Fatalf("probe %d exceeded half-open limit", i)
		}
	}
	if allowedCount != cfg.HalfOpenMaxCalls {
		t.Fatalf("allowed=%d, want %d", allowedCount, cfg.HalfOpenMaxCalls)
	}
}
func TestReleaseHalfOpenUsesDetachedContextWhenCallerCancelled(t *testing.T) {
	client, closeRedis := newBreakerRedis(t)
	defer closeRedis()
	id := uuid.New()
	flushBreakerKeys(t, client, id)
	ctx := context.Background()
	breaker := NewCandidateBreaker(client)
	cfg := breakerTestPolicy(1)
	if err := client.HSet(ctx, breakerKey(id.String()), map[string]any{
		"state":               breakerStateOpen,
		"failures":            1,
		"cooldown_until_ms":   time.Now().Add(-time.Millisecond).UnixMilli(),
		"half_open_inflight":  0,
		"half_open_expire_ms": 0,
	}).Err(); err != nil {
		t.Fatalf("seed expired open circuit: %v", err)
	}

	allowed, isHalf, guard := acquireHalfOpenAttempt(ctx, breaker, id.String(), cfg)
	if !allowed || !isHalf {
		t.Fatalf("acquire allowed=%v isHalf=%v", allowed, isHalf)
	}
	fields, err := client.HGetAll(ctx, breakerKey(id.String())).Result()
	if err != nil {
		t.Fatalf("read acquired hash: %v", err)
	}
	if fields["half_open_inflight"] != "1" {
		t.Fatalf("acquired inflight=%q, want 1", fields["half_open_inflight"])
	}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	guard.release(cancelledCtx)

	fields, err = client.HGetAll(ctx, breakerKey(id.String())).Result()
	if err != nil {
		t.Fatalf("read released hash: %v", err)
	}
	if fields["half_open_inflight"] != "0" {
		t.Fatalf("cancelled caller left inflight=%q, want 0", fields["half_open_inflight"])
	}
}

func TestBreakerStatesExpiredHalfOpenLeaseAllowsProbe(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000)

	t.Run("redis hash view", func(t *testing.T) {
		expired := breakerStatesFromHash(map[string]string{
			"state":               breakerStateHalfOpen,
			"half_open_inflight":  "2",
			"half_open_expire_ms": fmt.Sprint(now.Add(-time.Millisecond).UnixMilli()),
		}, now, 2)
		if !expired.HalfOpen || expired.Open || expired.HalfOpenInFlight != 0 {
			t.Fatalf("expired half-open state = %+v, want HalfOpen=true Open=false HalfOpenInFlight=0", expired)
		}

		saturated := breakerStatesFromHash(map[string]string{
			"state":               breakerStateHalfOpen,
			"half_open_inflight":  "2",
			"half_open_expire_ms": fmt.Sprint(now.Add(time.Second).UnixMilli()),
		}, now, 2)
		if !saturated.HalfOpen || !saturated.Open || saturated.HalfOpenInFlight != 2 {
			t.Fatalf("saturated half-open state = %+v, want HalfOpen=true Open=true HalfOpenInFlight=2", saturated)
		}

		available := breakerStatesFromHash(map[string]string{
			"state":               breakerStateHalfOpen,
			"half_open_inflight":  "1",
			"half_open_expire_ms": fmt.Sprint(now.Add(time.Second).UnixMilli()),
		}, now, 2)
		if !available.HalfOpen || available.Open || available.HalfOpenInFlight != 1 {
			t.Fatalf("available half-open state = %+v, want HalfOpen=true Open=false HalfOpenInFlight=1", available)
		}
	})

	t.Run("local fallback view", func(t *testing.T) {
		expired := localCircuitState(localBreakerEntry{
			state:            breakerStateHalfOpen,
			halfOpenInflight: 2,
			halfOpenExpireAt: now.Add(-time.Millisecond),
		}, now, 2)
		if !expired.HalfOpen || expired.Open || expired.HalfOpenInFlight != 0 {
			t.Fatalf("expired local half-open state = %+v, want HalfOpen=true Open=false HalfOpenInFlight=0", expired)
		}

		saturated := localCircuitState(localBreakerEntry{
			state:            breakerStateHalfOpen,
			halfOpenInflight: 2,
			halfOpenExpireAt: now.Add(time.Second),
		}, now, 2)
		if !saturated.HalfOpen || !saturated.Open || saturated.HalfOpenInFlight != 2 {
			t.Fatalf("saturated local half-open state = %+v, want HalfOpen=true Open=true HalfOpenInFlight=2", saturated)
		}

		available := localCircuitState(localBreakerEntry{
			state:            breakerStateHalfOpen,
			halfOpenInflight: 1,
			halfOpenExpireAt: now.Add(time.Second),
		}, now, 2)
		if !available.HalfOpen || available.Open || available.HalfOpenInFlight != 1 {
			t.Fatalf("available local half-open state = %+v, want HalfOpen=true Open=false HalfOpenInFlight=1", available)
		}
	})
}
