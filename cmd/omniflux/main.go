package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/alerts"
	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/inwinter04/omniflux/internal/bootstrap"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/dataplane"
	"github.com/inwinter04/omniflux/internal/fx"
	"github.com/inwinter04/omniflux/internal/governance"
	"github.com/inwinter04/omniflux/internal/httpx"
	"github.com/inwinter04/omniflux/internal/infra"
	"github.com/inwinter04/omniflux/internal/logging"
	"github.com/inwinter04/omniflux/internal/mail"
	"github.com/inwinter04/omniflux/internal/vault"
)

const usage = `Omniflux service and management commands.

Usage:
  omniflux                     Start the HTTP service
  omniflux reset-password      Reset a user password
    --email <email>            Target user email
    --password <new-password>  New password, at least 16 characters
  omniflux master-key wrap     Generate and print an external master-key ciphertext
  omniflux help                Show this help
`

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "reset-password":
			if err := runPasswordReset(os.Args[2:]); err != nil {
				slog.Error("reset-password failed", "error", err)
				os.Exit(1)
			}
			return
		case "master-key":
			if len(os.Args) < 3 || os.Args[2] != "wrap" {
				slog.Error("master-key command must be wrap")
				fmt.Print(usage)
				os.Exit(1)
			}
			if err := runMasterKeyWrap(context.Background(), os.Args[3:], os.Stdout); err != nil {
				slog.Error("master-key wrap failed", "error", err)
				os.Exit(1)
			}
			return
		case "help", "-h", "--help":
			fmt.Print(usage)
			return
		default:
			slog.Error("unknown command", "command", os.Args[1])
			fmt.Print(usage)
			os.Exit(1)
		}
	}
	if err := run(); err != nil {
		slog.Error("omniflux exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	return runWithContext(context.Background())
}

func runWithContext(parent context.Context) error {
	cfg, err := config.Load(parent)
	if err != nil {
		return err
	}
	logger := logging.New(cfg.Env)
	slog.SetDefault(logger)
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	telemetryShutdown, _, err := infra.InitTelemetry(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := telemetryShutdown(shutdownCtx); err != nil {
			logger.Warn("telemetry shutdown failed", "error", err)
		}
	}()
	pool, err := infra.NewPGXPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	mdb, err := infra.NewMigrationDB(cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer mdb.Close()
	if err := app.Migrate(ctx, logger, mdb); err != nil {
		return err
	}
	if err := bootstrap.Seed(ctx, logger, pool, cfg); err != nil {
		return err
	}
	app.StartMaintenance(ctx, logger, pool)
	redisClient, err := infra.NewRedis(ctx, cfg.RedisAddr)
	if err != nil {
		return err
	}
	defer redisClient.Close()
	gov := governance.NewManager(pool, cfg.MasterKey, logger, nil)
	initVer, err := infra.CurrentEngineConfigVersion(ctx, pool)
	if err != nil {
		return err
	}
	specs, err := loadProviderSpecs(ctx, pool, cfg.MasterKey, gov)
	if err != nil {
		return err
	}
	engine, engineErr := bifrostx.NewEngine(ctx, specs)
	if engineErr != nil {
		return engineErr
	}
	defer engine.Close()
	gov.SetEngine(engine)
	reloadRaw := func(ctx context.Context) error {
		next, err := loadProviderSpecs(ctx, pool, cfg.MasterKey, gov)
		if err != nil {
			return err
		}
		return engine.Reload(ctx, next)
	}
	watcher := infra.NewEngineConfigWatcher(pool, logger, initVer, 5*time.Second, reloadRaw)
	gov.SetOnConfigVersionBumped(func(ctx context.Context, newVer int64) {
		// 本机代理切换刚完成 applyEngineProxy；只有版本未被并发变更抢先时才 CAS 标记。
		if !watcher.MarkAppliedIfConsecutive(newVer-1, newVer) {
			if err := watcher.SyncIfNeeded(ctx); err != nil {
				logger.Warn("sync engine config after proxy switch failed", "error", err)
			}
		}
	})
	watcher.Start(ctx)
	gov.Start(ctx)
	logger.Info("provider engine loaded", "accounts", len(specs))
	authStore := auth.NewStore(pool)
	mailer := mail.NewService(pool, cfg.MasterKey)
	fxService := fx.NewService(pool, logger)
	alertsService := alerts.NewService(pool, mailer, cfg.MasterKey, logger)
	gov.SetAlerts(alertsService)
	alertsService.Start(ctx)
	alertsService.StartCostDetection(ctx)
	fxService.Start(ctx)
	draining := &atomic.Bool{}
	streams := dataplane.NewStreamTracker()
	handler := httpx.New(httpx.ServerDeps{
		Logger: logger, Pool: pool, Redis: redisClient, Engine: engine,
		FX: fxService, Auth: authStore, Mailer: mailer, Env: cfg.Env,
		MasterKey: cfg.MasterKey, APIKeyPepper: cfg.APIKeyPepper,
		Governance: gov, Alerts: alertsService,
		ReloadEngine: func(ctx context.Context) error {
			// 管理写节点先推进共享版本，再强制本机重建；其他副本由 NOTIFY/轮询收敛。
			if _, err := infra.BumpEngineConfigVersion(ctx, pool); err != nil {
				return err
			}
			return watcher.ForceReload(ctx)
		},
		RateLimitPerMin: cfg.RateLimitPerMin,
		BudgetFailOpen:  cfg.BudgetFailOpen,
		TrustedProxies:  cfg.TrustedProxies,
		Draining:        draining,
		Streams:         streams,
	})
	serverCtx, stopRequests := context.WithCancel(context.Background())
	defer stopRequests()
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      300 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 * 1024,
		BaseContext:       func(net.Listener) context.Context { return serverCtx },
	}
	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("omniflux listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
		serverErrors <- server.ListenAndServe()
	}()
	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.ShutdownDrainSeconds)*time.Second)
	defer cancel()
	logger.Info("omniflux shutting down", "drain_seconds", cfg.ShutdownDrainSeconds)
	if err := httpx.GracefulShutdown(drainCtx, server, draining, stopRequests, streams); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

