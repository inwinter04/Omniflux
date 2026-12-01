package httpx

import (
	"compress/flate"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"

	"github.com/inwinter04/omniflux/internal/auth"
	dsig "github.com/russellhaering/goxmldsig"
)

type scimResource struct {
	Schemas      []string       `json:"schemas"`
	ID           string         `json:"id"`
	UserName     string         `json:"userName"`
	Active       bool           `json:"active"`
	ExternalID   string         `json:"externalId"`
	DisplayName  string         `json:"displayName"`
	Detail       string         `json:"detail"`
	ScimType     string         `json:"scimType"`
	Status       string         `json:"status"`
	TotalResults int            `json:"totalResults"`
	StartIndex   int            `json:"startIndex"`
	ItemsPerPage int            `json:"itemsPerPage"`
	Resources    []scimResource `json:"Resources"`
	Name         struct {
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
}

func doSCIM(t *testing.T, method, path, token string, payload any) (int, scimResource, http.Header) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal SCIM payload: %v", err)
		}
		body = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, itEnv.base()+path, body)
	if err != nil {
		t.Fatalf("build SCIM request: %v", err)
	}
	req.Header.Set("Content-Type", scimContentType)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SCIM %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read SCIM response: %v", err)
	}
	var result scimResource
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatalf("decode SCIM response %d %s: %v", resp.StatusCode, string(raw), err)
		}
	}
	return resp.StatusCode, result, resp.Header
}

