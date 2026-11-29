package httpx

import (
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

const oidcBrowserBindingCookieName = "omniflux_oidc_browser_binding"

func (d ServerDeps) PublicOIDCProviders(w http.ResponseWriter, r *http.Request) {
	rows, err := d.Pool.Query(r.Context(), `SELECT id, name, organization_id FROM oidc_providers WHERE enabled ORDER BY name ASC`)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "OIDC_LIST_FAILED", "failed-to-query-oidc-providers", nil)
		return
	}
	defer rows.Close()
	type publicProvider struct {
		ID             uuid.UUID `json:"id"`
		Name           string    `json:"name"`
		OrganizationID uuid.UUID `json:"organization_id"`
	}
	result := []publicProvider{}
	for rows.Next() {
		var item publicProvider
		if err := rows.Scan(&item.ID, &item.Name, &item.OrganizationID); err != nil {
			adminError(w, http.StatusInternalServerError, "OIDC_LIST_FAILED", "failed-to-read-oidc-providers", nil)
			return
		}
		result = append(result, item)
	}
	adminOK(w, result)
}

func (d ServerDeps) OIDCLogin(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		redirectOIDCError(w, r, "invalid_provider")
		return
	}
	provider, err := d.Auth.OIDCProvider(r.Context(), providerID, true)
	if err != nil {
		redirectOIDCError(w, r, "provider_unavailable")
		return
	}
	discovery, err := auth.DiscoverOIDC(r.Context(), provider.IssuerURL)
	if err != nil {
		redirectOIDCError(w, r, "discovery_failed")
		return
	}
	state, err := auth.RandomOIDCToken(32)
	if err != nil {
		redirectOIDCError(w, r, "login_initialization_failed")
		return
	}
	nonce, err := auth.RandomOIDCToken(32)
	if err != nil {
		redirectOIDCError(w, r, "login_initialization_failed")
		return
	}
	verifier, err := auth.RandomOIDCToken(48)
	if err != nil {
		redirectOIDCError(w, r, "login_initialization_failed")
		return
	}
	browserBinding, err := auth.RandomOIDCToken(32)
	if err != nil {
		redirectOIDCError(w, r, "login_initialization_failed")
		return
	}
	redirectURI := requestOrigin(r) + "/api/v1/auth/oidc/" + providerID.String() + "/callback"
	if err := d.Auth.CreateOIDCState(r.Context(), providerID, auth.OIDCAuthState{State: state, Nonce: nonce,
		CodeVerifier: verifier, RedirectURI: redirectURI, BrowserBindingHash: auth.BrowserBindingHash(browserBinding), ExpiresAt: time.Now().Add(10 * time.Minute)}); err != nil {
		redirectOIDCError(w, r, "login_initialization_failed")
		return
	}
	authorizationURL, err := url.Parse(discovery.AuthorizationEndpoint)
	if err != nil {
		redirectOIDCError(w, r, "provider_unavailable")
		return
	}
	query := authorizationURL.Query()
	query.Set("response_type", "code")
	query.Set("client_id", provider.ClientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("scope", provider.Scopes)
	query.Set("state", state)
	query.Set("nonce", nonce)
	query.Set("code_challenge", auth.PKCEChallenge(verifier))
	query.Set("code_challenge_method", "S256")
	authorizationURL.RawQuery = query.Encode()
	setOIDCBrowserBindingCookie(w, providerID, browserBinding, int((10*time.Minute)/time.Second), cookieSecure(d.Env))
	http.Redirect(w, r, authorizationURL.String(), http.StatusFound)
}

