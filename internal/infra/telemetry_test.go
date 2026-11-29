package infra

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	"github.com/inwinter04/omniflux/internal/config"
)

type traceCollector struct {
	server *httptest.Server
	mu     sync.Mutex
	paths  []string
	raw    [][]byte
}

func newTraceCollector(t *testing.T) *traceCollector {
	t.Helper()
	collector := &traceCollector{}
	collector.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		collector.mu.Lock()
		collector.paths = append(collector.paths, r.URL.Path)
		collector.raw = append(collector.raw, body)
		collector.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		payload, _ := proto.Marshal(&collectortrace.ExportTraceServiceResponse{})
		_, _ = w.Write(payload)
	}))
	t.Cleanup(collector.server.Close)
	return collector
}

func (c *traceCollector) snapshot() ([]string, [][]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.paths...), append([][]byte(nil), c.raw...)
}

func preserveTelemetryGlobals(t *testing.T) {
	t.Helper()
	provider := otel.GetTracerProvider()
	propagator := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(provider)
		otel.SetTextMapPropagator(propagator)
	})
}

func TestTelemetryWithoutEndpointCreatesLocalTraceIDs(t *testing.T) {
	preserveTelemetryGlobals(t)
	shutdown, enabled, err := InitTelemetry(t.Context(), config.Config{OTELServiceName: "omniflux", Env: "test"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("exporter enabled without endpoint")
	}
	_, span := otel.Tracer("test").Start(t.Context(), "local")
	if !span.SpanContext().IsValid() {
		t.Fatal("local SDK provider must create valid trace and span IDs")
	}
	span.End()
	if err := shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := shutdown(t.Context()); err != nil {
		t.Fatalf("second shutdown: %v", err)
	}
}

func TestTelemetryExportsOTLPHTTPWithoutSensitiveContent(t *testing.T) {
	tests := []struct {
		name     string
		endpoint func(string) string
		wantPath string
	}{
		{name: "HTTP URL", endpoint: func(url string) string { return url }, wantPath: "/v1/traces"},
		{name: "bare host", endpoint: func(url string) string { return strings.TrimPrefix(url, "http://") }, wantPath: "/v1/traces"},
		{name: "custom path", endpoint: func(url string) string { return url + "/custom/v1/traces" }, wantPath: "/custom/v1/traces"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			preserveTelemetryGlobals(t)
			collector := newTraceCollector(t)
			cfg := config.Config{
				OTLTEndpoint:    tt.endpoint(collector.server.URL),
				OTELServiceName: "omniflux-test",
				Env:             "test",
			}
			exporter, err := newOTLPHTTPExporter(t.Context(), cfg.OTLTEndpoint)
			if err != nil {
				t.Fatal(err)
			}
			shutdown, enabled, err := initTelemetry(t.Context(), cfg, slog.New(slog.DiscardHandler), exporter)
			if err != nil {
				t.Fatal(err)
			}
			if !enabled {
				t.Fatal("exporter disabled with endpoint")
			}
			_, span := otel.Tracer("test").Start(t.Context(), "export")
			span.SetAttributes(attribute.String("omniflux.outcome", "success"))
			span.End()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := shutdown(ctx); err != nil {
				t.Fatal(err)
			}

			paths, payloads := collector.snapshot()
			if len(paths) != 1 || paths[0] != tt.wantPath {
				t.Fatalf("collector paths = %v, want %s", paths, tt.wantPath)
			}
			if len(payloads) != 1 {
				t.Fatalf("payload count = %d", len(payloads))
			}
			for _, secret := range []string{"sensitive-prompt", "sensitive-response", "sk-test-secret"} {
				if strings.Contains(string(payloads[0]), secret) {
					t.Fatalf("exported payload contains %q", secret)
				}
			}
			var request collectortrace.ExportTraceServiceRequest
			if err := proto.Unmarshal(payloads[0], &request); err != nil {
				t.Fatal(err)
			}
			if len(request.ResourceSpans) != 1 {
				t.Fatalf("resource span count = %d", len(request.ResourceSpans))
			}
			attributes := request.ResourceSpans[0].Resource.Attributes
			if got := resourceString(attributes, "service.name"); got != "omniflux-test" {
				t.Fatalf("service.name = %q", got)
			}
			if got := resourceString(attributes, "deployment.environment.name"); got != "test" {
				t.Fatalf("deployment.environment.name = %q", got)
			}
		})
	}
}

func TestTelemetryEndpointValidation(t *testing.T) {
	if _, err := otlpHTTPOptions("https://collector:4318/v1/traces"); err != nil {
		t.Fatalf("HTTPS endpoint: %v", err)
	}
	if _, err := otlpHTTPOptions("grpc://collector:4318"); err == nil {
		t.Fatal("unsupported scheme accepted")
	}
}

func resourceString(attributes []*commonpb.KeyValue, key string) string {
	for _, item := range attributes {
		if item.Key == key {
			return item.Value.GetStringValue()
		}
	}
	return ""
}
