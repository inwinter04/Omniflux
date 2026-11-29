package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/vault"
)

type oidcProviderResponse struct {
	ID              string            `json:"id"`
	OrganizationID  string            `json:"organization_id"`
	Name            string            `json:"name"`
	IssuerURL       string            `json:"issuer_url"`
	ClientID        string            `json:"client_id"`
	HasClientSecret bool              `json:"has_client_secret"`
	Scopes          string            `json:"scopes"`
	Enabled         bool              `json:"enabled"`
	AutoProvision   bool              `json:"auto_provision"`
	DefaultRole     string            `json:"default_role"`
	RoleClaim       string            `json:"role_claim"`
	RoleMapping     map[string]string `json:"role_mapping"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

type oidcProviderRequest struct {
	Name          string             `json:"name"`
	IssuerURL     string             `json:"issuer_url"`
	ClientID      string             `json:"client_id"`
	ClientSecret  *string            `json:"client_secret"`
	Scopes        *string            `json:"scopes"`
	Enabled       *bool              `json:"enabled"`
	AutoProvision *bool              `json:"auto_provision"`
	DefaultRole   *string            `json:"default_role"`
	RoleClaim     *string            `json:"role_claim"`
	RoleMapping   *map[string]string `json:"role_mapping"`
}

func (d ServerDeps) OIDCProviders(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgRead) != nil {
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, name, issuer_url, client_id, client_secret_ciphertext, scopes, enabled,
		       auto_provision, default_role, role_claim, role_mapping, created_at, updated_at
		FROM oidc_providers WHERE organization_id = $1 ORDER BY created_at ASC
	`, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_LIST_FAILED", "failed-to-query-oidc-providers", nil)
		return
	}
	defer rows.Close()
	result := []oidcProviderResponse{}
	for rows.Next() {
		item, err := scanOIDCProviderResponse(rows.Scan)
		if err != nil {
			adminError(w, http.StatusInternalServerError, "OIDC_LIST_FAILED", "failed-to-read-oidc-providers", nil)
			return
		}
		result = append(result, item)
	}
	adminOK(w, result)
}

