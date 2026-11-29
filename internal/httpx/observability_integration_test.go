package httpx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	io_prometheus_client "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/inwinter04/omniflux/internal/config"
	"github.com/inwinter04/omniflux/internal/dataplane"
	"github.com/inwinter04/omniflux/internal/infra"
)

func createObservabilityService(t *testing.T, env *integrationEnv, name string, upstreamURLs []string) (string, uuid.UUID) {
	t.Helper()
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/departments", map[string]any{"name": name + " Department"})
	assertAssetStatus(t, code, body, http.StatusOK)
	departmentID := assetDataMap(t, body)["id"].(string)
	projectID := createAssetTestProject(t, admin, departmentID, name+" Project")
	apiKey := createAssetTestKey(t, admin, projectID, name+" App", name+" Key")

	candidates := make([]any, 0, len(upstreamURLs))
	specs := make([]bifrostx.ProviderSpec, 0, len(upstreamURLs))
	for i, upstreamURL := range upstreamURLs {
		accountName := fmt.Sprintf("%s-upstream-%d", name, i+1)
		secret := fmt.Sprintf("sk-%s-secret-%d", name, i+1)
		code, body = doJSON(t, admin, http.MethodPost, "/api/v1/provider-accounts", map[string]any{
			"provider": "openai_compatible", "api_protocol": "openai_chat", "name": accountName,
			"base_url": upstreamURL, "api_key": secret,
		})
		assertAssetStatus(t, code, body, http.StatusOK)
		accountID := assetDataMap(t, body)["id"].(string)
		specs = append(specs, bifrostx.ProviderSpec{
			Provider: "openai_compatible", APIProtocol: "openai_chat", AccountID: accountID,
			Name: accountName, APIKey: secret, BaseURL: upstreamURL,
		})
		candidates = append(candidates, map[string]any{
			"provider_account_id": accountID, "upstream_model": fmt.Sprintf("%s-model-%d", name, i+1),
			"priority": i + 1, "weight": 1, "input_cost_per_million": 1.0, "output_cost_per_million": 1.0,
			"quality_score": 0.8, "capabilities": []string{"streaming"},
		})
	}
	if err := env.engine.Reload(t.Context(), specs); err != nil {
		t.Fatal(err)
	}
	code, body = doJSON(t, admin, http.MethodPost, "/api/v1/model-services", map[string]any{
		"name": name + "-service", "expose_router": true, "router_model_id": name + "-service", "candidates": candidates,
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	serviceID := uuid.MustParse(assetDataMap(t, body)["id"].(string))
	return apiKey, serviceID
}

func observabilityServerDeps(env *integrationEnv, logger *slog.Logger, redisClient *redis.Client, draining *atomic.Bool, streams *dataplane.StreamTracker) ServerDeps {
	return ServerDeps{
		Logger: logger, Pool: env.pool, Redis: redisClient, Engine: env.engine,
		Env: "test", MasterKey: bytes.Repeat([]byte{0x2a}, 32),
		APIKeyPepper: "integration-test-pepper-0123456789abcdef",
		Draining:     draining, Streams: streams,
	}
}

func newDataPlaneRequest(t *testing.T, baseURL, apiKey, model, prompt string, stream bool) *http.Request {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"model": model, "stream": stream,
		"messages": []any{map[string]any{"role": "user", "content": prompt}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req
}

func writeChatStream(t *testing.T, w http.ResponseWriter, r *http.Request, model string, delay time.Duration, waitForCancel bool) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	first, _ := json.Marshal(map[string]any{
		"id": "chatcmpl-stream", "object": "chat.completion.chunk", "created": 1, "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "stream-part"}}},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", first)
	w.(http.Flusher).Flush()
	if waitForCancel {
		<-r.Context().Done()
		return
	}
	time.Sleep(delay)
	usage, _ := json.Marshal(map[string]any{
		"id": "chatcmpl-stream", "object": "chat.completion.chunk", "created": 1, "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", usage)
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	w.(http.Flusher).Flush()
}

func TestIntegrationTelemetryAndMetricsContract(t *testing.T) {
	env := setupIntegration(t)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"message": "sensitive-response-marker sk-telemetry-contract-secret-1",
		}})
	}))
	defer primary.Close()
	streamUpstreamDone := &atomic.Int64{}
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			first, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-contract", "object": "chat.completion.chunk", "created": 1, "model": request.Model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "sensitive-response-marker"}}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", first)
			usage, _ := json.Marshal(map[string]any{
				"id": "chatcmpl-contract", "object": "chat.completion.chunk", "created": 1, "model": request.Model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", usage)
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			w.(http.Flusher).Flush()
			streamUpstreamDone.Store(time.Now().UnixNano())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-contract", "object": "chat.completion", "created": 1, "model": request.Model,
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{
				"role": "assistant", "content": "sensitive-response-marker",
			}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 8, "completion_tokens": 4, "total_tokens": 12},
		})
	}))
	defer secondary.Close()
	apiKey, _ := createObservabilityService(t, env, "telemetry-contract", []string{primary.URL, secondary.URL})

	collector := newHTTPXTraceCollector(t)
	loggerBuffer := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(loggerBuffer, nil))
	previousProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	telemetryShutdown, enabled, err := infra.InitTelemetry(t.Context(), config.Config{
		OTLTEndpoint: collector.server.URL, OTELServiceName: "omniflux-contract", Env: "test",
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("telemetry exporter disabled")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = telemetryShutdown(ctx)
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})

	redisClient := env.redis
	if redisClient == nil {
		redisClient = redis.NewClient(&redis.Options{Addr: fallbackRedisAddr})
		if err := redisClient.Ping(t.Context()).Err(); err != nil {
			_ = redisClient.Close()
			redisClient = nil
		} else {
			t.Cleanup(func() { _ = redisClient.Close() })
		}
	}
	handler := New(observabilityServerDeps(env, logger, redisClient, nil, dataplane.NewStreamTracker()))
	server := httptest.NewServer(handler)
	defer server.Close()

	req := newDataPlaneRequest(t, server.URL, apiKey, "telemetry-contract-service", "sensitive-prompt-marker", false)
	req.Header.Set("X-Request-ID", "telemetry-contract-request")
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	responseBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(responseBody, []byte("sensitive-response-marker")) {
		t.Fatalf("fallback response status=%d body=%s", resp.StatusCode, responseBody)
	}

	req = newDataPlaneRequest(t, server.URL, apiKey, "telemetry-contract-service", "stream contract", true)
	req.Header.Set("traceparent", "00-5bd2a6b7c1f54d2e9a30f7d6c84e2b19-6f0c3a1d9e2b4c5d-01")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	streamBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(streamBody, []byte("data: [DONE]")) {
		t.Fatalf("stream response status=%d body=%s", resp.StatusCode, streamBody)
	}

	resp, err = http.Get(server.URL + "/route-does-not-exist")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unmatched route status = %d", resp.StatusCode)
	}

	t.Run("rate_limit_429_metrics", func(t *testing.T) {
		if redisClient == nil {
			t.Skipf("集成测试被跳过: Redis is unavailable; skipping rate-limit metric contract")
		}
		if _, err := env.pool.Exec(t.Context(), `UPDATE api_keys SET rate_limit_per_min = 1 WHERE name = 'telemetry-contract Key'`); err != nil {
			t.Fatal(err)
		}
		rejected := false
		for range 4 {
			rateReq := newDataPlaneRequest(t, server.URL, apiKey, "telemetry-contract-service", "rate limit", false)
			rateResp, err := http.DefaultClient.Do(rateReq)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, rateResp.Body)
			_ = rateResp.Body.Close()
			if rateResp.StatusCode == http.StatusTooManyRequests {
				rejected = true
				break
			}
		}
		if !rejected {
			t.Fatal("rate-limited request did not return 429")
		}
		rateMetrics := scrapeMetricFamilies(t, server.URL)
		assertCounterWithLabels(t, rateMetrics, "omniflux_dataplane_rate_limit_rejected_total", map[string]string{"scope": "api_key"}, 1)
		assertCounterWithLabels(t, rateMetrics, "omniflux_http_requests_total", map[string]string{
			"method": http.MethodPost, "path": "/v1/*", "status": "429",
		}, 1)
	})

	metrics := scrapeMetricFamilies(t, server.URL)
	assertCounterWithLabels(t, metrics, "omniflux_http_requests_total", map[string]string{
		"method": http.MethodPost, "path": "/v1/chat/completions", "status": "200",
	}, 1)
	assertHistogramWithLabels(t, metrics, "omniflux_http_request_duration_seconds", map[string]string{
		"method": http.MethodPost, "path": "/v1/chat/completions",
	})
	assertCounterWithLabels(t, metrics, "omniflux_http_requests_total", map[string]string{
		"method": http.MethodGet, "path": "unmatched", "status": "404",
	}, 1)
	assertCounterWithLabels(t, metrics, "omniflux_dataplane_fallbacks_total", map[string]string{
		"protocol": "openai_chat", "from_provider": "openai", "to_provider": "openai", "reason": "server_error",
	}, 1)
	assertGaugeValue(t, metrics, "omniflux_dataplane_active_streams", 0)
	assertCounterWithLabels(t, metrics, "omniflux_dataplane_requests_total", map[string]string{"provider": "openai", "state": "success"}, 1)
	assertCounterWithLabels(t, metrics, "omniflux_dataplane_tokens_total", map[string]string{"provider": "openai", "state": "success", "type": "output"}, 1)
	assertCounterWithLabels(t, metrics, "omniflux_dataplane_cost_usd_total", map[string]string{"provider": "openai", "state": "success"}, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := telemetryShutdown(ctx); err != nil {
		t.Fatal(err)
	}
	paths, payloads := collector.snapshot()
	if len(payloads) == 0 {
		t.Fatal("collector received no spans")
	}
	for _, path := range paths {
		if path != "/v1/traces" {
			t.Fatalf("collector path = %q", path)
		}
	}
	spans := decodeTraceSpans(t, payloads)
	var root *tracepb.Span
	attempts := make([]*tracepb.Span, 0, 2)
	for _, span := range spans {
		if hex.EncodeToString(span.TraceId) != "4bf92f3577b34da6a3ce929d0e0e4736" {
			continue
		}
		switch span.Name {
		case "omniflux.http":
			root = span
		case "omniflux.upstream.attempt":
			attempts = append(attempts, span)
		}
	}
	if root == nil || len(attempts) != 2 {
		t.Fatalf("root=%v attempts=%d, want one root and two attempts", root != nil, len(attempts))
	}
	if got := spanString(root, "omniflux.request_id"); got != "telemetry-contract-request" {
		t.Fatalf("root request_id = %q", got)
	}
	if got := spanString(root, "http.route"); got != "/v1/chat/completions" {
		t.Fatalf("root route = %q", got)
	}
	outcomes := map[string]bool{}
	attemptRequestID := ""
	for _, span := range attempts {
		outcome := spanString(span, "omniflux.outcome")
		outcomes[outcome] = true
		if got := spanString(span, "omniflux.protocol"); got != "openai_chat" {
			t.Fatalf("attempt protocol = %q", got)
		}
		if got := spanString(span, "omniflux.service"); got != "telemetry-contract-service" {
			t.Fatalf("attempt service = %q", got)
		}
		id := spanString(span, "omniflux.request_id")
		if id == "" || (attemptRequestID != "" && id != attemptRequestID) {
			t.Fatalf("inconsistent attempt request IDs: %q and %q", attemptRequestID, id)
		}
		attemptRequestID = id
	}
	if !outcomes["failed"] || !outcomes["success"] {
		t.Fatalf("attempt outcomes = %v", outcomes)
	}

	var streamRoot *tracepb.Span
	var streamWinner *tracepb.Span
	for _, span := range spans {
		if hex.EncodeToString(span.TraceId) != "5bd2a6b7c1f54d2e9a30f7d6c84e2b19" {
			continue
		}
		switch span.Name {
		case "omniflux.http":
			streamRoot = span
		case "omniflux.upstream.attempt":
			if spanString(span, "omniflux.outcome") == "success" {
				streamWinner = span
			}
		}
	}
	if streamRoot == nil || streamWinner == nil {
		t.Fatalf("stream root=%v winner=%v, want root and successful winner attempt", streamRoot != nil, streamWinner != nil)
	}
	upstreamDone := streamUpstreamDone.Load()
	if upstreamDone == 0 || streamWinner.EndTimeUnixNano < uint64(upstreamDone) {
		t.Fatalf("winner ended before stream [DONE]: end=%d done=%d", streamWinner.EndTimeUnixNano, upstreamDone)
	}

	for _, secret := range []string{
		"sensitive-prompt-marker", "sensitive-response-marker", "sk-telemetry-contract-secret-1",
		"sk-telemetry-contract-secret-2", apiKey, "Bearer " + apiKey,
	} {
		for _, payload := range payloads {
			if bytes.Contains(payload, []byte(secret)) {
				t.Fatalf("OTLP payload contains sensitive marker %q", secret)
			}
		}
	}

	var requestLog map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(loggerBuffer.Bytes()))
	for scanner.Scan() {
		var entry map[string]any
		if json.Unmarshal(scanner.Bytes(), &entry) == nil && entry["request_id"] == "telemetry-contract-request" && entry["msg"] == "http request" {
			requestLog = entry
		}
	}
	if requestLog == nil {
		t.Fatal("missing correlated HTTP request log")
	}
	if requestLog["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" || requestLog["span_id"] != hex.EncodeToString(root.SpanId) {
		t.Fatalf("unexpected trace log fields: %v", requestLog)
	}
}

