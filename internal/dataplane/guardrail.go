package dataplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/inwinter04/omniflux/internal/guardrail"
)

// Guardrail 在请求进入上游前和响应回到客户端前按组织策略做确定性检查。
// 它放在 Payload 合规外侧，避免被拦截后留下孤儿的用量载荷记录。
func (d Deps) Guardrail(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 模板管理与 token 计数不是发给模型的业务内容；Agent 请求不跳过。
		if r.Method != http.MethodPost || strings.Contains(r.URL.Path, "/prompt-templates/") ||
			strings.HasSuffix(r.URL.Path, "/count_tokens") {
			next.ServeHTTP(w, r)
			return
		}
		keyCtx, ok := keyFromContext(r.Context())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		// 请求级指针让处理器和输出检查共享同一份待写缓存状态。
		cacheState := responseCacheStateFrom(r)
		if cacheState == nil {
			cacheState = &responseCacheState{}
			r = r.WithContext(withResponseCacheState(r.Context(), cacheState))
		}

		policy, err := guardrail.LoadPolicy(r.Context(), d.Pool, keyCtx.OrganizationID)
		if err != nil {
			d.writeGuardrailUnavailable(w, r, err)
			return
		}
		engine, err := guardrail.NewEngine(policy)
		if err != nil {
			d.writeGuardrailUnavailable(w, r, err)
			return
		}
		if !engine.InputActive() && !engine.OutputActive() {
			next.ServeHTTP(w, r)
			return
		}
		cacheState.guarded = engine.OutputActive()
		d.serveGuarded(w, r, next, engine, keyCtx)
	})
}

// serveGuarded 只负责已拿到 Engine 后的请求改写、输出缓冲和放行动作，便于不连数据库单测。
func (d Deps) serveGuarded(w http.ResponseWriter, r *http.Request, next http.Handler, engine *guardrail.Engine, keyCtx apiKeyContext) {
	cacheState := responseCacheStateFrom(r)
	if engine.InputActive() {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxChatBodyBytes))
		if err != nil {
			writeProtocolError(w, r, http.StatusBadRequest, "invalid_request", "Request body cannot be read or exceeds size limit.",
				apiErrorOptions{Reason: "invalid_json", Detail: err.Error()})
			return
		}
		// 后续 handler 和下方放行路径都必须还能读到原始请求体；只有确认脱敏后才替换字节。
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		contentType := strings.ToLower(r.Header.Get("Content-Type"))

		var value any
		if strings.HasPrefix(contentType, "multipart/form-data") {
			// multipart 只检查文本表单字段,音频/文件字节不进入规则引擎。
			form, err := multipart.NewReader(bytes.NewReader(body), contentTypeBoundary(contentType)).ReadForm(32 * 1024 * 1024)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			text := make(map[string]any)
			for key, values := range form.Value {
				if len(values) > 0 {
					text[key] = values[0]
				}
			}
			value = text
		} else {
			decoder := json.NewDecoder(bytes.NewReader(body))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				next.ServeHTTP(w, r)
				return
			}
		}
		decision := engine.InspectRequest(value)
		if decision.Blocked != nil {
			d.logGuardrailEvent("guardrail request blocked", keyCtx, decision.Blocked, decision.Blocked.Check, guardrail.StageInput)
			writeProtocolError(w, r, http.StatusBadRequest, "guardrail_blocked", "Request blocked by input guardrail.",
				apiErrorOptions{Reason: "guardrail_blocked", Params: hitParams(decision.Blocked, guardrail.StageInput)})
			return
		}
		if decision.Flagged {
			d.logGuardrailEvent("guardrail request flagged", keyCtx, nil, guardrail.CheckPromptInjection, guardrail.StageInput)
		}
		reason, blocked := d.invokeExtensionPoint(r.Context(), keyCtx.OrganizationID, "guardrail", map[string]any{
			"stage":      guardrail.StageInput,
			"request_id": requestIDFromContext(r.Context()).String(),
			"request":    value,
		})
		if blocked {
			writeProtocolError(w, r, http.StatusForbidden, "guardrail_plugin_blocked", "Request blocked by a guardrail plugin.",
				apiErrorOptions{Reason: "guardrail_plugin_blocked", Params: map[string]any{"stage": guardrail.StageInput, "reason": reason}})
			return
		}
		if decision.Redacted {
			// value 的所有类型都来自 JSON 解码，重新编码一定能产生合法 JSON。
			encoded, _ := json.Marshal(value)
			r.Body = io.NopCloser(bytes.NewReader(encoded))
			r.ContentLength = int64(len(encoded))
		}
	}

	if !engine.OutputActive() {
		next.ServeHTTP(w, r)
		return
	}

	// 输出检查需要拿到完整文本，因此先暂存成功响应；客户端断开时通过 done 让处理链及时停止。
	held := newHeldResponseWriter(w, r.Context().Done())
	next.ServeHTTP(held, r)
	if held.status != http.StatusOK {
		held.release()
		return
	}

	contentType := strings.ToLower(held.header.Get("Content-Type"))
	switch {
	case strings.Contains(contentType, "text/event-stream"):
		var parts []string
		for _, line := range strings.Split(held.body.String(), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				continue
			}
			// 单行解析不了就跳过这一行，其余事件照常检查。
			var value any
			if err := json.Unmarshal([]byte(payload), &value); err != nil {
				continue
			}
			parts = append(parts, collectGuardrailText(value))
		}
		outputText := strings.Join(parts, "\n")
		if hit := engine.InspectOutput(outputText); hit != nil {
			d.writeGuardrailBlockedResponse(w, r, keyCtx, hit)
			return
		}
		reason, blocked := d.invokeExtensionPoint(r.Context(), keyCtx.OrganizationID, "guardrail", map[string]any{
			"stage":      guardrail.StageOutput,
			"request_id": requestIDFromContext(r.Context()).String(),
			"text":       outputText,
		})
		if blocked {
			writeProtocolError(w, r, http.StatusForbidden, "guardrail_plugin_blocked", "Response blocked by a guardrail plugin.",
				apiErrorOptions{Reason: "guardrail_plugin_blocked", Params: map[string]any{"stage": guardrail.StageOutput, "reason": reason}})
			return
		}
	case strings.Contains(contentType, "json"):
		var value any
		if err := json.Unmarshal(held.body.Bytes(), &value); err != nil {
			held.release()
			return
		}
		outputText := collectGuardrailText(value)
		if hit := engine.InspectOutput(outputText); hit != nil {
			d.writeGuardrailBlockedResponse(w, r, keyCtx, hit)
			return
		}
		reason, blocked := d.invokeExtensionPoint(r.Context(), keyCtx.OrganizationID, "guardrail", map[string]any{
			"stage":      guardrail.StageOutput,
			"request_id": requestIDFromContext(r.Context()).String(),
			"text":       outputText,
		})
		if blocked {
			writeProtocolError(w, r, http.StatusForbidden, "guardrail_plugin_blocked", "Response blocked by a guardrail plugin.",
				apiErrorOptions{Reason: "guardrail_plugin_blocked", Params: map[string]any{"stage": guardrail.StageOutput, "reason": reason}})
			return
		}
	}
	held.release()
	cacheState.commit(r.Context())
}

