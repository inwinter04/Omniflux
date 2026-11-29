package dataplane

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func waitCircuitAlert(t *testing.T, deps Deps, candidateID string, want int, logger *capturedLogHandler) string {
	t.Helper()
	dedupePrefix := "cb_open:" + candidateID + ":"
	deadline := time.Now().Add(2 * time.Second)
	var dedupeKey string
	for time.Now().Before(deadline) {
		if err := deps.Pool.QueryRow(context.Background(), `
			SELECT dedupe_key FROM alert_outbox
			WHERE event_type='circuit_breaker.open' AND dedupe_key LIKE $1
			ORDER BY created_at DESC LIMIT 1
		`, dedupePrefix+"%").Scan(&dedupeKey); err == nil {
			var count int
			if err := deps.Pool.QueryRow(context.Background(), `
				SELECT count(*) FROM alert_outbox
				WHERE event_type='circuit_breaker.open' AND dedupe_key LIKE $1
			`, dedupePrefix+"%").Scan(&count); err == nil && count == want {
				return dedupeKey
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("circuit alerts did not reach %d for %s; logs=%#v", want, candidateID, logger.records)
	return ""
}

func TestCircuitBreakerOpenEnqueuesAlertRedisAndLocal(t *testing.T) {
	t.Run("redis", func(t *testing.T) {
		f := newSoftBudgetFixture(t)
		if _, err := f.pool.Exec(context.Background(), `
			INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
			VALUES ($1,$2,'Circuit alerts','email',true,'alerts@example.com')
		`, uuid.New(), f.orgID); err != nil {
			t.Fatal(err)
		}
		client, closeRedis := newBreakerRedis(t)
		defer closeRedis()
		f.deps.SetCircuitOpenAlert(f.alerts)
		if f.deps.Breaker().OnCircuitOpen == nil {
			t.Fatal("circuit open callback was not installed")
		}
		cfg := CircuitBreakerPolicy{Enabled: true, FailureThreshold: 1, CooldownSeconds: 30}
		candidate := f.expensive
		flushBreakerKeys(t, client, candidate)
		f.deps.Breaker().RecordFailure(context.Background(), candidate.String(), 500, "upstream_error", "", RetryPolicy{}, cfg)
		f.deps.Breaker().RecordFailure(context.Background(), candidate.String(), 500, "upstream_error", "", RetryPolicy{}, cfg)
		state := f.deps.Breaker().States(context.Background(), []uuid.UUID{candidate}, cfg)[candidate]
		if !state.Open || state.Failures != 2 {
			t.Fatalf("redis breaker state=%+v", state)
		}
		dedupe := waitCircuitAlert(t, f.deps, candidate.String(), 1, f.logger)
		var metadata map[string]any
		if err := f.pool.QueryRow(context.Background(), `
			SELECT metadata::jsonb FROM alert_outbox WHERE dedupe_key=$1
		`, dedupe).Scan(&metadata); err != nil {
			t.Fatal(err)
		}
		if failures, _ := metadata["failures"].(float64); failures != 1 {
			t.Fatalf("first Redis trip metadata=%v", metadata)
		}
	})

	t.Run("local", func(t *testing.T) {
		f := newSoftBudgetFixture(t)
		if _, err := f.pool.Exec(context.Background(), `
			INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target)
			VALUES ($1,$2,'Circuit alerts','email',true,'alerts@example.com')
		`, uuid.New(), f.orgID); err != nil {
			t.Fatal(err)
		}
		f.deps.SetCircuitOpenAlert(f.alerts)
		if f.deps.Breaker().OnCircuitOpen == nil {
			t.Fatal("circuit open callback was not installed")
		}
		cfg := CircuitBreakerPolicy{Enabled: true, FailureThreshold: 1, CooldownSeconds: 30}
		candidate := f.cheap
		f.deps.Breaker().RecordFailure(context.Background(), candidate.String(), 500, "upstream_error", "", RetryPolicy{}, cfg)
		f.deps.Breaker().RecordFailure(context.Background(), candidate.String(), 500, "upstream_error", "", RetryPolicy{}, cfg)
		state := f.deps.Breaker().States(context.Background(), []uuid.UUID{candidate}, cfg)[candidate]
		if !state.Open || state.Failures != 2 {
			t.Fatalf("local breaker state=%+v", state)
		}
		dedupe := waitCircuitAlert(t, f.deps, candidate.String(), 1, f.logger)
		var metadata map[string]any
		if err := f.pool.QueryRow(context.Background(), `
			SELECT metadata::jsonb FROM alert_outbox WHERE dedupe_key=$1
		`, dedupe).Scan(&metadata); err != nil {
			t.Fatal(err)
		}
		if failures, _ := metadata["failures"].(float64); failures != 1 {
			t.Fatalf("first local trip metadata=%v", metadata)
		}
	})
}
