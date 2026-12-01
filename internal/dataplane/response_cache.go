package dataplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/providers/anthropic"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/redis/go-redis/v9"
	"github.com/tidwall/sjson"
)

const responseCacheKeyPrefix = "omniflux:response-cache:"

// ResponseCacheConfig 是模型服务上的响应缓存配置。
type ResponseCacheConfig struct {
	Enabled    bool `json:"enabled"`
	TTLSeconds int  `json:"ttl_seconds"`
}

// NormalizeResponseCacheConfig 校验配置;创建时未传 TTL 使用默认 600 秒。
func NormalizeResponseCacheConfig(enabled bool, ttlSeconds *int) (ResponseCacheConfig, error) {
	ttl := 600
	if ttlSeconds != nil {
		ttl = *ttlSeconds
	}
	if ttl < 1 || ttl > 86400 {
		return ResponseCacheConfig{}, errors.New("ttl out of range")
	}
	return ResponseCacheConfig{Enabled: enabled, TTLSeconds: ttl}, nil
}

func decodeResponseCacheConfig(raw []byte) (ResponseCacheConfig, bool) {
	var cfg ResponseCacheConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ResponseCacheConfig{}, false
	}
	if cfg.TTLSeconds < 1 || cfg.TTLSeconds > 86400 {
		return ResponseCacheConfig{}, false
	}
	return cfg, true
}

// responseCacheStore 只使用 Redis;多副本共享同一份数据,不做本地内存兜底。
type responseCacheStore struct {
	client *redis.Client
	logger *slog.Logger
}

func newResponseCacheStore(client *redis.Client, logger *slog.Logger) *responseCacheStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &responseCacheStore{client: client, logger: logger}
}

// responseCacheCandidate 保存写缓存时真实命中的候选信息,命中时用于用量留痕。
type responseCacheCandidate struct {
	ID            string `json:"id"`
	Provider      string `json:"provider"`
	AccountID     string `json:"account_id"`
	AccountName   string `json:"account_name"`
	UpstreamModel string `json:"upstream_model"`
	CostCurrency  string `json:"cost_currency"`
}

type responseCacheEntry struct {
	Kind      string                 `json:"kind"`
	Response  json.RawMessage        `json:"response"`
	Candidate responseCacheCandidate `json:"candidate"`
	Usage     usageSnapshot          `json:"usage"`
}

func responseCacheCandidateFrom(c candidate) responseCacheCandidate {
	return responseCacheCandidate{
		ID: c.ID, Provider: c.Provider, AccountID: c.AccountID, AccountName: c.AccountName,
		UpstreamModel: c.UpstreamModel, CostCurrency: c.CostCurrency,
	}
}

func (c responseCacheCandidate) toCandidate() candidate {
	return candidate{
		ID: c.ID, Provider: c.Provider, AccountID: c.AccountID, AccountName: c.AccountName,
		UpstreamModel: c.UpstreamModel, CostCurrency: c.CostCurrency,
	}
}

func (s *responseCacheStore) key(organizationID, serviceID uuid.UUID, canonical []byte) string {
	joined := organizationID.String() + "\x00" + serviceID.String() + "\x00" + string(canonical)
	digest := sha256.Sum256([]byte(joined))
	return fmt.Sprintf("%s%s:%s:%s", responseCacheKeyPrefix, organizationID, serviceID, hex.EncodeToString(digest[:]))
}

func (s *responseCacheStore) get(ctx context.Context, key string) (responseCacheEntry, bool, bool) {
	if s == nil || s.client == nil {
		return responseCacheEntry{}, false, false
	}
	raw, err := s.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return responseCacheEntry{}, false, true
	}
	if err != nil {
		s.logger.Warn("response cache lookup failed", "error", err)
		return responseCacheEntry{}, false, false
	}
	var entry responseCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil || len(entry.Response) == 0 {
		s.logger.Warn("response cache value is invalid")
		return responseCacheEntry{}, false, true
	}
	return entry, true, true
}

