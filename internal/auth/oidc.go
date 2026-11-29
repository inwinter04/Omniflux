package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type OIDCProvider struct {
	ID                     uuid.UUID
	OrganizationID         uuid.UUID
	Name                   string
	IssuerURL              string
	ClientID               string
	ClientSecretCiphertext []byte
	Scopes                 string
	Enabled                bool
	AutoProvision          bool
	DefaultRole            string
	RoleClaim              string
	RoleMapping            map[string]string
}

type OIDCDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

type OIDCAuthState struct {
	State              string
	Nonce              string
	CodeVerifier       string
	RedirectURI        string
	BrowserBindingHash string
	ExpiresAt          time.Time
}

type OIDCTokenClaims struct {
	Subject string
	Email   string
	Claims  jwt.MapClaims
}

var oidcHTTPClient = &http.Client{Timeout: 10 * time.Second}

func (s *Store) OIDCProvider(ctx context.Context, id uuid.UUID, enabledOnly bool) (OIDCProvider, error) {
	var provider OIDCProvider
	var mapping []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, organization_id, name, issuer_url, client_id, client_secret_ciphertext, scopes,
		       enabled, auto_provision, default_role, role_claim, role_mapping
		FROM oidc_providers WHERE id = $1 AND (NOT $2 OR enabled)
	`, id, enabledOnly).Scan(&provider.ID, &provider.OrganizationID, &provider.Name, &provider.IssuerURL,
		&provider.ClientID, &provider.ClientSecretCiphertext, &provider.Scopes, &provider.Enabled,
		&provider.AutoProvision, &provider.DefaultRole, &provider.RoleClaim, &mapping)
	if err != nil {
		return provider, err
	}
	if err := json.Unmarshal(mapping, &provider.RoleMapping); err != nil {
		return provider, err
	}
	return provider, nil
}

func DiscoverOIDC(ctx context.Context, issuerURL string) (OIDCDiscovery, error) {
	var discovery OIDCDiscovery
	endpoint := strings.TrimRight(strings.TrimSpace(issuerURL), "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return discovery, err
	}
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return discovery, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return discovery, errors.New("OIDC discovery failed")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&discovery); err != nil {
		return discovery, err
	}
	if discovery.Issuer == "" || discovery.AuthorizationEndpoint == "" || discovery.TokenEndpoint == "" || discovery.JWKSURI == "" {
		return discovery, errors.New("OIDC discovery document is incomplete")
	}
	return discovery, nil
}

func RandomOIDCToken(bytes int) (string, error) {
	raw := make([]byte, bytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func BrowserBindingHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Store) CreateOIDCState(ctx context.Context, providerID uuid.UUID, state OIDCAuthState) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO oidc_auth_states(state, provider_id, nonce, code_verifier, redirect_uri, browser_binding_hash, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
	`, state.State, providerID, state.Nonce, state.CodeVerifier, state.RedirectURI, state.BrowserBindingHash, state.ExpiresAt)
	return err
}

func (s *Store) ConsumeOIDCState(ctx context.Context, providerID uuid.UUID, state, browserBindingHash string) (OIDCAuthState, error) {
	var result OIDCAuthState
	err := s.pool.QueryRow(ctx, `
		DELETE FROM oidc_auth_states WHERE state = $1 AND provider_id = $2 AND browser_binding_hash = $3
		RETURNING state, nonce, code_verifier, redirect_uri, browser_binding_hash, expires_at
	`, state, providerID, browserBindingHash).Scan(&result.State, &result.Nonce, &result.CodeVerifier, &result.RedirectURI, &result.BrowserBindingHash, &result.ExpiresAt)
	if err != nil {
		return result, err
	}
	if result.ExpiresAt.Before(time.Now()) {
		return result, errors.New("OIDC state expired")
	}
	return result, nil
}

func ExchangeOIDCCode(ctx context.Context, discovery OIDCDiscovery, provider OIDCProvider, clientSecret, code, verifier, redirectURI string) (string, string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {provider.ClientID},
		"client_secret": {clientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, discovery.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var payload struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", errors.New("OIDC token exchange failed")
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&payload); err != nil {
		return "", "", err
	}
	if payload.IDToken == "" {
		return "", "", errors.New("OIDC token response omitted id_token")
	}
	return payload.IDToken, payload.AccessToken, nil
}

