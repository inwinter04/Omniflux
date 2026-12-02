package dataplane

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/sjson"
)

const maxFileUploadBodyBytes = 64 * 1024 * 1024

// requireRouteID checks the OpenAI object ID and keeps malformed path values out of upstream calls.
func requireRouteID(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The "+name+" path parameter is required.",
			apiErrorOptions{Reason: "missing_id", Param: name})
		return "", false
	}
	if len(id) > 256 || strings.ContainsAny(id, " \t\r\n") {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The "+name+" path parameter is invalid.",
			apiErrorOptions{Reason: "invalid_id", Param: name})
		return "", false
	}
	return id, true
}

func contentTypePtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func modelFromQuery(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("model"))
}

func positiveLimit(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 || parsed > 100 {
		return fallback
	}
	return parsed
}

func optionalQuery(r *http.Request, name string) *string {
	value := strings.TrimSpace(r.URL.Query().Get(name))
	if value == "" {
		return nil
	}
	return &value
}

// finishFileBatch sends the normalized upstream object without ExtraFields and records zero usage.
func finishFileBatch(d Deps, w http.ResponseWriter, r *http.Request, served candidate, requestID uuid.UUID, attempts []AttemptRecord, totalMS int, body any) {
	if !writeFileBatchBody(w, r, body) {
		return
	}
	d.finalizeUnaryUsage(r, requestID, served, protocolForPath(r.URL.Path), usageSnapshot{}, 0, totalMS, attempts)
}

// writeFileBatchBody removes the Bifrost-only ExtraFields object before exposing the OpenAI contract.
func writeFileBatchBody(w http.ResponseWriter, r *http.Request, body any) bool {
	payload, err := json.Marshal(body)
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to serialize response.",
			apiErrorOptions{Reason: "internal_error", RequestID: requestIDFromContext(r.Context()).String()})
		return false
	}
	payload, err = sjson.DeleteBytes(payload, "extra_fields")
	if err != nil {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to normalize response.",
			apiErrorOptions{Reason: "internal_error", RequestID: requestIDFromContext(r.Context()).String()})
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
	return true
}

func writeBinary(d Deps, w http.ResponseWriter, r *http.Request, served candidate, requestID uuid.UUID, attempts []AttemptRecord, totalMS int, content []byte, contentType string) {
	if isHTMLFileContent(contentType, content) {
		htmlErr := &schemas.BifrostError{
			StatusCode: intPtr(http.StatusBadGateway),
			Type:       stringPtr("upstream_error"),
			Error: &schemas.ErrorField{
				Code:    stringPtr("unsupported_operation"),
				Message: "Upstream provider returned an HTML page instead of file content.",
			},
		}
		start := time.Now().Add(-time.Duration(totalMS) * time.Millisecond)
		d.recordChainFailureWithProtocol(r.Context(), nil, requestID, routeChain{served}, attempts, htmlErr,
			start, nil, usageSnapshot{}, protocolForPath(r.URL.Path))
		writeProtocolError(w, r, http.StatusBadGateway, "unsupported_operation",
			"Upstream provider returned an HTML page instead of file content.",
			apiErrorOptions{
				Type:      "upstream_error",
				Reason:    "upstream_file_content_unsupported",
				RequestID: requestIDFromContext(r.Context()).String(),
			})
		return
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
	d.finalizeUnaryUsage(r, requestID, served, protocolForPath(r.URL.Path), usageSnapshot{}, 0, totalMS, attempts)
}

func isHTMLFileContent(contentType string, content []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "text/html") {
		return true
	}
	trimmed := bytes.TrimLeft(content, " \t\r\n\uFEFF")
	prefix := trimmed
	if len(prefix) > 64 {
		prefix = prefix[:64]
	}
	lower := strings.ToLower(string(prefix))
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
} // UploadFile handles POST /v1/files; model is Omniflux's routing extension.
func (d Deps) UploadFile(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	if err := r.ParseMultipartForm(maxFileUploadBodyBytes); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The request must be multipart/form-data.",
			apiErrorOptions{Reason: "invalid_multipart", Detail: err.Error()})
		return
	}
	model := strings.TrimSpace(r.FormValue("model"))
	if model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}
	purpose := strings.TrimSpace(r.FormValue("purpose"))
	if purpose == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The purpose parameter is required.",
			apiErrorOptions{Reason: "missing_purpose", Param: "purpose"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The file parameter is required.",
			apiErrorOptions{Reason: "missing_file", Param: "file"})
		return
	}
	defer file.Close()
	content, err := io.ReadAll(http.MaxBytesReader(w, file, maxFileUploadBodyBytes))
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The uploaded file is missing or exceeds 64 MiB.",
			apiErrorOptions{Reason: "invalid_file", Detail: err.Error()})
		return
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, _, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIFiles, RequestID: usageRequestID, EstimatedInputTokens: 1,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostFileUploadResponse, usageSnapshot, *schemas.BifrostError) {
		resp, err := d.Engine.Client().FileUploadRequest(bctx, &schemas.BifrostFileUploadRequest{
			Provider: provider, Model: &model, File: content, Filename: header.Filename,
			Purpose: schemas.FilePurpose(purpose), ContentType: contentTypePtr(header.Header.Get("Content-Type")),
		})
		return resp, usageSnapshot{}, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	finishFileBatch(d, w, r, served, usageRequestID, attempts, totalMS, map[string]any{
		"id": result.ID, "object": "file", "bytes": result.Bytes,
		"created_at": result.CreatedAt, "filename": result.Filename,
		"purpose": result.Purpose, "status": result.Status,
	})
}