func (s *responseCacheStore) set(ctx context.Context, key string, ttl time.Duration, entry responseCacheEntry) {
	if s == nil || s.client == nil || ttl <= 0 {
		return
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		s.logger.Warn("marshal response cache value failed", "error", err)
		return
	}
	if err := s.client.Set(ctx, key, raw, ttl).Err(); err != nil {
		s.logger.Warn("response cache write failed", "error", err)
	}
}

// PurgeResponseCache 同步分批删除指定模型服务的全部响应缓存并返回实际删除数量。
func (d Deps) PurgeResponseCache(ctx context.Context, organizationID, serviceID uuid.UUID) (int64, error) {
	store := d.responseCache
	if store == nil || store.client == nil {
		return 0, errors.New("response cache unavailable")
	}
	var deleted int64
	var cursor uint64
	pattern := fmt.Sprintf("%s%s:%s:*", responseCacheKeyPrefix, organizationID, serviceID)
	for {
		keys, next, err := store.client.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return deleted, err
		}
		if len(keys) > 0 {
			removed, err := store.client.Del(ctx, keys...).Result()
			if err != nil {
				return deleted, err
			}
			deleted += removed
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return deleted, nil
}

// responseCacheState 是一次请求内的缓存指针;输出内容安全通过后由 Guardrail 提交写入。
type responseCacheState struct {
	store   *responseCacheStore
	orgID   uuid.UUID
	svcID   uuid.UUID
	ttl     time.Duration
	key     string
	bypass  bool
	guarded bool
	pending *responseCacheEntry

	chatStreamState    *schemas.ChatToResponsesStreamState
	chatStreamResponse *schemas.BifrostResponsesResponse
}

type responseCacheContextKey struct{}

func withResponseCacheState(ctx context.Context, state *responseCacheState) context.Context {
	return context.WithValue(ctx, responseCacheContextKey{}, state)
}

func responseCacheStateFrom(r *http.Request) *responseCacheState {
	state, _ := r.Context().Value(responseCacheContextKey{}).(*responseCacheState)
	return state
}

// beginResponseCacheState 复用 Guardrail 建立的请求级指针,避免处理链内替换 context 后外层不可见。
func (d Deps) beginResponseCacheState(r *http.Request, organizationID, serviceID uuid.UUID, cfg ResponseCacheConfig) *responseCacheState {
	state := responseCacheStateFrom(r)
	if state == nil {
		state = &responseCacheState{}
	}
	state.store = d.responseCache
	state.orgID = organizationID
	state.svcID = serviceID
	state.ttl = time.Duration(cfg.TTLSeconds) * time.Second
	return state
}

func (s *responseCacheState) prepare(canonical []byte) {
	if s == nil || s.store == nil {
		return
	}
	s.key = s.store.key(s.orgID, s.svcID, canonical)
}

func (s *responseCacheState) markBypass(w http.ResponseWriter) {
	if s == nil {
		return
	}
	s.bypass = true
	setResponseCacheHeader(w, "BYPASS")
}

func setResponseCacheHeader(w http.ResponseWriter, value string) {
	if w != nil {
		w.Header().Set("X-Omniflux-Cache", value)
	}
}

func (s *responseCacheState) lookup(w http.ResponseWriter, r *http.Request) (responseCacheEntry, bool, bool) {
	if s == nil || s.store == nil || s.key == "" || s.bypass {
		return responseCacheEntry{}, false, false
	}
	entry, hit, available := s.store.get(r.Context(), s.key)
	if !available {
		s.bypass = true
		setResponseCacheHeader(w, "BYPASS")
		return responseCacheEntry{}, false, false
	}
	if hit {
		setResponseCacheHeader(w, "HIT")
	} else {
		setResponseCacheHeader(w, "BYPASS")
	}
	return entry, hit, true
}

// prepareWrite 保存待写缓存;输出检查未启用时立即写入。
func (s *responseCacheState) prepareWrite(r *http.Request, entry responseCacheEntry) {
	if s == nil || s.store == nil || s.key == "" || s.bypass {
		return
	}
	if s.guarded {
		copied := entry
		s.pending = &copied
		return
	}
	s.store.set(r.Context(), s.key, s.ttl, entry)
}

// commit 在 Guardrail 输出检查通过后调用。
func (s *responseCacheState) commit(ctx context.Context) {
	if s == nil || !s.guarded || s.pending == nil || s.store == nil || s.key == "" {
		return
	}
	s.store.set(ctx, s.key, s.ttl, *s.pending)
	s.pending = nil
}

// cacheControlFromRequest 读取并剥离顶层 cache 字段;false 绕过,对象只能带整数 TTL。
func cacheControlFromRequest(w http.ResponseWriter, r *http.Request) (bypass bool, ttl *int, ok bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxChatBodyBytes))
	if err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body cannot be read or exceeds size limit.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return false, nil, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body is not valid JSON.",
			apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
		return false, nil, false
	}
	value, exists := probe["cache"]
	if !exists {
		// 保持原始字节不变,避免无 cache 字段的请求经历无意义重编码。
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		return false, nil, true
	}
	var directive any
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	if err := decoder.Decode(&directive); err != nil {
		writeInvalidCache(w, r, "invalid_cache")
		return false, nil, false
	}
	switch typed := directive.(type) {
	case bool:
		if !typed {
			bypass = true
		}
	case map[string]any:
		rawTTL, exists := typed["ttl"]
		if !exists {
			writeInvalidCache(w, r, "invalid_cache")
			return false, nil, false
		}
		number, isNumber := rawTTL.(json.Number)
		if !isNumber {
			writeInvalidCache(w, r, "invalid_cache")
			return false, nil, false
		}
		parsed, err := strconv.Atoi(number.String())
		if err != nil || parsed < 1 || parsed > 86400 {
			writeInvalidCache(w, r, "invalid_cache_ttl")
			return false, nil, false
		}
		ttl = &parsed
	default:
		writeInvalidCache(w, r, "invalid_cache")
		return false, nil, false
	}
	stripped, err := sjson.DeleteBytes(raw, "cache")
	if err != nil {
		writeInvalidCache(w, r, "invalid_cache")
		return false, nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(stripped))
	r.ContentLength = int64(len(stripped))
	return bypass, ttl, true
}

