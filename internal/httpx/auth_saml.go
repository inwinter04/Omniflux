package httpx

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/vault"
)

const samlBrowserBindingCookieName = "omniflux_saml_browser_binding"

type publicSAMLProvider struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

func (d ServerDeps) PublicSAMLProviders(w http.ResponseWriter, r *http.Request) {
	rows, err := d.Pool.Query(r.Context(), `SELECT id, name FROM saml_providers WHERE enabled ORDER BY name ASC`)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_LIST_FAILED", "failed-to-query-saml-providers", nil)
		return
	}
	defer rows.Close()
	result := []publicSAMLProvider{}
	for rows.Next() {
		var item publicSAMLProvider
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			adminError(w, http.StatusInternalServerError, "SAML_LIST_FAILED", "failed-to-read-saml-providers", nil)
			return
		}
		result = append(result, item)
	}
	adminOK(w, result)
}

func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return forwarded == "https"
}

func setSAMLBrowserBindingCookie(w http.ResponseWriter, providerID uuid.UUID, value string, maxAge int, r *http.Request) {
	secure := requestIsHTTPS(r)
	sameSite := http.SameSiteLaxMode
	if secure {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name: samlBrowserBindingCookieName, Value: value, Path: "/api/v1/auth/saml/" + providerID.String() + "/callback",
		MaxAge: maxAge, HttpOnly: true, Secure: secure, SameSite: sameSite,
	})
}

func redirectSAMLError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/admin/?saml_error="+url.QueryEscape(code), http.StatusFound)
}

