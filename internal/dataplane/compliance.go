package dataplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/compliance"
)

type payloadRequestIDContextKey struct{}

func requestIDFromContext(ctx context.Context) uuid.UUID {
	if value, ok := ctx.Value(payloadRequestIDContextKey{}).(uuid.UUID); ok {
		return value
	}
	return uuid.New()
}

func (d Deps) PayloadCompliance(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || strings.Contains(r.URL.Path, "/agents/") || strings.Contains(r.URL.Path, "/prompt-templates/") ||
			strings.HasSuffix(r.URL.Path, "/count_tokens") {
			next.ServeHTTP(w, r)
			return
		}
		keyCtx, ok := keyFromContext(r.Context())
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		policy, err := compliance.LoadPolicy(r.Context(), d.Pool, keyCtx.OrganizationID)
		if err != nil || !policy.PayloadCaptureEnabled {
			next.ServeHTTP(w, r)
			return
		}
		limit := policy.MaxPayloadBytes
		if limit <= 0 {
			limit = compliance.DefaultMaxPayloadBytes
		}
		requestCapture := newLimitedBuffer(limit)
		requestBody := r.Body
		if r.Method == http.MethodPost && strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
			// multipart 只留存文本字段;文件字节必须丢弃,避免合规库存储音频/文件内容。
			texts, err := extractMultipartTexts(r)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			requestCapture.Write([]byte(texts))
		} else {
			requestBody = struct {
				io.Reader
				io.Closer
			}{Reader: io.TeeReader(r.Body, requestCapture), Closer: r.Body}
		}
		r.Body = requestBody
		requestID := uuid.New()
		r = r.WithContext(context.WithValue(r.Context(), payloadRequestIDContextKey{}, requestID))
		recorder := newPayloadResponseWriter(w, limit)
		next.ServeHTTP(recorder, r)
		captureTruncated := requestCapture.truncated || recorder.captureTruncated()
		if err := compliance.StorePayload(r.Context(), d.Pool, requestID, keyCtx.OrganizationID,
			requestCapture.String(), recorder.responseBody(), policy, captureTruncated); err != nil {
			d.Logger.Warn("store compliant usage payload failed", "request_id", requestID, "error", err)
		}
	})
}

type limitedBuffer struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	originalLength := len(data)
	remaining := b.limit - b.buffer.Len()
	if remaining <= 0 {
		if len(data) > 0 {
			b.truncated = true
		}
		return originalLength, nil
	}
	if len(data) > remaining {
		data = data[:remaining]
		b.truncated = true
	}
	_, _ = b.buffer.Write(data)
	return originalLength, nil
}

func (b *limitedBuffer) Bytes() []byte { return b.buffer.Bytes() }
func (b *limitedBuffer) Len() int      { return b.buffer.Len() }
func (b *limitedBuffer) Reset() {
	b.buffer.Reset()
	b.truncated = false
}

func extractMultipartTexts(r *http.Request) (string, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return "", err
	}
	form, err := multipart.NewReader(r.Body, params["boundary"]).ReadForm(32 * 1024 * 1024)
	if err != nil {
		return "", err
	}
	value := make(map[string]any, len(form.Value))
	for key, values := range form.Value {
		if len(values) > 0 {
			value[key] = values[0]
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (b *limitedBuffer) String() string {
	text := b.buffer.String()
	if b.truncated {
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return text
}

type payloadResponseWriter struct {
	http.ResponseWriter
	body   *limitedBuffer
	sse    *sseTextExtractor
	limit  int
	status int
}

func newPayloadResponseWriter(w http.ResponseWriter, limit int) *payloadResponseWriter {
	return &payloadResponseWriter{ResponseWriter: w, body: newLimitedBuffer(limit), limit: limit}
}

func (w *payloadResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		w.sse = newSSETextExtractor(w.limit)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *payloadResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.sse != nil {
		w.sse.Write(data)
	} else {
		_, _ = w.body.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *payloadResponseWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *payloadResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *payloadResponseWriter) responseBody() string {
	if w.sse != nil {
		w.sse.finish()
		return w.sse.output.String()
	}
	return w.body.String()
}

func (w *payloadResponseWriter) captureTruncated() bool {
	if w.sse != nil {
		return w.sse.truncated || w.sse.output.truncated
	}
	return w.body.truncated
}

type sseTextExtractor struct {
	line       *limitedBuffer
	output     *limitedBuffer
	discarding bool
	truncated  bool
}

func newSSETextExtractor(limit int) *sseTextExtractor {
	return &sseTextExtractor{line: newLimitedBuffer(limit), output: newLimitedBuffer(limit)}
}

func (e *sseTextExtractor) Write(data []byte) {
	for len(data) > 0 {
		if e.discarding {
			newline := bytes.IndexByte(data, '\n')
			if newline < 0 {
				return
			}
			e.discarding = false
			e.line.Reset()
			data = data[newline+1:]
			continue
		}
		newline := bytes.IndexByte(data, '\n')
		fragment := data
		if newline >= 0 {
			fragment = data[:newline]
		}
		_, _ = e.line.Write(fragment)
		if e.line.truncated {
			e.discarding = true
			e.truncated = true
		}
		if newline < 0 {
			return
		}
		if !e.discarding {
			e.processLine(e.line.Bytes())
		}
		e.line.Reset()
		e.discarding = false
		data = data[newline+1:]
	}
}

func (e *sseTextExtractor) processLine(line []byte) {
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "data:") {
		return
	}
	data := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
	if data == "" || data == "[DONE]" {
		return
	}
	var value any
	if json.Unmarshal([]byte(data), &value) == nil {
		appendPayloadText(e.output, value)
	}
}

func (e *sseTextExtractor) finish() {
	if e.line.Len() > 0 && !e.discarding {
		e.processLine(e.line.Bytes())
	}
	e.line.Reset()
	e.discarding = false
}

func textFromSSE(input string, limit int) string {
	extractor := newSSETextExtractor(limit)
	extractor.Write([]byte(input))
	extractor.finish()
	return extractor.output.String()
}

func appendPayloadText(output *limitedBuffer, value any) {
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"delta", "content", "text", "message", "response", "output", "choices", "candidates"} {
			if child, ok := typed[key]; ok {
				appendPayloadText(output, child)
			}
		}
	case []any:
		for _, child := range typed {
			appendPayloadText(output, child)
		}
	case string:
		_, _ = output.Write([]byte(typed))
	}
}
