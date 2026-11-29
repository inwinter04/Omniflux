package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/bootstrap"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/infra"
)

func TestRunWithContextStartsHTTPWithoutAlertStartupBlocking(t *testing.T) {
	dbURL := os.Getenv("OMNIFLUX_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("OMNIFLUX_TEST_DATABASE_URL not set; skip server assembly smoke test")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release reserved port: %v", err)
	}

	// Reset into a known clean state so credentials encrypted by another test master key cannot break assembly.
	smokeCtx, stopSmoke := context.WithCancel(context.Background())
	defer stopSmoke()
	pool, err := pgxpool.New(smokeCtx, dbURL)
	if err != nil {
		t.Fatalf("connect smoke database: %v", err)
	}
	if _, err := pool.Exec(smokeCtx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		pool.Close()
		t.Fatalf("reset smoke schema: %v", err)
	}
	mdb, err := infra.NewMigrationDB(dbURL)
	if err != nil {
		pool.Close()
		t.Fatalf("migration db: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	if err := app.Migrate(smokeCtx, logger, mdb); err != nil {
		mdb.Close()
		pool.Close()
		t.Fatalf("migrate smoke schema: %v", err)
	}
	_ = mdb.Close()
	cfg := config.Config{
		Env: "development", DatabaseURL: dbURL,
		BootstrapEmail:    "startup-smoke@test.local",
		BootstrapPassword: "startup-smoke-password-123",
		MasterKey:         bytes.Repeat([]byte{0x31}, 32),
		APIKeyPepper:      "startup-smoke-pepper-0123456789abcdef",
	}
	if err := bootstrap.Seed(smokeCtx, logger, pool, cfg); err != nil {
		pool.Close()
		t.Fatalf("bootstrap smoke state: %v", err)
	}
	pool.Close()

	t.Setenv("OMNIFLUX_HTTP_ADDR", address)
	t.Setenv("OMNIFLUX_REDIS_ADDR", "localhost:6379")
	t.Setenv("OMNIFLUX_BOOTSTRAP_EMAIL", cfg.BootstrapEmail)
	t.Setenv("OMNIFLUX_BOOTSTRAP_PASSWORD", cfg.BootstrapPassword)
	t.Setenv("OMNIFLUX_DATABASE_URL", dbURL)
	t.Setenv("OMNIFLUX_MASTER_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	t.Setenv("OMNIFLUX_API_KEY_PEPPER", cfg.APIKeyPepper)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runWithContext(ctx) }()

	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(20 * time.Second)
	served := false
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + address + "/livez")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				served = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !served {
		select {
		case err := <-done:
			t.Fatalf("server assembly exited while waiting for HTTP: %v", err)
		default:
		}
		t.Fatal("HTTP listener did not serve /livez before timeout")
	}
	select {
	case err := <-done:
		t.Fatalf("server assembly exited before cancellation: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWithContext returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("runWithContext did not shut down after cancellation")
	}
}
