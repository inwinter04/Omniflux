package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestMapOIDCRoleRejectsPrivilegedTargets(t *testing.T) {
	mapping := map[string]string{"root": "platform_admin", "owner": "org_owner", "dev": "developer"}
	claims := map[string]any{"groups": []any{"root", "owner", "dev"}}
	if role := MapOIDCRole(claims, "groups", mapping, "viewer"); role != "developer" {
		t.Fatalf("role = %s, want developer", role)
	}
	if role := MapOIDCRole(map[string]any{}, "groups", map[string]string{}, "platform_admin"); role != "viewer" {
		t.Fatalf("privileged fallback was accepted: %s", role)
	}
}

func TestVerifyOIDCIDTokenRS256AndNonce(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuer := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/jwks" {
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
				"kid": "test-key", "kty": "RSA",
				"n": base64.RawURLEncoding.EncodeToString(privateKey.PublicKey.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.PublicKey.E)).Bytes()),
			}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/jwks",
		})
	}))
	defer server.Close()
	issuer = server.URL
	discovery, err := DiscoverOIDC(context.Background(), issuer+"/")
	if err != nil {
		t.Fatal(err)
	}
	provider := OIDCProvider{ClientID: "omniflux"}
	now := time.Now()
	claims := jwt.MapClaims{"iss": issuer, "aud": "omniflux", "sub": "subject-1", "email": "USER@example.com", "nonce": "expected",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nbf": now.Add(-time.Second).Unix()}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-key"
	raw, err := token.SignedString(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyOIDCIDToken(context.Background(), discovery, provider, raw, "expected")
	if err != nil || verified.Subject != "subject-1" || verified.Email != "user@example.com" {
		t.Fatalf("verified=%#v err=%v", verified, err)
	}
	if _, err := VerifyOIDCIDToken(context.Background(), discovery, provider, raw, "wrong"); err == nil {
		t.Fatal("nonce mismatch was accepted")
	}
	sign := func(claims jwt.MapClaims) string {
		t.Helper()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "test-key"
		raw, err := token.SignedString(privateKey)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	base := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": issuer, "sub": "subject-1", "nonce": "expected",
			"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nbf": now.Add(-time.Second).Unix()}
	}
	wrongAZP := base()
	wrongAZP["aud"] = []string{"omniflux", "another-client"}
	wrongAZP["azp"] = "another-client"
	if _, err := VerifyOIDCIDToken(context.Background(), discovery, provider, sign(wrongAZP), "expected"); err == nil {
		t.Fatal("multiple audiences with the wrong azp were accepted")
	}
	missingAZP := base()
	missingAZP["aud"] = []string{"omniflux", "another-client"}
	if _, err := VerifyOIDCIDToken(context.Background(), discovery, provider, sign(missingAZP), "expected"); err == nil {
		t.Fatal("multiple audiences without azp were accepted")
	}
	correctAZP := base()
	correctAZP["aud"] = []string{"omniflux", "another-client"}
	correctAZP["azp"] = "omniflux"
	if _, err := VerifyOIDCIDToken(context.Background(), discovery, provider, sign(correctAZP), "expected"); err != nil {
		t.Fatalf("multiple audiences with the correct azp were rejected: %v", err)
	}
}

func TestPKCEChallengeUsesS256(t *testing.T) {
	if got := PKCEChallenge("verifier"); len(got) != 43 || got != PKCEChallenge("verifier") {
		t.Fatalf("unexpected challenge %q", got)
	}
}
