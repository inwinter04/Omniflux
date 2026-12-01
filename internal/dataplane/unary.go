package dataplane

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

// unaryRouteOptions 描述一个非流式接口的公共路由与计量信息。
type unaryRouteOptions struct {
	Protocol              string
	RequiredCapability    string
	EstimatedInputTokens  int
	EstimatedOutputTokens int
	RequestID             uuid.UUID
	// MapUnsupportedOperation 用于 provider 明确返回 unsupported_operation 的路由级操作。
	// 这类结果不是上游故障,不应触发熔断、重试或候选回退。
	MapUnsupportedOperation bool
}

// executeUnary 是 rerank/audio/image/files/batches 共用的非流式路由执行器。
// 它复用现有授权解析、候选回退、熔断、预算预占与 pending 用量;成功响应和定稿
// 仍由各 handler 完成,因为二进制、JSONL 和普通 JSON 的写出方式不同。
func executeUnary[T any](d Deps, w http.ResponseWriter, r *http.Request, keyCtx apiKeyContext,
	requestedModel string, opts unaryRouteOptions,
	call func(candidate, schemas.ModelProvider, *schemas.BifrostContext) (*T, usageSnapshot, *schemas.BifrostError),
) (*T, candidate, usageSnapshot, []AttemptRecord, int, *schemas.BifrostError) {
	start := time.Now()
	svc, found, allowed, err := d.resolveAuthorizedTarget(r.Context(), keyCtx, requestedModel, "invoke")
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to resolve model service.")
		return nil, candidate{}, usageSnapshot{}, nil, 0, nil
	}
	if !found {
		writeProtocolError(w, r, http.StatusNotFound, "model_not_found", "Model service does not exist or is not enabled.",
			apiErrorOptions{Reason: "model_not_found", Param: "model", Params: map[string]any{"model": requestedModel}})
		return nil, candidate{}, usageSnapshot{}, nil, 0, nil
	}
	if !allowed {
		if svc.ID != uuid.Nil {
			d.auditDeniedModelAccess(r, keyCtx, svc.ID, "invoke")
		}
		writeProtocolError(w, r, http.StatusForbidden, "model_access_denied", "The current project is not allowed to invoke this model service.")
		return nil, candidate{}, usageSnapshot{}, nil, 0, nil
	}

	scores := d.loadCandidateHealthWithBreaker(r.Context(), keyCtx.OrganizationID, svc.Candidates, svc.Policy.CircuitBreaker)
	var rr uint64
	if svc.Policy.Strategy == StrategyRoundRobin {
		rr = d.Breaker().NextRoundRobin(r.Context(), svc.ID.String())
	}
	reqCtx := RouteContext{Source: "api"}
	if opts.RequiredCapability != "" {
		reqCtx.RequiredCapabilities = []string{opts.RequiredCapability}
	}
	reqCtx.EstimatedInputTokens = opts.EstimatedInputTokens
	reqCtx.EstimatedOutputTokens = opts.EstimatedOutputTokens
	d.applyBudgetSoftDowngrade(r.Context(), keyCtx, &reqCtx)
	decision := EvaluateRoute(svc.Candidates, svc.Policy, reqCtx, scores, d.fxRatesSnapshot(), rr)
	chain := decision.Chain
	if len(chain) == 0 {
		writeProtocolError(w, r, http.StatusNotFound, "no_eligible_candidates", "No upstream model candidate matches the route policy constraints.",
			apiErrorOptions{Reason: "no_eligible_candidates", Param: "model", Params: map[string]any{"model": requestedModel}})
		return nil, candidate{}, usageSnapshot{}, nil, 0, nil
	}

	requestID := opts.RequestID
	if requestID == uuid.Nil {
		requestID = requestIDFromContext(r.Context())
	}
	r = r.WithContext(withUpstreamTraceMetadata(r.Context(), requestID.String(), opts.Protocol))
	if !d.reserveBudgets(w, r, keyCtx, requestID, estimateChainBudgetCostByCurrency(chain, opts.EstimatedInputTokens, opts.EstimatedOutputTokens)) {
		return nil, candidate{}, usageSnapshot{}, nil, 0, nil
	}
	defer d.releaseBudget(context.WithoutCancel(r.Context()), requestID)

	// fallback 链不交给 Bifrost 隐式处理,确保每次尝试都有独立的熔断与审计记录。
	rp := svc.Policy.RetryPolicy
	cb := svc.Policy.CircuitBreaker
	attempts := make([]AttemptRecord, 0, len(chain))
	skipAccounts := make(map[string]bool)
	var lastErr *schemas.BifrostError
	sawCircuitDenial := false
	fallbacks := fallbackTracker{ctx: r.Context()}
	pendingRecorded := false

