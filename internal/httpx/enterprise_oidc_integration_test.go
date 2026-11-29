package httpx

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type oidcTestIdentity struct {
	mu            sync.Mutex
	subject       string
	email         string
	emailVerified bool
	roles         []string
	nonce         string
	codeChallenge string
}

func TestIntegrationOIDCEnterpriseLogin(t *testing.T) {
	env := setupIntegration(t)
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	identity := &oidcTestIdentity{subject: "employee-1", email: "employee@example.com", emailVerified: true, roles: []string{"root", "dev"}}
	var issuer string
	idp := httptestNewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity.mu.Lock()
		defer identity.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/jwks", "userinfo_endpoint": issuer + "/userinfo"})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kid": "enterprise-rsa", "kty": "RSA",
				"n": base64.RawURLEncoding.EncodeToString(privateKey.PublicKey.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.PublicKey.E)).Bytes())}}})
		case "/token":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_secret") != "oidc-test-secret" || r.Form.Get("code") != "safe-code" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(challenge[:]) != identity.codeChallenge || identity.nonce == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			now := time.Now()
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
				"iss": issuer, "aud": "enterprise-console", "sub": identity.subject, "email": identity.email,
				"email_verified": identity.emailVerified, "roles": identity.roles, "nonce": identity.nonce,
				"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nbf": now.Add(-time.Second).Unix(),
			})
			token.Header["kid"] = "enterprise-rsa"
			raw, signErr := token.SignedString(privateKey)
			if signErr != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id_token": raw, "access_token": "private-access-token", "token_type": "Bearer"})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"email": identity.email, "email_verified": identity.emailVerified, "roles": identity.roles})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	issuer = idp.URL
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/system/oidc-providers", map[string]any{
		"name": "企业 IdP", "issuer_url": issuer + "/", "client_id": "enterprise-console", "client_secret": "oidc-test-secret",
		"enabled": true, "auto_provision": true, "default_role": "viewer", "role_claim": "roles",
		"role_mapping": map[string]string{"root": "viewer", "dev": "developer"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	providerID := assetDataMap(t, body)["id"].(string)

	client := newOIDCTestClient(t)
	authorize := startOIDCForTest(t, client, providerID)
	identity.mu.Lock()
	identity.nonce = authorize.Query().Get("nonce")
	identity.codeChallenge = authorize.Query().Get("code_challenge")
	challenge := authorize.Query().Get("code_challenge")
	identity.mu.Unlock()
	if authorize.Query().Get("code_challenge_method") != "S256" || challenge == "" {
		t.Fatalf("PKCE parameters missing: %s", authorize.String())
	}
	crossBrowser := callbackOIDCForTest(t, newOIDCTestClient(t), providerID, authorize.Query().Get("state"), "safe-code")
	if crossBrowser.StatusCode != http.StatusFound || !strings.Contains(crossBrowser.Header.Get("Location"), "invalid_or_expired_state") {
		t.Fatalf("callback without its browser binding was accepted: %#v", crossBrowser.Header)
	}
	callback := callbackOIDCForTest(t, client, providerID, authorize.Query().Get("state"), "safe-code")
	if callback.StatusCode != http.StatusFound || callback.Header.Get("Location") != "/admin/" {
		t.Fatalf("callback status=%d location=%s", callback.StatusCode, callback.Header.Get("Location"))
	}
	cookie := findOIDCSessionCookie(callback.Cookies())
	if cookie == nil || cookie.SameSite != http.SameSiteLaxMode || !cookie.HttpOnly {
		t.Fatalf("session cookie = %#v", cookie)
	}
	if binding := findOIDCBrowserBindingCookie(callback.Cookies()); binding == nil || binding.MaxAge >= 0 || binding.Value != "" {
		t.Fatalf("browser binding cookie was not cleared: %#v", binding)
	}
	var role string
	if err := env.pool.QueryRow(t.Context(), `SELECT role FROM users WHERE email='employee@example.com'`).Scan(&role); err != nil || role != "developer" {
		t.Fatalf("mapped role=%q err=%v", role, err)
	}
	replay := callbackOIDCForTest(t, newOIDCTestClient(t), providerID, authorize.Query().Get("state"), "safe-code")
	if replay.StatusCode != http.StatusFound || !strings.Contains(replay.Header.Get("Location"), "invalid_or_expired_state") {
		t.Fatalf("replayed state was accepted: %#v", replay.Header)
	}
	code, _ = doJSON(t, client, http.MethodPost, "/api/v1/auth/logout", nil)
	if code != http.StatusOK {
		t.Fatalf("logout status=%d", code)
	}
	code, _ = doJSON(t, client, http.MethodGet, "/api/v1/auth/me", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked session status=%d", code)
	}

	for _, test := range []struct {
		name    string
		subject string
		email   string
	}{
		{name: "existing account binding", subject: "unverified-existing", email: "it-admin@test.local"},
		{name: "automatic provisioning", subject: "unverified-new", email: "unverified-new@example.com"},
	} {
		t.Run("unverified email rejects "+test.name, func(t *testing.T) {
			identity.mu.Lock()
			identity.subject, identity.email, identity.emailVerified = test.subject, test.email, false
			identity.mu.Unlock()
			unverifiedClient := newOIDCTestClient(t)
			authorize := startOIDCForTest(t, unverifiedClient, providerID)
			identity.mu.Lock()
			identity.nonce = authorize.Query().Get("nonce")
			identity.codeChallenge = authorize.Query().Get("code_challenge")
			identity.mu.Unlock()
			response := callbackOIDCForTest(t, unverifiedClient, providerID, authorize.Query().Get("state"), "safe-code")
			if !strings.Contains(response.Header.Get("Location"), "email_unverified") {
				t.Fatalf("unverified email redirect=%s", response.Header.Get("Location"))
			}
			var identityCount int
			if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM oidc_identities WHERE provider_id=$1 AND subject=$2`, providerID, test.subject).Scan(&identityCount); err != nil || identityCount != 0 {
				t.Fatalf("unverified identity bindings=%d err=%v", identityCount, err)
			}
			if test.name == "automatic provisioning" {
				var userCount int
				if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email=$1`, test.email).Scan(&userCount); err != nil || userCount != 0 {
					t.Fatalf("unverified email users=%d err=%v", userCount, err)
				}
			}
		})
	}
	var unverifiedAudits int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action='auth.oidc_login_failed' AND after_state->>'reason'='email_unverified'`).Scan(&unverifiedAudits); err != nil || unverifiedAudits != 2 {
		t.Fatalf("unverified email audit count=%d err=%v", unverifiedAudits, err)
	}

	identity.mu.Lock()
	identity.subject, identity.email, identity.emailVerified = "disabled-employee", "disabled@example.com", true
	identity.mu.Unlock()
	disabledClient := newOIDCTestClient(t)
	secondAuthorize := startOIDCForTest(t, disabledClient, providerID)
	identity.mu.Lock()
	identity.nonce = secondAuthorize.Query().Get("nonce")
	identity.codeChallenge = secondAuthorize.Query().Get("code_challenge")
	identity.mu.Unlock()
	disabledCallback := callbackOIDCForTest(t, disabledClient, providerID, secondAuthorize.Query().Get("state"), "safe-code")
	if disabledCallback.StatusCode != http.StatusFound {
		t.Fatalf("auto provision callback status=%d", disabledCallback.StatusCode)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE users SET status='disabled' WHERE email='disabled@example.com'`); err != nil {
		t.Fatal(err)
	}
	identity.mu.Lock()
	identity.subject = "disabled-employee-2"
	identity.mu.Unlock()
	disabledRetryClient := newOIDCTestClient(t)
	thirdAuthorize := startOIDCForTest(t, disabledRetryClient, providerID)
	identity.mu.Lock()
	identity.nonce = thirdAuthorize.Query().Get("nonce")
	identity.codeChallenge = thirdAuthorize.Query().Get("code_challenge")
	identity.mu.Unlock()
	rejected := callbackOIDCForTest(t, disabledRetryClient, providerID, thirdAuthorize.Query().Get("state"), "safe-code")
	if !strings.Contains(rejected.Header.Get("Location"), "account_unavailable") {
		t.Fatalf("disabled account redirect=%s", rejected.Header.Get("Location"))
	}
	var leaked int
	if err := env.pool.QueryRow(t.Context(), `
		SELECT count(*) FROM audit_events WHERE before_state::text || after_state::text || action || COALESCE(resource_id, '') ~ 'oidc-test-secret|private-access-token|safe-code'
	`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("sensitive audit records=%d err=%v", leaked, err)
	}
}

func httptestNewServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func newOIDCTestClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func startOIDCForTest(t *testing.T, client *http.Client, providerID string) *url.URL {
	t.Helper()
	resp, err := client.Get(itEnv.base() + "/api/v1/auth/oidc/" + providerID + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("OIDC login status=%d", resp.StatusCode)
	}
	binding := findOIDCBrowserBindingCookie(resp.Cookies())
	if binding == nil || binding.Value == "" || binding.MaxAge != 600 || !binding.HttpOnly || binding.SameSite != http.SameSiteLaxMode {
		t.Fatalf("OIDC browser binding cookie = %#v", binding)
	}
	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return location
}

func callbackOIDCForTest(t *testing.T, client *http.Client, providerID, state, code string) *http.Response {
	t.Helper()
	resp, err := client.Get(itEnv.base() + "/api/v1/auth/oidc/" + providerID + "/callback?state=" + url.QueryEscape(state) + "&code=" + url.QueryEscape(code))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func findOIDCSessionCookie(cookies []*http.Cookie) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == "omniflux_session" {
			return cookie
		}
	}
	return nil
}

func findOIDCBrowserBindingCookie(cookies []*http.Cookie) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == oidcBrowserBindingCookieName {
			return cookie
		}
	}
	return nil
}
