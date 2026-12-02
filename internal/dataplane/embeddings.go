package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/maximhq/bifrost/core/schemas"
)

const maxEmbeddingBodyBytes = 8 * 1024 * 1024

// embeddingRequestMeta 是 OpenAI 兼容 embeddings 请求体骨架。
type embeddingRequestMeta struct {
	Model string
	Input []string
}

// parseEmbeddingRequest 解析 model 与 input;input 支持 string 或 string[]。
// 其余字段(M 维参数)不透传,embedding 阶段仅做纯文本向量化。
func parseEmbeddingRequest(w http.ResponseWriter, r *http.Request) (embeddingRequestMeta, bool) {
	var raw struct {
		Model string          `json:"model"`
		Input json.RawMessage `json:"input"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEmbeddingBodyBytes))
	if err := decoder.Decode(&raw); err != nil {
		apiError(w, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.", apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return embeddingRequestMeta{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		apiError(w, http.StatusBadRequest, "invalid_request", "Request body must contain exactly one JSON object.", apiErrorOptions{Reason: "invalid_json"})
		return embeddingRequestMeta{}, false
	}
	if raw.Model == "" {
		apiError(w, http.StatusBadRequest, "invalid_request", "The model parameter is required.", apiErrorOptions{Reason: "missing_model", Param: "model"})
		return embeddingRequestMeta{}, false
	}
	meta := embeddingRequestMeta{Model: raw.Model}
	var single string
	if err := json.Unmarshal(raw.Input, &single); err == nil {
		meta.Input = []string{single}
	} else {
		if err := json.Unmarshal(raw.Input, &meta.Input); err != nil {
			apiError(w, http.StatusBadRequest, "invalid_request", "The input parameter must be a string or an array of strings.", apiErrorOptions{Reason: "invalid_input", Param: "input"})
			return embeddingRequestMeta{}, false
		}
	}
	if len(meta.Input) == 0 {
		apiError(w, http.StatusBadRequest, "invalid_request", "The input parameter is required.", apiErrorOptions{Reason: "missing_input", Param: "input"})
		return embeddingRequestMeta{}, false
	}
	for _, text := range meta.Input {
		if text == "" {
			apiError(w, http.StatusBadRequest, "invalid_request", "The input array contains empty text.", apiErrorOptions{Reason: "empty_input", Param: "input"})
			return embeddingRequestMeta{}, false
		}
	}
	return meta, true
}

// Embeddings 处理 POST /v1/embeddings:路由到主候选,失败时按 fallback 链重试(非流式)。
func (d Deps) Embeddings(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		apiError(w, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	cacheBypass, cacheTTL, cacheOK := cacheControlFromRequest(w, r)
	if !cacheOK {
		return
	}
	meta, ok := parseEmbeddingRequest(w, r)
	if !ok {
		return
	}
	start := time.Now()

	svc, found, allowed, err := d.resolveAuthorizedTarget(r.Context(), keyCtx, meta.Model, "invoke")
	if err != nil {
		apiError(w, http.StatusInternalServerError, "internal_error", "Failed to resolve model service.")
		return
	}
	if !found {
		apiError(w, http.StatusNotFound, "model_not_found", "Model service does not exist or is not enabled.", apiErrorOptions{Reason: "model_not_found", Param: "model", Params: map[string]any{"model": meta.Model}})
		return
	}
	if !allowed {
		if svc.ID != uuid.Nil {
			d.auditDeniedModelAccess(r, keyCtx, svc.ID, "embeddings")
		}
		apiError(w, http.StatusForbidden, "model_access_denied", "The current project is not allowed to invoke this model service.")
		return
	}

	canonical, canonicalErr := canonicalEmbeddingRequest(meta.Model, meta.Input)
	if canonicalErr != nil {
		apiError(w, http.StatusInternalServerError, "internal_error", "Failed to calculate response cache key.")
		return
	}
	cacheState, cacheEntry, cacheHit, cacheOK := d.lookupUnifiedResponseCache(w, r, &keyCtx, svc, cacheBypass, cacheTTL, canonical)
	if !cacheOK {
		return
	}
	if cacheHit {
		d.renderEmbeddingResponseCacheHit(w, r, &keyCtx, svc, cacheEntry, start)
		return
	}

	scores := d.loadCandidateHealthWithBreaker(r.Context(), keyCtx.OrganizationID, svc.Candidates, svc.Policy.CircuitBreaker)
	var rr uint64
	if svc.Policy.Strategy == StrategyRoundRobin {
		rr = d.Breaker().NextRoundRobin(r.Context(), svc.ID.String())
	}
	reqCtx := RouteContext{Source: "api"}
	d.applyBudgetSoftDowngrade(r.Context(), keyCtx, &reqCtx)
	decision := EvaluateRoute(svc.Candidates, svc.Policy, reqCtx, scores, d.fxRatesSnapshot(), rr)
	chain := decision.Chain
	if len(chain) == 0 {
		apiError(w, http.StatusNotFound, "no_eligible_candidates", "No upstream model candidate matches the route policy constraints.", apiErrorOptions{Reason: "no_eligible_candidates", Param: "model", Params: map[string]any{"model": meta.Model}})
		return
	}

	embeddingTokens := 0
	for _, text := range meta.Input {
		embeddingTokens += max((len(text)+2)/3, 1)
	}
	requestID := requestIDFromContext(r.Context())
	r = r.WithContext(withUpstreamTraceMetadata(r.Context(), requestID.String(), ClientProtocolOpenAIEmbeddings))
	if !d.reserveBudgets(w, r, keyCtx, requestID, estimateChainBudgetCostByCurrency(chain, embeddingTokens, 0)) {
		return
	}
	defer d.releaseBudget(context.WithoutCancel(r.Context()), requestID)

	// 不再把 fallback 链交给引擎隐式透传；每个真实上游调用前都单独获取熔断许可。
	rp := svc.Policy.RetryPolicy
	cb := svc.Policy.CircuitBreaker
	attempts := make([]AttemptRecord, 0, len(chain))
	skipAccounts := make(map[string]bool)
	var lastErr *schemas.BifrostError
	sawCircuitDenial := false
	fallbacks := fallbackTracker{ctx: r.Context()}
	var served candidate
	var resp *schemas.BifrostEmbeddingResponse
	var bifrostErr *schemas.BifrostError
	var bctx *schemas.BifrostContext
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
				StatusCode: intPtr(http.StatusBadGateway),
				Type:       stringPtr("unsupported_provider"),
				Error:      &schemas.ErrorField{Message: err.Error()},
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
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				Outcome: outcome,
			}
			circuitAttemptSpan(r.Context(), svc, cand, attemptIdx, 0, outcome)
			attempts = append(attempts, record)
			fallbacks.fail(cand, record)
			continue
		}

		if !pendingRecorded {
			if err := d.recordPendingDecision(r.Context(), requestID, &keyCtx, nil, "api", svc, decision); err != nil {
				halfOpen.release(r.Context())
				apiError(w, http.StatusInternalServerError, "internal_error", "Failed to record routing decision.")
				return
			}
			pendingRecorded = true
		}

		items := make([]schemas.EmbeddingInputItem, 0, len(meta.Input))
		for _, text := range meta.Input {
			text := text
			items = append(items, schemas.EmbeddingInputItem{
				Content: schemas.EmbeddingContent{
					{Type: schemas.EmbeddingContentPartTypeText, Text: &text},
				},
			})
		}

		timeout := time.Duration(svc.Policy.ProviderTimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 60 * time.Second
		}
		attemptStart := time.Now()
		traceCtx, attempt := startUpstreamAttempt(r.Context(), svc, cand, attemptIdx, 0)
		attemptCtx, cancelAttempt := context.WithTimeout(traceCtx, timeout)
		bctx = schemas.NewBifrostContext(attemptCtx, time.Now().Add(timeout))
		bctx.SetValue(schemas.BifrostContextKeyAPIKeyID, cand.AccountID)
		req := &schemas.BifrostEmbeddingRequest{
			Provider: provider,
			Model:    cand.UpstreamModel,
			Input:    items,
		}

		resp, bifrostErr = d.Engine.Client().EmbeddingRequest(bctx, req)
		cancelAttempt()
		attemptMS := int(time.Since(attemptStart).Milliseconds())
		if bifrostErr == nil && resp != nil {
			halfOpen.consume()
			d.Breaker().RecordSuccess(r.Context(), cand.ID)
			served = cand
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				StatusCode: http.StatusOK, LatencyMS: attemptMS, Outcome: "success",
			}
			attempt.finish(record, usageSnapshot(usageFromBifrost(resp.Usage)))
			attempts = append(attempts, record)
			break items
		}

		if bifrostErr == nil {
			bifrostErr = &schemas.BifrostError{
				StatusCode: intPtr(http.StatusBadGateway),
				Type:       stringPtr("upstream_error"),
				Error:      &schemas.ErrorField{Message: "Upstream returned an empty embedding response."},
			}
		}
		lastErr = bifrostErr
		statusCode, errCode, errType, errMsg := extractBifrostErrorInfo(bifrostErr)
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

	if resp == nil {
		if lastErr == nil && sawCircuitDenial {
			lastErr = circuitBreakerUnavailableError()
		}
		if lastErr == nil {
			lastErr = &schemas.BifrostError{
				StatusCode: intPtr(http.StatusBadGateway),
				Type:       stringPtr("upstream_error"),
				Error:      &schemas.ErrorField{Message: "All upstream embedding candidates failed."},
			}
		}
		if pendingRecorded {
			d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, chain, attempts, lastErr, start, nil, usageSnapshot{}, ClientProtocolOpenAIEmbeddings)
		}
		if sawCircuitDenial && lastErr.StatusCode != nil && *lastErr.StatusCode == http.StatusServiceUnavailable {
			apiError(w, http.StatusServiceUnavailable, "circuit_breaker_saturated", "All upstream embedding candidates are circuit-breaker saturated.", apiErrorOptions{Reason: "circuit_breaker_saturated"})
			return
		}
		writeEndpointBifrostError(w, r, lastErr)
		return
	}

	if cacheState != nil && !cacheState.bypass {
		setResponseCacheHeader(w, "MISS")
	}
	servedModel := resp.ExtraFields.RoutingInfo.Model
	if servedModel == "" {
		servedModel = served.UpstreamModel
	}
	usage := usageFromBifrost(resp.Usage)
	if cacheState != nil {
		if raw, err := json.Marshal(resp); err == nil {
			cacheState.prepareWrite(r, responseCacheEntry{Kind: "embedding", Response: raw, Candidate: responseCacheCandidateFrom(served), Usage: usageSnapshot(usage)})
		}
	}
	inputTokens, outputTokens, cachedTokens, _ := usage.tokens()
	cost := served.costUSD(inputTokens, 0)

	// 转回 OpenAI 响应结构;EmbeddingStruct 保留 provider 原始精度并自带 marshal。
	data := make([]map[string]any, 0, len(resp.Data))
	for _, item := range resp.Data {
		data = append(data, map[string]any{
			"object":    "embedding",
			"index":     item.Index,
			"embedding": item.Embedding,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"model":  servedModel,
		"data":   data,
		"usage": map[string]any{
			"prompt_tokens": inputTokens,
			"total_tokens":  inputTokens + outputTokens,
		},
	})

	total := int(time.Since(start).Milliseconds())
	store := usageStore{pool: d.Pool, fxRates: d.fxRatesSnapshot()}
	if err := store.finalize(context.WithoutCancel(r.Context()), requestID, finalUsage{
		State:         "success",
		StatusCode:    intPtr(http.StatusOK),
		CandidateID:   uuidPtr(served.ID, served.ID != ""),
		Provider:      stringPtr(logicalProviderName(served.Provider)),
		UpstreamModel: stringPtr(served.UpstreamModel),
		InputTokens:   inputTokens,
		OutputTokens:  outputTokens,
		CachedTokens:  cachedTokens,
		Protocol:      ClientProtocolOpenAIEmbeddings,
		Cost:          cost,
		Currency:      currencyOf(served),
		TotalMS:       total,
		UsageSource:   stringPtrNil("computed", usage.hasTokens()),
		AttemptTrail:  attemptTrailFromRecords(attempts),
	}); err != nil {
		d.Logger.Warn("finalize usage failed", "request_id", requestID, "error", err)
	}
	d.settleBudget(context.WithoutCancel(r.Context()), keyCtx, requestID, cost, currencyOf(served))
}