func writeInvalidCache(w http.ResponseWriter, r *http.Request, reason string) {
	writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "The response cache directive is invalid.",
		apiErrorOptions{Reason: reason})
}

// renderChatStreamResponseCacheHit 用完整缓存响应合成一个内容 chunk、usage chunk 和 DONE。
func (d Deps) renderChatStreamResponseCacheHit(w http.ResponseWriter, r *http.Request, requestID uuid.UUID,
	keyCtx *apiKeyContext, svc resolvedService, entry responseCacheEntry, requestedModel, sessionKey string, start time.Time) {
	var unified schemas.BifrostResponsesResponse
	if err := json.Unmarshal(entry.Response, &unified); err != nil {
		d.Logger.Warn("unmarshal cached response failed", "request_id", requestID, "error", err)
		apiError(w, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	resp := unified.ToBifrostChatResponse()
	if resp == nil || len(resp.Choices) == 0 {
		apiError(w, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	if requestedModel != "" {
		resp.Model = requestedModel
	}
	usage := usageFromBifrost(resp.Usage)
	served := entry.Candidate.toCandidate()
	decision := cacheHitDecision(svc, served, ClientProtocolOpenAIChat)
	decision.SessionKey = sessionKey
	flusher, ok := w.(http.Flusher)
	if !ok {
		apiError(w, http.StatusInternalServerError, "internal_error", "The current connection does not support streaming responses.",
			apiErrorOptions{Reason: "streaming_unsupported"})
		return
	}
	setResponseCacheHeader(w, "HIT")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	flusher.Flush()

	choice := resp.Choices[0]
	var message *schemas.ChatMessage
	if choice.ChatNonStreamResponseChoice != nil {
		message = choice.ChatNonStreamResponseChoice.Message
	}
	delta := &schemas.ChatStreamResponseChoiceDelta{}
	if message != nil {
		delta.Role = stringPtr(string(message.Role))
		delta.Content = message.Content.ContentStr
		if message.ChatAssistantMessage != nil {
			delta.Reasoning = message.ChatAssistantMessage.Reasoning
			delta.ToolCalls = message.ChatAssistantMessage.ToolCalls
			delta.Annotations = message.ChatAssistantMessage.Annotations
		}
	}
	contentChunk := chatStreamChunk{
		ID: resp.ID, Object: "chat.completion.chunk", Created: resp.Created, Model: requestedModel,
		Choices: []chatStreamChoice{{Index: 0, Delta: delta, FinishReason: choice.FinishReason}},
	}
	payload, err := json.Marshal(contentChunk)
	if err == nil {
		_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
		flusher.Flush()
	}
	final := chatStreamChunk{
		ID: resp.ID, Object: "chat.completion.chunk", Created: resp.Created, Model: requestedModel,
		Choices: []chatStreamChoice{},
		Usage: &chatCompletionUsage{
			PromptTokens: int(usage.InputTokens), CompletionTokens: int(usage.OutputTokens),
			TotalTokens: int(usage.InputTokens + usage.OutputTokens),
		},
	}
	if payload, err := json.Marshal(final); err == nil {
		_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	}
	firstToken := 0
	if err := d.finalizeCacheHit(r.Context(), requestID, keyCtx, svc, decision, served, usageSnapshot(usage), ClientProtocolOpenAIChat, start, &firstToken); err != nil {
		d.Logger.Warn("finalize cached chat usage failed", "request_id", requestID, "error", err)
	}
}

// lookupUnifiedResponseCache 是统一协议入口共用的键计算与缓存读取流程。
func (d Deps) lookupUnifiedResponseCache(w http.ResponseWriter, r *http.Request, keyCtx *apiKeyContext,
	svc resolvedService, bypass bool, ttlOverride *int, canonical []byte) (*responseCacheState, responseCacheEntry, bool, bool) {
	if !svc.ResponseCache.Enabled {
		return nil, responseCacheEntry{}, false, true
	}
	state := d.beginResponseCacheState(r, keyCtx.OrganizationID, svc.ID, svc.ResponseCache)
	if ttlOverride != nil {
		state.ttl = time.Duration(*ttlOverride) * time.Second
	}
	if bypass {
		state.markBypass(w)
		return state, responseCacheEntry{}, false, true
	}
	state.prepare(canonical)
	entry, hit, available := state.lookup(w, r)
	if !available {
		return state, responseCacheEntry{}, false, true
	}
	if hit {
		requestID := requestIDFromContext(r.Context())
		if !d.reserveBudgets(w, r, *keyCtx, requestID, map[string]float64{}) {
			return nil, responseCacheEntry{}, false, false
		}
	}
	return state, entry, hit, true
}

// renderUnifiedResponseCacheHit 按原始客户端协议还原非流式或流式响应。
func (d Deps) renderUnifiedResponseCacheHit(w http.ResponseWriter, r *http.Request, keyCtx *apiKeyContext,
	svc resolvedService, entry responseCacheEntry, requestedModel, sessionKey, protocol string,
	stream, useSSE bool, start time.Time) {
	var resp schemas.BifrostResponsesResponse
	if err := json.Unmarshal(entry.Response, &resp); err != nil {
		d.Logger.Warn("unmarshal cached response failed", "error", err)
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	if requestedModel != "" {
		resp.Model = requestedModel
	}
	served := entry.Candidate.toCandidate()
	snapshot := entry.Usage
	decision := cacheHitDecision(svc, served, protocol)
	decision.SessionKey = sessionKey
	setResponseCacheHeader(w, "HIT")
	if !stream {
		switch protocol {
		case ClientProtocolOpenAIResponses:
			normalizeResponsesOutputItems(&resp)
			payload, err := sanitizeOpenAIResponsesPayload(&resp)
			if err != nil {
				writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Failed to serialize cached response.")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case ClientProtocolAnthropicMessages:
			convCtx := schemas.NewBifrostContext(r.Context(), schemas.NoDeadline)
			out := anthropic.ToAnthropicResponsesResponse(convCtx, &resp)
			if out == nil {
				writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Cached response cannot be converted.")
				return
			}
			out.Model = requestedModel
			out.ExtraFields = nil
			writeJSON(w, http.StatusOK, out)
		case ClientProtocolGeminiNative:
			out := gemini.ToGeminiResponsesResponse(&resp)
			if out == nil {
				writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Cached response cannot be converted.")
				return
			}
			out.ModelVersion = requestedModel
			writeJSON(w, http.StatusOK, out)
		default:
			writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Cached response protocol is unsupported.")
			return
		}
		if err := d.finalizeCacheHit(r.Context(), requestIDFromContext(r.Context()), keyCtx, svc, decision, served, snapshot, protocol, start, nil); err != nil {
			d.Logger.Warn("finalize cached usage failed", "error", err)
		}
		return
	}

	created := schemas.BifrostResponsesStreamResponse{Type: schemas.ResponsesStreamResponseTypeCreated, Response: &resp, SequenceNumber: 0}
	completed := schemas.BifrostResponsesStreamResponse{Type: schemas.ResponsesStreamResponseTypeCompleted, Response: &resp, SequenceNumber: 1}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "The current connection does not support streaming responses.",
			apiErrorOptions{Reason: "streaming_unsupported"})
		return
	}
	switch protocol {
	case ClientProtocolOpenAIResponses:
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		flusher.Flush()
		for _, ev := range []*schemas.BifrostResponsesStreamResponse{&created, &completed} {
			payload, err := sanitizeOpenAIResponsesPayload(ev)
			if err != nil {
				return
			}
			_, _ = w.Write([]byte("event: " + string(ev.Type) + "\ndata: " + string(payload) + "\n\n"))
			flusher.Flush()
		}
	case ClientProtocolAnthropicMessages:
		convCtx := schemas.NewBifrostContext(r.Context(), schemas.NoDeadline)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		flusher.Flush()
		for _, ev := range []*schemas.BifrostResponsesStreamResponse{&created, &completed} {
			for _, frame := range anthropic.ToAnthropicResponsesStreamResponse(convCtx, ev) {
				if frame == nil {
					continue
				}
				if frame.Message != nil && requestedModel != "" {
					frame.Message.Model = requestedModel
				}
				payload, err := json.Marshal(frame)
				if err != nil {
					return
				}
				_, _ = w.Write([]byte("event: " + string(frame.Type) + "\ndata: " + string(payload) + "\n\n"))
			}
			flusher.Flush()
		}
	case ClientProtocolGeminiNative:
		state := gemini.NewBifrostToGeminiStreamState()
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
		first := true
		writeChunk := func(out *gemini.GenerateContentResponse) bool {
			if out == nil {
				return true
			}
			out.ModelVersion = requestedModel
			payload, err := json.Marshal(out)
			if err != nil {
				return false
			}
			if useSSE {
				_, _ = w.Write([]byte("data: " + string(payload) + "\n\n"))
			} else {
				if !first {
					_, _ = w.Write([]byte(",\n"))
				}
				_, _ = w.Write(payload)
			}
			first = false
			flusher.Flush()
			return true
		}
		for _, ev := range []*schemas.BifrostResponsesStreamResponse{&created, &completed} {
			if !writeChunk(gemini.ToGeminiResponsesStreamResponse(ev, state)) {
				return
			}
		}
		if !useSSE {
			_, _ = w.Write([]byte("\n]\n"))
		}
		flusher.Flush()
	default:
		writeProtocolError(w, r, http.StatusInternalServerError, "internal_error", "Cached response protocol is unsupported.")
		return
	}
	firstToken := 0
	if err := d.finalizeCacheHit(r.Context(), requestIDFromContext(r.Context()), keyCtx, svc, decision, served, snapshot, protocol, start, &firstToken); err != nil {
		d.Logger.Warn("finalize cached usage failed", "error", err)
	}
}

func canonicalEmbeddingRequest(model string, input []string) ([]byte, error) {
	return json.Marshal(map[string]any{"model": model, "input": input})
}

// renderEmbeddingResponseCacheHit 直接还原 embeddings 响应并按缓存 usage 计量。
func (d Deps) renderEmbeddingResponseCacheHit(w http.ResponseWriter, r *http.Request, keyCtx *apiKeyContext,
	svc resolvedService, entry responseCacheEntry, start time.Time) {
	var resp schemas.BifrostEmbeddingResponse
	if err := json.Unmarshal(entry.Response, &resp); err != nil {
		d.Logger.Warn("unmarshal cached embedding failed", "error", err)
		apiError(w, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	served := entry.Candidate.toCandidate()
	usage := usageInfo(entry.Usage)
	inputTokens, outputTokens, _, _ := usage.tokens()
	data := make([]map[string]any, 0, len(resp.Data))
	for _, item := range resp.Data {
		data = append(data, map[string]any{
			"object": "embedding", "index": item.Index, "embedding": item.Embedding,
		})
	}
	decision := cacheHitDecision(svc, served, ClientProtocolOpenAIEmbeddings)
	setResponseCacheHeader(w, "HIT")
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list", "model": entry.Candidate.UpstreamModel, "data": data,
		"usage": map[string]any{"prompt_tokens": inputTokens, "total_tokens": inputTokens + outputTokens},
	})
	if err := d.finalizeCacheHit(r.Context(), requestIDFromContext(r.Context()), keyCtx, svc, decision, served, entry.Usage, ClientProtocolOpenAIEmbeddings, start, nil); err != nil {
		d.Logger.Warn("finalize cached embedding usage failed", "error", err)
	}
}

// canonicalResponsesRequest 序列化统一请求,补齐被 schema 忽略的透传扩展并删除不影响输出的字段。
func canonicalResponsesRequest(req *schemas.BifrostResponsesRequest) ([]byte, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if req.Params == nil {
		return raw, nil
	}
	for _, field := range []string{"metadata", "stream_options", "prompt_cache_key", "prompt_cache_retention", "prompt_cache_options", "store", "user", "safety_identifier"} {
		raw, err = sjson.DeleteBytes(raw, "params."+field)
		if err != nil {
			return nil, err
		}
	}
	if len(req.Params.ExtraParams) == 0 {
		return raw, nil
	}
	extra, err := json.Marshal(req.Params.ExtraParams)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(raw, "params.extra_params", extra)
}

// canonicalChatRequest 与统一请求保持同一策略。
func canonicalChatRequest(req *schemas.BifrostChatRequest) ([]byte, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if req.Params == nil {
		return raw, nil
	}
	for _, field := range []string{"metadata", "stream_options", "prompt_cache_key", "prompt_cache_retention", "prompt_cache_options", "store", "user", "safety_identifier"} {
		raw, err = sjson.DeleteBytes(raw, "params."+field)
		if err != nil {
			return nil, err
		}
	}
	if len(req.Params.ExtraParams) == 0 {
		return raw, nil
	}
	extra, err := json.Marshal(req.Params.ExtraParams)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(raw, "params.extra_params", extra)
}

// beginChatStream 初始化 Chat 流到统一响应的装配状态。
func (s *responseCacheState) beginChatStream() {
	if s == nil || s.chatStreamState != nil {
		return
	}
	s.chatStreamState = schemas.AcquireChatToResponsesStreamState()
	s.chatStreamState.CreatedAt = int(time.Now().Unix())
}

// observeChatStream 只保存终态统一响应,不缓存逐步拼出的纯文本。
func (s *responseCacheState) observeChatStream(resp *schemas.BifrostChatResponse) {
	if s == nil || resp == nil {
		return
	}
	s.beginChatStream()
	for _, ev := range resp.ToBifrostResponsesStreamResponse(s.chatStreamState) {
		if ev == nil || ev.Response == nil {
			continue
		}
		switch ev.Type {
		case schemas.ResponsesStreamResponseTypeCreated,
			schemas.ResponsesStreamResponseTypeCompleted,
			schemas.ResponsesStreamResponseTypeIncomplete:
			copied := *ev.Response
			s.chatStreamResponse = &copied
		}
	}
}

// finalizeChatStreamUsage 把流末尾的 usage 补到终态统一响应。
func (s *responseCacheState) finalizeChatStreamUsage(snapshot usageSnapshot) {
	if s == nil || s.chatStreamResponse == nil {
		return
	}
	temp := &schemas.BifrostChatResponse{
		Usage: &schemas.BifrostLLMUsage{
			PromptTokens:     int(snapshot.InputTokens),
			CompletionTokens: int(snapshot.OutputTokens),
			TotalTokens:      int(snapshot.InputTokens + snapshot.OutputTokens),
			ReasoningTokens:  int(snapshot.ReasoningTokens),
			PromptTokensDetails: &schemas.ChatPromptTokensDetails{
				CachedReadTokens:  int(snapshot.CachedTokens),
				CachedWriteTokens: int(snapshot.CacheCreationTokens),
			},
		},
	}
	s.chatStreamResponse.Usage = temp.Usage.ToResponsesResponseUsage()
}

func (s *responseCacheState) marshaledChatStream() json.RawMessage {
	if s == nil || s.chatStreamResponse == nil {
		return []byte("{}")
	}
	raw, err := json.Marshal(s.chatStreamResponse)
	if err != nil {
		return []byte("{}")
	}
	if s.chatStreamState != nil {
		schemas.ReleaseChatToResponsesStreamState(s.chatStreamState)
		s.chatStreamState = nil
	}
	return raw
}

// lookupChatResponseCache 计算键、读取缓存并保证响应头在提交前设置。
func (d Deps) lookupChatResponseCache(w http.ResponseWriter, r *http.Request, keyCtx *apiKeyContext,
	svc resolvedService, bypass bool, ttlOverride *int, requestedModel string, input []schemas.ChatMessage,
	params *schemas.ChatParameters, sessionKey string) (*responseCacheState, responseCacheEntry, bool, bool) {
	if !svc.ResponseCache.Enabled {
		return nil, responseCacheEntry{}, false, true
	}
	state := d.beginResponseCacheState(r, keyCtx.OrganizationID, svc.ID, svc.ResponseCache)
	if ttlOverride != nil {
		state.ttl = time.Duration(*ttlOverride) * time.Second
	}
	if bypass {
		state.markBypass(w)
		return state, responseCacheEntry{}, false, true
	}
	req := &schemas.BifrostChatRequest{Model: requestedModel, Input: input, Params: params}
	canonical, err := canonicalChatRequest(req)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "internal_error", "Failed to calculate response cache key.")
		return nil, responseCacheEntry{}, false, false
	}
	state.prepare(canonical)
	entry, hit, available := state.lookup(w, r)
	if !available {
		return state, responseCacheEntry{}, false, true
	}
	if hit {
		requestID := requestIDFromContext(r.Context())
		if !d.reserveBudgets(w, r, *keyCtx, requestID, map[string]float64{}) {
			return nil, responseCacheEntry{}, false, false
		}
	}
	return state, entry, hit, true
}

// renderChatResponseCacheHit 把统一响应还原为 OpenAI Chat 响应。
func (d Deps) renderChatResponseCacheHit(w http.ResponseWriter, r *http.Request, requestID uuid.UUID,
	keyCtx *apiKeyContext, svc resolvedService, entry responseCacheEntry, requestedModel, sessionKey string, start time.Time) {
	var unified schemas.BifrostResponsesResponse
	if err := json.Unmarshal(entry.Response, &unified); err != nil {
		d.Logger.Warn("unmarshal cached response failed", "request_id", requestID, "error", err)
		apiError(w, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	resp := unified.ToBifrostChatResponse()
	if resp == nil {
		apiError(w, http.StatusInternalServerError, "internal_error", "Cached response is invalid.")
		return
	}
	if requestedModel != "" {
		resp.Model = requestedModel
	}
	usage := usageFromBifrost(resp.Usage)
	served := entry.Candidate.toCandidate()
	decision := cacheHitDecision(svc, served, ClientProtocolOpenAIChat)
	decision.SessionKey = sessionKey
	setResponseCacheHeader(w, "HIT")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(chatCompletionResponseFrom(entry.Candidate.UpstreamModel, requestedModel, resp, usage)); err != nil {
		d.Logger.Warn("write cached chat response failed", "request_id", requestID, "error", err)
	}
	if err := d.finalizeCacheHit(r.Context(), requestID, keyCtx, svc, decision, served, usageSnapshot(usage), ClientProtocolOpenAIChat, start, nil); err != nil {
		d.Logger.Warn("finalize cached chat usage failed", "request_id", requestID, "error", err)
	}
}

// cacheHitDecision 用缓存候选构造单项决策,不重新执行路由评分。
func cacheHitDecision(svc resolvedService, cached candidate, protocol string) RouteDecision {
	chain := routeChain{cached}
	return RouteDecision{
		Chain: chain, ChainIDs: []string{cached.ID}, PolicyID: uuidStrPtr(svc.PolicyID),
		PolicyVersion: svc.Policy.Version, Strategy: svc.Policy.Strategy,
		EffectiveStrategy: svc.Policy.Strategy, CompareCurrency: svc.Policy.CompareCurrency,
		Weights: svc.Policy.Weights, Protocol: protocol,
	}
}

// finalizeCacheHit 写入 pending 与 success 用量;硬预算已由 reserveBudgets(nil) 校验且无预占。
func (d Deps) finalizeCacheHit(ctx context.Context, requestID uuid.UUID, keyCtx *apiKeyContext, svc resolvedService,
	decision RouteDecision, cached candidate, snapshot usageSnapshot, protocol string, start time.Time, firstTokenMS *int) error {
	if err := d.recordPendingDecision(ctx, requestID, keyCtx, nil, "api", svc, decision); err != nil {
		return err
	}
	total := int(time.Since(start).Milliseconds())
	if svc.Policy.SessionAffinity.Enabled && decision.SessionKey != "" && cached.ID != "" {
		d.Affinity().Set(context.WithoutCancel(ctx), svc.ID.String(), decision.SessionKey, cached.ID,
			time.Duration(svc.Policy.SessionAffinity.TTLSeconds)*time.Second)
	}
	store := usageStore{pool: d.Pool, fxRates: d.fxRatesSnapshot()}
	return store.finalize(context.WithoutCancel(ctx), requestID, finalUsage{
		State: "success", StatusCode: intPtr(http.StatusOK), CandidateID: uuidPtr(cached.ID, cached.ID != ""),
		Provider:      stringPtrNil(logicalProviderName(cached.Provider), logicalProviderName(cached.Provider) != ""),
		UpstreamModel: stringPtrNil(cached.UpstreamModel, cached.UpstreamModel != ""),
		InputTokens:   snapshot.InputTokens, OutputTokens: snapshot.OutputTokens,
		CachedTokens: snapshot.CachedTokens, CacheCreationTokens: snapshot.CacheCreationTokens,
		ReasoningTokens: snapshot.ReasoningTokens, Protocol: protocol,
		Cost: 0, Currency: currencyOf(cached), FirstTokenMS: firstTokenMS, TotalMS: total, CacheHit: true,
		UsageSource: stringPtrNil("computed", snapshot.hasTokens()), AttemptTrail: attemptTrailFromRecords(nil),
	})
}
