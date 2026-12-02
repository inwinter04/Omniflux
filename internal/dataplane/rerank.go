package dataplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	maxRerankBodyBytes = 8 * 1024 * 1024
	maxRerankDocuments = 100
	maxRerankTextRune  = 32 * 1024
)

// rerankRequest 是 /v1/rerank 的对外骨架;documents 支持 Cohere/Jina 的字符串或对象形态。
type rerankRequest struct {
	Model           string
	Query           string
	Documents       []schemas.RerankDocument
	TopN            *int
	ReturnDocuments *bool
}

func parseRerankRequest(w http.ResponseWriter, r *http.Request) (rerankRequest, bool) {
	var raw struct {
		Model           string                   `json:"model"`
		Query           string                   `json:"query"`
		Documents       []schemas.RerankDocument `json:"documents"`
		TopN            *int                     `json:"top_n"`
		ReturnDocuments *bool                    `json:"return_documents"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRerankBodyBytes))
	if err := decoder.Decode(&raw); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return rerankRequest{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body must contain exactly one JSON object.",
			apiErrorOptions{Reason: "invalid_json"})
		return rerankRequest{}, false
	}
	if raw.Model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return rerankRequest{}, false
	}
	if raw.Query == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The query parameter is required.",
			apiErrorOptions{Reason: "missing_query", Param: "query"})
		return rerankRequest{}, false
	}
	if len(raw.Documents) == 0 {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The documents parameter is required.",
			apiErrorOptions{Reason: "missing_documents", Param: "documents"})
		return rerankRequest{}, false
	}
	if len(raw.Documents) > maxRerankDocuments {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The documents array is too large.",
			apiErrorOptions{Reason: "too_many_documents", Param: "documents"})
		return rerankRequest{}, false
	}
	for _, document := range raw.Documents {
		if document.Text == "" && len(document.Data) == 0 {
			writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "A rerank document is empty.",
				apiErrorOptions{Reason: "empty_document", Param: "documents"})
			return rerankRequest{}, false
		}
	}
	if raw.TopN != nil && (*raw.TopN < 0 || *raw.TopN > len(raw.Documents)) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "top_n must be between zero and the document count.",
			apiErrorOptions{Reason: "invalid_top_n", Param: "top_n"})
		return rerankRequest{}, false
	}
	return rerankRequest{
		Model: raw.Model, Query: raw.Query, Documents: raw.Documents,
		TopN: raw.TopN, ReturnDocuments: raw.ReturnDocuments,
	}, true
}

// estimateRerankTokens uses the existing three-characters-per-token approximation only
// for budget/route estimation; final usage always follows the upstream response.
func estimateRerankTokens(req rerankRequest) int {
	total := len([]rune(req.Query))
	for _, document := range req.Documents {
		total += len([]rune(document.Text))
	}
	return max((total+2)/3, 1)
}

// Rerank handles POST /v1/rerank using the Cohere/Jina response shape.
func (d Deps) Rerank(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	req, ok := parseRerankRequest(w, r)
	if !ok {
		return
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, usage, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, req.Model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIRerank, RequiredCapability: "rerank",
		RequestID: usageRequestID, EstimatedInputTokens: estimateRerankTokens(req), EstimatedOutputTokens: 1,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostRerankResponse, usageSnapshot, *schemas.BifrostError) {
		documents := make([]schemas.RerankDocument, len(req.Documents))
		copy(documents, req.Documents)
		resp, err := d.Engine.Client().RerankRequest(bctx, &schemas.BifrostRerankRequest{
			Provider: provider, Model: cand.UpstreamModel, Query: req.Query, Documents: documents,
			Params: &schemas.RerankParameters{TopN: req.TopN, ReturnDocuments: req.ReturnDocuments},
		})
		var snapshot usageSnapshot
		if resp != nil {
			snapshot = usageSnapshot(usageFromBifrost(resp.Usage))
		}
		return resp, snapshot, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}

	inputTokens, outputTokens, cachedTokens, reasoningTokens := usage.InputTokens, usage.OutputTokens, usage.CachedTokens, usage.ReasoningTokens
	cost := served.costForUsage(usage)
	results := make([]schemas.RerankResult, len(result.Results))
	copy(results, result.Results)
	responseModel := result.Model
	if responseModel == "" {
		responseModel = served.UpstreamModel
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      result.ID,
		"results": results,
		"model":   responseModel,
		"usage": map[string]any{
			"input_tokens":  inputTokens,
			"output_tokens": outputTokens,
			"total_tokens":  inputTokens + outputTokens,
		},
	})
	d.finalizeUnaryUsage(r, usageRequestID, served, ClientProtocolOpenAIRerank,
		usageSnapshot{InputTokens: inputTokens, OutputTokens: outputTokens, CachedTokens: cachedTokens, ReasoningTokens: reasoningTokens},
		cost, totalMS, attempts)
}
