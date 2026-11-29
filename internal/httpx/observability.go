package httpx

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

var (
	metricHTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "omniflux_http_requests_total",
		Help: "Total HTTP requests by route, method, and status",
	}, []string{"method", "path", "status"})

	metricHTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "omniflux_http_request_duration_seconds",
		Help:    "HTTP request duration in seconds by route and method",
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
	}, []string{"method", "path"})
)

func observabilityMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		ctx := otel.GetTextMapPropagator().Extract(req.Context(), propagation.HeaderCarrier(req.Header))
		ctx, span := otel.Tracer("github.com/inwinter04/omniflux/httpx").Start(ctx, "omniflux.http",
			trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		req = req.WithContext(ctx)

		sw := middleware.NewWrapResponseWriter(w, req.ProtoMajor)
		next.ServeHTTP(sw, req)

		status := sw.Status()
		if status == 0 {
			status = http.StatusOK
		}
		route := chi.RouteContext(req.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}
		requestID := middleware.GetReqID(req.Context())
		span.SetAttributes(
			attribute.String("http.request.method", req.Method),
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", status),
			attribute.String("omniflux.request_id", requestID),
		)
		if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, fmt.Sprintf("HTTP %d", status))
		}
		metricHTTPRequestsTotal.WithLabelValues(req.Method, route, strconv.Itoa(status)).Inc()
		metricHTTPRequestDuration.WithLabelValues(req.Method, route).Observe(time.Since(start).Seconds())

		if logger != nil {
			attrs := []any{
				"method", req.Method,
				"path", req.URL.Path,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", requestID,
			}
			if spanContext := span.SpanContext(); spanContext.IsValid() {
				attrs = append(attrs, "trace_id", spanContext.TraceID().String(), "span_id", spanContext.SpanID().String())
			}
			logger.Info("http request", attrs...)
		}
	})
}
