package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/inwinter04/omniflux/internal/app"
	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/inwinter04/omniflux/internal/bootstrap"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/dataplane"
	"github.com/inwinter04/omniflux/internal/fx"
	"github.com/inwinter04/omniflux/internal/governance"
	"github.com/inwinter04/omniflux/internal/infra"
	"github.com/inwinter04/omniflux/internal/mail"
	"github.com/inwinter04/omniflux/internal/vault"
)

type multiReplica struct {
	srv     *httptest.Server
	pool    *pgxpool.Pool
	engine  *bifrostx.Engine
	gov     *governance.Manager
	watcher *infra.EngineConfigWatcher
}

type multiUpstream struct {
	calls atomic.Int32
	keys  sync.Map
}

func multiJSON(t *testing.T, client *http.Client, base, method, path string, payload any) (int, map[string]any) {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", path, err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		t.Fatalf("build %s: %v", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	envelope := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode %s %s: %v", method, path, err)
	}
	return resp.StatusCode, envelope
}

func multiDataJSON(t *testing.T, base, apiKey, path string, payload any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal data request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build data request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("data request: %v", err)
	}
	defer resp.Body.Close()
	envelope := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode data request: %v", err)
	}
	return resp.StatusCode, envelope
}
func multiAdmin(t *testing.T, base string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	client := &http.Client{Jar: jar}
	code, body := multiJSON(t, client, base, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"email": "multi-admin@test.local", "password": "multi-admin-password-123456"})
	if code != http.StatusOK {
		t.Fatalf("login status=%d body=%v", code, body)
	}
	return client
}

