package dataplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/guardrail"
)

func newGuardrailEngine(t *testing.T, policy guardrail.Policy) *guardrail.Engine {
	t.Helper()
	engine, err := guardrail.NewEngine(policy)
	if err != nil {
		t.Fatalf("new guardrail engine: %v", err)
	}
	return engine
}

func guardrailRequestBody(t *testing.T, next *bool, captured *[]byte) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*next = true
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("next read body: %v", err)
			return
		}
		*captured = body
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"output":"safe"}`))
	})
}

func requireGuardrailError(t *testing.T, recorder *httptest.ResponseRecorder, status int, code, reason, stage, check string) map[string]any {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status = %d body = %q, want %d", recorder.Code, recorder.Body.String(), status)
	}
	var envelope map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	errObject, ok := envelope["error"].(map[string]any)
	if !ok {
		t.Fatalf("response has no error object: %#v", envelope)
	}
	if errObject["code"] != code || errObject["reason"] != reason {
		t.Fatalf("error = %#v, want code=%s reason=%s", errObject, code, reason)
	}
	params, ok := errObject["params"].(map[string]any)
	if !ok {
		t.Fatalf("error params missing: %#v", errObject)
	}
	if params["stage"] != stage || params["check"] != check {
		t.Fatalf("params = %#v, want stage=%s check=%s", params, stage, check)
	}
	return params
}

func TestGuardrailBlocksInputBeforeNext(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		InputEnabled: true,
		CustomRules: []guardrail.CustomRule{{
			Name: "secret-rule", Pattern: "secret", Action: guardrail.RuleActionBlock,
		}},
	})
	called := false
	var body []byte
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"content":"this is secret"}`))

	deps.serveGuarded(recorder, request, guardrailRequestBody(t, &called, &body), engine, apiKeyContext{KeyID: uuid.New()})

	if called {
		t.Fatal("next was called after input was blocked")
	}
	params := requireGuardrailError(t, recorder, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked", "input", "custom_rule")
	if params["rule"] != "secret-rule" {
		t.Fatalf("rule param = %#v, want secret-rule", params["rule"])
	}
}

func TestGuardrailRedactsInputBody(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		InputEnabled: true,
		CustomRules: []guardrail.CustomRule{{
			Name: "email-rule", Pattern: `user@example\.com`, Action: guardrail.RuleActionRedact,
		}},
	})
	called := false
	var body []byte
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"content":"user@example.com"}`))
	recorder := httptest.NewRecorder()

	deps.serveGuarded(recorder, request, guardrailRequestBody(t, &called, &body), engine, apiKeyContext{})

	if !called {
		t.Fatal("next was not called")
	}
	want := `{"content":"[REDACTED]"}`
	if string(body) != want || request.ContentLength != int64(len(want)) {
		t.Fatalf("next body = %q content-length = %d, want %q (%d)", body, request.ContentLength, want, len(want))
	}
}

func TestGuardrailPreservesUnredactedInputBytes(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		InputEnabled: true,
		CustomRules: []guardrail.CustomRule{{
			Name: "other-rule", Pattern: "never-matches", Action: guardrail.RuleActionRedact,
		}},
	})
	called := false
	var body []byte
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	const original = `{"content":"original text"}`
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(original))
	recorder := httptest.NewRecorder()

	deps.serveGuarded(recorder, request, guardrailRequestBody(t, &called, &body), engine, apiKeyContext{})

	if !called || string(body) != original || request.ContentLength != int64(len(original)) {
		t.Fatalf("next=%v body=%q content-length=%d, want original %q (%d)",
			called, body, request.ContentLength, original, len(original))
	}
}

func TestGuardrailBlocksJSONOutput(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		OutputEnabled:   true,
		BlockedKeywords: []string{"blocked"},
	})
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":"blocked response"}`))
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))

	deps.serveGuarded(recorder, request, next, engine, apiKeyContext{})

	requireGuardrailError(t, recorder, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked", "output", "blocked_keyword")
	if strings.Contains(recorder.Body.String(), "blocked response") {
		t.Fatalf("model output leaked: %q", recorder.Body.String())
	}
}

func TestGuardrailBlocksSSEOutput(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		OutputEnabled:   true,
		BlockedKeywords: []string{"blocked"},
	})
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"blocked\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))

	deps.serveGuarded(recorder, request, next, engine, apiKeyContext{})

	requireGuardrailError(t, recorder, http.StatusBadRequest, "guardrail_blocked", "guardrail_blocked", "output", "blocked_keyword")
	if strings.Contains(recorder.Body.String(), "blocked response") {
		t.Fatalf("model output leaked: %q", recorder.Body.String())
	}
}

func TestGuardrailPassesHeldResponseThroughUnchanged(t *testing.T) {
	engine := newGuardrailEngine(t, guardrail.Policy{
		OutputEnabled:   true,
		BlockedKeywords: []string{"blocked"},
	})
	deps := Deps{Logger: slog.New(slog.DiscardHandler)}
	const responseBody = `{"output":"safe response"}`
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Guardrail-Test", "yes")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(responseBody))
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))

	deps.serveGuarded(recorder, request, next, engine, apiKeyContext{})

	if recorder.Code != http.StatusCreated || recorder.Body.String() != responseBody ||
		recorder.Header().Get("X-Guardrail-Test") != "yes" || recorder.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status=%d headers=%v body=%q", recorder.Code, recorder.Header(), recorder.Body.String())
	}
}

func TestHeldResponseWriterStopsAfterDone(t *testing.T) {
	done := make(chan struct{})
	held := newHeldResponseWriter(httptest.NewRecorder(), done)
	close(done)
	n, err := held.Write([]byte("model output"))
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("Write n=%d err=%v, want canceled error", n, err)
	}
}
