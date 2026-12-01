package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/providers/openai"
	"github.com/maximhq/bifrost/core/schemas"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

// Responses handles POST /v1/responses (Codex CLI & OpenAI Responses API).
func (d Deps) Responses(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	cacheBypass, cacheTTL, cacheOK := cacheControlFromRequest(w, r)
	if !cacheOK {
		return
	}
	var wireReq openai.OpenAIResponsesRequest
	if _, ok := readJSONBody(w, r, &wireReq); !ok {
		return
	}
	if strings.TrimSpace(wireReq.Model) == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}

	bctx := schemas.NewBifrostContext(r.Context(), schemas.NoDeadline)
	bifrostReq := wireReq.ToBifrostResponsesRequest(bctx)
	if bifrostReq == nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Invalid Responses API payload.",
			apiErrorOptions{Reason: "invalid_parameters"})
		return
	}

	start := time.Now()
	requestedModel := strings.TrimSpace(wireReq.Model)
	isStream := wireReq.IsStreamingRequested()

	var promptCacheKey, prevRespID, metaUserID, reasoningSummaryMode string
	if bifrostReq.Params != nil {
		if bifrostReq.Params.PromptCacheKey != nil {
			promptCacheKey = *bifrostReq.Params.PromptCacheKey
		}
		if bifrostReq.Params.PreviousResponseID != nil {
			prevRespID = *bifrostReq.Params.PreviousResponseID
		}
		if bifrostReq.Params.Reasoning != nil && bifrostReq.Params.Reasoning.Summary != nil {
			reasoningSummaryMode = strings.ToLower(strings.TrimSpace(*bifrostReq.Params.Reasoning.Summary))
		}
		if bifrostReq.Params.Metadata != nil {
			if uid, exists := (*bifrostReq.Params.Metadata)["user_id"]; exists {
				metaUserID = fmt.Sprint(uid)
			}
		}
	}

	reqCtx := ExtractResponsesRouteContext(bifrostReq, isStream, ClientProtocolOpenAIResponses, keyCtx, r.Header, "")
	svc, found, allowed, loadErr := d.resolveAuthorizedTarget(r.Context(), keyCtx, requestedModel, "invoke")
	strategy := "auto"
	if loadErr == nil && found && allowed {
		strategy = svc.Policy.SessionAffinity.KeyStrategy
	}
	reqCtx.SessionKey = DeriveSessionKey(r, promptCacheKey, prevRespID, metaUserID, strategy)

	svc, decision, ok := d.resolveServiceAndRoute(w, r, keyCtx, requestedModel, reqCtx, "responses")
	if !ok {
		return
	}

	canonical, canonicalErr := canonicalResponsesRequest(bifrostReq)
	if canonicalErr != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to calculate response cache key.")
		return
	}
	cacheState, cacheEntry, cacheHit, cacheOK := d.lookupUnifiedResponseCache(w, r, &keyCtx, svc, cacheBypass, cacheTTL, canonical)
	if !cacheOK {
		return
	}
	if cacheHit {
		d.renderUnifiedResponseCacheHit(w, r, &keyCtx, svc, cacheEntry, requestedModel, reqCtx.SessionKey, ClientProtocolOpenAIResponses, isStream, false, start)
		return
	}

	estOut := 2048
	if bifrostReq.Params != nil && bifrostReq.Params.MaxOutputTokens != nil && *bifrostReq.Params.MaxOutputTokens > 0 {
		estOut = *bifrostReq.Params.MaxOutputTokens
	}
	requestID := requestIDFromContext(r.Context())
	r = r.WithContext(withUpstreamTraceMetadata(r.Context(), requestID.String(), ClientProtocolOpenAIResponses))
	if !d.reserveBudgets(w, r, keyCtx, requestID, estimateChainBudgetCostByCurrency(decision.Chain, reqCtx.EstimatedInputTokens, estOut)) {
		return
	}
	if isStream {
		finishLifecycle := d.beginStreamLifecycle()
		defer finishLifecycle()
	}
	defer d.releaseBudget(context.WithoutCancel(r.Context()), requestID)
	if err := d.recordPendingDecision(r.Context(), requestID, &keyCtx, nil, "api", svc, decision); err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record routing decision.")
		return
	}

	if !isStream {
		d.handleResponsesNonStream(r, w, requestID, keyCtx, svc, decision, requestedModel, bifrostReq, start, cacheState)
		return
	}
	d.handleResponsesStream(r, w, requestID, keyCtx, svc, decision, requestedModel, bifrostReq, reasoningSummaryMode, start, cacheState)
}

