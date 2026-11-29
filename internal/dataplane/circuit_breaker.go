package dataplane

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"
)

// CircuitState 是路由调度和 API 输出共用的候选熔断视图。
type CircuitState struct {
	Open             bool       `json:"open"`
	HalfOpen         bool       `json:"half_open,omitempty"`
	HalfOpenInFlight int        `json:"half_open_inflight,omitempty"`
	Failures         int        `json:"failures"`
	CooldownUntil    *time.Time `json:"cooldown_until,omitempty"`
}

const (
	breakerStateClosed   = "closed"
	breakerStateOpen     = "open"
	breakerStateHalfOpen = "half_open"

	halfOpenLeaseMS = int64(60_000)
)

var metricBreakerRedisFallback = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "omniflux_circuit_breaker_redis_fallback_total",
	Help: "Circuit breaker operations that fell back to the local state machine",
}, []string{"op"})

type localBreakerEntry struct {
	state            string
	failures         int
	cooldownUntil    time.Time
	halfOpenInflight int
	halfOpenExpireAt time.Time
	updatedAt        time.Time
}

type cachedServiceStats struct {
	expiresAt time.Time
	health    map[uuid.UUID]candidateHealth
}

// CandidateBreaker 维护候选熔断、round-robin 和健康统计缓存。
// 熔断以 Redis 为准实现跨副本状态；Redis 不可用时切换到等价本地状态机。
type CandidateBreaker struct {
	redis *redis.Client

	OnCircuitOpen func(ctx context.Context, candidateID string, failures int, cooldownUntil time.Time)

	mu       sync.RWMutex
	local    map[string]localBreakerEntry
	rrLocal  map[string]*atomic.Uint64
	statsMu  sync.RWMutex
	statsMap map[string]cachedServiceStats
}

func NewCandidateBreaker(client *redis.Client) *CandidateBreaker {
	return &CandidateBreaker{
		redis:    client,
		local:    make(map[string]localBreakerEntry),
		rrLocal:  make(map[string]*atomic.Uint64),
		statsMap: make(map[string]cachedServiceStats),
	}
}

func breakerKey(candidateID string) string {
	return "omniflux:cb:v2:" + candidateID
}

// breakerStatesFromHash 将 Redis Hash 映射为冷却、半开过期与并发限额状态。
func breakerStatesFromHash(fields map[string]string, now time.Time, maxHalfOpen int) CircuitState {
	st := CircuitState{}
	st.Failures, _ = strconv.Atoi(fields["failures"])
	if st.Failures < 0 {
		st.Failures = 0
	}

	switch fields["state"] {
	case breakerStateOpen:
		if untilMS, err := strconv.ParseInt(fields["cooldown_until_ms"], 10, 64); err == nil {
			until := time.UnixMilli(untilMS)
			st.CooldownUntil = &until
			st.Open = now.Before(until)
		} else {
			st.Open = true
		}
		if !st.Open {
			st.HalfOpen = true
		}
	case breakerStateHalfOpen:
		st.HalfOpen = true
		expireMS, _ := strconv.ParseInt(fields["half_open_expire_ms"], 10, 64)
		inflight, _ := strconv.Atoi(fields["half_open_inflight"])
		if inflight < 0 {
			inflight = 0
		}
		if now.UnixMilli() > expireMS {
			inflight = 0
		}
		st.HalfOpenInFlight = inflight
		st.Open = inflight >= maxHalfOpen
	}
	return st
}

func (b *CandidateBreaker) recordFallback(op string) {
	metricBreakerRedisFallback.WithLabelValues(op).Inc()
}

