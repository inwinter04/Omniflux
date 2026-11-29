package dataplane

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTextFromSSEExtractsFinalText(t *testing.T) {
	input := "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"世界\"}}]}\n\ndata: [DONE]\n\n"
	if got := textFromSSE(input, 1024); got != "你好世界" {
		t.Fatalf("text = %q", got)
	}
	anthropic := "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"safe\"}}\n\n"
	if got := textFromSSE(anthropic, 1024); got != "safe" {
		t.Fatalf("anthropic text = %q", got)
	}
}

func TestPayloadResponseCaptureIsBounded(t *testing.T) {
	const limit = 512
	body := strings.Repeat("汉", 4096)
	downstream := httptest.NewRecorder()
	recorder := newPayloadResponseWriter(downstream, limit)
	recorder.Header().Set("Content-Type", "application/json")
	n, err := recorder.Write([]byte(body))
	if err != nil || n != len(body) {
		t.Fatalf("Write n=%d err=%v, want %d", n, err, len(body))
	}
	if downstream.Body.Len() != len(body) {
		t.Fatalf("downstream received %d bytes, want %d", downstream.Body.Len(), len(body))
	}
	captured := recorder.responseBody()
	if recorder.body.Len() > limit || len(captured) > limit || !recorder.captureTruncated() || !utf8.ValidString(captured) {
		t.Fatalf("captured bytes=%d buffer=%d truncated=%v valid=%v", len(captured), recorder.body.Len(), recorder.captureTruncated(), utf8.ValidString(captured))
	}
}

func TestPayloadRequestCaptureIsBoundedAndForwardsEverything(t *testing.T) {
	const limit = 512
	body := strings.Repeat("request-body", 4096)
	capture := newLimitedBuffer(limit)
	forwarded, err := io.ReadAll(io.TeeReader(strings.NewReader(body), capture))
	if err != nil {
		t.Fatal(err)
	}
	if string(forwarded) != body || capture.Len() != limit || !capture.truncated {
		t.Fatalf("forwarded=%d captured=%d truncated=%v", len(forwarded), capture.Len(), capture.truncated)
	}
}

func TestSSECaptureBoundsIncrementallyExtractedText(t *testing.T) {
	const limit = 512
	downstream := httptest.NewRecorder()
	recorder := newPayloadResponseWriter(downstream, limit)
	recorder.Header().Set("Content-Type", "text/event-stream")
	event := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("汉", 128) + "\"}}]}\n\n")
	for range 8 {
		if _, err := recorder.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	captured := recorder.responseBody()
	if len(captured) > limit || recorder.sse.output.Len() > limit || recorder.sse.line.Len() > limit ||
		!recorder.captureTruncated() || !utf8.ValidString(captured) || downstream.Body.Len() != len(event)*8 {
		t.Fatalf("captured=%d output=%d line=%d truncated=%v valid=%v downstream=%d",
			len(captured), recorder.sse.output.Len(), recorder.sse.line.Len(), recorder.captureTruncated(), utf8.ValidString(captured), downstream.Body.Len())
	}
}