func startForwardProxy(t *testing.T, calls *atomic.Int32, targetBase string) *httptest.Server {
	t.Helper()
	transport := &http.Transport{}
	proxyClient := &http.Client{Transport: transport}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Bifrost 对 HTTP/HTTPS 上游都通过 CONNECT 建隧道；mock 必须支持双向转发。
		if r.Method == http.MethodConnect {
			target := r.URL.Host
			if _, _, err := net.SplitHostPort(target); err != nil {
				target = net.JoinHostPort(target, "80")
			}
			upstreamConn, err := net.Dial("tcp", target)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				_ = upstreamConn.Close()
				http.Error(w, "proxy does not support hijacking", http.StatusInternalServerError)
				return
			}
			clientConn, clientBuf, err := hijacker.Hijack()
			if err != nil {
				_ = upstreamConn.Close()
				return
			}
			_, _ = clientBuf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
			_ = clientBuf.Flush()
			closed := make(chan struct{}, 2)
			go func() {
				_, _ = io.Copy(upstreamConn, clientBuf)
				_ = upstreamConn.Close()
				closed <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(clientConn, upstreamConn)
				_ = clientConn.Close()
				closed <- struct{}{}
			}()
			<-closed
			<-closed
			return
		}
		// 兼容普通 proxy 绝对 URI 请求。
		outReq := r.Clone(r.Context())
		outReq.RequestURI = ""
		outReq.RequestURI = ""
		outResp, err := proxyClient.Do(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer outResp.Body.Close()
		for key, values := range outResp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(outResp.StatusCode)
		_, _ = io.Copy(w, outResp.Body)
	}))
}
func loadMultiProviderSpecs(ctx context.Context, pool *pgxpool.Pool, masterKey []byte, gov *governance.Manager) ([]bifrostx.ProviderSpec, error) {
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
			Provider: provider, APIProtocol: apiProtocol, AccountID: id.String(), Name: name,
			APIKey: string(plaintext), ProxyType: proxy.Type, ProxyURL: proxy.URL,
		}
		if baseURL != nil {
			spec.BaseURL = *baseURL
		}
		specs = append(specs, spec)
	}
	return specs, rows.Err()
}
func startMultiReplica(t *testing.T, ctx context.Context, dbURL string, redisClient *redis.Client, logger *slog.Logger) *multiReplica {
	t.Helper()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("replica pool: %v", err)
	}
	t.Cleanup(pool.Close)
	// 清理时先取消 watcher/后台 scheduler，让其释放专用连接，pool.Close 才不会等待。
	watchCtx, cancelWatch := context.WithCancel(ctx)
	t.Cleanup(cancelWatch)
	masterKey := bytes.Repeat([]byte{0x2b}, 32)
	gov := governance.NewManager(pool, masterKey, logger, nil)
	initVer, err := infra.CurrentEngineConfigVersion(ctx, pool)
	if err != nil {
		t.Fatalf("initial config version: %v", err)
	}
	specs, err := loadMultiProviderSpecs(ctx, pool, masterKey, gov)
	if err != nil {
		t.Fatalf("load specs: %v", err)
	}
	engine, err := bifrostx.NewEngine(ctx, specs)
	if err != nil {
		t.Fatalf("replica engine: %v", err)
	}
	t.Cleanup(engine.Close)
	gov.SetEngine(engine)
	reloadRaw := func(ctx context.Context) error {
		next, err := loadMultiProviderSpecs(ctx, pool, masterKey, gov)
		if err != nil {
			return err
		}
		return engine.Reload(ctx, next)
	}
	watcher := infra.NewEngineConfigWatcher(pool, logger, initVer, 20*time.Millisecond, reloadRaw)
	gov.SetOnConfigVersionBumped(func(ctx context.Context, newVer int64) {
		if !watcher.MarkAppliedIfConsecutive(newVer-1, newVer) {
			if err := watcher.SyncIfNeeded(ctx); err != nil {
				logger.Warn("multi-instance config sync failed", "error", err)
			}
		}
	})
	watcher.Start(watchCtx)
	gov.Start(watchCtx)
	fxService := fx.NewService(pool, logger)
	handler := New(ServerDeps{
		Logger: logger, Pool: pool, Redis: redisClient, Engine: engine, FX: fxService,
		Auth: auth.NewStore(pool), Mailer: mail.NewService(pool, masterKey), Env: "development",
		MasterKey: masterKey, APIKeyPepper: "multi-instance-pepper-0123456789abcdef",
		Governance: gov,
		ReloadEngine: func(ctx context.Context) error {
			if _, err := infra.BumpEngineConfigVersion(ctx, pool); err != nil {
				return err
			}
			return watcher.ForceReload(ctx)
		},
		RateLimitPerMin: 1000,
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &multiReplica{srv: srv, pool: pool, engine: engine, gov: gov, watcher: watcher}
}

func waitForConfigConvergence(t *testing.T, watcher *infra.EngineConfigWatcher, target int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if watcher.AppliedVersion() >= target {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("replica did not converge to version %d in 2s; applied=%d", target, watcher.AppliedVersion())
}

func TestMultiInstanceReplicaConsistency(t *testing.T) {
	dbURL := os.Getenv(integrationDBEnv)
	if dbURL == "" {
		t.Skipf("集成测试被跳过: %s not set", integrationDBEnv)
	}
	redisAddr := os.Getenv("OMNIFLUX_TEST_REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = fallbackRedisAddr
	}
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("setup pool: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		t.Fatalf("reset schema: %v", err)
	}
	mdb, err := infra.NewMigrationDB(dbURL)
	if err != nil {
		t.Fatalf("migration db: %v", err)
	}
	if err := app.Migrate(ctx, logger, mdb); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mdb.Close()
	cfg := config.Config{
		Env: "development", DatabaseURL: dbURL,
		BootstrapEmail: "multi-admin@test.local", BootstrapPassword: "multi-admin-password-123456",
		MasterKey: bytes.Repeat([]byte{0x2b}, 32), APIKeyPepper: "multi-instance-pepper-0123456789abcdef",
	}
	if err := bootstrap.Seed(ctx, logger, pool, cfg); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	redisClient := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer redisClient.Close()
	if err := redisClient.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis: %v", err)
	}
	redisClient.FlushDB(ctx)

	replicaA := startMultiReplica(t, ctx, dbURL, redisClient, logger)
	replicaB := startMultiReplica(t, ctx, dbURL, redisClient, logger)
	adminA := multiAdmin(t, replicaA.srv.URL)

	// ---- 1) A 写入 Provider 配置，B 不收任何管理请求，只通过配置版本同步。 ----
	var upstreamCalls atomic.Int32
	upstreamKeys := make(chan string, 20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := upstreamCalls.Add(1)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		upstreamKeys <- key
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("chatcmpl-%d", n), "object": "chat.completion", "created": 1, "model": "multi-mock",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": fmt.Sprintf("ok-%d", n)}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
		})
	}))
	defer upstream.Close()

	code, body := multiJSON(t, adminA, replicaA.srv.URL, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "openai_compatible", "name": "multi-account", "base_url": upstream.URL, "api_key": "sk-replica-key-v1",
	})
	if code != http.StatusOK {
		t.Fatalf("create account status=%d body=%v", code, body)
	}
	accountID := body["data"].(map[string]any)["id"].(string)
	code, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": "multi-service", "candidates": []any{map[string]any{
			"provider_account_id": accountID, "upstream_model": "multi-mock", "priority": 1, "weight": 1,
			"input_cost_per_million": 10, "output_cost_per_million": 20, "quality_score": 0.8,
		}},
	})
	if code != http.StatusOK {
		t.Fatalf("create service status=%d body=%v", code, body)
	}
	waitForConfigConvergence(t, replicaB.watcher, replicaA.watcher.AppliedVersion())

	_, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodGet, "/api/v1/departments", nil)
	deptID := body["data"].([]any)[0].(map[string]any)["id"].(string)
	_, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPost, "/api/v1/projects", map[string]string{"name": "multi-project", "department_id": deptID})
	projectID := body["data"].(map[string]any)["id"].(string)
	_, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPost, "/api/v1/applications", map[string]string{"name": "multi-app", "project_id": projectID})
	appID := body["data"].(map[string]any)["id"].(string)
	code, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "multi-key", "project_id": projectID, "application_id": appID, "rate_limit_per_min": 1000,
	})
	if code != http.StatusOK {
		t.Fatalf("create key status=%d body=%v", code, body)
	}
	plainKey := body["data"].(map[string]any)["key"].(string)
	if plainKey == "" {
		t.Fatal("created API key is empty")
	}

	callReplicaB := func() (int, map[string]any) {
		payload := map[string]any{"model": "multi-mock", "messages": []any{map[string]string{"role": "user", "content": "hello"}}}
		return multiDataJSON(t, replicaB.srv.URL, plainKey, "/v1/chat/completions", payload)
	}
	code, body = callReplicaB()
	if code != http.StatusOK {
		t.Fatalf("replica B first chat status=%d body=%v", code, body)
	}
	if got := <-upstreamKeys; got != "sk-replica-key-v1" {
		t.Fatalf("first upstream key=%q", got)
	}

	code, body = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPatch, "/api/v1/provider-accounts/"+accountID,
		map[string]any{"name": "multi-account", "api_key": "sk-replica-key-v2"})
	if code != http.StatusOK {
		t.Fatalf("rotate key status=%d body=%v", code, body)
	}
	waitForConfigConvergence(t, replicaB.watcher, replicaA.watcher.AppliedVersion())
	deadline := time.Now().Add(2 * time.Second)
	var rotated bool
	for time.Now().Before(deadline) {
		code, body = callReplicaB()
		if code == http.StatusOK {
			if got := <-upstreamKeys; got == "sk-replica-key-v2" {
				rotated = true
				break
			}
			continue
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !rotated {
		t.Fatalf("replica B did not use rotated key; last=%d %v", code, body)
	}

	code, _ = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPatch, "/api/v1/provider-accounts/"+accountID+"/status", map[string]any{"status": "disabled"})
	if code != http.StatusOK {
		t.Fatalf("disable account status=%d body=%v", code, body)
	}
	waitForConfigConvergence(t, replicaB.watcher, replicaA.watcher.AppliedVersion())
	deadline = time.Now().Add(2 * time.Second)
	var disabled bool
	for time.Now().Before(deadline) {
		code, body = callReplicaB()
		errBody := body["error"].(map[string]any)
		if code == http.StatusNotFound && errBody["reason"] == "model_not_found" {
			disabled = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !disabled {
		t.Fatalf("replica B still served disabled account; status=%d body=%v", code, body)
	}

	// ---- 2) 两个实例并发手动切换同一 provider 的活跃代理。 ----
	// 重新启用第一段测试禁用的账号，使代理切换可以用真实数据面请求验证。
	code, _ = multiJSON(t, adminA, replicaA.srv.URL, http.MethodPatch, "/api/v1/provider-accounts/"+accountID+"/status", map[string]any{"status": "active"})
	if code != http.StatusOK {
		t.Fatalf("re-enable account status=%d body=%v", code, body)
	}
	waitForConfigConvergence(t, replicaB.watcher, replicaA.watcher.AppliedVersion())

	// 两个本地 HTTP proxy 都转发到同一 mock upstream，用独立计数证明副本实际出口。
	var proxyACalls, proxyBCalls atomic.Int32
	targetURL := upstream.URL
	proxyA := startForwardProxy(t, &proxyACalls, targetURL)
	defer proxyA.Close()
	proxyB := startForwardProxy(t, &proxyBCalls, targetURL)
	defer proxyB.Close()

	proxyAID := uuid.New()
	proxyBID := uuid.New()
	proxyCipherA, err := vault.Encrypt(cfg.MasterKey, []byte(proxyA.URL))
	if err != nil {
		t.Fatalf("encrypt proxy a: %v", err)
	}
	proxyCipherB, err := vault.Encrypt(cfg.MasterKey, []byte(proxyB.URL))
	if err != nil {
		t.Fatalf("encrypt proxy b: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO platform_proxies(id, name, proxy_type, proxy_ciphertext, proxy_key_id, enabled)
		VALUES ($1,'multi-proxy-a','http',$2,'multi-key',true), ($3,'multi-proxy-b','http',$4,'multi-key',true)
	`, proxyAID, proxyCipherA, proxyBID, proxyCipherB)
	if err != nil {
		t.Fatalf("seed proxies: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO platform_proxy_providers(provider_key, proxy_id, priority, enabled)
		VALUES ('openai',$1,1,true),('openai',$2,2,true)
	`, proxyAID, proxyBID)
	if err != nil {
		t.Fatalf("seed bindings: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO proxy_health_states(provider_key, proxy_id, status, consecutive_successes, healthy_since, last_checked_at)
		VALUES ('openai',$1,'healthy',3,now(),now()),('openai',$2,'healthy',3,now(),now())
	`, proxyAID, proxyBID)
	if err != nil {
		t.Fatalf("seed health: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_proxy_states(provider_key, active_proxy_id, last_switched_at)
		VALUES ('openai',$1,now() - interval '1 hour')
	`, proxyAID)
	if err != nil {
		t.Fatalf("seed active proxy: %v", err)
	}

	var switchWg sync.WaitGroup
	switchErrs := make(chan error, 2)
	for _, replica := range []*multiReplica{replicaA, replicaB} {
		replicaGov := replica.gov
		switchWg.Add(1)
		go func() {
			defer switchWg.Done()
			_, err := replicaGov.ManualSwitchProxy(ctx, "openai", proxyBID, "multi-instance-cas")
			switchErrs <- err
		}()
	}
	switchWg.Wait()
	close(switchErrs)
	for err := range switchErrs {
		if err != nil {
			t.Fatalf("manual proxy switch: %v", err)
		}
	}
	waitForConfigConvergence(t, replicaB.watcher, replicaA.watcher.AppliedVersion())
	var eventCount int
	var activeID uuid.NullUUID
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM proxy_failover_events WHERE provider_key='openai' AND to_proxy_id=$1`, proxyBID).Scan(&eventCount); err != nil {
		t.Fatalf("count failover events: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT active_proxy_id FROM provider_proxy_states WHERE provider_key='openai'`).Scan(&activeID); err != nil {
		t.Fatalf("read active proxy: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("proxy switch event count=%d, want 1", eventCount)
	}
	if !activeID.Valid || activeID.UUID != proxyBID {
		t.Fatalf("active proxy=%v, want %s", activeID, proxyBID)
	}

	// 分别打到 A/B，必须都成功；且流量只出现在新 Proxy B 的计数中。
	proxyCallReplica := func(base string) (int, map[string]any) {
		payload := map[string]any{"model": "multi-mock", "messages": []any{map[string]string{"role": "user", "content": "proxy-check"}}}
		return multiDataJSON(t, base, plainKey, "/v1/chat/completions", payload)
	}
	code, body = proxyCallReplica(replicaA.srv.URL)
	if code != http.StatusOK {
		t.Fatalf("replica A proxied chat status=%d body=%v", code, body)
	}
	code, body = proxyCallReplica(replicaB.srv.URL)
	if code != http.StatusOK {
		t.Fatalf("replica B proxied chat status=%d body=%v", code, body)
	}
	if proxyBCalls.Load() < 2 {
		t.Fatalf("new proxy B call count=%d, want >=2", proxyBCalls.Load())
	}
	if proxyACalls.Load() != 0 {
		t.Fatalf("old proxy A call count=%d, want 0", proxyACalls.Load())
	}
	// ---- 3) 两个独立数据面 CandidateBreaker 共享 Redis，并发失败与半开限额跨实例收敛。 ----
	breakerID := uuid.New()
	_ = redisClient.Del(ctx, "omniflux:cb:v2:"+breakerID.String()).Err()
	breakerA := dataplane.NewCandidateBreaker(redisClient)
	breakerB := dataplane.NewCandidateBreaker(redisClient)
	cbCfg := dataplane.DefaultCircuitBreakerPolicy()
	cbCfg.FailureThreshold = 8
	cbCfg.CooldownSeconds = 5
	cbCfg.HalfOpenMaxCalls = 3
	cbRp := dataplane.DefaultRetryPolicy()
	var failureWg sync.WaitGroup
	for i := 0; i < 16; i++ {
		breaker := breakerA
		if i%2 == 1 {
			breaker = breakerB
		}
		failureWg.Add(1)
		go func() {
			defer failureWg.Done()
			breaker.RecordFailure(ctx, breakerID.String(), 500, "upstream_error", "", cbRp, cbCfg)
		}()
	}
	failureWg.Wait()
	fields, err := redisClient.HGetAll(ctx, "omniflux:cb:v2:"+breakerID.String()).Result()
	if err != nil {
		t.Fatalf("read shared breaker: %v", err)
	}
	if fields["state"] != "open" || fields["failures"] != "16" {
		t.Fatalf("shared breaker fields=%v", fields)
	}
	if breakerA.States(ctx, []uuid.UUID{breakerID}, cbCfg)[breakerID].Open != true {
		t.Fatalf("replica A did not see shared open circuit")
	}
	if breakerB.States(ctx, []uuid.UUID{breakerID}, cbCfg)[breakerID].Open != true {
		t.Fatalf("replica B did not see shared open circuit")
	}
	if err := redisClient.HSet(ctx, "omniflux:cb:v2:"+breakerID.String(), "cooldown_until_ms", time.Now().Add(-time.Millisecond).UnixMilli()).Err(); err != nil {
		t.Fatalf("expire shared breaker: %v", err)
	}

	var acquireWg sync.WaitGroup
	var inflight, maxInflight atomic.Int32
	for i := 0; i < 16; i++ {
		breaker := breakerA
		if i%2 == 1 {
			breaker = breakerB
		}
		acquireWg.Add(1)
		go func() {
			defer acquireWg.Done()
			allowed, isHalf := breaker.TryAcquireAttempt(ctx, breakerID.String(), cbCfg)
			if !allowed {
				return
			}
			if !isHalf {
				t.Errorf("half-open acquire returned isHalf=false")
				return
			}
			now := inflight.Add(1)
			for {
				old := maxInflight.Load()
				if now <= old || maxInflight.CompareAndSwap(old, now) {
					break
				}
			}
			// 先减本地计数再归还 Redis 名额：名额一旦归还，其他副本可立即拿到，
			// 若此时本地计数还没减，就会把已归还的探测和新探测重复计入。
			inflight.Add(-1)
			breaker.ReleaseHalfOpen(context.WithoutCancel(ctx), breakerID.String())
		}()
	}
	acquireWg.Wait()
	if maxInflight.Load() > int32(cbCfg.HalfOpenMaxCalls) {
		t.Fatalf("half-open max inflight=%d, want <= %d", maxInflight.Load(), cbCfg.HalfOpenMaxCalls)
	}
	breakerA.RecordSuccess(ctx, breakerID.String())
	if exists, _ := redisClient.Exists(ctx, "omniflux:cb:v2:"+breakerID.String()).Result(); exists != 0 {
		t.Fatalf("shared breaker success did not delete key")
	}
}
func TestEmbeddingsFallbackDoesNotBypassCircuit(t *testing.T) {
	// 该用例需要真实共享 Redis 熔断；未注入地址时 setupIntegration 保持本地回退行为。
	env := setupIntegration(t)
	if env.redis == nil {
		t.Skip("集成测试被跳过: Redis unavailable; skip shared circuit fallback test")
	}
	var secondaryCalls atomic.Int32
	failUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"primary failed"}}`))
	}))
	defer failUpstream.Close()
	successUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []any{map[string]any{
				"object": "embedding", "index": 0, "embedding": []float64{0.1, 0.2},
			}},
			"usage": map[string]any{"prompt_tokens": 3, "total_tokens": 3},
		})
	}))
	defer successUpstream.Close()

	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "openai_compatible", "name": "embedding-open-primary", "base_url": failUpstream.URL,
		"api_key": "sk-embedding-primary",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	primaryAccount := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
		"provider": "openai_compatible", "name": "embedding-open-secondary", "base_url": successUpstream.URL,
		"api_key": "sk-embedding-secondary",
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	secondaryAccount := assetDataMap(t, body)["id"].(string)

	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": "embedding-open-circuit", "candidates": []any{
			map[string]any{
				"provider_account_id": primaryAccount, "upstream_model": "embedding-mock",
				"priority": 1, "weight": 1, "input_cost_per_million": 10, "output_cost_per_million": 10,
				"quality_score": 0.8,
			},
			map[string]any{
				"provider_account_id": secondaryAccount, "upstream_model": "embedding-mock",
				"priority": 1, "weight": 1, "input_cost_per_million": 20, "output_cost_per_million": 20,
				"quality_score": 0.8,
			},
		},
	})
	assertAssetStatus(t, code, body, http.StatusOK)

	var primaryCandidate string
	err := env.pool.QueryRow(t.Context(), `
		SELECT mc.id
		FROM model_candidates mc
		JOIN model_services ms ON ms.id = mc.model_service_id
		WHERE mc.provider_account_id = $1 AND ms.name = 'embedding-open-circuit'
	`, primaryAccount).Scan(&primaryCandidate)
	if err != nil {
		t.Fatalf("load primary candidate: %v", err)
	}
	var secondaryCandidate string
	err = env.pool.QueryRow(t.Context(), `
		SELECT mc.id
		FROM model_candidates mc
		JOIN model_services ms ON ms.id = mc.model_service_id
		WHERE mc.provider_account_id = $1 AND ms.name = 'embedding-open-circuit'
	`, secondaryAccount).Scan(&secondaryCandidate)
	if err != nil {
		t.Fatalf("load secondary candidate: %v", err)
	}

	breaker := dataplane.NewCandidateBreaker(env.redis)
	cbCfg := dataplane.DefaultCircuitBreakerPolicy()
	cbCfg.FailureThreshold = 1
	breaker.RecordFailure(t.Context(), primaryCandidate, http.StatusBadGateway, "primary_failed", "", dataplane.DefaultRetryPolicy(), cbCfg)
	breaker.RecordFailure(t.Context(), secondaryCandidate, http.StatusBadGateway, "secondary_open", "", dataplane.DefaultRetryPolicy(), cbCfg)
	if !breaker.States(t.Context(), []uuid.UUID{uuid.MustParse(primaryCandidate), uuid.MustParse(secondaryCandidate)}, dataplane.DefaultCircuitBreakerPolicy())[uuid.MustParse(primaryCandidate)].Open {
		t.Fatalf("primary candidate is not open")
	}

	_, body = doJSON(t, admin, http.MethodGet, "/api/v1/departments", nil)
	deptID := body["data"].([]any)[0].(map[string]any)["id"].(string)
	_, body = doJSON(t, admin, http.MethodPost, "/api/v1/projects", map[string]string{"name": "embedding-open-project", "department_id": deptID})
	projectID := assetDataMap(t, body)["id"].(string)
	_, body = doJSON(t, admin, http.MethodPost, "/api/v1/applications", map[string]string{"name": "embedding-open-app", "project_id": projectID})
	applicationID := assetDataMap(t, body)["id"].(string)
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/api-keys", map[string]any{
		"name": "embedding-open-key", "project_id": projectID, "application_id": applicationID,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	apiKey := assetDataMap(t, body)["key"].(string)

	code, raw := doDataJSON(t, http.MethodPost, "/v1/embeddings", map[string]any{
		"model": "embedding-mock", "input": []string{"blocked"},
	}, apiKey)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("embeddings status=%d raw=%#v", code, raw)
	}
	errObj := raw.(map[string]any)["error"].(map[string]any)
	if errObj["code"] != "circuit_breaker_saturated" {
		t.Fatalf("error code=%v, want circuit_breaker_saturated", errObj["code"])
	}
	if secondaryCalls.Load() != 0 {
		t.Fatalf("open fallback was called %d times, want 0", secondaryCalls.Load())
	}
}