func (d ServerDeps) CreateOIDCProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body oidcProviderRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	secret := ""
	if body.ClientSecret != nil {
		secret = strings.TrimSpace(*body.ClientSecret)
	}
	if secret == "" {
		adminError(w, http.StatusBadRequest, "OIDC_CLIENT_SECRET_REQUIRED", "oidc-client-secret-is-required", nil)
		return
	}
	provider := auth.OIDCProvider{ID: uuid.New(), OrganizationID: principal.OrganizationID, Scopes: "openid email profile",
		AutoProvision: true, DefaultRole: "viewer", RoleClaim: "roles", RoleMapping: map[string]string{}}
	if body.Scopes != nil {
		provider.Scopes = *body.Scopes
	}
	if body.Enabled != nil {
		provider.Enabled = *body.Enabled
	}
	if body.AutoProvision != nil {
		provider.AutoProvision = *body.AutoProvision
	}
	if body.DefaultRole != nil {
		provider.DefaultRole = *body.DefaultRole
	}
	if body.RoleClaim != nil {
		provider.RoleClaim = *body.RoleClaim
	}
	if body.RoleMapping != nil {
		provider.RoleMapping = *body.RoleMapping
	}
	provider.Name, provider.IssuerURL, provider.ClientID = body.Name, body.IssuerURL, body.ClientID
	normalizeOIDCProvider(&provider)
	if !validOIDCProvider(provider) {
		adminError(w, http.StatusBadRequest, "OIDC_PROVIDER_INVALID", "invalid-oidc-provider-configuration", nil)
		return
	}
	ciphertext, err := vault.Encrypt(d.MasterKey, []byte(secret))
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_CREATE_FAILED", "failed-to-create-oidc-provider", nil)
		return
	}
	provider.ClientSecretCiphertext = ciphertext
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		mapping, _ := json.Marshal(provider.RoleMapping)
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO oidc_providers(id, organization_id, name, issuer_url, client_id, client_secret_ciphertext,
				scopes, enabled, auto_provision, default_role, role_claim, role_mapping)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		`, provider.ID, provider.OrganizationID, provider.Name, provider.IssuerURL, provider.ClientID, ciphertext,
			provider.Scopes, provider.Enabled, provider.AutoProvision, provider.DefaultRole, provider.RoleClaim, mapping); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "oidc.provider_created",
			"oidc_provider", provider.ID.String(), nil, oidcAuditState(provider))
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_CREATE_FAILED", "failed-to-create-oidc-provider", nil)
		return
	}
	adminOK(w, map[string]string{"id": provider.ID.String()})
}

func (d ServerDeps) UpdateOIDCProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "OIDC_INVALID_ID", "invalid-oidc-provider-id", nil)
		return
	}
	var body oidcProviderRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	var newSecret []byte
	if body.ClientSecret != nil && strings.TrimSpace(*body.ClientSecret) != "" {
		newSecret, err = vault.Encrypt(d.MasterKey, []byte(strings.TrimSpace(*body.ClientSecret)))
		if err != nil {
			adminError(w, http.StatusInternalServerError, "OIDC_UPDATE_FAILED", "failed-to-update-oidc-provider", nil)
			return
		}
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		provider, err := loadOIDCProviderForUpdate(r.Context(), tx, providerID, principal.OrganizationID)
		if err != nil {
			return err
		}
		before := oidcAuditState(provider)
		if body.Name != "" {
			provider.Name = body.Name
		}
		if body.IssuerURL != "" {
			provider.IssuerURL = body.IssuerURL
		}
		if body.ClientID != "" {
			provider.ClientID = body.ClientID
		}
		if body.Scopes != nil {
			provider.Scopes = *body.Scopes
		}
		if body.Enabled != nil {
			provider.Enabled = *body.Enabled
		}
		if body.AutoProvision != nil {
			provider.AutoProvision = *body.AutoProvision
		}
		if body.DefaultRole != nil {
			provider.DefaultRole = *body.DefaultRole
		}
		if body.RoleClaim != nil {
			provider.RoleClaim = *body.RoleClaim
		}
		if body.RoleMapping != nil {
			provider.RoleMapping = *body.RoleMapping
		}
		if len(newSecret) > 0 {
			provider.ClientSecretCiphertext = newSecret
		}
		normalizeOIDCProvider(&provider)
		if !validOIDCProvider(provider) {
			return errOIDCInvalid
		}
		mapping, _ := json.Marshal(provider.RoleMapping)
		if _, err := tx.Exec(r.Context(), `
			UPDATE oidc_providers SET name=$3, issuer_url=$4, client_id=$5, client_secret_ciphertext=$6,
				scopes=$7, enabled=$8, auto_provision=$9, default_role=$10, role_claim=$11, role_mapping=$12, updated_at=now()
			WHERE id=$1 AND organization_id=$2
		`, providerID, principal.OrganizationID, provider.Name, provider.IssuerURL, provider.ClientID,
			provider.ClientSecretCiphertext, provider.Scopes, provider.Enabled, provider.AutoProvision,
			provider.DefaultRole, provider.RoleClaim, mapping); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "oidc.provider_updated",
			"oidc_provider", providerID.String(), before, oidcAuditState(provider))
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "OIDC_NOT_FOUND", "oidc-provider-does-not-exist", nil)
		return
	}
	if errors.Is(err, errOIDCInvalid) {
		adminError(w, http.StatusBadRequest, "OIDC_PROVIDER_INVALID", "invalid-oidc-provider-configuration", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_UPDATE_FAILED", "failed-to-update-oidc-provider", nil)
		return
	}
	adminOK(w, nil)
}

func (d ServerDeps) DeleteOIDCProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "OIDC_INVALID_ID", "invalid-oidc-provider-id", nil)
		return
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		provider, err := loadOIDCProviderForUpdate(r.Context(), tx, providerID, principal.OrganizationID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM oidc_providers WHERE id=$1 AND organization_id=$2`, providerID, principal.OrganizationID); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "oidc.provider_deleted",
			"oidc_provider", providerID.String(), oidcAuditState(provider), nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "OIDC_NOT_FOUND", "oidc-provider-does-not-exist", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_DELETE_FAILED", "failed-to-delete-oidc-provider", nil)
		return
	}
	adminOK(w, nil)
}

