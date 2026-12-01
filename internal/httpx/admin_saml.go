package httpx

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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

type samlProviderResponse struct {
	ID             string            `json:"id"`
	OrganizationID string            `json:"organization_id"`
	Name           string            `json:"name"`
	IDPEntityID    string            `json:"idp_entity_id"`
	IDPSSOURL      string            `json:"idp_sso_url"`
	IDPCertificate string            `json:"idp_certificate"`
	HasIDPMetadata bool              `json:"has_idp_metadata"`
	DefaultRole    string            `json:"default_role"`
	RoleAttribute  string            `json:"role_attribute"`
	RoleMapping    map[string]string `json:"role_mapping"`
	AutoProvision  bool              `json:"auto_provision"`
	Enabled        bool              `json:"enabled"`
	SPEntityID     string            `json:"sp_entity_id"`
	ACSURL         string            `json:"acs_url"`
	MetadataURL    string            `json:"metadata_url"`
	SPCertificate  string            `json:"sp_certificate"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type createSAMLProviderRequest struct {
	Name           string             `json:"name"`
	IDPEntityID    string             `json:"idp_entity_id"`
	IDPSSOURL      string             `json:"idp_sso_url"`
	IDPCertificate string             `json:"idp_certificate"`
	IDPMetadataXML *string            `json:"idp_metadata_xml"`
	DefaultRole    *string            `json:"default_role"`
	RoleAttribute  *string            `json:"role_attribute"`
	RoleMapping    *map[string]string `json:"role_mapping"`
	AutoProvision  *bool              `json:"auto_provision"`
	Enabled        *bool              `json:"enabled"`
}

type updateSAMLProviderRequest struct {
	Name           string             `json:"name"`
	IDPEntityID    string             `json:"idp_entity_id"`
	IDPSSOURL      string             `json:"idp_sso_url"`
	IDPCertificate string             `json:"idp_certificate"`
	DefaultRole    *string            `json:"default_role"`
	RoleAttribute  *string            `json:"role_attribute"`
	RoleMapping    *map[string]string `json:"role_mapping"`
	AutoProvision  *bool              `json:"auto_provision"`
	Enabled        *bool              `json:"enabled"`
}

func samlACSURL(r *http.Request, providerID uuid.UUID) string {
	return requestOrigin(r) + "/api/v1/auth/saml/" + providerID.String() + "/callback"
}

func samlMetadataURL(r *http.Request, providerID uuid.UUID) string {
	return requestOrigin(r) + "/api/v1/auth/saml/" + providerID.String() + "/metadata"
}

func scimBaseURL(r *http.Request) string {
	return requestOrigin(r) + "/api/v1/scim/v2"
}

func newSAMLProviderResponse(r *http.Request, provider auth.SAMLProvider, createdAt, updatedAt time.Time) samlProviderResponse {
	return samlProviderResponse{
		ID: provider.ID.String(), OrganizationID: provider.OrganizationID.String(), Name: provider.Name,
		IDPEntityID: provider.IDPEntityID, IDPSSOURL: provider.IDPSSOURL, IDPCertificate: provider.IDPCertificate,
		HasIDPMetadata: provider.IDPMetadataXML != nil, DefaultRole: provider.DefaultRole,
		RoleAttribute: provider.RoleAttribute, RoleMapping: provider.RoleMapping,
		AutoProvision: provider.AutoProvision, Enabled: provider.Enabled,
		SPEntityID: provider.SPEntityID, ACSURL: samlACSURL(r, provider.ID),
		MetadataURL: samlMetadataURL(r, provider.ID), SPCertificate: provider.SPCertificate,
		CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}

func requirePlatformAdministrator(w http.ResponseWriter, principal auth.Principal) bool {
	if !isPlatformAdmin(principal) {
		adminError(w, http.StatusForbidden, "PERMISSION_DENIED", "platform-admin-permission-is-required", nil)
		return false
	}
	return true
}

func (d ServerDeps) SAMLProviders(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || !requirePlatformAdministrator(w, principal) {
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, name, idp_entity_id, idp_sso_url, idp_certificate, idp_metadata_xml,
		       default_role, role_attribute, role_mapping, auto_provision, enabled,
		       sp_entity_id, sp_certificate, created_at, updated_at
		FROM saml_providers WHERE organization_id = $1 ORDER BY created_at ASC
	`, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_LIST_FAILED", "failed-to-query-saml-providers", nil)
		return
	}
	defer rows.Close()
	result := []samlProviderResponse{}
	for rows.Next() {
		var provider auth.SAMLProvider
		var mapping []byte
		var metadata *string
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&provider.ID, &provider.OrganizationID, &provider.Name, &provider.IDPEntityID,
			&provider.IDPSSOURL, &provider.IDPCertificate, &metadata, &provider.DefaultRole,
			&provider.RoleAttribute, &mapping, &provider.AutoProvision, &provider.Enabled,
			&provider.SPEntityID, &provider.SPCertificate, &createdAt, &updatedAt); err != nil {
			adminError(w, http.StatusInternalServerError, "SAML_LIST_FAILED", "failed-to-read-saml-providers", nil)
			return
		}
		if err := json.Unmarshal(mapping, &provider.RoleMapping); err != nil {
			adminError(w, http.StatusInternalServerError, "SAML_LIST_FAILED", "failed-to-read-saml-providers", nil)
			return
		}
		provider.IDPMetadataXML = metadata
		provider.ACSURL = samlACSURL(r, provider.ID)
		result = append(result, newSAMLProviderResponse(r, provider, createdAt, updatedAt))
	}
	adminOK(w, result)
}