// States 批量读取 Redis 中的候选状态；任一批量命令失败则全部回退本地视图。
func (b *CandidateBreaker) States(ctx context.Context, candidateIDs []uuid.UUID, cfg CircuitBreakerPolicy) map[uuid.UUID]CircuitState {
	out := make(map[uuid.UUID]CircuitState, len(candidateIDs))
	if b == nil || !cfg.Enabled || len(candidateIDs) == 0 {
		return out
	}
	now := time.Now()
	maxHalfOpen := cfg.HalfOpenMaxCalls
	if maxHalfOpen < 1 {
		maxHalfOpen = 1
	}

	if b.redis == nil {
		b.recordFallback("states")
	} else {
		keys := make([]string, len(candidateIDs))
		cmds := make([]*redis.MapStringStringCmd, len(candidateIDs))
		pipe := b.redis.Pipeline()
		for i, id := range candidateIDs {
			keys[i] = breakerKey(id.String())
			cmds[i] = pipe.HGetAll(ctx, keys[i])
		}
		_, err := pipe.Exec(ctx)
		if err == nil {
			for i, cmd := range cmds {
				fields, cmdErr := cmd.Result()
				if cmdErr != nil && cmdErr != redis.Nil {
					break
				}
				st := breakerStatesFromHash(fields, now, maxHalfOpen)
				if st.Open || st.Failures > 0 || st.HalfOpen {
					out[candidateIDs[i]] = st
				}
			}
			return out
		}
		b.recordFallback("states")
	}

	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, id := range candidateIDs {
		entry, ok := b.local[id.String()]
		if !ok {
			continue
		}
		st := localCircuitState(entry, now, maxHalfOpen)
		if st.Open || st.Failures > 0 || st.HalfOpen {
			out[id] = st
		}
	}
	return out
}

func localCircuitState(entry localBreakerEntry, now time.Time, maxHalfOpen int) CircuitState {
	st := CircuitState{Failures: entry.failures}
	if entry.cooldownUntil.After(now) {
		until := entry.cooldownUntil
		st.CooldownUntil = &until
		st.Open = true
		return st
	}
	if entry.state == breakerStateHalfOpen {
		st.HalfOpen = true
		if now.After(entry.halfOpenExpireAt) {
			st.HalfOpenInFlight = 0
			st.Open = false
		} else {
			st.HalfOpenInFlight = entry.halfOpenInflight
			st.Open = entry.halfOpenInflight >= maxHalfOpen
		}
	} else if entry.state == breakerStateOpen {
		// 冷却已过期的 open 暴露为 half-open 候选。
		st.HalfOpen = true
	}
	return st
}

// breakerRedisContext 为熔断结论写回使用独立短超时；客户端取消不能阻断跨副本状态更新。
func breakerRedisContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
}

func clampHalfOpenMaxCalls(maxCalls int) int {
	if maxCalls < 1 {
		return 1
	}
	if maxCalls > 10 {
		return 10
	}
	return maxCalls
}

// tryAcquireScript 保证 open -> half-open、半开过期重置与名额占用在同一 Redis 原子操作内完成。
var tryAcquireScript = redis.NewScript(`
local state = redis.call('HGET', KEYS[1], 'state')
if not state then state = 'closed' end
local nowMS = tonumber(ARGV[1])
local maxCalls = tonumber(ARGV[2])
local leaseMS = tonumber(ARGV[3])
local ttlSec = tonumber(ARGV[4])

if state == 'closed' then
	return {1, 0}
end
if state == 'open' then
	local untilMS = tonumber(redis.call('HGET', KEYS[1], 'cooldown_until_ms') or '0')
	if nowMS < untilMS then
		return {0, 0}
	end
	redis.call('HMSET', KEYS[1], 'state', 'half_open', 'half_open_inflight', 1, 'half_open_expire_ms', nowMS + leaseMS)
	redis.call('EXPIRE', KEYS[1], ttlSec)
	return {1, 1}
end

local inflight = tonumber(redis.call('HGET', KEYS[1], 'half_open_inflight') or '0')
local expireMS = tonumber(redis.call('HGET', KEYS[1], 'half_open_expire_ms') or '0')
if nowMS > expireMS then
	inflight = 0
end
if inflight >= maxCalls then
	return {0, 1}
end
redis.call('HMSET', KEYS[1], 'state', 'half_open', 'half_open_inflight', inflight + 1, 'half_open_expire_ms', nowMS + leaseMS)
redis.call('EXPIRE', KEYS[1], ttlSec)
return {1, 1}
`)