type httpxTraceCollector struct {
	server   *httptest.Server
	mu       sync.Mutex
	paths    []string
	payloads [][]byte
}

func newHTTPXTraceCollector(t *testing.T) *httpxTraceCollector {
	t.Helper()
	collector := &httpxTraceCollector{}
	collector.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := io.ReadAll(r.Body)
		collector.mu.Lock()
		collector.paths = append(collector.paths, r.URL.Path)
		collector.payloads = append(collector.payloads, payload)
		collector.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		response, _ := proto.Marshal(&collectortrace.ExportTraceServiceResponse{})
		_, _ = w.Write(response)
	}))
	t.Cleanup(collector.server.Close)
	return collector
}

func (c *httpxTraceCollector) snapshot() ([]string, [][]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.paths...), append([][]byte(nil), c.payloads...)
}

func decodeTraceSpans(t *testing.T, payloads [][]byte) []*tracepb.Span {
	t.Helper()
	var spans []*tracepb.Span
	for _, payload := range payloads {
		var request collectortrace.ExportTraceServiceRequest
		if err := proto.Unmarshal(payload, &request); err != nil {
			t.Fatal(err)
		}
		for _, resource := range request.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				spans = append(spans, scope.Spans...)
			}
		}
	}
	return spans
}

func spanAttribute(span *tracepb.Span, key string) *commonpb.KeyValue {
	for _, attribute := range span.Attributes {
		if attribute.Key == key {
			return attribute
		}
	}
	return nil
}