func (d Deps) handleResponsesNonStream(r *http.Request, w http.ResponseWriter, requestID uuid.UUID,
	keyCtx apiKeyContext, svc resolvedService, decision RouteDecision, requestedModel string,
	bifrostReq *schemas.BifrostResponsesRequest, start time.Time, cacheState *responseCacheState) {
	served, resp, attempts, bifrostErr := d.executeResponsesNonStreamChain(r.Context(), svc, decision.Chain, bifrostReq, nil)
	if bifrostErr != nil {
		d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, decision.Chain, attempts, bifrostErr, start, nil, usageSnapshot{}, ClientProtocolOpenAIResponses)
		writeProtocolBifrostError(w, r, bifrostErr)
		return
	}
	resp = resp.WithDefaults()
	normalizeResponsesOutputItems(resp)
	if requestedModel != "" {
		resp.Model = requestedModel
	}
	if cacheState != nil {
		if raw, err := json.Marshal(resp); err == nil {
			cacheState.prepareWrite(r, responseCacheEntry{Kind: "responses", Response: raw, Candidate: responseCacheCandidateFrom(served), Usage: usageFromResponses(resp.Usage)})
		}
	}
	if cacheState != nil && !cacheState.bypass {
		setResponseCacheHeader(w, "MISS")
	}
	payload, err := sanitizeOpenAIResponsesPayload(resp)
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to serialize response payload.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)

	snap := usageFromResponses(resp.Usage)
	d.finalizeResponsesUsage(r.Context(), requestID, keyCtx, svc, decision, served, attempts, snap, ClientProtocolOpenAIResponses, start, nil)
}

