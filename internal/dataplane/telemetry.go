package dataplane

import (
	"context"
	"net/http"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type upstreamTraceContextKey struct{}

type upstreamTraceMetadata struct {
	requestID string
	protocol  string
}

func withUpstreamTraceMetadata(ctx context.Context, requestID, protocol string) context.Context {
	return context.WithValue(ctx, upstreamTraceContextKey{}, upstreamTraceMetadata{requestID: requestID, protocol: protocol})
}

func upstreamMetadata(ctx context.Context) upstreamTraceMetadata {
	metadata, _ := ctx.Value(upstreamTraceContextKey{}).(upstreamTraceMetadata)
	return metadata
}

type upstreamAttemptSpan struct {
	span trace.Span
	once sync.Once
}

func startUpstreamAttempt(ctx context.Context, svc resolvedService, cand candidate, attemptIndex, retryIndex int) (context.Context, *upstreamAttemptSpan) {
	metadata := upstreamMetadata(ctx)
	ctx, span := otel.Tracer("github.com/inwinter04/omniflux/dataplane").Start(ctx, "omniflux.upstream.attempt",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("omniflux.request_id", metadata.requestID),
			attribute.String("omniflux.protocol", metadata.protocol),
			attribute.String("omniflux.service", svc.Name),
			attribute.String("omniflux.candidate_id", cand.ID),
			attribute.String("omniflux.provider", logicalProviderName(cand.Provider)),
			attribute.String("omniflux.upstream_model", cand.UpstreamModel),
			attribute.Int("omniflux.attempt_index", attemptIndex),
			attribute.Int("omniflux.retry_index", retryIndex),
		))
	return ctx, &upstreamAttemptSpan{span: span}
}

func (a *upstreamAttemptSpan) finish(record AttemptRecord, usage usageSnapshot) {
	if a == nil || a.span == nil {
		return
	}
	a.once.Do(func() {
		a.span.SetAttributes(attribute.String("omniflux.outcome", record.Outcome))
		if record.StatusCode != 0 {
			a.span.SetAttributes(attribute.Int("http.response.status_code", record.StatusCode))
		}
		if usage.hasTokens() {
			a.span.SetAttributes(
				attribute.Int64("omniflux.tokens.input", usage.InputTokens),
				attribute.Int64("omniflux.tokens.output", usage.OutputTokens),
			)
		}
		if record.Outcome != "success" {
			summary := record.Outcome
			if summary == "" {
				summary = "failed"
			}
			if record.ErrorClass != "" {
				summary += ": " + record.ErrorClass
			}
			a.span.SetStatus(codes.Error, summary)
		}
		a.span.End()
	})
}

type fallbackTracker struct {
	ctx      context.Context
	previous *candidate
	reason   string
}

func (f *fallbackTracker) next(cand candidate) {
	if f.previous != nil && f.previous.ID != cand.ID {
		reason := f.reason
		if reason == "" {
			reason = "upstream_error"
		}
		metricFallbacksTotal.WithLabelValues(
			upstreamMetadata(f.ctx).protocol,
			logicalProviderName(f.previous.Provider),
			logicalProviderName(cand.Provider),
			reason,
		).Inc()
		f.previous = nil
		f.reason = ""
	}
}

func (f *fallbackTracker) fail(cand candidate, record AttemptRecord) {
	f.previous = &cand
	f.reason = fallbackReason(record)
}

func fallbackReason(record AttemptRecord) string {
	switch record.Outcome {
	case "ttft_timeout", "circuit_open", "circuit_half_open_saturated":
		return record.Outcome
	}
	if record.ErrorClass != "" {
		return record.ErrorClass
	}
	if record.StatusCode == http.StatusTooManyRequests {
		return "rate_limit"
	}
	if record.StatusCode >= 500 || record.StatusCode == 0 {
		return "server_error"
	}
	if record.StatusCode >= 400 {
		return "client_error"
	}
	return "upstream_error"
}

func circuitAttemptSpan(ctx context.Context, svc resolvedService, cand candidate, attemptIndex, retryIndex int, outcome string) {
	_, attempt := startUpstreamAttempt(ctx, svc, cand, attemptIndex, retryIndex)
	attempt.finish(AttemptRecord{Outcome: outcome}, usageSnapshot{})
}

func validateAttemptMetadata(ctx context.Context, protocol string) context.Context {
	metadata := upstreamMetadata(ctx)
	if metadata.protocol == "" {
		return withUpstreamTraceMetadata(ctx, metadata.requestID, protocol)
	}
	return ctx
}
