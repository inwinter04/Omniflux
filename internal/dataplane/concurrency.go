package dataplane

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const concurrencyLeaseTTL = 5 * time.Minute

var acquireConcurrencyScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
  return 0
end
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[4])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return 1
`)

type concurrencyLimiter struct {
	redis *redis.Client
	mu    sync.Mutex
	local map[uuid.UUID]int
}

func newConcurrencyLimiter(client *redis.Client) *concurrencyLimiter {
	return &concurrencyLimiter{redis: client, local: map[uuid.UUID]int{}}
}

func (d Deps) ConcurrencyLimit(next http.Handler) http.Handler {
	limiter := d.concurrency
	if limiter == nil {
		limiter = newConcurrencyLimiter(nil)
	}
	return limiter.middleware(next)
}

func (l *concurrencyLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keyCtx, ok := keyFromContext(r.Context())
		if !ok || keyCtx.MaxConcurrency <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		leaseID := uuid.NewString()
		acquired, redisLease := l.acquire(r, keyCtx, leaseID)
		if !acquired {
			writeProtocolError(w, r, http.StatusTooManyRequests, "concurrency_limit_exceeded",
				fmt.Sprintf("Concurrency limit exceeded (%d concurrent requests).", keyCtx.MaxConcurrency),
				apiErrorOptions{Reason: "concurrency_limit_exceeded", Params: map[string]any{"limit": keyCtx.MaxConcurrency}})
			return
		}
		defer func() {
			if redisLease {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
				defer cancel()
				if err := l.redis.ZRem(ctx, concurrencyRedisKey(keyCtx), leaseID).Err(); err != nil {
					// Redis 归还失败时租约会在五分钟后自动过期。
					_ = err
				}
				return
			}
			l.releaseLocal(keyCtx.KeyID)
		}()
		next.ServeHTTP(w, r)
	})
}

func (l *concurrencyLimiter) acquire(r *http.Request, keyCtx apiKeyContext, leaseID string) (bool, bool) {
	if l.redis != nil {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		now := time.Now()
		result, err := acquireConcurrencyScript.Run(ctx, l.redis, []string{concurrencyRedisKey(keyCtx)},
			now.UnixMilli(), keyCtx.MaxConcurrency, now.Add(concurrencyLeaseTTL).UnixMilli(), leaseID, concurrencyLeaseTTL.Milliseconds()).Int()
		cancel()
		if err == nil {
			return result == 1, true
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.local[keyCtx.KeyID] >= keyCtx.MaxConcurrency {
		return false, false
	}
	l.local[keyCtx.KeyID]++
	return true, false
}

func (l *concurrencyLimiter) releaseLocal(keyID uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.local[keyID] <= 1 {
		delete(l.local, keyID)
		return
	}
	l.local[keyID]--
}

func concurrencyRedisKey(keyCtx apiKeyContext) string {
	return fmt.Sprintf("omniflux:conc:%s", keyCtx.KeyID)
}
