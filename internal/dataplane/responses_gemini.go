package dataplane

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/schemas"

	"github.com/inwinter04/omniflux/internal/bifrostx"
)

// GeminiListModels handles GET /v1beta/models (Gemini CLI / Google GenAI SDK model discovery).
func (d Deps) GeminiListModels(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide x-goog-api-key or ?key=<key>.")
		return
	}
	items, err := d.listAuthorizedModels(r.Context(), keyCtx)
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to query model list.")
		return
	}

	type geminiModelEntry struct {
		Name                       string   `json:"name"`
		DisplayName                string   `json:"displayName"`
		SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
	}
	models := make([]geminiModelEntry, 0, len(items))
	for _, item := range items {
		models = append(models, geminiModelEntry{
			Name:                       "models/" + item.ID,
			DisplayName:                item.ID,
			SupportedGenerationMethods: []string{"generateContent", "streamGenerateContent", "countTokens"},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func parseGeminiModelAction(urlPath string) (model string, action string, ok bool) {
	trimmed := strings.TrimPrefix(urlPath, "/v1beta/models/")
	trimmed = strings.TrimPrefix(trimmed, "models/")
	idx := strings.LastIndex(trimmed, ":")
	if idx <= 0 || idx >= len(trimmed)-1 {
		return "", "", false
	}
	model = strings.TrimSpace(trimmed[:idx])
	action = strings.TrimSpace(trimmed[idx+1:])
	if model == "" {
		return "", "", false
	}
	return model, action, true
}

// GeminiModelAction handles POST /v1beta/models/{model}:{action}
// supporting :generateContent, :streamGenerateContent (?alt=sse or JSON array), and :countTokens.
func (d Deps) GeminiModelAction(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide x-goog-api-key or ?key=<key>.")
		return
	}

	requestedModel, action, parsed := parseGeminiModelAction(r.URL.Path)
	if !parsed {
		writeProtocolError(w, r, http.StatusNotFound, "not_found", "Invalid Gemini model action path.",
			apiErrorOptions{Reason: "invalid_model_action"})
		return
	}
	switch action {
	case "generateContent", "streamGenerateContent", "countTokens":
	default:
		writeProtocolError(w, r, http.StatusNotFound, "unsupported_action", "Unsupported Gemini model action.",
			apiErrorOptions{Reason: "unsupported_gemini_action", Params: map[string]any{"action": action}})
		return
	}

	cacheBypass, cacheTTL, cacheOK := cacheControlFromRequest(w, r)
	if !cacheOK {
		return
	}
	var wireReq gemini.GeminiGenerationRequest
	if _, ok := readJSONBody(w, r, &wireReq); !ok {
		return
	}
	wireReq.Model = requestedModel
	wireReq.Stream = action == "streamGenerateContent"
	wireReq.IsCountTokens = action == "countTokens"

	bctx := schemas.NewBifrostContext(r.Context(), schemas.NoDeadline)
	bifrostReq := wireReq.ToBifrostResponsesRequest(bctx)
	if bifrostReq == nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Invalid Gemini generation payload.",
			apiErrorOptions{Reason: "invalid_parameters"})
		return
	}

	if action == "countTokens" {
		d.handleGeminiCountTokens(r, w, keyCtx, requestedModel, bifrostReq)
		return
	}

	start := time.Now()
	reqCtx := ExtractResponsesRouteContext(bifrostReq, wireReq.Stream, ClientProtocolGeminiNative, keyCtx, r.Header, "")
	svc, found, allowed, loadErr := d.resolveAuthorizedTarget(r.Context(), keyCtx, requestedModel, "invoke")
	strategy := "auto"
	if loadErr == nil && found && allowed {
		strategy = svc.Policy.SessionAffinity.KeyStrategy
	}
	reqCtx.SessionKey = DeriveSessionKey(r, "", "", "", strategy)

	svc, decision, ok := d.resolveServiceAndRoute(w, r, keyCtx, requestedModel, reqCtx, "gemini_"+action)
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
		d.renderUnifiedResponseCacheHit(w, r, &keyCtx, svc, cacheEntry, requestedModel, reqCtx.SessionKey, ClientProtocolGeminiNative, wireReq.Stream, strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("alt")), "sse"), start)
		return
	}

	estOut := 2048
	if bifrostReq.Params != nil && bifrostReq.Params.MaxOutputTokens != nil && *bifrostReq.Params.MaxOutputTokens > 0 {
		estOut = *bifrostReq.Params.MaxOutputTokens
	}
	requestID := requestIDFromContext(r.Context())
	r = r.WithContext(withUpstreamTraceMetadata(r.Context(), requestID.String(), ClientProtocolGeminiNative))
	if !d.reserveBudgets(w, r, keyCtx, requestID, estimateChainBudgetCostByCurrency(decision.Chain, reqCtx.EstimatedInputTokens, estOut)) {
		return
	}
	if wireReq.Stream {
		finishLifecycle := d.beginStreamLifecycle()
		defer finishLifecycle()
	}
	defer d.releaseBudget(context.WithoutCancel(r.Context()), requestID)
	if err := d.recordPendingDecision(r.Context(), requestID, &keyCtx, nil, "api", svc, decision); err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record routing decision.")
		return
	}

	if !wireReq.Stream {
		d.handleGeminiNonStream(r, w, requestID, keyCtx, svc, decision, requestedModel, bifrostReq, start, cacheState)
		return
	}
	d.handleGeminiStream(r, w, requestID, keyCtx, svc, decision, requestedModel, bifrostReq, start, cacheState)
}