func applySAMLProviderMetadata(provider *auth.SAMLProvider, raw []byte) error {
	entityID, ssoURL, certificate, err := auth.ParseSAMLMetadata(raw)
	if err != nil {
		return err
	}
	provider.IDPEntityID = entityID
	provider.IDPSSOURL = ssoURL
	provider.IDPCertificate = certificate
	metadata := string(raw)
	provider.IDPMetadataXML = &metadata
	return nil
}

func (d ServerDeps) CreateSAMLProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || !requirePlatformAdministrator(w, principal) {
		return
	}
	var body createSAMLProviderRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	provider := auth.SAMLProvider{
		ID: uuid.New(), OrganizationID: principal.OrganizationID, DefaultRole: "viewer",
		RoleMapping: map[string]string{}, AutoProvision: true, RoleAttribute: "",
	}
	if body.DefaultRole != nil {
		provider.DefaultRole = *body.DefaultRole
	}
	if body.RoleAttribute != nil {
		provider.RoleAttribute = *body.RoleAttribute
	}
	if body.RoleMapping != nil {
		provider.RoleMapping = *body.RoleMapping
	}
	if body.AutoProvision != nil {
		provider.AutoProvision = *body.AutoProvision
	}
	if body.Enabled != nil {
		provider.Enabled = *body.Enabled
	}
	provider.Name = body.Name
	provider.IDPEntityID = body.IDPEntityID
	provider.IDPSSOURL = body.IDPSSOURL
	provider.IDPCertificate = body.IDPCertificate
	provider.SPEntityID = "urn:omniflux:saml:" + principal.OrganizationID.String() + ":" + provider.ID.String()
	if body.IDPMetadataXML != nil && strings.TrimSpace(*body.IDPMetadataXML) != "" {
		if err := applySAMLProviderMetadata(&provider, []byte(*body.IDPMetadataXML)); err != nil {
			adminError(w, http.StatusBadRequest, "SAML_METADATA_INVALID", "saml-metadata-invalid", nil, err.Error())
			return
		}
	}
	normalizeSAMLProvider(&provider)
	if !validSAMLProvider(provider) {
		adminError(w, http.StatusBadRequest, "SAML_PROVIDER_INVALID", "invalid-saml-provider-configuration", nil)
		return
	}
	certificate, privateKey, err := auth.GenerateSAMLSPCredentials(provider.SPEntityID)
	if err != nil || certificate == "" {
		adminError(w, http.StatusInternalServerError, "SAML_CREATE_FAILED", "failed-to-create-saml-provider", nil)
		return
	}
	provider.SPCertificate = certificate
	privateKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	ciphertext, err := vault.Encrypt(d.MasterKey, privateKeyPEM)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_CREATE_FAILED", "failed-to-create-saml-provider", nil)
		return
	}
	provider.SPPrivateKeyCiphertext = ciphertext
	provider.ACSURL = samlACSURL(r, provider.ID)
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		mapping, _ := json.Marshal(provider.RoleMapping)
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO saml_providers(id, organization_id, name, idp_entity_id, idp_sso_url, idp_certificate,
				idp_metadata_xml, default_role, role_attribute, role_mapping, auto_provision, enabled,
				sp_entity_id, sp_certificate, sp_private_key_ciphertext)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		`, provider.ID, provider.OrganizationID, provider.Name, provider.IDPEntityID, provider.IDPSSOURL,
			provider.IDPCertificate, provider.IDPMetadataXML, provider.DefaultRole, provider.RoleAttribute,
			mapping, provider.AutoProvision, provider.Enabled, provider.SPEntityID, provider.SPCertificate,
			provider.SPPrivateKeyCiphertext); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "saml.provider_created",
			"saml_provider", provider.ID.String(), nil, samlAuditState(provider))
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_CREATE_FAILED", "failed-to-create-saml-provider", nil)
		return
	}
	adminOK(w, map[string]string{"id": provider.ID.String()})
}

func (d ServerDeps) UpdateSAMLProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || !requirePlatformAdministrator(w, principal) {
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "SAML_INVALID_ID", "invalid-saml-provider-id", nil)
		return
	}
	var body updateSAMLProviderRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		provider, loadErr := loadSAMLProviderForUpdate(r.Context(), tx, providerID, principal.OrganizationID)
		if loadErr != nil {
			return loadErr
		}
		before := samlAuditState(provider)
		if body.Name != "" {
			provider.Name = body.Name
		}
		if body.IDPEntityID != "" {
			provider.IDPEntityID = body.IDPEntityID
		}
		if body.IDPSSOURL != "" {
			provider.IDPSSOURL = body.IDPSSOURL
		}
		if body.IDPCertificate != "" {
			provider.IDPCertificate = body.IDPCertificate
		}
		if body.DefaultRole != nil {
			provider.DefaultRole = *body.DefaultRole
		}
		if body.RoleAttribute != nil {
			provider.RoleAttribute = *body.RoleAttribute
		}
		if body.RoleMapping != nil {
			provider.RoleMapping = *body.RoleMapping
		}
		if body.AutoProvision != nil {
			provider.AutoProvision = *body.AutoProvision
		}
		if body.Enabled != nil {
			provider.Enabled = *body.Enabled
		}
		normalizeSAMLProvider(&provider)
		if !validSAMLProvider(provider) {
			return errSAMLInvalid
		}
		mapping, _ := json.Marshal(provider.RoleMapping)
		if _, updateErr := tx.Exec(r.Context(), `
			UPDATE saml_providers SET name=$3, idp_entity_id=$4, idp_sso_url=$5, idp_certificate=$6,
				default_role=$7, role_attribute=$8, role_mapping=$9, auto_provision=$10, enabled=$11, updated_at=now()
			WHERE id=$1 AND organization_id=$2
		`, providerID, principal.OrganizationID, provider.Name, provider.IDPEntityID, provider.IDPSSOURL,
			provider.IDPCertificate, provider.DefaultRole, provider.RoleAttribute, mapping,
			provider.AutoProvision, provider.Enabled); updateErr != nil {
			return updateErr
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "saml.provider_updated",
			"saml_provider", providerID.String(), before, samlAuditState(provider))
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "SAML_NOT_FOUND", "saml-provider-does-not-exist", nil)
		return
	}
	if errors.Is(err, errSAMLInvalid) {
		adminError(w, http.StatusBadRequest, "SAML_PROVIDER_INVALID", "invalid-saml-provider-configuration", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_UPDATE_FAILED", "failed-to-update-saml-provider", nil)
		return
	}
	adminOK(w, nil)
}

func (d ServerDeps) SAMLProviderMetadata(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || !requirePlatformAdministrator(w, principal) {
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "SAML_INVALID_ID", "invalid-saml-provider-id", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		var metadata *string
		err = d.Pool.QueryRow(r.Context(), `
			SELECT idp_metadata_xml FROM saml_providers WHERE id=$1 AND organization_id=$2
		`, providerID, principal.OrganizationID).Scan(&metadata)
		if errors.Is(err, pgx.ErrNoRows) {
			adminError(w, http.StatusNotFound, "SAML_NOT_FOUND", "saml-provider-does-not-exist", nil)
			return
		}
		if err != nil {
			adminError(w, http.StatusInternalServerError, "SAML_METADATA_READ_FAILED", "failed-to-read-saml-provider-metadata", nil)
			return
		}
		metadataText := ""
		if metadata != nil {
			metadataText = *metadata
		}
		adminOK(w, map[string]any{"idp_metadata_xml": metadataText})
	case http.MethodPut:
		var body struct {
			MetadataXML string `json:"idp_metadata_xml"`
		}
		if !d.decodeJSON(w, r, &body) {
			return
		}
		err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
			provider, loadErr := loadSAMLProviderForUpdate(r.Context(), tx, providerID, principal.OrganizationID)
			if loadErr != nil {
				return loadErr
			}
			before := samlAuditState(provider)
			if err := applySAMLProviderMetadata(&provider, []byte(body.MetadataXML)); err != nil {
				return errSAMLMetadataInvalid
			}
			normalizeSAMLProvider(&provider)
			if !validSAMLProvider(provider) {
				return errSAMLInvalid
			}
			if _, updateErr := tx.Exec(r.Context(), `
				UPDATE saml_providers SET idp_entity_id=$3, idp_sso_url=$4, idp_certificate=$5,
					idp_metadata_xml=$6, updated_at=now()
				WHERE id=$1 AND organization_id=$2
			`, providerID, principal.OrganizationID, provider.IDPEntityID, provider.IDPSSOURL,
				provider.IDPCertificate, provider.IDPMetadataXML); updateErr != nil {
				return updateErr
			}
			return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "saml.provider_updated",
				"saml_provider", providerID.String(), before, samlAuditState(provider))
		})
		if errors.Is(err, pgx.ErrNoRows) {
			adminError(w, http.StatusNotFound, "SAML_NOT_FOUND", "saml-provider-does-not-exist", nil)
			return
		}
		if errors.Is(err, errSAMLMetadataInvalid) {
			adminError(w, http.StatusBadRequest, "SAML_METADATA_INVALID", "saml-metadata-invalid", nil)
			return
		}
		if errors.Is(err, errSAMLInvalid) {
			adminError(w, http.StatusBadRequest, "SAML_PROVIDER_INVALID", "invalid-saml-provider-configuration", nil)
			return
		}
		if err != nil {
			adminError(w, http.StatusInternalServerError, "SAML_METADATA_UPDATE_FAILED", "failed-to-update-saml-provider-metadata", nil)
			return
		}
		adminOK(w, nil)
	default:
		adminError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method-is-not-allowed", nil)
	}
}

func (d ServerDeps) DeleteSAMLProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || !requirePlatformAdministrator(w, principal) {
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "SAML_INVALID_ID", "invalid-saml-provider-id", nil)
		return
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		provider, loadErr := loadSAMLProviderForUpdate(r.Context(), tx, providerID, principal.OrganizationID)
		if loadErr != nil {
			return loadErr
		}
		if _, delErr := tx.Exec(r.Context(), `DELETE FROM saml_providers WHERE id=$1 AND organization_id=$2`, providerID, principal.OrganizationID); delErr != nil {
			return delErr
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "saml.provider_deleted",
			"saml_provider", providerID.String(), samlAuditState(provider), nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "SAML_NOT_FOUND", "saml-provider-does-not-exist", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_DELETE_FAILED", "failed-to-delete-saml-provider", nil)
		return
	}
	adminOK(w, nil)
}

var (
	errSAMLInvalid         = errors.New("invalid SAML provider")
	errSAMLMetadataInvalid = errors.New("invalid SAML metadata")
)

func normalizeSAMLProvider(provider *auth.SAMLProvider) {
	provider.Name = strings.TrimSpace(provider.Name)
	provider.IDPEntityID = strings.TrimSpace(provider.IDPEntityID)
	provider.IDPSSOURL = strings.TrimRight(strings.TrimSpace(provider.IDPSSOURL), "/")
	provider.IDPCertificate = strings.TrimSpace(provider.IDPCertificate)
	provider.DefaultRole = strings.TrimSpace(provider.DefaultRole)
	provider.RoleAttribute = strings.TrimSpace(provider.RoleAttribute)
}

func validSAMLProvider(provider auth.SAMLProvider) bool {
	parsed, err := url.Parse(provider.IDPSSOURL)
	return provider.Name != "" && provider.IDPEntityID != "" && provider.IDPSSOURL != "" && provider.IDPCertificate != "" &&
		err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" &&
		parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" &&
		auth.ValidOIDCRole(provider.DefaultRole) && auth.ValidateOIDCRoleMapping(provider.RoleMapping) == nil &&
		auth.ValidateSAMLProviderCertificate(provider.IDPCertificate) == nil
}

func samlAuditState(provider auth.SAMLProvider) map[string]any {
	return map[string]any{
		"name": provider.Name, "idp_entity_id": provider.IDPEntityID, "idp_sso_url": provider.IDPSSOURL,
		"has_idp_certificate": provider.IDPCertificate != "", "has_idp_metadata": provider.IDPMetadataXML != nil,
		"default_role": provider.DefaultRole, "role_attribute": provider.RoleAttribute,
		"role_mapping": provider.RoleMapping, "auto_provision": provider.AutoProvision, "enabled": provider.Enabled,
		"sp_entity_id": provider.SPEntityID, "has_sp_certificate": provider.SPCertificate != "",
		"has_sp_private_key": len(provider.SPPrivateKeyCiphertext) > 0,
	}
}

func loadSAMLProviderForUpdate(ctx context.Context, tx pgx.Tx, id, organizationID uuid.UUID) (auth.SAMLProvider, error) {
	var provider auth.SAMLProvider
	var mapping []byte
	var metadata *string
	err := tx.QueryRow(ctx, `
		SELECT id, organization_id, name, idp_entity_id, idp_sso_url, idp_certificate, idp_metadata_xml,
		       default_role, role_attribute, role_mapping, auto_provision, enabled,
		       sp_entity_id, sp_certificate, sp_private_key_ciphertext
		FROM saml_providers WHERE id=$1 AND organization_id=$2 FOR UPDATE
	`, id, organizationID).Scan(&provider.ID, &provider.OrganizationID, &provider.Name, &provider.IDPEntityID,
		&provider.IDPSSOURL, &provider.IDPCertificate, &metadata, &provider.DefaultRole,
		&provider.RoleAttribute, &mapping, &provider.AutoProvision, &provider.Enabled,
		&provider.SPEntityID, &provider.SPCertificate, &provider.SPPrivateKeyCiphertext)
	if err == nil {
		if jsonErr := json.Unmarshal(mapping, &provider.RoleMapping); jsonErr != nil {
			return provider, jsonErr
		}
		provider.IDPMetadataXML = metadata
	}
	return provider, err
}
