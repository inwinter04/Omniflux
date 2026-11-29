package infra

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/inwinter04/omniflux/internal/config"
)

// InitTelemetry 注册全局 W3C 上下文传播器，并按配置启用 OTLP/HTTP Trace 导出。
func InitTelemetry(ctx context.Context, cfg config.Config, logger *slog.Logger) (func(context.Context) error, bool, error) {
	return initTelemetry(ctx, cfg, logger, nil)
}

func initTelemetry(ctx context.Context, cfg config.Config, logger *slog.Logger, exporter sdktrace.SpanExporter) (func(context.Context) error, bool, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	serviceName := strings.TrimSpace(cfg.OTELServiceName)
	if serviceName == "" {
		serviceName = "omniflux"
	}
	res := resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
		semconv.DeploymentEnvironmentNameKey.String(cfg.Env),
	)
	enabled := strings.TrimSpace(cfg.OTLTEndpoint) != ""
	if enabled && exporter == nil {
		var err error
		exporter, err = newOTLPHTTPExporter(ctx, cfg.OTLTEndpoint)
		if err != nil {
			return nil, false, err
		}
	}

	options := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if enabled {
		options = append(options, sdktrace.WithBatcher(exporter))
	}
	provider := sdktrace.NewTracerProvider(options...)
	otel.SetTracerProvider(provider)

	var once sync.Once
	var shutdownErr error
	shutdown := func(ctx context.Context) error {
		once.Do(func() {
			shutdownErr = provider.Shutdown(ctx)
		})
		return shutdownErr
	}
	if logger != nil {
		logger.Info("telemetry initialized", "enabled", enabled, "service_name", serviceName)
	}
	return shutdown, enabled, nil
}

func newOTLPHTTPExporter(ctx context.Context, endpoint string) (sdktrace.SpanExporter, error) {
	options, err := otlpHTTPOptions(endpoint)
	if err != nil {
		return nil, err
	}
	exporter, err := otlptracehttp.New(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP HTTP trace exporter: %w", err)
	}
	return exporter, nil
}

func otlpHTTPOptions(endpoint string) ([]otlptracehttp.Option, error) {
	value := strings.TrimSpace(endpoint)
	if value == "" {
		return nil, fmt.Errorf("OTLP endpoint is empty")
	}
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("parse OTLP endpoint: %w", err)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("OTLP endpoint must include host and port")
	}

	options := []otlptracehttp.Option{otlptracehttp.WithEndpoint(parsed.Host)}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		options = append(options, otlptracehttp.WithInsecure())
	case "https":
	default:
		return nil, fmt.Errorf("unsupported OTLP endpoint scheme %q", parsed.Scheme)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		options = append(options, otlptracehttp.WithURLPath(parsed.Path))
	}
	return options, nil
}