func (d ServerDeps) OIDCCallback(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		redirectOIDCError(w, r, "invalid_provider")
		return
	}
	provider, err := d.Auth.OIDCProvider(r.Context(), providerID, true)
	if err != nil {
		redirectOIDCError(w, r, "provider_unavailable")
		return
	}
	fail := func(code string) {
		d.recordOIDCAuth(r, provider, nil, "auth.oidc_login_failed", "failure", code)
		redirectOIDCError(w, r, code)
	}
	if r.URL.Query().Get("error") != "" {
		fail("identity_provider_denied")
		return
	}
	binding, cookieErr := r.Cookie(oidcBrowserBindingCookieName)
	if cookieErr != nil || binding.Value == "" {
		fail("invalid_or_expired_state")
		return
	}
	state, err := d.Auth.ConsumeOIDCState(r.Context(), providerID, r.URL.Query().Get("state"), auth.BrowserBindingHash(binding.Value))
	if err != nil {
		fail("invalid_or_expired_state")
		return
	}
	setOIDCBrowserBindingCookie(w, providerID, "", -1, cookieSecure(d.Env))
	discovery, err := auth.DiscoverOIDC(r.Context(), provider.IssuerURL)
	if err != nil {
		fail("discovery_failed")
		return
	}
	secret, err := vault.Decrypt(d.MasterKey, provider.ClientSecretCiphertext)
	if err != nil {
		fail("provider_configuration_invalid")
		return
	}
	rawIDToken, accessToken, err := auth.ExchangeOIDCCode(r.Context(), discovery, provider, string(secret),
		r.URL.Query().Get("code"), state.CodeVerifier, state.RedirectURI)
	if err != nil {
		fail("token_exchange_failed")
		return
	}
	claims, err := auth.VerifyOIDCIDToken(r.Context(), discovery, provider, rawIDToken, state.Nonce)
	if err != nil {
		fail("token_validation_failed")
		return
	}
	if claims.Email == "" || claims.Claims[provider.RoleClaim] == nil || !oidcEmailVerified(claims.Claims) {
		userinfo, userinfoErr := auth.FetchOIDCUserinfo(r.Context(), discovery, accessToken)
		if userinfoErr == nil {
			if claims.Email == "" {
				claims.Email, _ = userinfo["email"].(string)
				claims.Email = strings.ToLower(strings.TrimSpace(claims.Email))
			}
			if claims.Claims[provider.RoleClaim] == nil {
				claims.Claims[provider.RoleClaim] = userinfo[provider.RoleClaim]
			}
			if !oidcEmailVerified(claims.Claims) {
				if verified, ok := userinfo["email_verified"]; ok {
					claims.Claims["email_verified"] = verified
				}
			}
		}
	}
	if claims.Email == "" {
		fail("email_required")
		return
	}
	role := auth.MapOIDCRole(claims.Claims, provider.RoleClaim, provider.RoleMapping, provider.DefaultRole)
	var sessionSecret string
	var userID uuid.UUID
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		var currentRole, status string
		var lockedUntil *time.Time
		err := tx.QueryRow(r.Context(), `
			SELECT u.id, u.role, u.status, u.locked_until FROM oidc_identities i
			JOIN users u ON u.id = i.user_id
			WHERE i.provider_id=$1 AND i.subject=$2 AND u.organization_id=$3 FOR UPDATE OF u
		`, providerID, claims.Subject, provider.OrganizationID).Scan(&userID, &currentRole, &status, &lockedUntil)
		if errors.Is(err, pgx.ErrNoRows) {
			if !oidcEmailVerified(claims.Claims) {
				return errOIDCEmailUnverified
			}
			err = tx.QueryRow(r.Context(), `
				SELECT id, role, status, locked_until FROM users
				WHERE organization_id=$1 AND lower(email)=$2 FOR UPDATE
			`, provider.OrganizationID, claims.Email).Scan(&userID, &currentRole, &status, &lockedUntil)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			if !provider.AutoProvision {
				return errOIDCProvisioningDisabled
			}
			randomPassword, randomErr := auth.RandomOIDCToken(48)
			if randomErr != nil {
				return randomErr
			}
			passwordHash, hashErr := auth.HashPassword(randomPassword)
			if hashErr != nil {
				return hashErr
			}
			currentRole, status = role, "active"
			if insertErr := tx.QueryRow(r.Context(), `
				INSERT INTO users(id, organization_id, email, password_hash, role, status)
				VALUES ($1,$2,$3,$4,$5,'active') RETURNING id
			`, uuid.New(), provider.OrganizationID, claims.Email, passwordHash, role).Scan(&userID); insertErr != nil {
				return insertErr
			}
		} else if err != nil {
			return err
		}
		if status != "active" || (lockedUntil != nil && lockedUntil.After(time.Now())) {
			return errOIDCUserDisabled
		}
		newRole := role
		if currentRole == "platform_admin" || currentRole == "org_owner" {
			newRole = currentRole
		}
		if _, err := tx.Exec(r.Context(), `
			UPDATE users SET role=$2, failed_login_count=0, locked_until=NULL, last_login_at=now(), updated_at=now()
			WHERE id=$1 AND status='active'
		`, userID, newRole); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO oidc_identities(id, provider_id, subject, user_id, email)
			VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (provider_id, subject) DO UPDATE SET user_id=EXCLUDED.user_id, email=EXCLUDED.email, updated_at=now()
		`, uuid.New(), providerID, claims.Subject, userID, claims.Email); err != nil {
			return err
		}
		sessionSecret, err = d.Auth.CreateWithTx(r.Context(), tx, userID, d.clientIP(r), r.UserAgent())
		if err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, provider.OrganizationID, userID, "auth.oidc_login", "session", userID.String(), nil,
			map[string]any{"provider_id": providerID.String(), "role": newRole})
	})
	if err != nil {
		code := "login_failed"
		switch {
		case errors.Is(err, errOIDCUserDisabled):
			code = "account_unavailable"
		case errors.Is(err, errOIDCProvisioningDisabled):
			code = "auto_provisioning_disabled"
		case errors.Is(err, errOIDCEmailUnverified):
			code = "email_unverified"
		}
		var actorUserID *uuid.UUID
		if userID != uuid.Nil {
			actorUserID = &userID
		}
		d.recordOIDCAuth(r, provider, actorUserID, "auth.oidc_login_failed", "failure", code)
		redirectOIDCError(w, r, code)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: auth.SessionCookieName, Value: sessionSecret, Path: "/", MaxAge: int(auth.SessionTTL / time.Second),
		HttpOnly: true, Secure: cookieSecure(d.Env), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

var (
	errOIDCUserDisabled         = errors.New("OIDC user is unavailable")
	errOIDCProvisioningDisabled = errors.New("OIDC auto provisioning is disabled")
	errOIDCEmailUnverified      = errors.New("OIDC email is not verified")
)

func oidcEmailVerified(claims map[string]any) bool {
	verified, ok := claims["email_verified"].(bool)
	return ok && verified
}

func setOIDCBrowserBindingCookie(w http.ResponseWriter, providerID uuid.UUID, value string, maxAge int, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: oidcBrowserBindingCookieName, Value: value,
		Path: "/api/v1/auth/oidc/" + providerID.String() + "/callback", MaxAge: maxAge,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode})
}

func (d ServerDeps) recordOIDCAuth(r *http.Request, provider auth.OIDCProvider, userID *uuid.UUID, action, result, reason string) {
	_, _ = d.Pool.Exec(r.Context(), `
		INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, result, after_state, ip_address, user_agent)
		VALUES ($1,$2,'user',$3,'oidc_provider',$4,$5,$6,$7,$8)
	`, provider.OrganizationID, nullableUUID(userID), action, provider.ID.String(), result,
		auditJSON(map[string]any{"reason": reason}), nullableInet(d.clientIP(r)), r.UserAgent())
}

func requestOrigin(r *http.Request) string {
	scheme := "https"
	if r.TLS == nil {
		scheme = "http"
	}
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded == "http" || forwarded == "https" {
		scheme = forwarded
	}
	return scheme + "://" + r.Host
}

func redirectOIDCError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/admin/?oidc_error="+url.QueryEscape(code), http.StatusFound)
}