// loadProviderSpecs 从数据库读取 active Provider 账号并解密凭据,构建上游引擎配置。
func loadProviderSpecs(ctx context.Context, pool *pgxpool.Pool, masterKey []byte, gov *governance.Manager) ([]bifrostx.ProviderSpec, error) {
	proxies, err := gov.ResolveAllActiveProxies(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := pool.Query(ctx, `
  SELECT a.id, a.provider, a.api_protocol, a.name, a.base_url, c.ciphertext
  FROM provider_accounts a
  JOIN provider_credentials c ON c.provider_account_id = a.id
  WHERE a.status = 'active'
 `)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	specs := []bifrostx.ProviderSpec{}
	for rows.Next() {
		var id uuid.UUID
		var provider, apiProtocol, name string
		var baseURL *string
		var ciphertext []byte
		if err := rows.Scan(&id, &provider, &apiProtocol, &name, &baseURL, &ciphertext); err != nil {
			return nil, err
		}
		plaintext, err := vault.Decrypt(masterKey, ciphertext)
		if err != nil {
			return nil, err
		}
		providerKey, err := bifrostx.MapProvider(provider)
		if err != nil {
			return nil, err
		}
		proxy := proxies[string(providerKey)]
		spec := bifrostx.ProviderSpec{
			Provider:    provider,
			APIProtocol: apiProtocol,
			AccountID:   id.String(),
			Name:        name,
			APIKey:      string(plaintext),
			ProxyType:   proxy.Type,
			ProxyURL:    proxy.URL,
		}
		if baseURL != nil {
			spec.BaseURL = *baseURL
		}
		specs = append(specs, spec)
	}
	return specs, rows.Err()
}