func (d ServerDeps) SAMLLogin(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		redirectSAMLError(w, r, "invalid_provider")
		return
	}
	provider, err := d.Auth.SAMLProvider(r.Context(), providerID, true)
	if err != nil {
		redirectSAMLError(w, r, "provider_unavailable")
		return
	}
	state, err := auth.RandomOIDCToken(32)
	if err != nil {
		redirectSAMLError(w, r, "login_initialization_failed")
		return
	}
	browserBinding, err := auth.RandomOIDCToken(32)
	if err != nil {
		redirectSAMLError(w, r, "login_initialization_failed")
		return
	}
	requestID := "_" + state
	privateKeyPEM, err := vault.Decrypt(d.MasterKey, provider.SPPrivateKeyCiphertext)
	if err != nil {
		redirectSAMLError(w, r, "provider_configuration_invalid")
		return
	}
	privateKey, err := auth.ParseSAMLPrivateKeyPEM(privateKeyPEM)
	if err != nil {
		redirectSAMLError(w, r, "provider_configuration_invalid")
		return
	}
	provider.ACSURL = samlACSURL(r, providerID)
	redirectURL, err := auth.BuildSAMLRedirect(provider, requestID, privateKey)
	if err != nil {
		redirectSAMLError(w, r, "login_initialization_failed")
		return
	}
	if err := d.Auth.CreateSAMLState(r.Context(), providerID, auth.SAMLAuthState{
		RequestID: requestID, State: requestID, BrowserBindingHash: auth.BrowserBindingHash(browserBinding),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		redirectSAMLError(w, r, "login_initialization_failed")
		return
	}
	setSAMLBrowserBindingCookie(w, providerID, browserBinding, 600, r)
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (d ServerDeps) SAMLCallback(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		redirectSAMLError(w, r, "invalid_provider")
		return
	}
	provider, err := d.Auth.SAMLProvider(r.Context(), providerID, true)
	if err != nil {
		redirectSAMLError(w, r, "provider_unavailable")
		return
	}
	fail := func(code string) {
		d.recordSAMLAuth(r, provider, nil, "auth.saml_login_failed", code)
		redirectSAMLError(w, r, code)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024*1024)
	if err := r.ParseForm(); err != nil {
		fail("invalid_saml_response")
		return
	}
	binding, cookieErr := r.Cookie(samlBrowserBindingCookieName)
	if cookieErr != nil || binding.Value == "" || r.PostFormValue("RelayState") == "" || r.PostFormValue("SAMLResponse") == "" {
		fail("invalid_or_expired_state")
		return
	}
	state, err := d.Auth.ConsumeSAMLState(r.Context(), providerID, r.PostFormValue("RelayState"), auth.BrowserBindingHash(binding.Value))
	if err != nil {
		fail("invalid_or_expired_state")
		return
	}
	setSAMLBrowserBindingCookie(w, providerID, "", -1, r)
	rawResponse, err := base64.StdEncoding.DecodeString(r.PostFormValue("SAMLResponse"))
	if err != nil {
		fail("invalid_saml_response")
		return
	}
	provider.ACSURL = samlACSURL(r, providerID)
	assertion, err := auth.VerifySAMLResponse(rawResponse, provider, state.RequestID, time.Now())
	if err != nil {
		// 只记录 provider 与解析器给出的失败原因,不记录 SAMLResponse 内容或断言属性。
		if d.Logger != nil {
			d.Logger.Warn("SAML callback validation failed", "provider_id", providerID.String(), "error", err)
		}
		fail("saml_validation_failed")
		return
	}
	role := auth.MapOIDCRole(attributesToClaims(assertion.Attributes), provider.RoleAttribute, provider.RoleMapping, provider.DefaultRole)
	var sessionSecret string
	var userID uuid.UUID
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		var consumed bool
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO saml_assertion_ids(provider_id, assertion_id, expires_at)
			SELECT $1,$2,$3
			ON CONFLICT (provider_id, assertion_id) DO NOTHING
			RETURNING true
		`, providerID, assertion.ID, assertion.ExpiresAt).Scan(&consumed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errSAMLAssertionReplayed
			}
			return err
		}
		var currentRole, status string
		var lockedUntil *time.Time
		identityErr := tx.QueryRow(r.Context(), `
			SELECT u.id, u.role, u.status, u.locked_until FROM saml_identities i
			JOIN users u ON u.id = i.user_id
			WHERE i.provider_id=$1 AND i.name_id=$2 AND u.organization_id=$3 FOR UPDATE OF u
		`, providerID, assertion.NameID, provider.OrganizationID).Scan(&userID, &currentRole, &status, &lockedUntil)
		if errors.Is(identityErr, pgx.ErrNoRows) {
			identityErr = tx.QueryRow(r.Context(), `
				SELECT id, role, status, locked_until FROM users
				WHERE organization_id=$1 AND lower(email)=$2 FOR UPDATE
			`, provider.OrganizationID, assertion.Email).Scan(&userID, &currentRole, &status, &lockedUntil)
		}
		if errors.Is(identityErr, pgx.ErrNoRows) {
			if !provider.AutoProvision {
				return errSAMLProvisioningDisabled
			}
			// 全局邮箱唯一约束保持不变;其他组织占用时显式失败。
			var globalID uuid.UUID
			globalErr := tx.QueryRow(r.Context(), `SELECT id FROM users WHERE lower(email)=$1 FOR UPDATE`, assertion.Email).Scan(&globalID)
			if globalErr == nil {
				return errSAMLEmailConflict
			}
			if !errors.Is(globalErr, pgx.ErrNoRows) {
				return globalErr
			}
			randomPassword, passwordErr := auth.RandomOIDCToken(48)
			if passwordErr != nil {
				return passwordErr
			}
			passwordHash, hashErr := auth.HashPassword(randomPassword)
			if hashErr != nil {
				return hashErr
			}
			currentRole, status = role, "active"
			userID = uuid.New()
			if insertErr := tx.QueryRow(r.Context(), `
				INSERT INTO users(id, organization_id, email, password_hash, role, status)
				VALUES ($1,$2,$3,$4,$5,'active') RETURNING id
			`, userID, provider.OrganizationID, assertion.Email, passwordHash, role).Scan(&userID); insertErr != nil {
				return insertErr
			}
		} else if identityErr != nil {
			return identityErr
		}
		if status != "active" || (lockedUntil != nil && lockedUntil.After(time.Now())) {
			return errSAMLUserDisabled
		}
		newRole := role
		if currentRole == "platform_admin" || currentRole == "org_owner" {
			newRole = currentRole
		}
		if _, updateErr := tx.Exec(r.Context(), `
			UPDATE users SET role=$2, failed_login_count=0, locked_until=NULL, last_login_at=now(), updated_at=now()
			WHERE id=$1 AND status='active'
		`, userID, newRole); updateErr != nil {
			return updateErr
		}
		if _, identityErr := tx.Exec(r.Context(), `
			INSERT INTO saml_identities(id, provider_id, name_id, user_id, email)
			VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (provider_id, name_id) DO UPDATE SET user_id=EXCLUDED.user_id, email=EXCLUDED.email, updated_at=now()
		`, uuid.New(), providerID, assertion.NameID, userID, assertion.Email); identityErr != nil {
			return identityErr
		}
		var sessionErr error
		sessionSecret, sessionErr = d.Auth.CreateWithTx(r.Context(), tx, userID, d.clientIP(r), r.UserAgent())
		if sessionErr != nil {
			return sessionErr
		}
		return writeAuditEvent(r.Context(), tx, provider.OrganizationID, userID, "auth.saml_login", "session", userID.String(), nil,
			map[string]any{"provider_id": providerID.String(), "role": newRole})
	})
	if err != nil {
		code := "login_failed"
		switch {
		case errors.Is(err, errSAMLUserDisabled):
			code = "account_unavailable"
		case errors.Is(err, errSAMLProvisioningDisabled):
			code = "auto_provisioning_disabled"
		case errors.Is(err, errSAMLEmailConflict):
			code = "email_conflict"
		case errors.Is(err, errSAMLAssertionReplayed):
			code = "saml_validation_failed"
		}
		var actorUserID *uuid.UUID
		if userID != uuid.Nil {
			actorUserID = &userID
		}
		d.recordSAMLAuth(r, provider, actorUserID, "auth.saml_login_failed", code)
		redirectSAMLError(w, r, code)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: auth.SessionCookieName, Value: sessionSecret, Path: "/",
		MaxAge: int(auth.SessionTTL / time.Second), HttpOnly: true, Secure: cookieSecure(d.Env), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

func (d ServerDeps) SAMLMetadata(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "SAML_INVALID_ID", "invalid-saml-provider-id", nil)
		return
	}
	provider, err := d.Auth.SAMLProvider(r.Context(), providerID, false)
	if err != nil {
		adminError(w, http.StatusNotFound, "SAML_NOT_FOUND", "saml-provider-does-not-exist", nil)
		return
	}
	provider.ACSURL = samlACSURL(r, providerID)
	entity := etree.NewElement("EntityDescriptor")
	entity.CreateAttr("xmlns", "urn:oasis:names:tc:SAML:2.0:metadata")
	entity.CreateAttr("entityID", provider.SPEntityID)
	descriptor := entity.CreateElement("SPSSODescriptor")
	descriptor.CreateAttr("AuthnRequestsSigned", "true")
	descriptor.CreateAttr("WantAssertionsSigned", "true")
	descriptor.CreateAttr("protocolSupportEnumeration", "urn:oasis:names:tc:SAML:2.0:protocol")
	keyDescriptor := descriptor.CreateElement("KeyDescriptor")
	keyDescriptor.CreateAttr("use", "signing")
	keyInfo := keyDescriptor.CreateElement("KeyInfo")
	keyInfo.CreateAttr("xmlns", "http://www.w3.org/2000/09/xmldsig#")
	x509Data := keyInfo.CreateElement("X509Data")
	x509Certificate := x509Data.CreateElement("X509Certificate")
	x509Certificate.SetText(certificatePEMBody(provider.SPCertificate))
	nameIDFormat := descriptor.CreateElement("NameIDFormat")
	nameIDFormat.SetText("urn:oasis:names:tc:SAML:1.1:nameid-format:unspecified")
	acs := descriptor.CreateElement("AssertionConsumerService")
	acs.CreateAttr("Binding", "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST")
	acs.CreateAttr("Location", provider.ACSURL)
	acs.CreateAttr("index", "0")
	acs.CreateAttr("isDefault", "true")
	document := etree.NewDocument()
	document.SetRoot(entity)
	document.WriteSettings.CanonicalEndTags = true
	raw, err := document.WriteToString()
	if err != nil {
		adminError(w, http.StatusInternalServerError, "SAML_METADATA_FAILED", "failed-to-build-saml-metadata", nil)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(raw))
}

func (d ServerDeps) recordSAMLAuth(r *http.Request, provider auth.SAMLProvider, userID *uuid.UUID, action, reason string) {
	_, _ = d.Pool.Exec(r.Context(), `
		INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, result, after_state, ip_address, user_agent)
		VALUES ($1,$2,'user',$3,'saml_provider',$4,'failure',$5,$6,$7)
	`, provider.OrganizationID, nullableUUID(userID), action, provider.ID.String(),
		auditJSON(map[string]any{"reason": reason}), nullableInet(d.clientIP(r)), r.UserAgent())
}

func attributesToClaims(attributes map[string][]string) map[string]any {
	claims := map[string]any{}
	for name, values := range attributes {
		if len(values) == 1 {
			claims[name] = values[0]
			continue
		}
		claims[name] = values
	}
	return claims
}

func certificatePEMBody(value string) string {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(value), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return ""
	}
	return strings.Join(lines[1:len(lines)-1], "")
}

var (
	errSAMLUserDisabled         = errors.New("SAML user is unavailable")
	errSAMLProvisioningDisabled = errors.New("SAML auto provisioning is disabled")
	errSAMLEmailConflict        = errors.New("SAML email belongs to another organization")
	errSAMLAssertionReplayed    = errors.New("SAML assertion replayed")
)