func (d Deps) handleGeminiCountTokens(r *http.Request, w http.ResponseWriter, keyCtx apiKeyContext,
	requestedModel string, bifrostReq *schemas.BifrostResponsesRequest) {
	reqCtx := ExtractResponsesRouteContext(bifrostReq, false, ClientProtocolGeminiNative, keyCtx, r.Header, "")
	svc, found, allowed, err := d.resolveAuthorizedTarget(r.Context(), keyCtx, requestedModel, "invoke")
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to resolve model service.")
		return
	}
	if !found {
		writeProtocolError(w, r, http.StatusNotFound, "model_not_found", "Model service does not exist or is not enabled.",
			apiErrorOptions{Reason: "model_not_found", Param: "model", Params: map[string]any{"model": requestedModel}})
		return
	}
	if !allowed {
		if svc.ID != uuid.Nil {
			d.auditDeniedModelAccess(r, keyCtx, svc.ID, "gemini_count_tokens")
		}
		writeProtocolError(w, r, http.StatusForbidden, "model_access_denied", "The current project is not allowed to invoke this model service.")
		return
	}

	scores := d.loadCandidateHealthWithBreaker(r.Context(), keyCtx.OrganizationID, svc.Candidates, svc.Policy.CircuitBreaker)
	decision := EvaluateRoute(svc.Candidates, svc.Policy, reqCtx, scores, d.fxRatesSnapshot(), 0)
	for _, cand := range decision.Chain {
		provider, pErr := bifrostx.EngineProviderKey(cand.AccountID, cand.Provider, cand.APIProtocol)
		if pErr != nil {
			continue
		}
		candReq := cloneResponsesRequestForCandidate(bifrostReq, provider, cand.UpstreamModel)
		cctx := schemas.NewBifrostContext(r.Context(), time.Now().Add(15*time.Second))
		cctx.SetValue(schemas.BifrostContextKeyAPIKeyID, cand.AccountID)
		if resp, bErr := d.Engine.Client().CountTokensRequest(cctx, candReq); bErr == nil && resp != nil {
			writeJSON(w, http.StatusOK, map[string]any{"totalTokens": resp.InputTokens})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"totalTokens": reqCtx.EstimatedInputTokens})
}

func (d Deps) handleGeminiNonStream(r *http.Request, w http.ResponseWriter, requestID uuid.UUID,
	keyCtx apiKeyContext, svc resolvedService, decision RouteDecision, requestedModel string,
	bifrostReq *schemas.BifrostResponsesRequest, start time.Time, cacheState *responseCacheState) {
	served, resp, attempts, bifrostErr := d.executeResponsesNonStreamChain(r.Context(), svc, decision.Chain, bifrostReq, nil)
	if bifrostErr != nil {
		d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, decision.Chain, attempts, bifrostErr, start, nil, usageSnapshot{}, ClientProtocolGeminiNative)
		writeProtocolBifrostError(w, r, bifrostErr)
		return
	}

	out := gemini.ToGeminiResponsesResponse(resp)
	if out == nil {
		writeProtocolError(w, r, http.StatusBadGateway, "upstream_error", "Failed to convert upstream response into Gemini format.")
		return
	}
	if requestedModel != "" {
		out.ModelVersion = requestedModel
	}
	if cacheState != nil {
		if raw, err := json.Marshal(resp); err == nil {
			cacheState.prepareWrite(r, responseCacheEntry{Kind: "responses", Response: raw, Candidate: responseCacheCandidateFrom(served), Usage: usageFromResponses(resp.Usage)})
		}
	}
	writeJSON(w, http.StatusOK, out)

	snap := usageFromResponses(resp.Usage)
	d.finalizeResponsesUsage(r.Context(), requestID, keyCtx, svc, decision, served, attempts, snap, ClientProtocolGeminiNative, start, nil)
}

