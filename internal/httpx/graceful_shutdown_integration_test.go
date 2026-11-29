package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/dataplane"
)

func TestIntegrationGracefulShutdownDrainsAndFinalizesStreams(t *testing.T) {
	env := setupIntegration(t)
	longMode := &atomic.Bool{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if longMode.Load() {
			writeChatStream(t, w, r, request.Model, 0, true)
			return
		}
		writeChatStream(t, w, r, request.Model, 200*time.Millisecond, false)
	}))
	defer upstream.Close()
	apiKey, serviceID := createObservabilityService(t, env, "drain-contract", []string{upstream.URL})
	var keyID uuid.UUID
	if err := env.pool.QueryRow(t.Context(), `SELECT id FROM api_keys WHERE name = 'drain-contract Key'`).Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	var budgetID uuid.UUID
	if err := env.pool.QueryRow(t.Context(), `
		INSERT INTO budget_windows(organization_id, scope_type, scope_id, window_start, window_end,
			limit_amount, spent_amount, reserved_amount, currency)
		SELECT organization_id, 'api_key', $1, now(), now() + interval '1 hour', 100, 0, 0, 'USD'
		FROM api_keys WHERE id = $1
		RETURNING id
	`, keyID).Scan(&budgetID); err != nil {
		t.Fatal(err)
	}

	runCase(t, env, apiKey, serviceID, budgetID, longMode, "short", 2*time.Second)
	runCase(t, env, apiKey, serviceID, budgetID, longMode, "long", 250*time.Millisecond)
}

func runCase(t *testing.T, env *integrationEnv, apiKey string, serviceID, budgetID uuid.UUID, longMode *atomic.Bool, kind string, drainWindow time.Duration) {
	t.Helper()
	t.Run(kind, func(t *testing.T) {
		longMode.Store(kind == "long")
		draining := &atomic.Bool{}
		streams := dataplane.NewStreamTracker()
		logger := slog.New(slog.DiscardHandler)
		handler := New(observabilityServerDeps(env, logger, nil, draining, streams))
		serverCtx, stopRequests := context.WithCancel(context.Background())
		defer stopRequests()
		server := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: time.Second,
			BaseContext:       func(net.Listener) context.Context { return serverCtx },
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		baseURL := "http://" + listener.Addr().String()
		serveErrors := make(chan error, 1)
		go func() { serveErrors <- server.Serve(listener) }()
		defer func() {
			stopRequests()
			_ = server.Close()
		}()

		if kind == "short" {
			draining.Store(true)
			resp, err := http.Get(baseURL + "/readyz")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable || !bytes.Contains(body, []byte(`{"status":"draining"}`)) {
				t.Fatalf("draining readiness status=%d body=%s", resp.StatusCode, body)
			}
			draining.Store(false)
		}

		req := newDataPlaneRequest(t, baseURL, apiKey, "drain-contract-service", "drain "+kind, true)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(resp.Body)
		first, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(first, "stream-part") {
			t.Fatalf("first stream line=%q err=%v", first, err)
		}
		type bodyResult struct {
			body string
			err  error
		}
		bodyResults := make(chan bodyResult, 1)
		go func() {
			remaining, readErr := io.ReadAll(reader)
			_ = resp.Body.Close()
			bodyResults <- bodyResult{body: first + string(remaining), err: readErr}
		}()

		drainCtx, cancel := context.WithTimeout(context.Background(), drainWindow)
		defer cancel()
		var shutdownErr error
		if kind == "long" {
			readinessServer := httptest.NewServer(handler)
			defer readinessServer.Close()
			shutdownResults := make(chan error, 1)
			go func() {
				shutdownResults <- GracefulShutdown(drainCtx, server, draining, stopRequests, streams)
			}()
			for !draining.Load() {
				time.Sleep(time.Millisecond)
			}
			readyResponse, err := http.Get(readinessServer.URL + "/readyz")
			if err != nil {
				t.Fatal(err)
			}
			readyBody, _ := io.ReadAll(readyResponse.Body)
			_ = readyResponse.Body.Close()
			if readyResponse.StatusCode != http.StatusServiceUnavailable || !bytes.Contains(readyBody, []byte(`{"status":"draining"}`)) {
				t.Fatalf("concurrent draining readiness status=%d body=%s", readyResponse.StatusCode, readyBody)
			}
			shutdownErr = <-shutdownResults
		} else {
			shutdownErr = GracefulShutdown(drainCtx, server, draining, stopRequests, streams)
		}
		if !draining.Load() {
			t.Fatal("shutdown did not set draining state")
		}
		result := <-bodyResults
		if kind == "short" {
			if shutdownErr != nil {
				t.Fatalf("short stream shutdown: %v", shutdownErr)
			}
			if result.err != nil || !strings.Contains(result.body, "data: [DONE]") {
				t.Fatalf("short stream body=%q err=%v", result.body, result.err)
			}
		} else {
			if !errors.Is(shutdownErr, context.DeadlineExceeded) {
				t.Fatalf("long stream shutdown error=%v, want deadline exceeded", shutdownErr)
			}
			if strings.Contains(result.body, "data: [DONE]") {
				t.Fatalf("long stream unexpectedly completed: %q", result.body)
			}
		}
		if serveErr := <-serveErrors; !errors.Is(serveErr, http.ErrServerClosed) {
			t.Fatalf("serve error = %v", serveErr)
		}

		wantState := "success"
		wantReservation := "settled"
		if kind == "long" {
			wantState = "interrupted"
			wantReservation = "released"
		}
		var state string
		if err := env.pool.QueryRow(t.Context(), `
			SELECT state FROM usage_records WHERE model_service_id = $1
			ORDER BY created_at DESC LIMIT 1
		`, serviceID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != wantState {
			t.Fatalf("usage state = %q, want %q", state, wantState)
		}
		var reservationState string
		if err := env.pool.QueryRow(t.Context(), `
			SELECT r.state FROM budget_reservations r
			JOIN usage_records u ON u.request_id = r.request_id
			WHERE u.model_service_id = $1
			ORDER BY r.created_at DESC LIMIT 1
		`, serviceID).Scan(&reservationState); err != nil {
			t.Fatal(err)
		}
		if reservationState != wantReservation {
			t.Fatalf("reservation state = %q, want %q", reservationState, wantReservation)
		}
		var unfinished int
		if err := env.pool.QueryRow(t.Context(), `
			SELECT
				(SELECT count(*) FROM usage_records WHERE model_service_id = $1 AND state = 'pending') +
				(SELECT count(*) FROM budget_reservations r
				 JOIN usage_records u ON u.request_id = r.request_id
				 WHERE u.model_service_id = $1 AND r.state = 'reserved')
		`, serviceID).Scan(&unfinished); err != nil {
			t.Fatal(err)
		}
		if unfinished != 0 {
			t.Fatalf("unfinished usage or budget records = %d", unfinished)
		}
		var reserved string
		if err := env.pool.QueryRow(t.Context(), `SELECT reserved_amount::text FROM budget_windows WHERE id = $1`, budgetID).Scan(&reserved); err != nil {
			t.Fatal(err)
		}
		if reserved != "0.00000000" {
			t.Fatalf("reserved amount = %s", reserved)
		}
		t.Log(fmt.Sprintf("%s stream finalized as %s with reservation %s", kind, state, reservationState))
	})
}