func (d Deps) ListFiles(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	executeFileOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostFileListResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		req := &schemas.BifrostFileListRequest{
			Provider: provider, Model: &model, Limit: positiveLimit(r.URL.Query().Get("limit"), 20),
			After: optionalQuery(r, "after"), Order: optionalQuery(r, "order"),
		}
		if purpose := strings.TrimSpace(r.URL.Query().Get("purpose")); purpose != "" {
			req.Purpose = schemas.FilePurpose(purpose)
		}
		resp, err := d.Engine.Client().FileListRequest(bctx, req)
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) RetrieveFile(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "file")
	if !ok {
		return
	}
	executeFileOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostFileRetrieveResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().FileRetrieveRequest(bctx, &schemas.BifrostFileRetrieveRequest{Provider: provider, Model: &model, FileID: id})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) DeleteFile(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "file")
	if !ok {
		return
	}
	executeFileOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostFileDeleteResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().FileDeleteRequest(bctx, &schemas.BifrostFileDeleteRequest{Provider: provider, Model: &model, FileID: id})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) FileContent(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "file")
	if !ok {
		return
	}
	executeFileOperation(d, w, r, usageRequestID, true, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostFileContentResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().FileContentRequest(bctx, &schemas.BifrostFileContentRequest{Provider: provider, Model: &model, FileID: id})
		return resp, usageSnapshot{}, err
	})
}

// executeFileOperation routes a GET/DELETE file operation selected by ?model=.
func executeFileOperation[T any](d Deps, w http.ResponseWriter, r *http.Request, requestID uuid.UUID, binary bool,
	call func(candidate, schemas.ModelProvider, *schemas.BifrostContext) (*T, usageSnapshot, *schemas.BifrostError),
) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	model := modelFromQuery(r)
	if model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model query parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}
	w.Header().Set("X-Request-ID", requestID.String())
	result, served, _, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIFiles, RequestID: requestID, EstimatedInputTokens: 1,
	}, call)
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	if binary {
		if content, ok := any(result).(*schemas.BifrostFileContentResponse); ok {
			writeBinary(d, w, r, served, requestID, attempts, totalMS, content.Content, content.ContentType)
			return
		}
	}
	finishFileBatch(d, w, r, served, requestID, attempts, totalMS, result)
}

