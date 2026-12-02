package dataplane

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	maxSpeechBodyBytes        = 1 * 1024 * 1024
	maxTranscriptionBodyBytes = 32 * 1024 * 1024
	maxTranscriptionAudioFile = 25 * 1024 * 1024
)

// speechRequest 只暴露 OpenAI /v1/audio/speech 的必要字段。
type speechRequest struct {
	Model          string
	Input          string
	Voice          string
	Instructions   string
	ResponseFormat string
	Speed          *float64
}

func parseSpeechRequest(w http.ResponseWriter, r *http.Request) (speechRequest, bool) {
	var raw struct {
		Model          string   `json:"model"`
		Input          string   `json:"input"`
		Voice          string   `json:"voice"`
		Instructions   string   `json:"instructions"`
		ResponseFormat string   `json:"response_format"`
		Speed          *float64 `json:"speed"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSpeechBodyBytes))
	if err := decoder.Decode(&raw); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return speechRequest{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body must contain exactly one JSON object.",
			apiErrorOptions{Reason: "invalid_json"})
		return speechRequest{}, false
	}
	if raw.Model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return speechRequest{}, false
	}
	if raw.Input == "" || raw.Voice == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The input and voice parameters are required.",
			apiErrorOptions{Reason: "missing_speech_input", Param: "input"})
		return speechRequest{}, false
	}
	if raw.Speed != nil && (*raw.Speed < 0.25 || *raw.Speed > 4) {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "speed must be between 0.25 and 4.",
			apiErrorOptions{Reason: "invalid_speed", Param: "speed"})
		return speechRequest{}, false
	}
	if raw.ResponseFormat == "" {
		raw.ResponseFormat = "mp3"
	}
	return speechRequest{
		Model: raw.Model, Input: raw.Input, Voice: raw.Voice, Instructions: raw.Instructions,
		ResponseFormat: raw.ResponseFormat, Speed: raw.Speed,
	}, true
}

func speechContentType(format string) string {
	switch strings.ToLower(format) {
	case "mp3":
		return "audio/mpeg"
	case "opus":
		return "audio/ogg"
	case "aac":
		return "audio/aac"
	case "flac":
		return "audio/flac"
	case "wav":
		return "audio/wav"
	case "pcm":
		return "audio/pcm"
	default:
		return "application/octet-stream"
	}
}

// Speech handles POST /v1/audio/speech and writes the upstream audio bytes without retaining them.
func (d Deps) Speech(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	req, ok := parseSpeechRequest(w, r)
	if !ok {
		return
	}
	inputTokens := max((len([]rune(req.Input))+len([]rune(req.Instructions))+2)/3, 1)
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, usage, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, req.Model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAISpeech, RequiredCapability: "speech",
		RequestID: usageRequestID, EstimatedInputTokens: inputTokens, EstimatedOutputTokens: inputTokens,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostSpeechResponse, usageSnapshot, *schemas.BifrostError) {
		params := &schemas.SpeechParameters{
			VoiceConfig:    &schemas.SpeechVoiceInput{Voice: &req.Voice},
			Instructions:   req.Instructions,
			ResponseFormat: req.ResponseFormat,
			Speed:          req.Speed,
		}
		resp, err := d.Engine.Client().SpeechRequest(bctx, &schemas.BifrostSpeechRequest{
			Provider: provider, Model: cand.UpstreamModel, Input: &schemas.SpeechInput{Input: req.Input}, Params: params,
		})
		var snapshot usageSnapshot
		if resp != nil && resp.Usage != nil {
			snapshot = usageSnapshot{InputTokens: int64(resp.Usage.InputTokens), OutputTokens: int64(resp.Usage.OutputTokens)}
			if snapshot.InputTokens == 0 && resp.Usage.InputChars > 0 {
				snapshot.InputTokens = int64(max((resp.Usage.InputChars+2)/3, 1))
			}
		}
		return resp, snapshot, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	if len(result.Audio) == 0 && result.AudioBase64 == nil {
		writeProtocolError(w, r, http.StatusBadGateway, "upstream_error", "Upstream returned empty audio.",
			apiErrorOptions{Reason: "upstream_empty_response"})
		return
	}
	audio := result.Audio
	if len(audio) == 0 && result.AudioBase64 != nil {
		decoded, err := base64.StdEncoding.DecodeString(*result.AudioBase64)
		if err != nil {
			writeProtocolError(w, r, http.StatusBadGateway, "upstream_error", "Upstream audio could not be decoded.",
				apiErrorOptions{Reason: "upstream_invalid_audio"})
			return
		}
		audio = decoded
	}
	contentType := speechContentType(req.ResponseFormat)
	if value, ok := result.ExtraFields.ProviderResponseHeaders["Content-Type"]; ok && value != "" {
		contentType = value
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audio)
	d.finalizeUnaryUsage(r, usageRequestID, served, ClientProtocolOpenAISpeech, usage,
		served.costForUsage(usage), totalMS, attempts)
}

// transcriptionRequest is the multipart form accepted by POST /v1/audio/transcriptions.
type transcriptionRequest struct {
	Model                  string
	File                   []byte
	Filename               string
	Language               *string
	Prompt                 *string
	ResponseFormat         string
	Temperature            *float64
	TimestampGranularities []string
}

func parseTranscriptionRequest(w http.ResponseWriter, r *http.Request) (transcriptionRequest, bool) {
	if err := r.ParseMultipartForm(maxTranscriptionAudioFile); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The request must be multipart/form-data.",
			apiErrorOptions{Reason: "invalid_multipart", Detail: err.Error()})
		return transcriptionRequest{}, false
	}
	model := strings.TrimSpace(r.FormValue("model"))
	if model == "" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The model parameter is required.",
			apiErrorOptions{Reason: "missing_model", Param: "model"})
		return transcriptionRequest{}, false
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The file parameter is required.",
			apiErrorOptions{Reason: "missing_file", Param: "file"})
		return transcriptionRequest{}, false
	}
	defer file.Close()
	content, err := io.ReadAll(http.MaxBytesReader(w, file, maxTranscriptionAudioFile))
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The uploaded audio is missing or exceeds 25 MiB.",
			apiErrorOptions{Reason: "invalid_file", Detail: err.Error()})
		return transcriptionRequest{}, false
	}
	if len(content) == 0 {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The uploaded audio file is empty.",
			apiErrorOptions{Reason: "empty_file", Param: "file"})
		return transcriptionRequest{}, false
	}
	responseFormat := strings.TrimSpace(r.FormValue("response_format"))
	if responseFormat == "" {
		responseFormat = "json"
	}
	if responseFormat != "text" && responseFormat != "json" && responseFormat != "verbose_json" {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "response_format must be text, json, or verbose_json.",
			apiErrorOptions{Reason: "invalid_response_format", Param: "response_format"})
		return transcriptionRequest{}, false
	}
	req := transcriptionRequest{
		Model: model, File: content, Filename: header.Filename, ResponseFormat: responseFormat,
	}
	if value := strings.TrimSpace(r.FormValue("language")); value != "" {
		req.Language = &value
	}
	if value := r.FormValue("prompt"); value != "" {
		req.Prompt = &value
	}
	if value := strings.TrimSpace(r.FormValue("temperature")); value != "" {
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil || parsed < 0 || parsed > 1 {
			writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "temperature must be between zero and one.",
				apiErrorOptions{Reason: "invalid_temperature", Param: "temperature"})
			return transcriptionRequest{}, false
		}
		req.Temperature = &parsed
	}
	for _, value := range r.Form["timestamp_granularities[]"] {
		value = strings.TrimSpace(value)
		if value == "word" || value == "segment" {
			req.TimestampGranularities = append(req.TimestampGranularities, value)
		}
	}
	return req, true
}

// transcriptionOutput returns the body and content type requested by response_format.
func transcriptionOutput(resp *schemas.BifrostTranscriptionResponse, format string) (any, string) {
	if format == "json" {
		return map[string]any{"text": resp.Text}, "application/json"
	}
	if format != "verbose_json" {
		return resp.Text, "text/plain; charset=utf-8"
	}
	output := map[string]any{
		"object": "transcription.verbose",
		"text":   resp.Text,
	}
	if resp.Language != nil {
		output["language"] = *resp.Language
	}
	if resp.Duration != nil {
		output["duration"] = *resp.Duration
	}
	if len(resp.Segments) > 0 {
		output["segments"] = resp.Segments
	}
	if len(resp.Words) > 0 {
		output["words"] = resp.Words
	}
	if resp.Usage != nil {
		usage := map[string]any{}
		if resp.Usage.InputTokens != nil {
			usage["input_tokens"] = *resp.Usage.InputTokens
		}
		if resp.Usage.OutputTokens != nil {
			usage["output_tokens"] = *resp.Usage.OutputTokens
		}
		if resp.Usage.TotalTokens != nil {
			usage["total_tokens"] = *resp.Usage.TotalTokens
		}
		if resp.Usage.Seconds != nil {
			usage["seconds"] = *resp.Usage.Seconds
		}
		if len(usage) > 0 {
			output["usage"] = usage
		}
	}
	return output, "application/json"
}

// transcriptionUsage normalizes token-based usage; duration-only usage does not create fake tokens.
func transcriptionUsage(resp *schemas.BifrostTranscriptionResponse) usageSnapshot {
	if resp.Usage == nil {
		return usageSnapshot{}
	}
	var snapshot usageSnapshot
	if resp.Usage.InputTokens != nil {
		snapshot.InputTokens = int64(*resp.Usage.InputTokens)
	}
	if resp.Usage.OutputTokens != nil {
		snapshot.OutputTokens = int64(*resp.Usage.OutputTokens)
	}
	return snapshot
}

// Transcription handles POST /v1/audio/transcriptions with multipart audio.
func (d Deps) Transcription(w http.ResponseWriter, r *http.Request) {
	keyCtx, ok := keyFromContext(r.Context())
	if !ok {
		writeProtocolError(w, r, http.StatusUnauthorized, "missing_api_key", "Missing API key. Provide Authorization: Bearer <key>.")
		return
	}
	req, ok := parseTranscriptionRequest(w, r)
	if !ok {
		return
	}
	estimate := 1
	if req.Prompt != nil {
		estimate = max((len([]rune(*req.Prompt))+2)/3, 1)
	}
	usageRequestID := requestIDFromContext(r.Context())
	w.Header().Set("X-Request-ID", usageRequestID.String())
	result, served, usage, attempts, totalMS, bifrostErr := executeUnary(d, w, r, keyCtx, req.Model, unaryRouteOptions{
		Protocol: ClientProtocolOpenAITranscriptions, RequiredCapability: "transcription", RequestID: usageRequestID,
		EstimatedInputTokens: estimate, EstimatedOutputTokens: estimate,
	}, func(cand candidate, provider schemas.ModelProvider, bctx *schemas.BifrostContext) (*schemas.BifrostTranscriptionResponse, usageSnapshot, *schemas.BifrostError) {
		format := req.ResponseFormat
		resp, err := d.Engine.Client().TranscriptionRequest(bctx, &schemas.BifrostTranscriptionRequest{
			Provider: provider, Model: cand.UpstreamModel,
			Input: &schemas.TranscriptionInput{File: req.File, Filename: req.Filename},
			Params: &schemas.TranscriptionParameters{
				Language: req.Language, Prompt: req.Prompt, ResponseFormat: &format,
				Temperature: req.Temperature, TimestampGranularities: req.TimestampGranularities,
			},
		})
		var snapshot usageSnapshot
		if resp != nil {
			snapshot = transcriptionUsage(resp)
		}
		return resp, snapshot, err
	})
	if bifrostErr != nil || result == nil {
		if bifrostErr != nil {
			writeEndpointBifrostError(w, r, bifrostErr)
		}
		return
	}
	body, contentType := transcriptionOutput(result, req.ResponseFormat)
	if contentType == "application/json" {
		writeJSON(w, http.StatusOK, body)
	} else {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(result.Text))
	}
	d.finalizeUnaryUsage(r, usageRequestID, served, ClientProtocolOpenAITranscriptions, usage,
		served.costForUsage(usage), totalMS, attempts)
}
