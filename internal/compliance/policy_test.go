package compliance

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStandardChainRedactsSensitiveValues(t *testing.T) {
	input := "email=user@example.com phone=13800138000 id=11010519491231002X card=4111111111111111 " +
		"Authorization: Bearer very-secret-token sk-abcdefghijklmnop ofk_abcdefghijkl AKIAABCDEFGHIJKLMNOP"
	output, changed := StandardChain().Redact(input)
	if !changed {
		t.Fatal("expected redaction")
	}
	for _, marker := range []string{"[REDACTED_EMAIL]", "[REDACTED_PHONE]", "[REDACTED_ID_CARD]", "[REDACTED_CARD]", "[REDACTED_SECRET]"} {
		if !strings.Contains(output, marker) {
			t.Fatalf("missing %s in %s", marker, output)
		}
	}
	for _, sensitive := range []string{"user@example.com", "13800138000", "11010519491231002X", "4111111111111111", "very-secret-token", "sk-abcdefghijklmnop"} {
		if strings.Contains(output, sensitive) {
			t.Fatalf("sensitive value %q remained in %s", sensitive, output)
		}
	}
}

func TestCardDetectorRequiresLuhn(t *testing.T) {
	input := "timestamp=1712345678901 card=4111111111111111"
	output, changed := StandardChain().Redact(input)
	if !changed || !strings.Contains(input, "1712345678901") || !strings.Contains(output, "timestamp=1712345678901") {
		t.Fatalf("non-Luhn number was redacted: %s", output)
	}
}

func TestApplyPolicyTruncatesAtUTF8Boundary(t *testing.T) {
	output, redacted, truncated := ApplyPolicy("前缀 user@example.com 后缀", Policy{PIIRedactionEnabled: true, MaxPayloadBytes: 12})
	if !redacted || !truncated || len(output) > 12 || !utf8.ValidString(output) {
		t.Fatalf("output=%q redacted=%v truncated=%v bytes=%d", output, redacted, truncated, len(output))
	}
}

func TestDefaultPolicyDisablesCapture(t *testing.T) {
	policy := DefaultPolicy()
	if policy.PayloadCaptureEnabled || !policy.PIIRedactionEnabled || policy.MaxPayloadBytes != 16384 || policy.RetentionDays != 30 {
		t.Fatalf("unexpected defaults: %#v", policy)
	}
}

type fixedDetector struct{}

func (fixedDetector) Name() string { return "fixed" }
func (fixedDetector) Redact(input string) (string, bool) {
	output := strings.ReplaceAll(input, "custom-sensitive", "[CUSTOM_REDACTED]")
	return output, output != input
}

func TestApplyPolicyAcceptsCustomDetectorChain(t *testing.T) {
	chain := Chain{Detectors: []Detector{fixedDetector{}}}
	output, redacted, truncated := ApplyPolicy("custom-sensitive user@example.com", Policy{PIIRedactionEnabled: true, MaxPayloadBytes: 512}, chain)
	if !redacted || truncated || strings.Contains(output, "custom-sensitive") || !strings.Contains(output, "[CUSTOM_REDACTED]") {
		t.Fatalf("custom chain output=%q redacted=%v truncated=%v", output, redacted, truncated)
	}
	if !strings.Contains(output, "user@example.com") {
		t.Fatalf("custom chain unexpectedly ran standard detectors: %q", output)
	}
	defaultOutput, _, _ := ApplyPolicy("custom-sensitive", Policy{PIIRedactionEnabled: true, MaxPayloadBytes: 512})
	if defaultOutput != "custom-sensitive" {
		t.Fatalf("default chain behavior changed: %q", defaultOutput)
	}
}

func TestStandardChainDetectorOrder(t *testing.T) {
	expected := []string{"secret", "email", "phone", "id_card", "card"}
	chain := StandardChain()
	if len(chain.Detectors) != len(expected) {
		t.Fatalf("detector count=%d", len(chain.Detectors))
	}
	for index, detector := range chain.Detectors {
		if detector.Name() != expected[index] {
			t.Fatalf("detector %d=%s expected=%s", index, detector.Name(), expected[index])
		}
	}
}
