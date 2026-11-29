package httpx

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/compliance"
)

type updateCompliancePolicyRequest struct {
	PayloadCaptureEnabled *bool `json:"payload_capture_enabled"`
	PIIRedactionEnabled   *bool `json:"pii_redaction_enabled"`
	MaxPayloadBytes       *int  `json:"max_payload_bytes"`
	RetentionDays         *int  `json:"retention_days"`
}

func (d ServerDeps) CompliancePolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	if !principal.HasPermission(auth.PermAuditRead) && !principal.HasPermission(auth.PermOrgRead) {
		adminError(w, http.StatusForbidden, "PERMISSION_DENIED", "organization-read-permission-is-required", nil)
		return
	}
	policy, err := compliance.LoadPolicy(r.Context(), d.Pool, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "COMPLIANCE_POLICY_READ_FAILED", "failed-to-query-compliance-policy", nil)
		return
	}
	adminOK(w, policy)
}

func (d ServerDeps) UpdateCompliancePolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body updateCompliancePolicyRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	current, err := compliance.LoadPolicy(r.Context(), d.Pool, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "COMPLIANCE_POLICY_UPDATE_FAILED", "failed-to-update-compliance-policy", nil)
		return
	}
	updated := current
	if body.PayloadCaptureEnabled != nil {
		updated.PayloadCaptureEnabled = *body.PayloadCaptureEnabled
	}
	if body.PIIRedactionEnabled != nil {
		updated.PIIRedactionEnabled = *body.PIIRedactionEnabled
	}
	if body.MaxPayloadBytes != nil {
		updated.MaxPayloadBytes = *body.MaxPayloadBytes
	}
	if body.RetentionDays != nil {
		updated.RetentionDays = *body.RetentionDays
	}
	if updated.MaxPayloadBytes < 512 || updated.MaxPayloadBytes > 1048576 {
		adminError(w, http.StatusBadRequest, "COMPLIANCE_PAYLOAD_SIZE_INVALID", "max-payload-bytes-must-be-between-512-and-1048576", nil)
		return
	}
	if updated.RetentionDays < 1 || updated.RetentionDays > 3650 {
		adminError(w, http.StatusBadRequest, "COMPLIANCE_RETENTION_INVALID", "retention-days-must-be-between-1-and-3650", nil)
		return
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO compliance_policies(organization_id, payload_capture_enabled, pii_redaction_enabled, max_payload_bytes, retention_days, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (organization_id) DO UPDATE SET payload_capture_enabled=EXCLUDED.payload_capture_enabled,
				pii_redaction_enabled=EXCLUDED.pii_redaction_enabled, max_payload_bytes=EXCLUDED.max_payload_bytes,
				retention_days=EXCLUDED.retention_days, updated_by=EXCLUDED.updated_by, updated_at=now()
		`, principal.OrganizationID, updated.PayloadCaptureEnabled, updated.PIIRedactionEnabled, updated.MaxPayloadBytes,
			updated.RetentionDays, principal.UserID); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "compliance.policy_updated",
			"compliance_policy", principal.OrganizationID.String(), complianceAuditState(current), complianceAuditState(updated))
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "COMPLIANCE_POLICY_UPDATE_FAILED", "failed-to-update-compliance-policy", nil)
		return
	}
	d.CompliancePolicy(w, r)
}

type usagePayloadResponse struct {
	RequestID       string    `json:"request_id"`
	RequestPayload  string    `json:"request_payload"`
	ResponsePayload string    `json:"response_payload"`
	Redacted        bool      `json:"redacted"`
	Truncated       bool      `json:"truncated"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
}

func (d ServerDeps) UsagePayload(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	if !principal.HasPermission(auth.PermUsageRead) || !principal.HasPermission(auth.PermAuditRead) {
		adminError(w, http.StatusForbidden, "PERMISSION_DENIED", "usage-and-audit-read-permissions-are-required", nil)
		return
	}
	requestID, err := uuid.Parse(chi.URLParam(r, "requestID"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "USAGE_REQUEST_ID_INVALID", "invalid-request-id", nil)
		return
	}
	var result usagePayloadResponse
	var id uuid.UUID
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(r.Context(), `
			SELECT request_id, request_payload, response_payload, redacted, truncated, expires_at, created_at
			FROM usage_payloads WHERE request_id=$1 AND organization_id=$2 AND expires_at >= now()
		`, requestID, principal.OrganizationID).Scan(&id, &result.RequestPayload, &result.ResponsePayload,
			&result.Redacted, &result.Truncated, &result.ExpiresAt, &result.CreatedAt)
		if err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "usage.payload_viewed",
			"usage_payload", requestID.String(), nil, map[string]any{"request_id": requestID.String()})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "USAGE_PAYLOAD_NOT_FOUND", "payload-was-not-captured-or-has-expired", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "USAGE_PAYLOAD_READ_FAILED", "failed-to-query-usage-payload", nil)
		return
	}
	result.RequestID = id.String()
	adminOK(w, result)
}

func complianceAuditState(policy compliance.Policy) map[string]any {
	return map[string]any{"payload_capture_enabled": policy.PayloadCaptureEnabled, "pii_redaction_enabled": policy.PIIRedactionEnabled,
		"max_payload_bytes": policy.MaxPayloadBytes, "retention_days": policy.RetentionDays}
}