// TryAcquireAttempt 在真正调用上游前原子获取 closed/half-open 尝试许可。
func (b *CandidateBreaker) TryAcquireAttempt(ctx context.Context, candidateID string, cfg CircuitBreakerPolicy) (bool, bool) {
	if b == nil || !cfg.Enabled || candidateID == "" {
		return true, false
	}
	maxCalls := clampHalfOpenMaxCalls(cfg.HalfOpenMaxCalls)
	now := time.Now()

	if b.redis == nil {
		b.recordFallback("try_acquire")
	} else {
		result, err := tryAcquireScript.Run(ctx, b.redis, []string{breakerKey(candidateID)},
			now.UnixMilli(), maxCalls, halfOpenLeaseMS, breakerTTLSeconds(cfg.CooldownSeconds)).Result()
		if err == nil {
			if values, ok := result.([]any); ok && len(values) == 2 {
				allowed := toScriptBool(values[0])
				halfOpen := toScriptBool(values[1])
				return allowed, halfOpen
			}
		}
		b.recordFallback("try_acquire")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.local[candidateID]
	if entry.state == "" {
		entry.state = breakerStateClosed
	}
	entry.updatedAt = now
	switch {
	case entry.state == breakerStateOpen && entry.cooldownUntil.After(now):
		b.local[candidateID] = entry
		return false, false
	case entry.state == breakerStateOpen || (entry.state == breakerStateHalfOpen && now.After(entry.halfOpenExpireAt)):
		entry.state = breakerStateHalfOpen
		entry.halfOpenInflight = 1
		entry.halfOpenExpireAt = now.Add(time.Duration(halfOpenLeaseMS) * time.Millisecond)
		b.local[candidateID] = entry
		return true, true
	case entry.state == breakerStateHalfOpen:
		if entry.halfOpenInflight >= maxCalls {
			b.local[candidateID] = entry
			return false, true
		}
		entry.halfOpenInflight++
		entry.halfOpenExpireAt = now.Add(time.Duration(halfOpenLeaseMS) * time.Millisecond)
		b.local[candidateID] = entry
		return true, true
	default:
		b.local[candidateID] = entry
		return true, false
	}
}

var releaseHalfOpenScript = redis.NewScript(`
local state = redis.call('HGET', KEYS[1], 'state')
if state ~= 'half_open' then return 0 end
local inflight = tonumber(redis.call('HGET', KEYS[1], 'half_open_inflight') or '0')
if inflight <= 0 then return 0 end
redis.call('HSET', KEYS[1], 'half_open_inflight', inflight - 1)
return 1
`)

// ReleaseHalfOpen 归还未产生熔断结论的半开探测名额。
func (b *CandidateBreaker) ReleaseHalfOpen(ctx context.Context, candidateID string) {
	if b == nil || candidateID == "" {
		return
	}
	released := false
	if b.redis == nil {
		b.recordFallback("release")
	} else {
		redisCtx, cancelRedis := breakerRedisContext(ctx)
		defer cancelRedis()
		if err := releaseHalfOpenScript.Run(redisCtx, b.redis, []string{breakerKey(candidateID)}).Err(); err == nil {
			released = true
		} else if err != redis.Nil {
			b.recordFallback("release")
		}
	}
	if released {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.local[candidateID]
	if !ok || entry.state != breakerStateHalfOpen || entry.halfOpenInflight <= 0 {
		return
	}
	entry.halfOpenInflight--
	b.local[candidateID] = entry
}

var recordFailureScript = redis.NewScript(`
local prevState = redis.call('HGET', KEYS[1], 'state')
if not prevState then prevState = 'closed' end
local failures = redis.call('HINCRBY', KEYS[1], 'failures', 1)
local threshold = tonumber(ARGV[2])
local cooldownMS = tonumber(ARGV[3])
local ttlSec = tonumber(ARGV[4])
local nowMS = tonumber(ARGV[1])
local opened = 0

if prevState == 'half_open' then
	opened = 1
elseif prevState ~= 'open' and failures >= threshold then
	opened = 1
end

if opened == 1 then
	redis.call('HMSET', KEYS[1], 'state', 'open', 'cooldown_until_ms', nowMS + cooldownMS,
		'half_open_inflight', 0, 'half_open_expire_ms', 0)
end
redis.call('EXPIRE', KEYS[1], ttlSec)
return failures, opened, nowMS + cooldownMS
`)

func toScriptBool(value any) bool {
	if number, ok := value.(int64); ok {
		return number == 1
	}
	return false
}

func breakerTTLSeconds(cooldownSeconds int) int {
	cooldown := time.Duration(cooldownSeconds) * time.Second
	if cooldown < 5*time.Second {
		cooldown = 30 * time.Second
	}
	ttl := int((cooldown + 60*time.Second).Seconds())
	if ttl < 90 {
		ttl = 90
	}
	return ttl
}

func effectiveBreakerLimits(cfg CircuitBreakerPolicy) (int, time.Duration) {
	threshold := cfg.FailureThreshold
	if threshold < 1 {
		threshold = 5
	}
	cooldown := time.Duration(cfg.CooldownSeconds) * time.Second
	if cooldown < 5*time.Second {
		cooldown = 30 * time.Second
	}
	return threshold, cooldown
}

// RecordFailure 只记录会触发熔断的错误；Redis 脚本确保并发计数和打开状态不丢失。
func (b *CandidateBreaker) RecordFailure(ctx context.Context, candidateID string, statusCode int,
	errCode, errType string, rp RetryPolicy, cfg CircuitBreakerPolicy) {
	if b == nil || !cfg.Enabled || candidateID == "" {
		return
	}
	action := ClassifyAttemptOutcome(statusCode, errCode, errType, rp)
	if !action.TripBreaker {
		return
	}
	threshold, cooldown := effectiveBreakerLimits(cfg)
	now := time.Now()

	if b.redis == nil {
		b.recordFallback("failure")
	} else {
		redisCtx, cancelRedis := breakerRedisContext(ctx)
		defer cancelRedis()
		result, err := recordFailureScript.Run(redisCtx, b.redis, []string{breakerKey(candidateID)},
			now.UnixMilli(), threshold, cooldown.Milliseconds(), breakerTTLSeconds(cfg.CooldownSeconds)).Result()
		if err == nil {
			b.notifyCircuitOpenResult(ctx, candidateID, result)
			return
		}
		b.recordFallback("failure")
	}

	b.mu.Lock()
	entry := b.local[candidateID]
	if entry.state == "" {
		entry.state = breakerStateClosed
	}
	entry.failures++
	entry.updatedAt = now
	previousState := entry.state
	opened := previousState == breakerStateHalfOpen ||
		(previousState != breakerStateOpen && entry.failures >= threshold)
	if opened {
		entry.state = breakerStateOpen
		entry.cooldownUntil = now.Add(cooldown)
		entry.halfOpenInflight = 0
		entry.halfOpenExpireAt = time.Time{}
	}
	b.local[candidateID] = entry
	b.mu.Unlock()

	// 回调可能在本地降级路径访问 DB,必须在互斥锁释放后异步执行。
	if opened && b.OnCircuitOpen != nil {
		b.notifyCircuitOpen(ctx, candidateID, entry.failures, entry.cooldownUntil)
	}
}

func (b *CandidateBreaker) notifyCircuitOpenResult(ctx context.Context, candidateID string, result any) {
	if b == nil || b.OnCircuitOpen == nil {
		return
	}
	values, ok := result.([]any)
	if !ok || len(values) != 3 {
		return
	}
	failureCount, _ := values[0].(int64)
	openedFlag, _ := values[1].(int64)
	cooldownMS, _ := values[2].(int64)
	if openedFlag != 1 || failureCount < 1 || cooldownMS <= 0 {
		return
	}
	b.notifyCircuitOpen(ctx, candidateID, int(failureCount), time.UnixMilli(cooldownMS))
}

func (b *CandidateBreaker) notifyCircuitOpen(ctx context.Context, candidateID string, failures int, cooldownUntil time.Time) {
	if b == nil || b.OnCircuitOpen == nil || failures < 1 || cooldownUntil.IsZero() {
		return
	}
	notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	go func() {
		defer cancel()
		b.OnCircuitOpen(notifyCtx, candidateID, failures, cooldownUntil)
	}()
}

func (b *CandidateBreaker) RecordSuccess(ctx context.Context, candidateID string) {
	if b == nil || candidateID == "" {
		return
	}
	if b.redis != nil {
		redisCtx, cancelRedis := breakerRedisContext(ctx)
		defer cancelRedis()
		_ = b.redis.Del(redisCtx, breakerKey(candidateID)).Err()
	}
	b.mu.Lock()
	delete(b.local, candidateID)
	b.mu.Unlock()
}

func (b *CandidateBreaker) NextRoundRobin(ctx context.Context, serviceID string) uint64 {
	if b == nil || serviceID == "" {
		return 0
	}
	if b.redis != nil {
		if val, err := b.redis.Incr(ctx, "omniflux:rr:"+serviceID).Result(); err == nil && val > 0 {
			return uint64(val - 1)
		}
	}
	b.mu.Lock()
	ctr, ok := b.rrLocal[serviceID]
	if !ok {
		ctr = &atomic.Uint64{}
		b.rrLocal[serviceID] = ctr
	}
	b.mu.Unlock()
	return ctr.Add(1) - 1
}

func (b *CandidateBreaker) CachedStats(orgID uuid.UUID, candidateIDs []uuid.UUID) (map[uuid.UUID]candidateHealth, bool) {
	if b == nil || len(candidateIDs) == 0 {
		return nil, false
	}
	key := statsCacheKey(orgID, candidateIDs)
	b.statsMu.RLock()
	cached, ok := b.statsMap[key]
	b.statsMu.RUnlock()
	if !ok || time.Now().After(cached.expiresAt) {
		return nil, false
	}
	return cached.health, true
}

func (b *CandidateBreaker) StoreStats(orgID uuid.UUID, candidateIDs []uuid.UUID, health map[uuid.UUID]candidateHealth) {
	if b == nil || len(candidateIDs) == 0 {
		return
	}
	b.statsMu.Lock()
	b.statsMap[statsCacheKey(orgID, candidateIDs)] = cachedServiceStats{
		expiresAt: time.Now().Add(30 * time.Second),
		health:    health,
	}
	b.statsMu.Unlock()
}

func statsCacheKey(orgID uuid.UUID, candidateIDs []uuid.UUID) string {
	key := orgID.String()
	for _, id := range candidateIDs {
		key += ":" + id.String()
	}
	return key
}

// halfOpenAttempt 跟踪一次真实上游调用的半开许可，避免取消或不计错请求长期占用探测名额。
type halfOpenAttempt struct {
	breaker  *CandidateBreaker
	id       string
	active   bool
	halfOpen bool
}

func acquireHalfOpenAttempt(ctx context.Context, breaker *CandidateBreaker, candidateID string, cfg CircuitBreakerPolicy) (bool, bool, halfOpenAttempt) {
	allowed, isHalfOpen := breaker.TryAcquireAttempt(ctx, candidateID, cfg)
	return allowed, isHalfOpen, halfOpenAttempt{breaker: breaker, id: candidateID, active: allowed, halfOpen: isHalfOpen}
}

func (g *halfOpenAttempt) consume() {
	if g == nil || !g.active || !g.halfOpen {
		return
	}
	g.active = false
}

func (g *halfOpenAttempt) release(ctx context.Context) {
	if g == nil || !g.active || !g.halfOpen {
		return
	}
	g.active = false
	g.breaker.ReleaseHalfOpen(ctx, g.id)
}

func circuitBreakerUnavailableError() *schemas.BifrostError {
	return &schemas.BifrostError{
		StatusCode: intPtr(http.StatusServiceUnavailable),
		Type:       stringPtr("circuit_breaker_error"),
		Error: &schemas.ErrorField{
			Code:    stringPtr("circuit_breaker_saturated"),
			Message: "All upstream model candidates are circuit-breaker saturated.",
		},
	}
}