func (d Deps) handleResponsesStream(r *http.Request, w http.ResponseWriter, requestID uuid.UUID,
	keyCtx apiKeyContext, svc resolvedService, decision RouteDecision, requestedModel string,
	bifrostReq *schemas.BifrostResponsesRequest, reasoningSummaryMode string, start time.Time, cacheState *responseCacheState) {
	winner, attempts, lastErr, lastTTFT, clientAborted := d.openResponsesStreamWinner(r, svc, decision, bifrostReq, nil)
	if winner == nil {
		d.handleResponsesStreamPreCommitFailure(r, w, requestID, keyCtx, decision, attempts, lastErr, lastTTFT, clientAborted, start, ClientProtocolOpenAIResponses)
		return
	}
	if cacheState != nil && !cacheState.bypass {
		setResponseCacheHeader(w, "MISS")
	}
	flusher, ok := commitSSEHeaders(w)
	if !ok {
		winner.Attempt.finish(AttemptRecord{CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel, Outcome: "failed", ErrorClass: "streaming_unsupported"}, winner.Snapshot)
		winner.Cancel()
		winner.HalfOpen.release(context.WithoutCancel(r.Context()))
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "The current connection does not support streaming responses.",
			apiErrorOptions{Reason: "streaming_unsupported"})
		return
	}
	finishStream := d.beginStream()
	defer finishStream()
	// 半开许可跟随 winner：成功/重开已消费，中断或未结论路径由此归还。
	defer winner.HalfOpen.release(context.WithoutCancel(r.Context()))
	defer winner.Cancel()

	elapsedFirst := int(time.Since(start).Milliseconds())
	firstTokenMS := &elapsedFirst
	snapshot := winner.Snapshot
	attempts = winner.Attempts
	defer func() {
		winner.Attempt.finish(AttemptRecord{
			CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel,
			Outcome: "interrupted",
		}, snapshot)
	}()
	sawTerminalEvent := false
	var cachedUnified *schemas.BifrostResponsesResponse
	normalizer := newResponsesStreamNormalizer(reasoningSummaryMode)

	var (
		eventsSent      int
		reasoningDeltas int
		textDeltas      int
		toolDeltas      int
		firstDeltaMS    *int
		maxGapMS        int64
		lastEventAt     = start
	)

	emitSingle := func(out *schemas.BifrostResponsesStreamResponse) bool {
		now := time.Now()
		if eventsSent > 0 {
			if gap := now.Sub(lastEventAt).Milliseconds(); gap > maxGapMS {
				maxGapMS = gap
			}
		}
		lastEventAt = now
		eventsSent++

		switch out.Type {
		case schemas.ResponsesStreamResponseTypeReasoningTextDelta,
			schemas.ResponsesStreamResponseTypeReasoningSummaryTextDelta:
			reasoningDeltas++
			if firstDeltaMS == nil {
				v := int(now.Sub(start).Milliseconds())
				firstDeltaMS = &v
			}
		case schemas.ResponsesStreamResponseTypeOutputTextDelta:
			textDeltas++
			if firstDeltaMS == nil {
				v := int(now.Sub(start).Milliseconds())
				firstDeltaMS = &v
			}
		case schemas.ResponsesStreamResponseTypeFunctionCallArgumentsDelta,
			schemas.ResponsesStreamResponseTypeCustomToolCallInputDelta:
			toolDeltas++
			if firstDeltaMS == nil {
				v := int(now.Sub(start).Milliseconds())
				firstDeltaMS = &v
			}
		}

		payload, err := sanitizeOpenAIResponsesPayload(out)
		if err != nil {
			d.Logger.Warn("marshal responses sse event failed", "request_id", requestID, "error", err)
			return false
		}
		frame := fmt.Sprintf("event: %s\ndata: %s\n\n", out.Type, payload)
		if _, err := w.Write([]byte(frame)); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	emitEvent := func(ev *schemas.BifrostResponsesStreamResponse) bool {
		if ev == nil {
			return true
		}
		if isResponsesTerminalEvent(ev) {
			sawTerminalEvent = true
		}
		if ev.Response != nil && isResponsesTerminalEvent(ev) {
			copied := *ev.Response
			cachedUnified = &copied
		}
		if ev.Response != nil {
			if requestedModel != "" {
				ev.Response.Model = requestedModel
			}
			if ev.Response.Usage != nil {
				mergeUsageSnapshot(&snapshot, usageFromResponses(ev.Response.Usage))
			}
		}
		for _, normalized := range normalizer.Normalize(ev) {
			if !emitSingle(normalized) {
				return false
			}
		}
		return true
	}

	logStreamSummary := func(outcome string) {
		firstDelta := -1
		if firstDeltaMS != nil {
			firstDelta = *firstDeltaMS
		}
		d.Logger.Info("responses stream completed",
			"request_id", requestID,
			"provider", winner.Candidate.Provider,
			"upstream_model", winner.Candidate.UpstreamModel,
			"outcome", outcome,
			"first_token_ms", elapsedFirst,
			"first_delta_ms", firstDelta,
			"total_ms", time.Since(start).Milliseconds(),
			"events_sent", eventsSent,
			"reasoning_deltas", reasoningDeltas,
			"text_deltas", textDeltas,
			"tool_deltas", toolDeltas,
			"max_inter_event_gap_ms", maxGapMS,
		)
	}

	interrupted := false
	for _, ev := range winner.Buffered {
		if !emitEvent(ev) {
			interrupted = true
			break
		}
	}

	var streamErr *schemas.BifrostError
	if !interrupted {
		keepalive := time.NewTicker(sseKeepaliveInterval)
		defer keepalive.Stop()
	streamLoop:
		for {
			select {
			case <-r.Context().Done():
				interrupted = true
				break streamLoop
			case <-keepalive.C:
				if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
					interrupted = true
					break streamLoop
				}
				flusher.Flush()
			case chunk, open := <-winner.Stream:
				if !open {
					break streamLoop
				}
				keepalive.Reset(sseKeepaliveInterval)
				if chunk.BifrostError != nil {
					streamErr = chunk.BifrostError
					break streamLoop
				}
				if chunk.BifrostResponsesStreamResponse != nil {
					if !emitEvent(chunk.BifrostResponsesStreamResponse) {
						interrupted = true
						break streamLoop
					}
				}
			}
		}
	}

	if interrupted {
		logStreamSummary("interrupted")
		record := AttemptRecord{
			CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel,
			LatencyMS: int(time.Since(start).Milliseconds()), Outcome: "interrupted",
		}
		winner.Attempt.finish(record, snapshot)
		attempts = append(attempts, record)
		d.recordStreamInterruptedWithProtocol(r.Context(), &keyCtx, requestID, winner.Candidate, attempts, start, firstTokenMS, snapshot, ClientProtocolOpenAIResponses)
		return
	}

	if streamErr == nil && !sawTerminalEvent {
		status := http.StatusBadGateway
		errType := "upstream_stream_closed"
		errMsg := "Upstream stream closed before response.completed."
		var ctxErr error
		if winner.Ctx != nil {
			ctxErr = winner.Ctx.Err()
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
				errType = "stream_timeout"
				errMsg = "Upstream stream timed out before response.completed."
			}
		}
		streamErr = &schemas.BifrostError{
			StatusCode: intPtr(status),
			Type:       stringPtr(errType),
			Error:      &schemas.ErrorField{Message: errMsg},
		}
		d.Logger.Warn("responses stream closed without terminal event",
			"request_id", requestID,
			"provider", winner.Candidate.Provider,
			"upstream_model", winner.Candidate.UpstreamModel,
			"duration_ms", time.Since(start).Milliseconds(),
			"ctx_err", ctxErr)
	}

	if streamErr != nil {
		logStreamSummary("failed")
		statusCode, errCode, errType, errMsg := extractBifrostErrorInfo(streamErr)
		action := ClassifyAttemptOutcome(statusCode, errCode, errType, svc.Policy.RetryPolicy)
		if action.TripBreaker {
			winner.HalfOpen.consume()
		} else {
			winner.HalfOpen.release(r.Context())
		}
		d.Breaker().RecordFailure(r.Context(), winner.Candidate.ID, statusCode, errCode, errType, svc.Policy.RetryPolicy, svc.Policy.CircuitBreaker)
		record := AttemptRecord{
			CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel,
			StatusCode: statusCode, ErrorType: errType, ErrorMessage: errMsg,
			LatencyMS: int(time.Since(start).Milliseconds()), Outcome: "failed",
		}
		winner.Attempt.finish(record, snapshot)
		attempts = append(attempts, record)
		errPayload := apiErrorEvent(http.StatusBadGateway, "upstream_error", "Upstream request failed.", requestID.String(),
			apiErrorOptions{Type: "upstream_error", Reason: "upstream_request_failed", Detail: errMsg, Params: map[string]any{"upstream_type": errType}})
		_, _ = w.Write([]byte("event: error\ndata: " + string(errPayload) + "\n\n"))
		flusher.Flush()
		d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, decision.Chain, attempts, streamErr, start, firstTokenMS, snapshot, ClientProtocolOpenAIResponses)
		return
	}

	logStreamSummary("success")
	d.Breaker().RecordSuccess(r.Context(), winner.Candidate.ID)
	record := AttemptRecord{
		CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel,
		StatusCode: http.StatusOK, LatencyMS: int(time.Since(start).Milliseconds()), Outcome: "success",
	}
	winner.Attempt.finish(record, snapshot)
	attempts = append(attempts, record)
	if cacheState != nil && cachedUnified != nil {
		if raw, err := json.Marshal(cachedUnified); err == nil {
			cacheState.prepareWrite(r, responseCacheEntry{Kind: "responses", Response: raw, Candidate: responseCacheCandidateFrom(winner.Candidate), Usage: snapshot})
		}
	}
	d.finalizeResponsesUsage(r.Context(), requestID, keyCtx, svc, decision, winner.Candidate, attempts, snapshot, ClientProtocolOpenAIResponses, start, firstTokenMS)
}