func contentTypeBoundary(contentType string) string {
	for _, part := range strings.Split(contentType, ";") {
		part = strings.TrimSpace(part)
		if value, found := strings.CutPrefix(part, "boundary="); found {
			return strings.Trim(value, "\"")
		}
	}
	return ""
}

func (d Deps) writeGuardrailUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	d.Logger.Error("guardrail policy load failed", "error", err)
	writeProtocolError(w, r, http.StatusServiceUnavailable, "guardrail_unavailable", "Guardrail policy is temporarily unavailable.",
		apiErrorOptions{Reason: "guardrail_check_failed"})
}

func (d Deps) writeGuardrailBlockedResponse(w http.ResponseWriter, r *http.Request, keyCtx apiKeyContext, hit *guardrail.Hit) {
	d.logGuardrailEvent("guardrail request blocked", keyCtx, hit, hit.Check, guardrail.StageOutput)
	writeProtocolError(w, r, http.StatusBadRequest, "guardrail_blocked", "Response blocked by output guardrail.",
		apiErrorOptions{Reason: "guardrail_blocked", Params: hitParams(hit, guardrail.StageOutput)})
}

// logGuardrailEvent 只记录稳定标识，不记录命中的原文或敏感词。
func (d Deps) logGuardrailEvent(event string, keyCtx apiKeyContext, hit *guardrail.Hit, check, stage string) {
	args := []any{
		"organization_id", keyCtx.OrganizationID,
		"api_key_id", keyCtx.KeyID,
		"project_id", keyCtx.ProjectID,
		"application_id", keyCtx.ApplicationID,
		"stage", stage,
		"check", check,
	}
	if hit != nil && hit.Check == guardrail.CheckCustomRule {
		args = append(args, "rule", hit.Rule)
	}
	if hit != nil && hit.Check == guardrail.CheckBlockedKeyword {
		args = append(args, "keyword_index", hit.KeywordIndex)
	}
	d.Logger.Info(event, args...)
}

func hitParams(hit *guardrail.Hit, stage string) map[string]any {
	params := map[string]any{"stage": stage, "check": hit.Check}
	if hit.Check == guardrail.CheckCustomRule {
		params["rule"] = hit.Rule
	}
	return params
}

// collectGuardrailText 把 JSON 中的对话文本按遍历顺序拼接给输出检查。
func collectGuardrailText(value any) string {
	var parts []string
	guardrail.WalkText(value, func(_ string, slot *string) {
		parts = append(parts, *slot)
	})
	return strings.Join(parts, "\n")
}

// heldResponseWriter 先暂存 200 响应，等输出检查通过后再一次性写回客户端。
type heldResponseWriter struct {
	target  http.ResponseWriter
	header  http.Header
	status  int
	body    bytes.Buffer
	done    <-chan struct{}
	doneErr error
}

func newHeldResponseWriter(target http.ResponseWriter, done <-chan struct{}) *heldResponseWriter {
	return &heldResponseWriter{target: target, header: make(http.Header), done: done, doneErr: context.Canceled}
}

func (w *heldResponseWriter) Header() http.Header { return w.header }

func (w *heldResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *heldResponseWriter) Write(data []byte) (int, error) {
	select {
	case <-w.done:
		return 0, w.doneErr
	default:
	}
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(data)
}

func (w *heldResponseWriter) Flush() {
	select {
	case <-w.done:
		return
	default:
	}
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
}

func (w *heldResponseWriter) Unwrap() http.ResponseWriter { return w.target }

func (w *heldResponseWriter) release() {
	for key, values := range w.header {
		w.target.Header()[key] = values
	}
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	w.target.WriteHeader(status)
	_, _ = w.target.Write(w.body.Bytes())
}
