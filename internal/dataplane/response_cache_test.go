package dataplane

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
)

func TestNormalizeResponseCacheConfig(t *testing.T) {
	ttl := 600
	cfg, err := NormalizeResponseCacheConfig(true, nil)
	if err != nil || cfg != (ResponseCacheConfig{Enabled: true, TTLSeconds: 600}) {
		t.Fatalf("default config = %#v err = %v", cfg, err)
	}
	cfg, err = NormalizeResponseCacheConfig(false, &ttl)
	if err != nil || cfg != (ResponseCacheConfig{Enabled: false, TTLSeconds: 600}) {
		t.Fatalf("explicit config = %#v err = %v", cfg, err)
	}
	invalid := 0
	if _, err := NormalizeResponseCacheConfig(true, &invalid); err == nil {
		t.Fatal("zero TTL accepted")
	}
	invalid = 86401
	if _, err := NormalizeResponseCacheConfig(true, &invalid); err == nil {
		t.Fatal("oversized TTL accepted")
	}
}

func TestCanonicalResponsesRequest(t *testing.T) {
	metadata := map[string]any{"request_id": "wire-only"}
	req := &schemas.BifrostResponsesRequest{
		Model: "cache-mock",
		Params: &schemas.ResponsesParameters{
			Temperature: schemas.Ptr(0.2),
			Metadata:    &metadata,
			ExtraParams: map[string]any{"provider_output_option": "exact"},
		},
	}
	raw, err := canonicalResponsesRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	params := decoded["params"].(map[string]any)
	if _, exists := params["metadata"]; exists {
		t.Fatalf("metadata leaked into cache key: %#v", params)
	}
	extra := params["extra_params"].(map[string]any)
	if extra["provider_output_option"] != "exact" {
		t.Fatalf("extra params omitted: %#v", params)
	}
}

func TestCanonicalChatRequest(t *testing.T) {
	req := &schemas.BifrostChatRequest{
		Model: "cache-mock",
		Params: &schemas.ChatParameters{
			Temperature: schemas.Ptr(0.3),
			Metadata:    &map[string]any{"user_id": "wire-only"},
			ExtraParams: map[string]any{"provider_seed": float64(7)},
		},
	}
	raw, err := canonicalChatRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	params := decoded["params"].(map[string]any)
	if _, exists := params["metadata"]; exists {
		t.Fatalf("metadata leaked into cache key: %#v", params)
	}
	if params["extra_params"].(map[string]any)["provider_seed"].(float64) != 7 {
		t.Fatalf("extra params omitted: %#v", params)
	}
}

func TestResponseCacheKeyIsolation(t *testing.T) {
	store := newResponseCacheStore(nil, nil)
	org := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	serviceA := uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	serviceB := uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	canonical := []byte(`{"input":"same"}`)
	if store.key(org, serviceA, canonical) == store.key(org, serviceB, canonical) {
		t.Fatal("different model services shared a response cache key")
	}
	otherOrg := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	if store.key(org, serviceA, canonical) == store.key(otherOrg, serviceA, canonical) {
		t.Fatal("different organizations shared a response cache key")
	}
}