var errOIDCInvalid = errors.New("invalid OIDC provider")

func normalizeOIDCProvider(provider *auth.OIDCProvider) {
	provider.Name = strings.TrimSpace(provider.Name)
	provider.IssuerURL = strings.TrimRight(strings.TrimSpace(provider.IssuerURL), "/")
	provider.ClientID = strings.TrimSpace(provider.ClientID)
	provider.Scopes = strings.TrimSpace(provider.Scopes)
	provider.RoleClaim = strings.TrimSpace(provider.RoleClaim)
	provider.DefaultRole = strings.TrimSpace(provider.DefaultRole)
}

func validOIDCProvider(provider auth.OIDCProvider) bool {
	parsed, err := url.Parse(provider.IssuerURL)
	return provider.Name != "" && provider.ClientID != "" && provider.Scopes != "" && provider.RoleClaim != "" && err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && parsed.Fragment == "" &&
		auth.ValidOIDCRole(provider.DefaultRole) && auth.ValidateOIDCRoleMapping(provider.RoleMapping) == nil
}

func oidcAuditState(provider auth.OIDCProvider) map[string]any {
	return map[string]any{"name": provider.Name, "issuer_url": provider.IssuerURL, "client_id": provider.ClientID,
		"scopes": provider.Scopes, "enabled": provider.Enabled, "auto_provision": provider.AutoProvision,
		"default_role": provider.DefaultRole, "role_claim": provider.RoleClaim, "role_mapping": provider.RoleMapping,
		"has_client_secret": len(provider.ClientSecretCiphertext) > 0}
}

func loadOIDCProviderForUpdate(ctx context.Context, tx pgx.Tx, id, organizationID uuid.UUID) (auth.OIDCProvider, error) {
	var provider auth.OIDCProvider
	var mapping []byte
	err := tx.QueryRow(ctx, `
		SELECT id, organization_id, name, issuer_url, client_id, client_secret_ciphertext, scopes, enabled,
		       auto_provision, default_role, role_claim, role_mapping
		FROM oidc_providers WHERE id=$1 AND organization_id=$2 FOR UPDATE
	`, id, organizationID).Scan(&provider.ID, &provider.OrganizationID, &provider.Name, &provider.IssuerURL,
		&provider.ClientID, &provider.ClientSecretCiphertext, &provider.Scopes, &provider.Enabled, &provider.AutoProvision,
		&provider.DefaultRole, &provider.RoleClaim, &mapping)
	if err == nil {
		err = json.Unmarshal(mapping, &provider.RoleMapping)
	}
	return provider, err
}

func scanOIDCProviderResponse(scan func(dest ...any) error) (oidcProviderResponse, error) {
	var item oidcProviderResponse
	var id, organizationID uuid.UUID
	var ciphertext []byte
	var mapping []byte
	err := scan(&id, &organizationID, &item.Name, &item.IssuerURL, &item.ClientID, &ciphertext, &item.Scopes,
		&item.Enabled, &item.AutoProvision, &item.DefaultRole, &item.RoleClaim, &mapping, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return item, err
	}
	item.ID, item.OrganizationID = id.String(), organizationID.String()
	item.HasClientSecret = len(ciphertext) > 0
	if err := json.Unmarshal(mapping, &item.RoleMapping); err != nil {
		return item, err
	}
	return item, nil
}
