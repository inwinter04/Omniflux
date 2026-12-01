package httpx

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
)

func scimTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func writeSCIMSystemAuditEvent(ctx context.Context, q rowQuerier, organizationID uuid.UUID, action, resourceType, resourceID string, before, after any) error {
	_, err := q.Exec(ctx, `
		INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, before_state, after_state)
		VALUES ($1,NULL,'system',$2,$3,$4,$5,$6)
	`, organizationID, action, resourceType, resourceID, auditAnyJSON(before), auditAnyJSON(after))
	return err
}

func (d ServerDeps) GenerateSCIMToken(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermUserManage) != nil {
		return
	}
	token, err := auth.RandomOIDCToken(32)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SCIM_TOKEN_GENERATE_FAILED", "failed-to-generate-scim-token", nil)
		return
	}
	var revokedOld bool
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		tag, revokeErr := tx.Exec(r.Context(), `
			UPDATE scim_tokens SET revoked_at=now()
			WHERE organization_id=$1 AND revoked_at IS NULL
		`, principal.OrganizationID)
		if revokeErr != nil {
			return revokeErr
		}
		revokedOld = tag.RowsAffected() > 0
		if revokedOld {
			if err := writeSCIMSystemAuditEvent(r.Context(), tx, principal.OrganizationID, "scim.token_revoked", "scim_token", principal.OrganizationID.String(), nil,
				map[string]any{"rotation": true}); err != nil {
				return err
			}
		}
		tokenID := uuid.New()
		if _, insertErr := tx.Exec(r.Context(), `
			INSERT INTO scim_tokens(id, organization_id, token_hash, created_by)
			VALUES ($1,$2,$3,$4)
		`, tokenID, principal.OrganizationID, scimTokenHash(token), principal.UserID); insertErr != nil {
			return insertErr
		}
		return writeSCIMSystemAuditEvent(r.Context(), tx, principal.OrganizationID, "scim.token_generated", "scim_token", tokenID.String(), nil,
			map[string]any{"created_by": principal.UserID.String()})
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SCIM_TOKEN_GENERATE_FAILED", "failed-to-generate-scim-token", nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	adminOK(w, map[string]any{"token": token, "base_url": scimBaseURL(r), "created_at": time.Now().UTC().Format(time.RFC3339)})
}

func (d ServerDeps) RevokeSCIMToken(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermUserManage) != nil {
		return
	}
	var tokenID uuid.UUID
	var createdAt time.Time
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		queryErr := tx.QueryRow(r.Context(), `
			SELECT id, created_at FROM scim_tokens
			WHERE organization_id=$1 AND revoked_at IS NULL FOR UPDATE
		`, principal.OrganizationID).Scan(&tokenID, &createdAt)
		if queryErr != nil {
			return queryErr
		}
		if _, updateErr := tx.Exec(r.Context(), `
			UPDATE scim_tokens SET revoked_at=now() WHERE id=$1
		`, tokenID); updateErr != nil {
			return updateErr
		}
		return writeSCIMSystemAuditEvent(r.Context(), tx, principal.OrganizationID, "scim.token_revoked", "scim_token", tokenID.String(),
			map[string]any{"created_at": createdAt}, nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "SCIM_TOKEN_NOT_FOUND", "scim-token-not-configured", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SCIM_TOKEN_REVOKE_FAILED", "failed-to-revoke-scim-token", nil)
		return
	}
	adminOK(w, nil)
}
