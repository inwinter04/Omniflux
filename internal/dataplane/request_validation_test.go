package dataplane

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// parseValidationError 读取数据面解析函数返回的 OpenAI 兼容错误契约。
func parseValidationError(t *testing.T, w *httptest.ResponseRecorder) (string, string, string) {
	t.Helper()
	var body struct {
		Error struct {
			Code   string `json:"code"`
			Reason string `json:"reason"`
			Param  string `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response %q: %v", w.Body.String(), err)
	}
	return body.Error.Code, body.Error.Reason, body.Error.Param
}

func requestWithBody(body string) (*httptest.ResponseRecorder, *http.Request) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	return w, r
}

func TestParseChatRequestMessages(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		reason string
	}{
		{name: "missing messages", body: `{"model":"m"}`, reason: "missing_messages"},
		{name: "null messages", body: `{"model":"m","messages":null}`, reason: "invalid_messages"},
		{name: "empty messages", body: `{"model":"m","messages":[]}`, reason: "invalid_messages"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, r := requestWithBody(tt.body)
			_, _, ok := parseChatRequest(w, r)
			if ok {
				t.Fatalf("parseChatRequest accepted body %s", tt.body)
			}
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			errType, reason, param := parseValidationError(t, w)
			if errType != "invalid_request" || reason != tt.reason || param != "messages" {
				t.Fatalf("error contract code=%s reason=%s param=%s", errType, reason, param)
			}
		})
	}

	w, r := requestWithBody(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	meta, input, ok := parseChatRequest(w, r)
	if !ok {
		t.Fatalf("parseChatRequest rejected valid body: %s", w.Body.String())
	}
	if meta.Model != "m" || len(input) != 1 || string(input[0].Role) != "user" {
		t.Fatalf("valid chat meta=%#v input=%#v", meta, input)
	}
}

func TestParseRequestsRejectTrailingJSON(t *testing.T) {
	chatValid := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	embeddingValid := `{"model":"m","input":"hello"}`
	tests := []struct {
		name  string
		parse func(w http.ResponseWriter, r *http.Request) bool
		body  string
	}{
		{name: "chat empty objects", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, _, ok := parseChatRequest(w, r)
			return ok
		}, body: `{} {}`},
		{name: "chat second object", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, _, ok := parseChatRequest(w, r)
			return ok
		}, body: chatValid + ` {}`},
		{name: "chat trailing garbage", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, _, ok := parseChatRequest(w, r)
			return ok
		}, body: `{} trailing`},
		{name: "embedding empty objects", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, ok := parseEmbeddingRequest(w, r)
			return ok
		}, body: `{} {}`},
		{name: "embedding second object", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, ok := parseEmbeddingRequest(w, r)
			return ok
		}, body: embeddingValid + ` {}`},
		{name: "embedding trailing garbage", parse: func(w http.ResponseWriter, r *http.Request) bool {
			_, ok := parseEmbeddingRequest(w, r)
			return ok
		}, body: `{} trailing`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tt.body))
			if tt.parse(w, r) {
				t.Fatalf("parser accepted body %s", tt.body)
			}
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", w.Code)
			}
			errType, reason, _ := parseValidationError(t, w)
			if errType != "invalid_request" || reason != "invalid_json" {
				t.Fatalf("error contract code=%s reason=%s", errType, reason)
			}
		})
	}

	w, r := requestWithBody(chatValid)
	if _, _, ok := parseChatRequest(w, r); !ok {
		t.Fatalf("parseChatRequest rejected single valid object: %s", w.Body.String())
	}
	embeddingRecorder := httptest.NewRecorder()
	embeddingRequest := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(embeddingValid))
	meta, ok := parseEmbeddingRequest(embeddingRecorder, embeddingRequest)
	if !ok {
		t.Fatalf("parseEmbeddingRequest rejected single valid object: %s", embeddingRecorder.Body.String())
	}
	if meta.Model != "m" || len(meta.Input) != 1 || meta.Input[0] != "hello" {
		t.Fatalf("valid embedding meta=%#v", meta)
	}
}