items:
	for attemptIdx, cand := range chain {
		if r.Context().Err() != nil {
			break
		}
		if skipAccounts[cand.AccountID] {
			attempts = append(attempts, AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				Outcome: "skipped_same_account",
			})
			continue
		}
		provider, err := bifrostx.EngineProviderKey(cand.AccountID, cand.Provider, cand.APIProtocol)
		if err != nil {
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				ErrorClass: "unsupported_provider", ErrorMessage: err.Error(), Outcome: "failed",
			}
			_, attempt := startUpstreamAttempt(r.Context(), svc, cand, attemptIdx, 0)
			attempt.finish(record, usageSnapshot{})
			attempts = append(attempts, record)
			fallbacks.fail(cand, record)
			lastErr = &schemas.BifrostError{
				StatusCode: intPtr(http.StatusBadGateway), Type: stringPtr("unsupported_provider"),
				Error: &schemas.ErrorField{Message: err.Error()},
			}
			continue
		}
		fallbacks.next(cand)

		permitted, isHalfOpen, halfOpen := acquireHalfOpenAttempt(r.Context(), d.Breaker(), cand.ID, cb)
		if !permitted {
			sawCircuitDenial = true
			outcome := "circuit_open"
			if isHalfOpen {
				outcome = "circuit_half_open_saturated"
			}
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel, Outcome: outcome,
			}
			circuitAttemptSpan(r.Context(), svc, cand, attemptIdx, 0, outcome)
			attempts = append(attempts, record)
			fallbacks.fail(cand, record)
			continue
		}

		if !pendingRecorded {
			if err := d.recordPendingDecision(r.Context(), requestID, &keyCtx, nil, "api", svc, decision); err != nil {
				halfOpen.release(r.Context())
				writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record routing decision.")
				return nil, candidate{}, usageSnapshot{}, nil, 0, nil
			}
			pendingRecorded = true
		}

		timeout := time.Duration(svc.Policy.ProviderTimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 60 * time.Second
		}
		attemptStart := time.Now()
		traceCtx, attempt := startUpstreamAttempt(r.Context(), svc, cand, attemptIdx, 0)
		attemptCtx, cancelAttempt := context.WithTimeout(traceCtx, timeout)
		bctx := schemas.NewBifrostContext(attemptCtx, time.Now().Add(timeout))
		bctx.SetValue(schemas.BifrostContextKeyAPIKeyID, cand.AccountID)

		resp, usage, bifrostErr := call(cand, provider, bctx)
		cancelAttempt()
		attemptMS := int(time.Since(attemptStart).Milliseconds())
		if bifrostErr == nil && resp != nil {
			halfOpen.consume()
			d.Breaker().RecordSuccess(r.Context(), cand.ID)
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				StatusCode: http.StatusOK, LatencyMS: attemptMS, Outcome: "success",
			}
			attempt.finish(record, usage)
			attempts = append(attempts, record)
			totalMS := int(time.Since(start).Milliseconds())
			return resp, cand, usage, attempts, totalMS, nil
		}

		if bifrostErr == nil {
			bifrostErr = &schemas.BifrostError{
				StatusCode: intPtr(http.StatusBadGateway), Type: stringPtr("upstream_error"),
				Error: &schemas.ErrorField{Message: "Upstream returned an empty response."},
			}
		}
		statusCode, errCode, errType, errMsg := extractBifrostErrorInfo(bifrostErr)
		if opts.MapUnsupportedOperation && errCode == "unsupported_operation" {
			// provider 明确声明不支持该操作;把它固定为 501 的客户端路由错误。
			errType = "invalid_request_error"
			bifrostErr = &schemas.BifrostError{
				IsBifrostError: false,
				StatusCode:     intPtr(http.StatusNotImplemented),
				Type:           stringPtr(errType),
				Error:          &schemas.ErrorField{Code: stringPtr(errCode), Message: errMsg},
				ExtraFields:    bifrostErr.ExtraFields,
			}
			halfOpen.release(r.Context())
			lastErr = bifrostErr
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				StatusCode: http.StatusNotImplemented, ErrorClass: "unsupported_operation",
				ErrorType: errType, ErrorMessage: errMsg, LatencyMS: attemptMS, Outcome: "failed",
			}
			attempt.finish(record, usageSnapshot{})
			attempts = append(attempts, record)
			fallbacks.fail(cand, record)
			break items
		}
		lastErr = bifrostErr
		if d.OnTransportError != nil && statusCode == 0 {
			d.OnTransportError(logicalProviderName(cand.Provider))
		}
		action := ClassifyAttemptOutcome(statusCode, errCode, errType, rp)
		if action.TripBreaker {
			halfOpen.consume()
		} else {
			halfOpen.release(r.Context())
		}
		d.Breaker().RecordFailure(r.Context(), cand.ID, statusCode, errCode, errType, rp, cb)
		record := AttemptRecord{
			CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
			StatusCode: statusCode, ErrorClass: action.Class, ErrorType: errType, ErrorMessage: errMsg,
			LatencyMS: attemptMS, Outcome: "failed",
		}
		attempt.finish(record, usageSnapshot{})
		attempts = append(attempts, record)
		fallbacks.fail(cand, record)
		if action.SkipSameAccount {
			skipAccounts[cand.AccountID] = true
		}
		if !action.ShouldFallback {
			break items
		}
	}

	if lastErr == nil && sawCircuitDenial {
		lastErr = circuitBreakerUnavailableError()
	}
	if lastErr == nil {
		lastErr = &schemas.BifrostError{
			StatusCode: intPtr(http.StatusBadGateway), Type: stringPtr("upstream_error"),
			Error: &schemas.ErrorField{Message: "All upstream candidates failed."},
		}
	}
	if pendingRecorded {
		d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, chain, attempts, lastErr, start, nil, usageSnapshot{}, opts.Protocol)
	}
	return nil, candidate{}, usageSnapshot{}, attempts, int(time.Since(start).Milliseconds()), lastErr
}

// finalizeUnaryUsage writes success usage after the handler has chosen the exact response shape.
func (d Deps) finalizeUnaryUsage(r *http.Request, requestID uuid.UUID, served candidate,
	protocol string, usage usageSnapshot, cost float64, totalMS int, attempts []AttemptRecord,
) {
	store := usageStore{pool: d.Pool, fxRates: d.fxRatesSnapshot()}
	if err := store.finalize(context.WithoutCancel(r.Context()), requestID, finalUsage{
		State: "success", StatusCode: intPtr(http.StatusOK),
		CandidateID: uuidPtr(served.ID, served.ID != ""), Provider: stringPtr(logicalProviderName(served.Provider)),
		UpstreamModel: stringPtr(served.UpstreamModel), InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
		CachedTokens: usage.CachedTokens, ReasoningTokens: usage.ReasoningTokens, Protocol: protocol,
		Cost: cost, Currency: currencyOf(served), TotalMS: totalMS,
		UsageSource: stringPtrNil("computed", usage.hasTokens()), AttemptTrail: attemptTrailFromRecords(attempts),
	}); err != nil {
		d.Logger.Warn("finalize usage failed", "request_id", requestID, "error", err)
	}
}