// parseBatchCreate accepts the OpenAI shape plus the Omniflux routing extension.
func parseBatchCreate(w http.ResponseWriter, r *http.Request) (*schemas.BifrostBatchCreateRequest, string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFileUploadBodyBytes))
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body cannot be read or exceeds size limit.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return nil, "", false
	}
	var body struct {
		Model              string                     `json:"model"`
		InputFileID        string                     `json:"input_file_id"`
		Endpoint           string                     `json:"endpoint"`
		CompletionWindow   string                     `json:"completion_window"`
		Metadata           map[string]string          `json:"metadata"`
		Requests           []schemas.BatchRequestItem `json:"requests"`
		OutputExpiresAfter *schemas.BatchExpiresAfter `json:"output_expires_after"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return nil, "", false
	}
	if body.Model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return nil, "", false
	}
	if body.InputFileID == "" && len(body.Requests) == 0 {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "input_file_id or requests is required.",
			apiErrorOptions{Reason: "missing_batch_input"})
		return nil, "", false
	}
	req := &schemas.BifrostBatchCreateRequest{
		InputFileID: body.InputFileID, Requests: body.Requests, Endpoint: schemas.BatchEndpoint(body.Endpoint),
		CompletionWindow: body.CompletionWindow, Metadata: body.Metadata, OutputExpiresAfter: body.OutputExpiresAfter,
	}
	return req, body.Model, true
}

func (d Deps) CreateBatch(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	req, model, ok := parseBatchCreate(w, r)
	if !ok {
		return
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, _, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIBatches, RequestID: usageRequestID, EstimatedInputTokens: 1,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchCreateResponse, usageSnapshot, *schemas.BifrostError) {
		req.Model = &model
		req.Provider = provider
		resp, err := d.Engine.Client().BatchCreateRequest(bctx, req)
		return resp, usageSnapshot{}, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	finishFileBatch(d, w, r, served, usageRequestID, attempts, totalMS, result)
}

func (d Deps) ListBatches(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	executeBatchOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchListResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().BatchListRequest(bctx, &schemas.BifrostBatchListRequest{
			Provider: provider, Model: &model, Limit: positiveLimit(r.URL.Query().Get("limit"), 20), After: optionalQuery(r, "after"),
		})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) RetrieveBatch(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "batch")
	if !ok {
		return
	}
	executeBatchOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchRetrieveResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().BatchRetrieveRequest(bctx, &schemas.BifrostBatchRetrieveRequest{Provider: provider, Model: &model, BatchID: id})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) CancelBatch(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "batch")
	if !ok {
		return
	}
	executeBatchOperation(d, w, r, usageRequestID, false, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchCancelResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().BatchCancelRequest(bctx, &schemas.BifrostBatchCancelRequest{Provider: provider, Model: &model, BatchID: id})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) DeleteBatch(w http.ResponseWriter, r *http.Request) {
	usageRequestID := requestIDFromContext(r.Context())
	id, ok := requireRouteID(w, r, "batch")
	if !ok {
		return
	}
	executeBatchOperation(d, w, r, usageRequestID, true, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchDeleteResponse, usageSnapshot, *schemas.BifrostError) {
		model := cand.UpstreamModel
		resp, err := d.Engine.Client().BatchDeleteRequest(bctx, &schemas.BifrostBatchDeleteRequest{Provider: provider, Model: &model, BatchID: id})
		return resp, usageSnapshot{}, err
	})
}

func (d Deps) BatchResults(w http.ResponseWriter, r *http.Request) {
	id, ok := requireRouteID(w, r, "batch")
	if !ok {
		return
	}
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	model := modelFromQuery(r)
	if model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model query parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, _, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIBatches, RequestID: usageRequestID, EstimatedInputTokens: 1,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostBatchResultsResponse, usageSnapshot, *schemas.BifrostError) {
		resp, err := d.Engine.Client().BatchResultsRequest(bctx, &schemas.BifrostBatchResultsRequest{Provider: provider, Model: &model, BatchID: id})
		return resp, usageSnapshot{}, err
	})
	if bifrostErr != nil {
		writeEndpointBifrostError(w, r, bifrostErr)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	encoder := json.NewEncoder(w)
	for _, item := range result.Results {
		if err := encoder.Encode(item); err != nil {
			// 客户端断开是普通取消;encoder 错误不改变已经定稿的成功状态。
			break
		}
	}
	d.finalizeUnaryUsage(r, usageRequestID, served, ClientProtocolOpenAIBatches, usageSnapshot{}, 0, totalMS, attempts)
}

// executeBatchOperation routes GET/POST id/DELETE batch operations selected by ?model=.
func executeBatchOperation[T any](d Deps, w http.ResponseWriter, r *http.Request, requestID uuid.UUID, mapUnsupportedOperation bool,
	call func(candidate, schemas.ModelProvider, *schemas.BifrostContext) (*T, usageSnapshot, *schemas.BifrostError),
) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	model := modelFromQuery(r)
	if model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model query parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return
	}
	w.Header().Set("X-Request-ID", requestID.String())
	result, served, _, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAIBatches, RequestID: requestID, EstimatedInputTokens: 1,
		MapUnsupportedOperation: mapUnsupportedOperation,
	}, call)
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			if mapUnsupportedOperation {
				_, errCode, _, _ := extractBifrostErrorInfo(bifrostErr)
				if errCode == "unsupported_operation" {
					writeProtocolError(w, r, http.StatusNotImplemented, "unsupported_operation", "The upstream provider does not currently support batch deletion.", apiErrorOptions{Type: "invalid_request_error", Reason: "unsupported_operation", RequestID: requestID.String()})
					return
				}
			}
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	finishFileBatch(d, w, r, served, requestID, attempts, totalMS, result)
}
