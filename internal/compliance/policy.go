package compliance

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	DefaultMaxPayloadBytes = 16384
	DefaultRetentionDays   = 30
)

type Policy struct {
	PayloadCaptureEnabled bool      `json:"payload_capture_enabled"`
	PIIRedactionEnabled   bool      `json:"pii_redaction_enabled"`
	MaxPayloadBytes       int       `json:"max_payload_bytes"`
	RetentionDays         int       `json:"retention_days"`
	UpdatedBy             *string   `json:"updated_by"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func DefaultPolicy() Policy {
	return Policy{PIIRedactionEnabled: true, MaxPayloadBytes: DefaultMaxPayloadBytes, RetentionDays: DefaultRetentionDays}
}

func LoadPolicy(ctx context.Context, pool *pgxpool.Pool, organizationID uuid.UUID) (Policy, error) {
	policy := DefaultPolicy()
	var updatedBy *uuid.UUID
	err := pool.QueryRow(ctx, `
		SELECT payload_capture_enabled, pii_redaction_enabled, max_payload_bytes, retention_days, updated_by, updated_at
		FROM compliance_policies WHERE organization_id = $1
	`, organizationID).Scan(&policy.PayloadCaptureEnabled, &policy.PIIRedactionEnabled, &policy.MaxPayloadBytes,
		&policy.RetentionDays, &updatedBy, &policy.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPolicy(), nil
	}
	if updatedBy != nil {
		value := updatedBy.String()
		policy.UpdatedBy = &value
	}
	return policy, err
}

type Detector interface {
	Name() string
	Redact(input string) (output string, changed bool)
}

type Chain struct {
	Detectors []Detector
}

func SecretDetector() Detector {
	return regexpDetector{name: "secret", expression: regexp.MustCompile(`(?i)Authorization:\s*Bearer\s+[^\s,;"']+|Bearer\s+[A-Za-z0-9._~+/-]{8,}=*|sk-[A-Za-z0-9_-]{16,}|ofk_[A-Za-z0-9._-]{12,}|AKIA[0-9A-Z]{16}`), replacement: "[REDACTED_SECRET]"}
}

// PIIDetectors 返回除密钥外的标准个人信息检测器，供 Payload 合规和 Guardrails 复用。
func PIIDetectors() []Detector {
	return []Detector{
		regexpDetector{name: "email", expression: regexp.MustCompile(`\b[A-Za-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+\b`), replacement: "[REDACTED_EMAIL]"},
		regexpDetector{name: "phone", expression: regexp.MustCompile(`\b1[3-9]\d{9}\b`), replacement: "[REDACTED_PHONE]"},
		regexpDetector{name: "id_card", expression: regexp.MustCompile(`\b[1-9]\d{5}(?:18|19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[0-9Xx]\b`), replacement: "[REDACTED_ID_CARD]"},
		cardDetector{},
	}
}

func StandardChain() Chain {
	return Chain{Detectors: append([]Detector{SecretDetector()}, PIIDetectors()...)}
}

func (c Chain) Redact(input string) (string, bool) {
	changed := false
	for _, detector := range c.Detectors {
		var current bool
		input, current = detector.Redact(input)
		changed = changed || current
	}
	return input, changed
}

type regexpDetector struct {
	name        string
	expression  *regexp.Regexp
	replacement string
}

func (d regexpDetector) Name() string { return d.name }
func (d regexpDetector) Redact(input string) (string, bool) {
	if !d.expression.MatchString(input) {
		return input, false
	}
	return d.expression.ReplaceAllString(input, d.replacement), true
}

type cardDetector struct{}

var cardPattern = regexp.MustCompile(`\b\d{13,19}\b`)

func (cardDetector) Name() string { return "card" }
func (cardDetector) Redact(input string) (string, bool) {
	changed := false
	output := cardPattern.ReplaceAllStringFunc(input, func(candidate string) string {
		if !luhnValid(candidate) {
			return candidate
		}
		changed = true
		return "[REDACTED_CARD]"
	})
	return output, changed
}

func luhnValid(value string) bool {
	sum := 0
	double := false
	for index := len(value) - 1; index >= 0; index-- {
		digit := int(value[index] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return sum%10 == 0
}

func ApplyPolicy(text string, policy Policy, chains ...Chain) (out string, redacted bool, truncated bool) {
	if policy.PIIRedactionEnabled {
		chain := StandardChain()
		if len(chains) > 0 {
			chain = chains[0]
		}
		text, redacted = chain.Redact(text)
	}
	limit := policy.MaxPayloadBytes
	if limit <= 0 {
		limit = DefaultMaxPayloadBytes
	}
	if len(text) <= limit {
		return text, redacted, false
	}
	end := limit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], redacted, true
}

func StorePayload(ctx context.Context, pool *pgxpool.Pool, requestID, organizationID uuid.UUID, requestPayload, responsePayload string, policy Policy, captureTruncated bool, chains ...Chain) error {
	if !policy.PayloadCaptureEnabled {
		return nil
	}
	requestPayload, requestRedacted, requestTruncated := ApplyPolicy(requestPayload, policy, chains...)
	responsePayload, responseRedacted, responseTruncated := ApplyPolicy(responsePayload, policy, chains...)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := pool.Exec(ctx, `
		INSERT INTO usage_payloads(request_id, organization_id, request_payload, response_payload, redacted, truncated, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,now() + ($7 * interval '1 day'))
		ON CONFLICT (request_id) DO NOTHING
	`, requestID, organizationID, requestPayload, responsePayload, requestRedacted || responseRedacted,
		requestTruncated || responseTruncated || captureTruncated, policy.RetentionDays)
	return err
}

func NormalizeText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\x00", ""))
}