// ResponsesCompact handles POST /v1/responses/compact (Codex CLI context compaction).
func (d Deps) ResponsesCompact(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	var wireReq openai.OpenAICompactionRequest
	if _, ok := readJSONBody(w, r, &wireReq); !ok {
		return
	}
	if strings.TrimSpace(wireReq.Model) == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}

	bctx := schemas.NewBifrostContext(r.Context(), schemas.NoDeadline)
	compactReq := wireReq.ToBifrostCompactionRequest(bctx)
	if compactReq == nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Invalid compaction payload.",
			apiErrorOptions{Reason: "invalid_parameters"})
		return
	}

	requestedModel := strings.TrimSpace(wireReq.Model)
	var promptCacheKey, prevRespID string
	if compactReq.PromptCacheKey != nil {
		promptCacheKey = *compactReq.PromptCacheKey
	}
	if compactReq.PreviousResponseID != nil {
		prevRespID = *compactReq.PreviousResponseID
	}

	syntheticReq := &schemas.BifrostResponsesRequest{
		Model: requestedModel,
		Input: compactReq.Input,
	}
	reqCtx := ExtractResponsesRouteContext(syntheticReq, false, ClientProtocolOpenAIResponses, keyCtx, r.Header,
		DeriveSessionKey(r, promptCacheKey, prevRespID, "", "auto"))

	svc, decision, ok := d.resolveServiceAndRoute(w, r, keyCtx, requestedModel, reqCtx, "responses_compact")
	if !ok {
		return
	}

	start := time.Now()
	requestID := requestIDFromContext(r.Context())
	r = r.WithContext(withUpstreamTraceMetadata(r.Context(), requestID.String(), ClientProtocolOpenAIResponses))
	if !d.reserveBudgets(w, r, keyCtx, requestID, estimateChainBudgetCostByCurrency(decision.Chain, reqCtx.EstimatedInputTokens, 2048)) {
		return
	}
	defer d.releaseBudget(context.WithoutCancel(r.Context()), requestID)
	if err := d.recordPendingDecision(r.Context(), requestID, &keyCtx, nil, "api", svc, decision); err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record routing decision.")
		return
	}

	perTimeout := time.Duration(svc.Policy.ProviderTimeoutMS) * time.Millisecond
	if perTimeout <= 0 {
		perTimeout = 60 * time.Second
	}
	var attempts []AttemptRecord
	var lastErr *schemas.BifrostError
	fallbacks := fallbackTracker{ctx: r.Context()}

	for attemptIdx, cand := range decision.Chain {
		if bifrostx.EffectiveProtocol(cand.Provider, cand.APIProtocol) != bifrostx.ProtocolOpenAIResponses {
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				ErrorClass: "unsupported_operation", ErrorMessage: "candidate does not expose OpenAI Responses compaction", Outcome: "failed",
			}
			_, attempt := startUpstreamAttempt(r.Context(), svc, cand, attemptIdx, 0)
			attempt.finish(record, usageSnapshot{})
			attempts = append(attempts, record)
			fallbacks.fail(cand, record)
			continue
		}
		provider, err := bifrostx.EngineProviderKey(cand.AccountID, cand.Provider, cand.APIProtocol)
		if err != nil {
			continue
		}
		fallbacks.next(cand)
		attemptStart := time.Now()
		traceCtx, attempt := startUpstreamAttempt(r.Context(), svc, cand, attemptIdx, 0)
		attemptCtx, cancel := context.WithTimeout(traceCtx, perTimeout)
		cctx := schemas.NewBifrostContext(attemptCtx, time.Now().Add(perTimeout))
		cctx.SetValue(schemas.BifrostContextKeyAPIKeyID, cand.AccountID)
		candCompact := *compactReq
		candCompact.Provider = provider
		candCompact.Model = cand.UpstreamModel
		candCompact.Fallbacks = nil

		resp, bifrostErr := d.Engine.Client().CompactionRequest(cctx, &candCompact)
		cancel()
		attemptMS := int(time.Since(attemptStart).Milliseconds())

		if bifrostErr == nil && resp != nil {
			d.Breaker().RecordSuccess(r.Context(), cand.ID)
			record := AttemptRecord{
				CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
				StatusCode: http.StatusOK, LatencyMS: attemptMS, Outcome: "success",
			}
			attempt.finish(record, usageFromResponses(resp.Usage))
			attempts = append(attempts, record)
			resp = resp.WithDefaults()
			if requestedModel != "" {
				resp.Model = requestedModel
			}
			payload, serErr := sanitizeOpenAIResponsesPayload(resp)
			if serErr != nil {
				writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to serialize compaction response.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)

			snap := usageFromResponses(resp.Usage)
			d.finalizeResponsesUsage(r.Context(), requestID, keyCtx, svc, decision, cand, attempts, snap, ClientProtocolOpenAIResponses, start, nil)
			return
		}
		lastErr = bifrostErr
		statusCode, errCode, errType, errMsg := extractBifrostErrorInfo(bifrostErr)
		if !isUnsupportedOpErr(bifrostErr) {
			d.Breaker().RecordFailure(r.Context(), cand.ID, statusCode, errCode, errType, svc.Policy.RetryPolicy, svc.Policy.CircuitBreaker)
		}
		record := AttemptRecord{
			CandidateID: cand.ID, Provider: cand.Provider, UpstreamModel: cand.UpstreamModel,
			StatusCode: statusCode, ErrorType: errType, ErrorMessage: errMsg,
			LatencyMS: attemptMS, Outcome: "failed",
		}
		attempt.finish(record, usageSnapshot{})
		attempts = append(attempts, record)
		fallbacks.fail(cand, record)
	}

	if lastErr == nil {
		lastErr = &schemas.BifrostError{
			StatusCode: intPtr(http.StatusNotImplemented),
			Type:       stringPtr("invalid_request_error"),
			Error:      &schemas.ErrorField{Message: "No upstream candidate supports /v1/responses/compact."},
		}
	}
	d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, decision.Chain, attempts, lastErr, start, nil, usageSnapshot{}, ClientProtocolOpenAIResponses)
	writeProtocolBifrostError(w, r, lastErr)
}