func VerifyOIDCIDToken(ctx context.Context, discovery OIDCDiscovery, provider OIDCProvider, rawToken, expectedNonce string) (OIDCTokenClaims, error) {
	var result OIDCTokenClaims
	jwks, err := fetchJWKS(ctx, discovery.JWKSURI)
	if err != nil {
		return result, err
	}
	claims := jwt.MapClaims{}
	methods := []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512"}
	token, err := jwt.ParseWithClaims(rawToken, claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		key, ok := jwks[kid]
		if !ok {
			return nil, errors.New("OIDC signing key not found")
		}
		switch token.Method.Alg() {
		case "RS256", "RS384", "RS512":
			if _, ok := key.(*rsa.PublicKey); !ok {
				return nil, errors.New("OIDC signing key type mismatch")
			}
		case "ES256", "ES384", "ES512":
			if _, ok := key.(*ecdsa.PublicKey); !ok {
				return nil, errors.New("OIDC signing key type mismatch")
			}
		}
		return key, nil
	}, jwt.WithValidMethods(methods), jwt.WithIssuer(discovery.Issuer), jwt.WithAudience(provider.ClientID),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(30*time.Second))
	if err != nil || !token.Valid {
		return result, errors.New("OIDC ID token validation failed")
	}
	audience, audienceErr := claims.GetAudience()
	if audienceErr != nil {
		return result, errors.New("OIDC audience is invalid")
	}
	authorizedParty, _ := claims["azp"].(string)
	if (authorizedParty != "" && authorizedParty != provider.ClientID) || (len(audience) > 1 && authorizedParty == "") {
		return result, errors.New("OIDC authorized party mismatch")
	}
	nonce, _ := claims["nonce"].(string)
	if nonce == "" || subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
		return result, errors.New("OIDC nonce mismatch")
	}
	result.Subject, _ = claims["sub"].(string)
	result.Email, _ = claims["email"].(string)
	result.Email = strings.ToLower(strings.TrimSpace(result.Email))
	result.Claims = claims
	if result.Subject == "" {
		return result, errors.New("OIDC subject is missing")
	}
	return result, nil
}

func FetchOIDCUserinfo(ctx context.Context, discovery OIDCDiscovery, accessToken string) (map[string]any, error) {
	result := map[string]any{}
	if discovery.UserinfoEndpoint == "" || accessToken == "" {
		return result, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discovery.UserinfoEndpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return nil, err
	}
	return result, nil
}

func MapOIDCRole(claims map[string]any, claimName string, mapping map[string]string, fallback string) string {
	if !ValidOIDCRole(fallback) {
		fallback = "viewer"
	}
	values := []string{}
	switch raw := claims[claimName].(type) {
	case string:
		values = append(values, raw)
	case []string:
		values = append(values, raw...)
	case []any:
		for _, value := range raw {
			if text, ok := value.(string); ok {
				values = append(values, text)
			}
		}
	}
	rank := map[string]int{"pending": 0, "viewer": 1, "developer": 2, "project_admin": 3, "org_admin": 4}
	selected := fallback
	for _, value := range values {
		role, ok := mapping[value]
		if ok && ValidOIDCRole(role) && rank[role] > rank[selected] {
			selected = role
		}
	}
	return selected
}

func ValidOIDCRole(role string) bool {
	switch role {
	case "pending", "viewer", "developer", "project_admin", "org_admin":
		return true
	default:
		return false
	}
}

func ValidateOIDCRoleMapping(mapping map[string]string) error {
	for source, target := range mapping {
		if strings.TrimSpace(source) == "" || !ValidOIDCRole(target) {
			return fmt.Errorf("invalid OIDC role mapping")
		}
	}
	return nil
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func fetchJWKS(ctx context.Context, endpoint string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := oidcHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("OIDC JWKS request failed")
	}
	var document struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&document); err != nil {
		return nil, err
	}
	result := map[string]any{}
	for _, item := range document.Keys {
		if item.Kid == "" {
			continue
		}
		switch item.Kty {
		case "RSA":
			n, err := base64.RawURLEncoding.DecodeString(item.N)
			if err != nil {
				continue
			}
			e, err := base64.RawURLEncoding.DecodeString(item.E)
			if err != nil {
				continue
			}
			result[item.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		case "EC":
			x, errX := base64.RawURLEncoding.DecodeString(item.X)
			y, errY := base64.RawURLEncoding.DecodeString(item.Y)
			curves := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}
			curve := curves[item.Crv]
			if errX == nil && errY == nil && curve != nil {
				result[item.Kid] = &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
			}
		}
	}
	return result, nil
}

func IsOIDCNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
