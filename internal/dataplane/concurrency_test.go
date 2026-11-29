package dataplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestConcurrencyLimitSharedRedisAndRelease(t *testing.T) {
	addr := os.Getenv("OMNIFLUX_TEST_REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()
	if err := client.Ping(t.Context()).Err(); err != nil {
		t.Skipf("Redis unavailable: %v", err)
	}
	keyCtx := apiKeyContext{KeyID: uuid.New(), MaxConcurrency: 1}
	defer client.Del(context.Background(), concurrencyRedisKey(keyCtx))
	first := newConcurrencyLimiter(client)
	second := newConcurrencyLimiter(client)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler := first.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}))
		handler.ServeHTTP(httptest.NewRecorder(), concurrencyRequest(keyCtx))
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first request did not acquire lease")
	}
	blocked := httptest.NewRecorder()
	second.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(blocked, concurrencyRequest(keyCtx))
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("shared second replica status=%d body=%s", blocked.Code, blocked.Body.String())
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("first request did not release lease")
	}
	allowed := httptest.NewRecorder()
	second.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(allowed, concurrencyRequest(keyCtx))
	if allowed.Code != http.StatusOK {
		t.Fatalf("released lease status=%d body=%s", allowed.Code, allowed.Body.String())
	}
}

func TestConcurrencyLimitLocalFallback(t *testing.T) {
	limiter := newConcurrencyLimiter(nil)
	keyCtx := apiKeyContext{KeyID: uuid.New(), MaxConcurrency: 1}
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		limiter.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
		})).ServeHTTP(httptest.NewRecorder(), concurrencyRequest(keyCtx))
	}()
	<-started
	blocked := httptest.NewRecorder()
	limiter.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})).ServeHTTP(blocked, concurrencyRequest(keyCtx))
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("local fallback status=%d", blocked.Code)
	}
	close(release)
	<-done
	allowed := httptest.NewRecorder()
	limiter.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(allowed, concurrencyRequest(keyCtx))
	if allowed.Code != http.StatusOK {
		t.Fatalf("local release status=%d", allowed.Code)
	}
}

func concurrencyRequest(keyCtx apiKeyContext) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return req.WithContext(context.WithValue(req.Context(), apiKeyContextKey{}, keyCtx))
}