func TestIntegrationSCIMUserLifecycle(t *testing.T) {
	setupIntegration(t)
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	settingsCode, settingsBody := doJSON(t, admin, http.MethodGet, "/api/v1/system/settings", nil)
	assertAssetStatus(t, settingsCode, settingsBody, http.StatusOK)
	settingsBefore := assetDataMap(t, settingsBody)
	if settingsBefore["scim_token_configured"] != false || !strings.HasSuffix(fmt.Sprint(settingsBefore["scim_base_url"]), "/api/v1/scim/v2") {
		t.Fatalf("initial SCIM settings = %#v", settingsBefore)
	}
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/scim/tokens", nil)
	assertAssetStatus(t, code, body, http.StatusOK)
	tokenData := assetDataMap(t, body)
	token, _ := tokenData["token"].(string)
	if token == "" || tokenData["base_url"] == "" {
		t.Fatalf("SCIM token response = %#v", tokenData)
	}
	if tokenData["token"] != nil && fmt.Sprint(tokenData["token"]) == "" {
		t.Fatal("empty token")
	}
	settingsCode, settingsBody = doJSON(t, admin, http.MethodGet, "/api/v1/system/settings", nil)
	assertAssetStatus(t, settingsCode, settingsBody, http.StatusOK)
	settingsGenerated := assetDataMap(t, settingsBody)
	if settingsGenerated["scim_token_configured"] != true {
		t.Fatalf("generated SCIM settings = %#v", settingsGenerated)
	}

	unauthorizedCode, unauthorizedBody, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users", "", nil)
	if unauthorizedCode != http.StatusUnauthorized || unauthorizedBody.Status != "401" {
		t.Fatalf("SCIM unauthenticated status=%d body=%#v", unauthorizedCode, unauthorizedBody)
	}
	invalidCode, invalidBody, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users", "wrong-token", nil)
	if invalidCode != http.StatusUnauthorized || invalidBody.Status != "401" {
		t.Fatalf("SCIM invalid token status=%d body=%#v", invalidCode, invalidBody)
	}

	email := "scim-created@example.com"
	createdCode, created, headers := doSCIM(t, http.MethodPost, "/api/v1/scim/v2/Users", token, map[string]any{
		"schemas":  []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName": email, "externalId": "idp-1", "displayName": "SCIM User",
		"name": map[string]string{"givenName": "Given", "familyName": "Family"},
	})
	if createdCode != http.StatusCreated || !created.Active || created.ExternalID != "idp-1" ||
		created.Name.GivenName != "Given" || created.Name.FamilyName != "Family" || headers.Get("Content-Type") != scimContentType {
		t.Fatalf("SCIM create status=%d body=%#v headers=%#v", createdCode, created, headers)
	}
	var userID, displayName, givenName, familyName, externalID string
	var managed bool
	if err := itEnv.pool.QueryRow(t.Context(), `
		SELECT id, display_name, given_name, family_name, scim_external_id, scim_managed
		FROM users WHERE lower(email)=$1
	`, email).Scan(&userID, &displayName, &givenName, &familyName, &externalID, &managed); err != nil {
		t.Fatalf("query SCIM user: %v", err)
	}
	if userID != created.ID || displayName != "SCIM User" || givenName != "Given" || familyName != "Family" || externalID != "idp-1" || !managed {
		t.Fatalf("SCIM user row id=%s display=%q given=%q family=%q external=%q managed=%v", userID, displayName, givenName, familyName, externalID, managed)
	}

	duplicateCode, duplicate, _ := doSCIM(t, http.MethodPost, "/api/v1/scim/v2/Users", token, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"}, "userName": email,
	})
	if duplicateCode != http.StatusConflict || duplicate.ScimType != "uniqueness" || duplicate.Status != "409" {
		t.Fatalf("SCIM duplicate status=%d body=%#v", duplicateCode, duplicate)
	}

	listCode, list, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users?filter="+url.QueryEscape(`userName eq "`+email+`"`), token, nil)
	if listCode != http.StatusOK || list.TotalResults != 1 || len(list.Resources) != 1 || list.Resources[0].ID != created.ID {
		t.Fatalf("SCIM userName filter status=%d body=%#v", listCode, list)
	}
	externalCode, externalList, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users?filter="+url.QueryEscape(`externalId eq "idp-1"`), token, nil)
	if externalCode != http.StatusOK || externalList.TotalResults != 1 || externalList.Resources[0].ID != created.ID {
		t.Fatalf("SCIM externalId filter status=%d body=%#v", externalCode, externalList)
	}

	patchCode, patched, _ := doSCIM(t, http.MethodPatch, "/api/v1/scim/v2/Users/"+created.ID, token, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": false}},
	})
	if patchCode != http.StatusOK || patched.Active {
		t.Fatalf("SCIM boolean disable status=%d body=%#v", patchCode, patched)
	}
	var status string
	if err := itEnv.pool.QueryRow(t.Context(), `SELECT status FROM users WHERE id=$1`, created.ID).Scan(&status); err != nil || status != "disabled" {
		t.Fatalf("SCIM boolean disabled status=%q err=%v", status, err)
	}
	reactivateCode, reactivated, _ := doSCIM(t, http.MethodPatch, "/api/v1/scim/v2/Users/"+created.ID, token, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": true}},
	})
	if reactivateCode != http.StatusOK || !reactivated.Active {
		t.Fatalf("SCIM boolean reactivate status=%d body=%#v", reactivateCode, reactivated)
	}

	// 保留 RFC 7644 之前的字符串表达,兼容既有目录实现。
	compatibilityCode, compatibilityPatched, _ := doSCIM(t, http.MethodPatch, "/api/v1/scim/v2/Users/"+created.ID, token, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": "false"}},
	})
	if compatibilityCode != http.StatusOK || compatibilityPatched.Active {
		t.Fatalf("SCIM compatibility disable status=%d body=%#v", compatibilityCode, compatibilityPatched)
	}
	if err := itEnv.pool.QueryRow(t.Context(), `SELECT status FROM users WHERE id=$1`, created.ID).Scan(&status); err != nil || status != "disabled" {
		t.Fatalf("SCIM compatibility disabled status=%q err=%v", status, err)
	}
	finalReactivateCode, finalReactivated, _ := doSCIM(t, http.MethodPatch, "/api/v1/scim/v2/Users/"+created.ID, token, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": true}},
	})
	if finalReactivateCode != http.StatusOK || !finalReactivated.Active {
		t.Fatalf("SCIM final reactivate status=%d body=%#v", finalReactivateCode, finalReactivated)
	}

	deleteCode, _, _ := doSCIM(t, http.MethodDelete, "/api/v1/scim/v2/Users/"+created.ID, token, nil)
	if deleteCode != http.StatusNoContent {
		t.Fatalf("SCIM delete status=%d", deleteCode)
	}
	if err := itEnv.pool.QueryRow(t.Context(), `SELECT status FROM users WHERE id=$1`, created.ID).Scan(&status); err != nil || status != "disabled" {
		t.Fatalf("SCIM deleted user status=%q err=%v", status, err)
	}

	var createdAuditCount, updatedAuditCount, deactivatedAuditCount int
	if err := itEnv.pool.QueryRow(t.Context(), `
		SELECT count(*) FILTER (WHERE action='scim.user_created'),
			count(*) FILTER (WHERE action='scim.user_updated'),
			count(*) FILTER (WHERE action='scim.user_deactivated')
		FROM audit_events WHERE actor_type='system' AND resource_id=$1
	`, created.ID).Scan(&createdAuditCount, &updatedAuditCount, &deactivatedAuditCount); err != nil ||
		createdAuditCount != 1 || updatedAuditCount != 2 || deactivatedAuditCount != 3 {
		t.Fatalf("SCIM user audits created=%d updated=%d deactivated=%d err=%v",
			createdAuditCount, updatedAuditCount, deactivatedAuditCount, err)
	}
	var tokenAuditCount int
	if err := itEnv.pool.QueryRow(t.Context(), `
		SELECT count(*) FROM audit_events
		WHERE actor_type='system' AND action='scim.token_generated'
	`).Scan(&tokenAuditCount); err != nil || tokenAuditCount < 1 {
		t.Fatalf("SCIM token audit count=%d err=%v", tokenAuditCount, err)
	}

	usersCode, usersBody := doJSON(t, admin, http.MethodGet, "/api/v1/users", nil)
	assertAssetStatus(t, usersCode, usersBody, http.StatusOK)
	users, ok := usersBody["data"].([]any)
	if !ok {
		t.Fatalf("user list data type=%T", usersBody["data"])
	}
	var foundUser map[string]any
	for _, item := range users {
		if user, isMap := item.(map[string]any); isMap && user["email"] == email {
			foundUser = user
			break
		}
	}
	if foundUser == nil || foundUser["display_name"] != "SCIM User" || foundUser["given_name"] != "Given" ||
		foundUser["family_name"] != "Family" || foundUser["scim_managed"] != true {
		t.Fatalf("user list SCIM fields missing: %#v", foundUser)
	}

	rotationCode, rotationBody := doJSON(t, admin, http.MethodPost, "/api/v1/scim/tokens", nil)
	assertAssetStatus(t, rotationCode, rotationBody, http.StatusOK)
	newToken, _ := assetDataMap(t, rotationBody)["token"].(string)
	oldCode, oldBody, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users", token, nil)
	if oldCode != http.StatusUnauthorized || oldBody.Status != "401" {
		t.Fatalf("old SCIM token status=%d body=%#v", oldCode, oldBody)
	}
	newCode, newList, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users", newToken, nil)
	if newCode != http.StatusOK || newList.TotalResults < 1 {
		t.Fatalf("new SCIM token status=%d body=%#v", newCode, newList)
	}
	revokeCode, revokeBody := doJSON(t, admin, http.MethodDelete, "/api/v1/scim/tokens", nil)
	assertAssetStatus(t, revokeCode, revokeBody, http.StatusOK)
	finalCode, finalBody, _ := doSCIM(t, http.MethodGet, "/api/v1/scim/v2/Users", newToken, nil)
	if finalCode != http.StatusUnauthorized || finalBody.Status != "401" {
		t.Fatalf("revoked SCIM token status=%d body=%#v", finalCode, finalBody)
	}
	settingsCode, settingsBody = doJSON(t, admin, http.MethodGet, "/api/v1/system/settings", nil)
	assertAssetStatus(t, settingsCode, settingsBody, http.StatusOK)
	settingsRevoked := assetDataMap(t, settingsBody)
	if settingsRevoked["scim_token_configured"] != false {
		t.Fatalf("revoked SCIM settings = %#v", settingsRevoked)
	}
	if err := itEnv.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE actor_type='system' AND action='scim.token_generated'`).Scan(&tokenAuditCount); err != nil || tokenAuditCount < 2 {
		t.Fatalf("SCIM token rotation audit count=%d err=%v", tokenAuditCount, err)
	}
}

func TestIntegrationSAMLEnterpriseLogin(t *testing.T) {
	env := setupIntegration(t)
	idpCert, idpKey, certErr := auth.GenerateSAMLSPCredentials("urn:idp:test")
	if certErr != nil {
		t.Fatal(certErr)
	}
	admin := sessionClient(t, "it-admin@test.local", "it-admin-password-123456")
	code, body := doJSON(t, admin, http.MethodPost, "/api/v1/system/saml-providers", map[string]any{
		"name": "Test SAML", "idp_entity_id": "urn:idp:test", "idp_sso_url": "https://idp.example.com/sso",
		"idp_certificate": idpCert, "enabled": true, "auto_provision": true, "default_role": "developer",
		"role_attribute": "department", "role_mapping": map[string]string{"engineering": "developer"},
	})
	assertAssetStatus(t, code, body, http.StatusOK)
	providerID := assetDataMap(t, body)["id"].(string)

	publicCode, publicBody := doJSON(t, admin, http.MethodGet, "/api/v1/auth/saml-providers", nil)
	assertAssetStatus(t, publicCode, publicBody, http.StatusOK)

	client := newSAMLTestClient(t)
	state, location := startSAMLForTest(t, client, providerID)
	if !strings.Contains(location, "SigAlg=") || !strings.Contains(location, "Signature=") || !strings.Contains(location, "RelayState="+url.QueryEscape(state)) {
		t.Fatalf("SAML redirect signature parameters missing: %s", location)
	}
	var requestID, spEntityID string
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, state).Scan(&requestID); err != nil {
		t.Fatalf("query SAML state: %v", err)
	}
	var spCertificate string
	if err := env.pool.QueryRow(t.Context(), `SELECT sp_entity_id, sp_certificate FROM saml_providers WHERE id=$1`, providerID).Scan(&spEntityID, &spCertificate); err != nil {
		t.Fatalf("query SP provider: %v", err)
	}
	validateSAMLRedirectForTest(t, location, requestID, spCertificate)
	acsURL := itEnv.base() + "/api/v1/auth/saml/" + providerID + "/callback"
	metadataResp, err := client.Get(itEnv.base() + "/api/v1/auth/saml/" + providerID + "/metadata")
	if err != nil {
		t.Fatal(err)
	}
	metadataRaw, err := io.ReadAll(metadataResp.Body)
	metadataResp.Body.Close()
	if err != nil || metadataResp.StatusCode != http.StatusOK {
		t.Fatalf("SP metadata status=%d err=%v", metadataResp.StatusCode, err)
	}
	metadataDocument := etree.NewDocument()
	if err := metadataDocument.ReadFromBytes(metadataRaw); err != nil {
		t.Fatalf("parse SP metadata: %v", err)
	}
	if metadataDocument.Root().Tag != "EntityDescriptor" || metadataDocument.Root().SelectAttrValue("entityID", "") != spEntityID {
		t.Fatalf("SP metadata invalid: %s", string(metadataRaw))
	}

	valid := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, spEntityID, "sam@example.com", "sam-name-id", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), map[string]string{"department": "engineering"})
	callback := postSAMLResponseForTest(t, client, providerID, state, valid)
	if callback.StatusCode != http.StatusFound || callback.Header.Get("Location") != "/admin/" || findOIDCSessionCookie(callback.Cookies()) == nil {
		t.Fatalf("SAML valid callback status=%d location=%s cookies=%#v", callback.StatusCode, callback.Header.Get("Location"), callback.Cookies())
	}

	// 同一邮箱使用新 NameID 再次登录,应绑定同一个账号。
	boundClient := newSAMLTestClient(t)
	boundState, _ := startSAMLForTest(t, boundClient, providerID)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, boundState).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	bound := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, spEntityID, "sam@example.com", "sam-name-id-2", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), map[string]string{"department": "engineering"})
	boundCallback := postSAMLResponseForTest(t, boundClient, providerID, boundState, bound)
	if boundCallback.StatusCode != http.StatusFound || boundCallback.Header.Get("Location") != "/admin/" {
		t.Fatalf("SAML binding callback status=%d location=%s", boundCallback.StatusCode, boundCallback.Header.Get("Location"))
	}
	var bindingCount, userIDCount int
	if err := env.pool.QueryRow(t.Context(), `
		SELECT count(*), count(DISTINCT user_id) FROM saml_identities WHERE provider_id=$1
	`, providerID).Scan(&bindingCount, &userIDCount); err != nil || bindingCount != 2 || userIDCount != 1 {
		t.Fatalf("SAML bindings count=%d users=%d err=%v", bindingCount, userIDCount, err)
	}

	// 真实 IdP 的 Response 根几乎都使用带前缀声明,这里回归同一语义命名空间。
	prefixedClient := newSAMLTestClient(t)
	prefixedState, _ := startSAMLForTest(t, prefixedClient, providerID)
	var prefixedRequestID string
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, prefixedState).Scan(&prefixedRequestID); err != nil {
		t.Fatal(err)
	}
	prefixed := buildPrefixedSignedSAMLResponseForTest(t, idpKey, idpCert, prefixedRequestID, acsURL, spEntityID, "prefixed@example.com", "prefixed-name-id", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), map[string]string{"department": "engineering"})
	prefixedCallback := postSAMLResponseForTest(t, prefixedClient, providerID, prefixedState, prefixed)
	if prefixedCallback.StatusCode != http.StatusFound || prefixedCallback.Header.Get("Location") != "/admin/" || findOIDCSessionCookie(prefixedCallback.Cookies()) == nil {
		t.Fatalf("prefixed SAML callback status=%d location=%s cookies=%#v", prefixedCallback.StatusCode, prefixedCallback.Header.Get("Location"), prefixedCallback.Cookies())
	}
	var prefixedUserID, prefixedRole string
	if err := env.pool.QueryRow(t.Context(), `SELECT id, role FROM users WHERE email=$1`, "prefixed@example.com").Scan(&prefixedUserID, &prefixedRole); err != nil || prefixedRole != "developer" {
		t.Fatalf("prefixed SAML provisioned user id=%s role=%s err=%v", prefixedUserID, prefixedRole, err)
	}

	// 签名修改后必须拒绝。
	tamperClient := newSAMLTestClient(t)
	tamperState, _ := startSAMLForTest(t, tamperClient, providerID)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, tamperState).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	tamperedResponse := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, spEntityID, "tampered@example.com", "tampered-id", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), map[string]string{"department": "engineering"})
	tamperedResponse = strings.Replace(tamperedResponse, "tampered@example.com", "changed@example.com", 1)
	tamperCallback := postSAMLResponseForTest(t, tamperClient, providerID, tamperState, tamperedResponse)
	if !strings.Contains(tamperCallback.Header.Get("Location"), "saml_validation_failed") {
		t.Fatalf("tampered SAML response accepted: %#v", tamperCallback.Header)
	}

	replayClient := newSAMLTestClient(t)
	replayState, _ := startSAMLForTest(t, replayClient, providerID)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, replayState).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	replay := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, spEntityID, "replay@example.com", "replay-id", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), nil)
	first := postSAMLResponseForTest(t, replayClient, providerID, replayState, replay)
	second := postSAMLResponseForTest(t, replayClient, providerID, replayState, replay)
	if first.Header.Get("Location") != "/admin/" || !strings.Contains(second.Header.Get("Location"), "invalid_or_expired_state") {
		t.Fatalf("SAML replay first=%s second=%s", first.Header.Get("Location"), second.Header.Get("Location"))
	}

	expiredClient := newSAMLTestClient(t)
	expiredState, _ := startSAMLForTest(t, expiredClient, providerID)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, expiredState).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	expired := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, spEntityID, "expired@example.com", "expired-id", time.Now().Add(-20*time.Minute), time.Now().Add(-10*time.Minute), nil)
	expiredCallback := postSAMLResponseForTest(t, expiredClient, providerID, expiredState, expired)
	if !strings.Contains(expiredCallback.Header.Get("Location"), "saml_validation_failed") {
		t.Fatalf("expired SAML response accepted: %#v", expiredCallback.Header)
	}

	audienceClient := newSAMLTestClient(t)
	audienceState, _ := startSAMLForTest(t, audienceClient, providerID)
	if err := env.pool.QueryRow(t.Context(), `SELECT request_id FROM saml_auth_states WHERE state=$1`, audienceState).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	wrongAudience := buildSignedSAMLResponseForTest(t, idpKey, idpCert, requestID, acsURL, "urn:wrong:audience", "audience@example.com", "audience-id", time.Now().Add(-time.Minute), time.Now().Add(10*time.Minute), nil)
	audienceCallback := postSAMLResponseForTest(t, audienceClient, providerID, audienceState, wrongAudience)
	if !strings.Contains(audienceCallback.Header.Get("Location"), "saml_validation_failed") {
		t.Fatalf("wrong audience accepted: %#v", audienceCallback.Header)
	}

	disabledCode, disabledBody := doJSON(t, admin, http.MethodPost, "/api/v1/system/saml-providers", map[string]any{
		"name": "Disabled SAML", "idp_entity_id": "urn:idp:disabled", "idp_sso_url": "https://idp.example.com/disabled",
		"idp_certificate": idpCert, "enabled": false,
	})
	assertAssetStatus(t, disabledCode, disabledBody, http.StatusOK)
	disabledID := assetDataMap(t, disabledBody)["id"].(string)
	disabledClient := newSAMLTestClient(t)
	disabledResp, err := disabledClient.Get(itEnv.base() + "/api/v1/auth/saml/" + disabledID + "/login")
	if err != nil {
		t.Fatal(err)
	}
	disabledResp.Body.Close()
	if disabledResp.StatusCode != http.StatusFound || !strings.Contains(disabledResp.Header.Get("Location"), "provider_unavailable") {
		t.Fatalf("disabled SAML login status=%d location=%s", disabledResp.StatusCode, disabledResp.Header.Get("Location"))
	}

	metadata := `<?xml version="1.0"?><EntityDescriptor entityID="urn:idp:uploaded"><IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"><KeyDescriptor use="signing"><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data><X509Certificate>` +
		certificateBase64ForTest(t, idpCert) + `</X509Certificate></X509Data></KeyInfo></KeyDescriptor><SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://uploaded.example.com/sso"/></IDPSSODescriptor></EntityDescriptor>`
	uploadedCode, uploadedBody := doJSON(t, admin, http.MethodPut, "/api/v1/system/saml-providers/"+providerID+"/metadata", map[string]any{"idp_metadata_xml": metadata})
	assertAssetStatus(t, uploadedCode, uploadedBody, http.StatusOK)
	var uploadedEntity, uploadedURL string
	if err := env.pool.QueryRow(t.Context(), `
		SELECT idp_entity_id, idp_sso_url FROM saml_providers WHERE id=$1
	`, providerID).Scan(&uploadedEntity, &uploadedURL); err != nil || uploadedEntity != "urn:idp:uploaded" || uploadedURL != "https://uploaded.example.com/sso" {
		t.Fatalf("uploaded metadata entity=%q url=%q err=%v", uploadedEntity, uploadedURL, err)
	}
}

func newSAMLTestClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func startSAMLForTest(t *testing.T, client *http.Client, providerID string) (string, string) {
	t.Helper()
	resp, err := client.Get(itEnv.base() + "/api/v1/auth/saml/" + providerID + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("SAML login status=%d", resp.StatusCode)
	}
	location := resp.Header.Get("Location")
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse SAML redirect: %v", err)
	}
	state := parsed.Query().Get("RelayState")
	if state == "" {
		t.Fatalf("SAML RelayState missing: %s", location)
	}
	return state, location
}

// validateSAMLRedirectForTest 按 IdP 的标准查询串解析方式验证 Redirect 绑定。
func validateSAMLRedirectForTest(t *testing.T, location, requestID, certificatePEM string) {
	t.Helper()
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse SAML redirect URL: %v", err)
	}
	if strings.ContainsAny(parsed.RawQuery, "+/") {
		t.Fatalf("unescaped base64 character in SAML redirect query: %s", parsed.RawQuery)
	}
	query := parsed.Query()
	samlRequest := query.Get("SAMLRequest")
	relayState := query.Get("RelayState")
	sigAlg := query.Get("SigAlg")
	signature := query.Get("Signature")
	if samlRequest == "" || relayState != requestID || sigAlg != "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256" || signature == "" {
		t.Fatalf("SAML redirect parameters invalid: samlRequest=%d relayState=%q sigAlg=%q signature=%d", len(samlRequest), relayState, sigAlg, len(signature))
	}
	compressed, decodeErr := base64.StdEncoding.DecodeString(samlRequest)
	if decodeErr != nil {
		t.Fatalf("decode SAMLRequest: %v", decodeErr)
	}
	reader := flate.NewReader(strings.NewReader(string(compressed)))
	requestXML, inflateErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if inflateErr != nil || closeErr != nil || len(requestXML) == 0 {
		t.Fatalf("inflate SAMLRequest: inflate=%v close=%v bytes=%d", inflateErr, closeErr, len(requestXML))
	}
	requestDocument := etree.NewDocument()
	if err := requestDocument.ReadFromBytes(requestXML); err != nil {
		t.Fatalf("parse inflated SAMLRequest: %v", err)
	}
	if gotID := requestDocument.Root().SelectAttrValue("ID", ""); gotID != requestID {
		t.Fatalf("SAMLRequest ID=%q, want %q", gotID, requestID)
	}
	rawSignature, decodeErr := base64.StdEncoding.DecodeString(signature)
	if decodeErr != nil {
		t.Fatalf("decode SAML Signature: %v", decodeErr)
	}
	block, _ := pem.Decode([]byte(certificatePEM))
	if block == nil {
		t.Fatal("invalid SP certificate PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, ok := certificate.PublicKey.(*rsa.PublicKey)
	if !ok {
		t.Fatalf("SP certificate public key type=%T", certificate.PublicKey)
	}
	digest := sha256.Sum256([]byte("SAMLRequest=" + samlRequest + "&RelayState=" + relayState + "&SigAlg=" + sigAlg))
	if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], rawSignature); err != nil {
		t.Fatalf("verify SAML redirect signature: %v", err)
	}
}