func spanString(span *tracepb.Span, key string) string {
	attribute := spanAttribute(span, key)
	if attribute == nil {
		return ""
	}
	return attribute.Value.GetStringValue()
}

func scrapeMetricFamilies(t *testing.T, baseURL string) map[string]*io_prometheus_client.MetricFamily {
	t.Helper()
	resp, err := http.Get(baseURL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	parser := expfmt.TextParser{}
	families, err := parser.TextToMetricFamilies(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return families
}

func metricWithLabels(family *io_prometheus_client.MetricFamily, labels map[string]string) *io_prometheus_client.Metric {
	if family == nil {
		return nil
	}
	for _, metric := range family.Metric {
		matched := true
		for key, want := range labels {
			found := false
			for _, label := range metric.Label {
				if label.GetName() == key && label.GetValue() == want {
					found = true
					break
				}
			}
			if !found {
				matched = false
				break
			}
		}
		if matched {
			return metric
		}
	}
	return nil
}

func assertCounterWithLabels(t *testing.T, families map[string]*io_prometheus_client.MetricFamily, name string, labels map[string]string, minimum float64) {
	t.Helper()
	metric := metricWithLabels(families[name], labels)
	if metric == nil || metric.Counter.GetValue() < minimum {
		t.Fatalf("metric %s labels=%v value=%v, want >= %f; family=%v", name, labels, metric, minimum, families[name])
	}
}

func assertHistogramWithLabels(t *testing.T, families map[string]*io_prometheus_client.MetricFamily, name string, labels map[string]string) {
	t.Helper()
	metric := metricWithLabels(families[name], labels)
	if metric == nil || metric.Histogram.GetSampleCount() == 0 {
		t.Fatalf("histogram %s labels=%v has no samples", name, labels)
	}
}

func assertGaugeValue(t *testing.T, families map[string]*io_prometheus_client.MetricFamily, name string, want float64) {
	t.Helper()
	family := families[name]
	if family == nil || len(family.Metric) == 0 || family.Metric[0].Gauge.GetValue() != want {
		t.Fatalf("gauge %s = %v, want %f", name, family, want)
	}
}