func (d Deps) handleGeminiStream(r *http.Request, w http.ResponseWriter, requestID uuid.UUID,
	keyCtx apiKeyContext, svc resolvedService, decision RouteDecision, requestedModel string,
	bifrostReq *schemas.BifrostResponsesRequest, start time.Time, cacheState *responseCacheState) {
	winner, attempts, lastErr, lastTTFT, clientAborted := d.openResponsesStreamWinner(r, svc, decision, bifrostReq, nil)
	if winner == nil {
		d.handleResponsesStreamPreCommitFailure(r, w, requestID, keyCtx, decision, attempts, lastErr, lastTTFT, clientAborted, start, ClientProtocolGeminiNative)
		return
	}
	useSSE := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("alt")), "sse")
	flusher, ok := w.(http.Flusher)
	if !ok {
		winner.Attempt.finish(AttemptRecord{CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel, Outcome: "failed", ErrorClass: "streaming_unsupported"}, winner.Snapshot)
		winner.Cancel()
		winner.HalfOpen.release(context.WithoutCancel(r.Context()))
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "The current connection does not support streaming responses.",
			apiErrorOptions{Reason: "streaming_unsupported"})
		return
	}
	if cacheState != nil && !cacheState.bypass {
		setResponseCacheHeader(w, "MISS")
	}
	if useSSE {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	if !useSSE {
		_, _ = w.Write([]byte("[\n"))
	}
	flusher.Flush()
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
	state := gemini.NewBifrostToGeminiStreamState()
	wroteAnyChunk := false
	sawTerminalEvent := false
	var cachedUnified *schemas.BifrostResponsesResponse

	emitEvent := func(ev *schemas.BifrostResponsesStreamResponse) bool {
		if ev == nil {
			return true
		}
		if isResponsesTerminalEvent(ev) {
			sawTerminalEvent = true
		}
		if ev.Response != nil {
			if isResponsesTerminalEvent(ev) {
				copied := *ev.Response
				cachedUnified = &copied
			}
		}
		if ev.Response != nil && ev.Response.Usage != nil {
			mergeUsageSnapshot(&snapshot, usageFromResponses(ev.Response.Usage))
		}
		out := gemini.ToGeminiResponsesStreamResponse(ev, state)
		if out == nil {
			return true
		}
		if requestedModel != "" {
			out.ModelVersion = requestedModel
		}
		payload, err := json.Marshal(out)
		if err != nil {
			d.Logger.Warn("marshal gemini stream chunk failed", "request_id", requestID, "error", err)
			return false
		}
		if useSSE {
			if _, err := w.Write([]byte("data: " + string(payload) + "\n\n")); err != nil {
				return false
			}
		} else {
			prefix := ""
			if wroteAnyChunk {
				prefix = ",\n"
			}
			if _, err := w.Write([]byte(prefix + string(payload))); err != nil {
				return false
			}
		}
		wroteAnyChunk = true
		flusher.Flush()
		return true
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
		var keepalive *time.Ticker
		var keepaliveCh <-chan time.Time
		if useSSE {
			keepalive = time.NewTicker(sseKeepaliveInterval)
			defer keepalive.Stop()
			keepaliveCh = keepalive.C
		}
	streamLoop:
		for {
			select {
			case <-r.Context().Done():
				interrupted = true
				break streamLoop
			case <-keepaliveCh:
				if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
					interrupted = true
					break streamLoop
				}
				flusher.Flush()
			case chunk, open := <-winner.Stream:
				if !open {
					break streamLoop
				}
				if keepalive != nil {
					keepalive.Reset(sseKeepaliveInterval)
				}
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
		record := AttemptRecord{
			CandidateID: winner.Candidate.ID, Provider: winner.Candidate.Provider, UpstreamModel: winner.Candidate.UpstreamModel,
			LatencyMS: int(time.Since(start).Milliseconds()), Outcome: "interrupted",
		}
		winner.Attempt.finish(record, snapshot)
		attempts = append(attempts, record)
		d.recordStreamInterruptedWithProtocol(r.Context(), &keyCtx, requestID, winner.Candidate, attempts, start, firstTokenMS, snapshot, ClientProtocolGeminiNative)
		return
	}

	if streamErr == nil && !sawTerminalEvent {
		streamErr = &schemas.BifrostError{
			StatusCode: intPtr(http.StatusBadGateway),
			Type:       stringPtr("upstream_stream_closed"),
			Error:      &schemas.ErrorField{Message: "Upstream stream closed before completion."},
		}
		d.Logger.Warn("gemini stream closed without terminal event",
			"request_id", requestID,
			"provider", winner.Candidate.Provider,
			"upstream_model", winner.Candidate.UpstreamModel,
			"duration_ms", time.Since(start).Milliseconds())
	}

	if streamErr != nil {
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
		errFrame, _ := json.Marshal(map[string]any{
			"error": map[string]any{
				"code":       http.StatusBadGateway,
				"status":     "INTERNAL",
				"error_code": "upstream_error",
				"reason":     "upstream_request_failed",
				"message":    "Upstream request failed.",
				"detail":     errMsg,
				"request_id": requestID.String(),
			},
		})
		if useSSE {
			_, _ = w.Write([]byte("data: " + string(errFrame) + "\n\n"))
		} else {
			prefix := ""
			if wroteAnyChunk {
				prefix = ",\n"
			}
			_, _ = w.Write([]byte(prefix + string(errFrame) + "\n]"))
		}
		flusher.Flush()
		d.recordChainFailureWithProtocol(r.Context(), &keyCtx, requestID, decision.Chain, attempts, streamErr, start, firstTokenMS, snapshot, ClientProtocolGeminiNative)
		return
	}

	if !useSSE {
		_, _ = w.Write([]byte("\n]"))
		flusher.Flush()
	}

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
	d.finalizeResponsesUsage(r.Context(), requestID, keyCtx, svc, decision, winner.Candidate, attempts, snapshot, ClientProtocolGeminiNative, start, firstTokenMS)
}
