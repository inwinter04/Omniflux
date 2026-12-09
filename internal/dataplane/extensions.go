package dataplane

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/inwinter04/omniflux/internal/plugin"
)

// invokeExtensionPoint 只阻塞已声明 block 的插件；插件自身失败不中断数据面请求。
func (d Deps) invokeExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string, payload any) (string, bool) {
	if d.Extensions == nil {
		return "", false
	}
	results, err := d.Extensions.InvokeExtensionPoint(ctx, organizationID, point, nil, "api_key", payload)
	reason, blocked, decisionErr := plugin.ExtensionBlockReason(results)
	if decisionErr != nil && d.Logger != nil {
		d.Logger.Warn("plugin extension invocation failed", "extension_point", point, "error", decisionErr)
	}
	if err != nil && d.Logger != nil {
		d.Logger.Warn("query plugin extension failed", "extension_point", point, "error", err)
	}
	return reason, blocked
}

type postChatResponseWriter struct {
	target      http.ResponseWriter
	header      http.Header
	status      int
	bytes       int64
	wroteHeader bool
}

func newPostChatResponseWriter(target http.ResponseWriter) *postChatResponseWriter {
	return &postChatResponseWriter{target: target, header: target.Header()}
}

func (w *postChatResponseWriter) Header() http.Header { return w.header }

func (w *postChatResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.target.WriteHeader(status)
}

func (w *postChatResponseWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	w.bytes += int64(len(data))
	return w.target.Write(data)
}

func (w *postChatResponseWriter) Flush() {
	if flusher, ok := w.target.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *postChatResponseWriter) Unwrap() http.ResponseWriter { return w.target }