func postSAMLResponseForTest(t *testing.T, client *http.Client, providerID, state, response string) *http.Response {
	t.Helper()
	form := url.Values{"RelayState": {state}, "SAMLResponse": {base64.StdEncoding.EncodeToString([]byte(response))}}
	resp, err := client.PostForm(itEnv.base()+"/api/v1/auth/saml/"+providerID+"/callback", form)
	if err != nil {
		t.Fatalf("SAML callback: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func certificateBase64ForTest(t *testing.T, certPEM string) string {
	t.Helper()
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		t.Fatal("invalid test certificate PEM")
	}
	return base64.StdEncoding.EncodeToString(block.Bytes)
}

// buildPrefixedSignedSAMLResponseForTest 构造真实 IdP 常见的带前缀 Response 与 Assertion。
func buildPrefixedSignedSAMLResponseForTest(t *testing.T, key *rsa.PrivateKey, certPEM, requestID, acsURL, audience, email, nameID string, notBefore, notOnOrAfter time.Time, attributes map[string]string) string {
	t.Helper()
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		t.Fatal("invalid certificate PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	assertion := etree.NewElement("saml:Assertion")
	assertion.CreateAttr("xmlns:saml", "urn:oasis:names:tc:SAML:2.0:assertion")
	assertion.CreateAttr("ID", "_prefixed-assertion-"+fmt.Sprint(time.Now().UnixNano()))
	assertion.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	assertion.CreateAttr("Version", "2.0")
	assertionIssuer := assertion.CreateElement("saml:Issuer")
	assertionIssuer.SetText("urn:idp:test")
	subject := assertion.CreateElement("saml:Subject")
	nameIDElement := subject.CreateElement("saml:NameID")
	nameIDElement.SetText(nameID)
	confirmation := subject.CreateElement("saml:SubjectConfirmation")
	confirmation.CreateAttr("Method", "urn:oasis:names:tc:SAML:2.0:cm:bearer")
	confirmationData := confirmation.CreateElement("saml:SubjectConfirmationData")
	confirmationData.CreateAttr("InResponseTo", requestID)
	confirmationData.CreateAttr("NotOnOrAfter", notOnOrAfter.UTC().Format(time.RFC3339))
	confirmationData.CreateAttr("Recipient", acsURL)
	conditions := assertion.CreateElement("saml:Conditions")
	conditions.CreateAttr("NotBefore", notBefore.UTC().Format(time.RFC3339))
	conditions.CreateAttr("NotOnOrAfter", notOnOrAfter.UTC().Format(time.RFC3339))
	restriction := conditions.CreateElement("saml:AudienceRestriction")
	audienceElement := restriction.CreateElement("saml:Audience")
	audienceElement.SetText(audience)
	attributeStatement := assertion.CreateElement("saml:AttributeStatement")
	for attributeName, attributeValue := range attributes {
		attribute := attributeStatement.CreateElement("saml:Attribute")
		attribute.CreateAttr("Name", attributeName)
		value := attribute.CreateElement("saml:AttributeValue")
		value.SetText(attributeValue)
	}
	emailAttribute := attributeStatement.CreateElement("saml:Attribute")
	emailAttribute.CreateAttr("Name", "email")
	emailValue := emailAttribute.CreateElement("saml:AttributeValue")
	emailValue.SetText(email)
	signingContext, err := dsig.NewSigningContext(key, [][]byte{certificate.Raw})
	if err != nil {
		t.Fatal(err)
	}
	signedAssertion, err := signingContext.SignEnveloped(assertion)
	if err != nil {
		t.Fatal(err)
	}
	response := etree.NewElement("saml2p:Response")
	response.CreateAttr("xmlns:saml2p", "urn:oasis:names:tc:SAML:2.0:protocol")
	response.CreateAttr("xmlns:saml", "urn:oasis:names:tc:SAML:2.0:assertion")
	response.CreateAttr("ID", "_prefixed-response-"+fmt.Sprint(time.Now().UnixNano()))
	response.CreateAttr("InResponseTo", requestID)
	response.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	response.CreateAttr("Destination", acsURL)
	responseIssuer := response.CreateElement("saml:Issuer")
	responseIssuer.SetText("urn:idp:test")
	status := response.CreateElement("saml2p:Status")
	statusCode := status.CreateElement("saml2p:StatusCode")
	statusCode.CreateAttr("Value", "urn:oasis:names:tc:SAML:2.0:status:Success")
	response.AddChild(signedAssertion)
	document := etree.NewDocument()
	document.SetRoot(response)
	raw, err := document.WriteToString()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func buildSignedSAMLResponseForTest(t *testing.T, key *rsa.PrivateKey, certPEM, requestID, acsURL, audience, email, nameID string, notBefore, notOnOrAfter time.Time, attributes map[string]string) string {
	t.Helper()
	return signedSAMLResponseForTest(t, key, certPEM, requestID, acsURL, audience, email, nameID, notBefore, notOnOrAfter, attributes)
}

func signedSAMLResponseForTest(t *testing.T, key *rsa.PrivateKey, certPEM, requestID, acsURL, audience, email, nameID string, notBefore, notOnOrAfter time.Time, attributes map[string]string) string {
	t.Helper()
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		t.Fatal("invalid certificate PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	assertion := etree.NewElement("Assertion")
	assertion.CreateAttr("xmlns", "urn:oasis:names:tc:SAML:2.0:assertion")
	assertion.CreateAttr("ID", "_assertion-"+nameID+"-"+fmt.Sprint(time.Now().UnixNano()))
	assertion.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	assertion.CreateAttr("Version", "2.0")
	issuer := assertion.CreateElement("Issuer")
	issuer.SetText("urn:idp:test")
	subject := assertion.CreateElement("Subject")
	name := subject.CreateElement("NameID")
	name.SetText(nameID)
	confirmation := subject.CreateElement("SubjectConfirmation")
	confirmation.CreateAttr("Method", "urn:oasis:names:tc:SAML:2.0:cm:bearer")
	confirmationData := confirmation.CreateElement("SubjectConfirmationData")
	confirmationData.CreateAttr("InResponseTo", requestID)
	confirmationData.CreateAttr("NotOnOrAfter", notOnOrAfter.UTC().Format(time.RFC3339))
	confirmationData.CreateAttr("Recipient", acsURL)
	conditions := assertion.CreateElement("Conditions")
	conditions.CreateAttr("NotBefore", notBefore.UTC().Format(time.RFC3339))
	conditions.CreateAttr("NotOnOrAfter", notOnOrAfter.UTC().Format(time.RFC3339))
	restriction := conditions.CreateElement("AudienceRestriction")
	audienceElement := restriction.CreateElement("Audience")
	audienceElement.SetText(audience)
	attributeStatement := assertion.CreateElement("AttributeStatement")
	for attributeName, attributeValue := range attributes {
		attribute := attributeStatement.CreateElement("Attribute")
		attribute.CreateAttr("Name", attributeName)
		value := attribute.CreateElement("AttributeValue")
		value.SetText(attributeValue)
	}
	emailAttribute := attributeStatement.CreateElement("Attribute")
	emailAttribute.CreateAttr("Name", "email")
	emailValue := emailAttribute.CreateElement("AttributeValue")
	emailValue.SetText(email)

	signingContext, err := dsig.NewSigningContext(key, [][]byte{certificate.Raw})
	if err != nil {
		t.Fatal(err)
	}
	signedAssertion, err := signingContext.SignEnveloped(assertion)
	if err != nil {
		t.Fatal(err)
	}
	response := etree.NewElement("Response")
	response.CreateAttr("xmlns", "urn:oasis:names:tc:SAML:2.0:protocol")
	response.CreateAttr("ID", "_response-"+fmt.Sprint(time.Now().UnixNano()))
	response.CreateAttr("InResponseTo", requestID)
	response.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	response.CreateAttr("Destination", acsURL)
	responseIssuer := response.CreateElement("Issuer")
	responseIssuer.CreateAttr("xmlns", "urn:oasis:names:tc:SAML:2.0:assertion")
	responseIssuer.SetText("urn:idp:test")
	status := response.CreateElement("Status")
	statusCode := status.CreateElement("StatusCode")
	statusCode.CreateAttr("Value", "urn:oasis:names:tc:SAML:2.0:status:Success")
	response.AddChild(signedAssertion)
	document := etree.NewDocument()
	document.SetRoot(response)
	raw, err := document.WriteToString()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
