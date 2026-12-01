package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
		t.Skip("集成测试被跳过: OMNIFLUX_TEST_DATABASE_URL not set")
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
func TestRunMasterKeyWrapVault(t *testing.T) {
	dataKey := bytes.Repeat([]byte{0x51}, 32)
	innerCiphertext := "vault:v1:wrapped"
	outerCiphertext := base64.StdEncoding.EncodeToString([]byte(innerCiphertext))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/transit/encrypt/omniflux-master" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var request struct {
			Plaintext string `json:"plaintext"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		plaintext, err := base64.StdEncoding.DecodeString(request.Plaintext)
		if err != nil {
			t.Errorf("decode plaintext: %v", err)
		}
		if len(plaintext) != 32 {
			t.Errorf("plaintext length = %d, want 32", len(plaintext))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]string{"ciphertext": innerCiphertext},
		})
	}))
	defer server.Close()

	t.Setenv("OMNIFLUX_MASTER_KEY_PROVIDER", "vault_transit")
	t.Setenv("OMNIFLUX_VAULT_ADDR", server.URL)
	t.Setenv("OMNIFLUX_TRANSIT_KEY_NAME", "omniflux-master")
	t.Setenv("OMNIFLUX_VAULT_TOKEN", "root")

	var stdout bytes.Buffer
	if err := runMasterKeyWrap(context.Background(), nil, &stdout); err != nil {
		t.Fatal(err)
	}
	want := "OMNIFLUX_MASTER_KEY_CIPHERTEXT=" + outerCiphertext + "\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
	if strings.Contains(stdout.String(), string(dataKey)) {
		t.Fatal("stdout must not contain plaintext data key")
	}
}

func TestRunMasterKeyWrapRejectsArguments(t *testing.T) {
	var stdout bytes.Buffer
	err := runMasterKeyWrap(context.Background(), []string{"--help"}, &stdout)
	if err == nil || stdout.Len() != 0 {
		t.Fatalf("err = %v, stdout = %q, want validation failure with empty stdout", err, stdout.String())
	}
}
