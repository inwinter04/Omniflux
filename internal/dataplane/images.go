package dataplane

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/maximhq/bifrost/core/schemas"
)

const maxImageBodyBytes = 2 * 1024 * 1024

// imageGenerationRequest follows OpenAI images/generations; no edit or variation inputs are accepted.
type imageGenerationRequest struct {
	Model          string
	Prompt         string
	N              *int
	Size           *string
	Quality        *string
	ResponseFormat *string
}

func parseImageGenerationRequest(w http.ResponseWriter, r *http.Request) (imageGenerationRequest, bool) {
	var raw struct {
		Model          string  `json:"model"`
		Prompt         string  `json:"prompt"`
		N              *int    `json:"n"`
		Size           *string `json:"size"`
		Quality        *string `json:"quality"`
		ResponseFormat *string `json:"response_format"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImageBodyBytes))
	if err := decoder.Decode(&raw); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return imageGenerationRequest{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body must contain exactly one JSON object.",
			apiErrorOptions{Reason: "invalid_json"})
		return imageGenerationRequest{}, false
	}
	if raw.Model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return imageGenerationRequest{}, false
	}
	if raw.Prompt == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The prompt parameter is required.",
			apiErrorOptions{Reason: "missing_prompt", Param: "prompt"})
		return imageGenerationRequest{}, false
	}
	if raw.N != nil && (*raw.N < 1 || *raw.N > 10) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "n must be between 1 and 10.",
			apiErrorOptions{Reason: "invalid_n", Param: "n"})
		return imageGenerationRequest{}, false
	}
	if raw.ResponseFormat != nil && *raw.ResponseFormat != "url" && *raw.ResponseFormat != "b64_json" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "response_format must be url or b64_json.",
			apiErrorOptions{Reason: "invalid_response_format", Param: "response_format"})
		return imageGenerationRequest{}, false
	}
	return imageGenerationRequest{
		Model: raw.Model, Prompt: raw.Prompt, N: raw.N, Size: raw.Size,
		Quality: raw.Quality, ResponseFormat: raw.ResponseFormat,
	}, true
}

// ImageGeneration handles POST /v1/images/generations.
func (d Deps) ImageGeneration(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	req, ok := parseImageGenerationRequest(w, r)
	if !ok {
		return
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, usage, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, req.Model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIImages, RequiredCapability: "image_generation",
		RequestID: usageRequestID, EstimatedInputTokens: max((len([]rune(req.Prompt))+2)/3, 1), EstimatedOutputTokens: 1,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostImageGenerationResponse, usageSnapshot, *schemas.BifrostError) {
		params := &schemas.ImageGenerationParameters{
			N: req.N, Size: req.Size, Quality: req.Quality, ResponseFormat: req.ResponseFormat,
		}
		resp, err := d.Engine.Client().ImageGenerationRequest(bctx, &schemas.BifrostImageGenerationRequest{
			Provider: provider, Model: cand.UpstreamModel, Input: &schemas.ImageGenerationInput{Prompt: req.Prompt}, Params: params,
		})
		var snapshot usageSnapshot
		if resp != nil && resp.Usage != nil {
			snapshot = usageSnapshot{InputTokens: int64(resp.Usage.InputTokens), OutputTokens: int64(resp.Usage.OutputTokens)}
		}
		return resp, snapshot, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	if len(result.Data) == 0 {
		writeProtocolError(w, r, http.StatusBadGateway, "upstream_error", "Upstream returned no images.",
			apiErrorOptions{Reason: "upstream_empty_response"})
		return
	}
	data := make([]map[string]any, 0, len(result.Data))
	for _, image := range result.Data {
		item := map[string]any{"index": image.Index}
		if image.URL != "" {
			item["url"] = image.URL
		}
		if image.B64JSON != "" {
			item["b64_json"] = image.B64JSON
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list", "created": result.Created, "model": served.UpstreamModel, "data": data,
	})
	d.finalizeUnaryUsage(r, usageRequestID, served, ClientProtocolOpenAIImages, usage,
		served.costForUsage(usage), totalMS, attempts)
}
