package auth

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/google/uuid"
	dsig "github.com/russellhaering/goxmldsig"
)

// SAMLProvider 保存组织级 SP 配置;私钥密文不对外输出。
type SAMLProvider struct {
	ID                     uuid.UUID
	OrganizationID         uuid.UUID
	Name                   string
	IDPEntityID            string
	IDPSSOURL              string
	IDPCertificate         string
	IDPMetadataXML         *string
	DefaultRole            string
	RoleAttribute          string
	RoleMapping            map[string]string
	AutoProvision          bool
	Enabled                bool
	SPEntityID             string
	SPCertificate          string
	SPPrivateKeyCiphertext []byte
	ACSURL                 string
}

type SAMLAuthState struct {
	RequestID          string
	State              string
	BrowserBindingHash string
	ExpiresAt          time.Time
}

type SAMLAssertion struct {
	ID         string
	NameID     string
	Email      string
	ExpiresAt  time.Time
	Attributes map[string][]string
}

const (
	samlProtocolNamespace   = "urn:oasis:names:tc:SAML:2.0:protocol"
	samlAssertionNamespace  = "urn:oasis:names:tc:SAML:2.0:assertion"
	samlMetadataNamespace   = "urn:oasis:names:tc:SAML:2.0:metadata"
	samlStatusSuccess       = "urn:oasis:names:tc:SAML:2.0:status:Success"
	samlBindingRedirect     = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect"
	samlBindingPOST         = "urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST"
	samlConfirmationBearer  = "urn:oasis:names:tc:SAML:2.0:cm:bearer"
	samlSignatureAlgorithm  = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"
	samlAuthnRequestBaseURL = "urn:oasis:names:tc:SAML:2.0:protocol"
)

func (s *Store) SAMLProvider(ctx context.Context, id uuid.UUID, enabledOnly bool) (SAMLProvider, error) {
	var provider SAMLProvider
	var mapping []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, organization_id, name, idp_entity_id, idp_sso_url, idp_certificate, idp_metadata_xml,
		       default_role, role_attribute, role_mapping, auto_provision, enabled,
		       sp_entity_id, sp_certificate, sp_private_key_ciphertext
		FROM saml_providers WHERE id = $1 AND (NOT $2 OR enabled)
	`, id, enabledOnly).Scan(&provider.ID, &provider.OrganizationID, &provider.Name, &provider.IDPEntityID,
		&provider.IDPSSOURL, &provider.IDPCertificate, &provider.IDPMetadataXML, &provider.DefaultRole,
		&provider.RoleAttribute, &mapping, &provider.AutoProvision, &provider.Enabled,
		&provider.SPEntityID, &provider.SPCertificate, &provider.SPPrivateKeyCiphertext)
	if err == nil {
		err = json.Unmarshal(mapping, &provider.RoleMapping)
	}
	return provider, err
}

func (s *Store) CreateSAMLState(ctx context.Context, providerID uuid.UUID, state SAMLAuthState) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO saml_auth_states(request_id, state, provider_id, browser_binding_hash, expires_at)
		VALUES ($1,$2,$3,$4,$5)
	`, state.RequestID, state.State, providerID, state.BrowserBindingHash, state.ExpiresAt)
	return err
}

// ConsumeSAMLState 用一次 DELETE 保证 RelayState 只能成功消费一次。
func (s *Store) ConsumeSAMLState(ctx context.Context, providerID uuid.UUID, state, browserBindingHash string) (SAMLAuthState, error) {
	var result SAMLAuthState
	err := s.pool.QueryRow(ctx, `
		DELETE FROM saml_auth_states
		WHERE state = $1 AND provider_id = $2 AND browser_binding_hash = $3
		RETURNING request_id, state, browser_binding_hash, expires_at
	`, state, providerID, browserBindingHash).Scan(&result.RequestID, &result.State,
		&result.BrowserBindingHash, &result.ExpiresAt)
	if err != nil {
		return result, err
	}
	if result.ExpiresAt.Before(time.Now()) {
		return result, errors.New("SAML state expired")
	}
	return result, nil
}

// ConsumeSAMLAssertion 插入成功才返回 true,用于阻断同一 Assertion ID 重放。
func (s *Store) ConsumeSAMLAssertion(ctx context.Context, providerID uuid.UUID, assertionID string, expiresAt time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO saml_assertion_ids(provider_id, assertion_id, expires_at)
		VALUES ($1,$2,$3)
		ON CONFLICT (provider_id, assertion_id) DO NOTHING
	`, providerID, assertionID, expiresAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ParseSAMLMetadata 从 IdP 元数据解析实体 ID、SSO 地址和签名证书 PEM。
func ParseSAMLMetadata(raw []byte) (string, string, string, error) {
	document := etree.NewDocument()
	if err := document.ReadFromBytes(raw); err != nil {
		return "", "", "", fmt.Errorf("parse SAML metadata: %w", err)
	}
	entity := document.FindElement("//EntityDescriptor")
	if entity == nil {
		return "", "", "", errors.New("SAML metadata EntityDescriptor is missing")
	}
	entityID := strings.TrimSpace(entity.SelectAttrValue("entityID", ""))
	descriptor := entity.FindElement(".//IDPSSODescriptor")
	if descriptor == nil {
		return "", "", "", errors.New("SAML metadata IDPSSODescriptor is missing")
	}
	var ssoURL string
	for _, service := range descriptor.FindElements(".//SingleSignOnService") {
		binding := service.SelectAttrValue("Binding", "")
		location := strings.TrimSpace(service.SelectAttrValue("Location", ""))
		if location == "" {
			continue
		}
		if binding == samlBindingRedirect {
			ssoURL = location
			break
		}
		if binding == samlBindingPOST && ssoURL == "" {
			ssoURL = location
		}
	}
	if ssoURL == "" {
		return "", "", "", errors.New("SAML metadata SingleSignOnService is missing")
	}
	var certificatePEM string
	for _, keyDescriptor := range descriptor.FindElements(".//KeyDescriptor") {
		if keyDescriptor.SelectAttrValue("use", "signing") != "signing" {
			continue
		}
		certificate := keyDescriptor.FindElement(".//X509Certificate")
		if certificate == nil {
			continue
		}
		parsed, err := certificateFromXMLValue(certificate.Text())
		if err != nil {
			return "", "", "", err
		}
		certificatePEM = parsed
		break
	}
	if entityID == "" {
		return "", "", "", errors.New("SAML metadata entityID is missing")
	}
	if certificatePEM == "" {
		return "", "", "", errors.New("SAML metadata signing certificate is missing")
	}
	return entityID, ssoURL, certificatePEM, nil
}

// GenerateSAMLSPCredentials 生成自签名 SP 证书和 Redirect 绑定签名私钥。
func GenerateSAMLSPCredentials(spEntityID string) (certificatePEM string, key *rsa.PrivateKey, err error) {
	if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		return "", nil, err
	}
	if spEntityID == "" {
		spEntityID = "omniflux-saml-sp"
	}
	template := x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: spEntityID},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return "", nil, err
	}
	certificatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return certificatePEM, key, nil
}

// ValidateSAMLProviderCertificate 检查配置中保存的是可用 X.509 PEM。
func ValidateSAMLProviderCertificate(value string) error {
	_, err := certificateFromPEM(value)
	return err
}

// ParseSAMLPrivateKeyPEM 读取 vault 解密后的 SP 私钥。
func ParseSAMLPrivateKeyPEM(value []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(value)
	if block == nil || block.Type != "RSA PRIVATE KEY" || len(block.Bytes) == 0 {
		return nil, errors.New("SAML private key PEM is invalid")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// BuildSAMLRedirect 构造 HTTP Redirect 绑定并签名查询串;requestID 同时作为 RelayState。
func BuildSAMLRedirect(provider SAMLProvider, requestID string, key *rsa.PrivateKey) (string, error) {
	if provider.IDPSSOURL == "" || requestID == "" || key == nil {
		return "", errors.New("SAML redirect request is incomplete")
	}
	request := etree.NewElement("AuthnRequest")
	request.CreateAttr("xmlns", samlAuthnRequestBaseURL)
	request.CreateAttr("ID", requestID)
	request.CreateAttr("Version", "2.0")
	request.CreateAttr("IssueInstant", time.Now().UTC().Format(time.RFC3339))
	request.CreateAttr("Destination", provider.IDPSSOURL)
	request.CreateAttr("AssertionConsumerServiceURL", provider.ACSURL)
	request.CreateAttr("ProtocolBinding", samlBindingPOST)
	issuer := request.CreateElement("Issuer")
	issuer.CreateAttr("xmlns", samlAssertionNamespace)
	issuer.SetText(provider.SPEntityID)
	document := etree.NewDocument()
	document.SetRoot(request)
	requestXML, err := document.WriteToString()
	if err != nil {
		return "", err
	}
	var compressed bytes.Buffer
	writer, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(writer, requestXML); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	signingContext, err := dsig.NewSigningContext(key, [][]byte{})
	if err != nil {
		return "", err
	}
	// 参与签名的值是未做 URL 编码的原始值;HTTP URL 展示时再逐个参数编码。
	samlRequest := base64.StdEncoding.EncodeToString(compressed.Bytes())
	signature, err := signingContext.SignString("SAMLRequest=" + samlRequest +
		"&RelayState=" + requestID + "&SigAlg=" + samlSignatureAlgorithm)
	if err != nil {
		return "", err
	}
	return provider.IDPSSOURL + "?SAMLRequest=" + url.QueryEscape(samlRequest) +
		"&RelayState=" + url.QueryEscape(requestID) + "&SigAlg=" + url.QueryEscape(samlSignatureAlgorithm) +
		"&Signature=" + url.QueryEscape(base64.StdEncoding.EncodeToString(signature)), nil
}

// VerifySAMLResponse 验证签名、一次断言、Conditions、Audience 和 InResponseTo 后返回身份。
func VerifySAMLResponse(raw []byte, provider SAMLProvider, requestID string, now time.Time) (SAMLAssertion, error) {
	var result SAMLAssertion
	certificate, err := certificateFromPEM(provider.IDPCertificate)
	if err != nil {
		return result, err
	}
	document := etree.NewDocument()
	if err := document.ReadFromBytes(raw); err != nil {
		return result, fmt.Errorf("parse SAML response: %w", err)
	}
	response := document.Root()
	if response == nil || response.Tag != "Response" || !hasNamespaceURI(response, samlProtocolNamespace) {
		return result, errors.New("document is not a SAML Response")
	}
	statusCode := strings.TrimSpace(response.SelectAttrValue("StatusCode", ""))
	if statusCode == "" {
		statusElement := response.FindElement("./Status/StatusCode")
		if statusElement != nil {
			statusCode = strings.TrimSpace(statusElement.SelectAttrValue("Value", ""))
		}
	}
	if statusCode != samlStatusSuccess {
		return result, errors.New("SAML response status is not success")
	}
	if response.SelectAttrValue("Destination", "") != provider.ACSURL {
		return result, errors.New("SAML Destination mismatch")
	}
	if strings.TrimSpace(response.SelectAttrValue("InResponseTo", "")) != requestID {
		return result, errors.New("SAML InResponseTo mismatch")
	}
	assertions := elementsByLocalName(response)
	if len(assertions) != 1 {
		return result, errors.New("SAML Response must contain exactly one Assertion")
	}
	validationContext := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{certificate}})
	validated, responseSignatureErr := validationContext.Validate(response)
	if responseSignatureErr != nil {
		validated, err = validationContext.Validate(assertions[0])
		if err != nil {
			return result, fmt.Errorf("SAML signature validation failed: %w", err)
		}
	} else {
		validatedAssertions := elementsByLocalName(validated)
		if len(validatedAssertions) != 1 {
			return result, errors.New("validated SAML Response assertion count mismatch")
		}
		validated = validatedAssertions[0]
	}
	if validated.Tag != "Assertion" {
		return result, errors.New("signed XML element is not the consumed Assertion")
	}
	issuer := textOfFirst(validated, "Issuer")
	if issuer != provider.IDPEntityID {
		return result, errors.New("SAML issuer mismatch")
	}
	assertionID := strings.TrimSpace(validated.SelectAttrValue("ID", ""))
	if assertionID == "" {
		return result, errors.New("SAML Assertion ID is missing")
	}
	conditions := validated.FindElement("./Conditions")
	if conditions == nil {
		return result, errors.New("SAML Conditions are missing")
	}
	expiresAt, conditionErr := validateSAMLConditions(conditions, provider.SPEntityID, now)
	if conditionErr != nil {
		return result, conditionErr
	}
	result.ExpiresAt = expiresAt
	confirmation := validated.FindElement("./Subject/SubjectConfirmation")
	if confirmation == nil || confirmation.SelectAttrValue("Method", "") != samlConfirmationBearer {
		return result, errors.New("SAML bearer SubjectConfirmation is missing")
	}
	confirmationData := confirmation.FindElement("./SubjectConfirmationData")
	if confirmationData == nil || confirmationData.SelectAttrValue("Recipient", "") != provider.ACSURL ||
		confirmationData.SelectAttrValue("InResponseTo", "") != requestID {
		return result, errors.New("SAML SubjectConfirmationData mismatch")
	}
	nameIDElement := validated.FindElement("./Subject/NameID")
	if nameIDElement == nil || strings.TrimSpace(nameIDElement.Text()) == "" {
		return result, errors.New("SAML NameID is missing")
	}
	result.NameID = strings.TrimSpace(nameIDElement.Text())
	result.ID = assertionID
	result.Attributes = map[string][]string{}
	for _, attribute := range validated.FindElements("./AttributeStatement/Attribute") {
		name := attribute.SelectAttrValue("Name", "")
		if name == "" {
			continue
		}
		for _, value := range attribute.FindElements("./AttributeValue") {
			result.Attributes[name] = append(result.Attributes[name], value.Text())
		}
	}
	email := attributeValue(result.Attributes, "email")
	if email == "" {
		email = attributeValue(result.Attributes, "mail")
	}
	if email == "" && isEmail(result.NameID) {
		email = result.NameID
	}
	if !isEmail(email) {
		return result, errors.New("SAML email is missing or invalid")
	}
	result.Email = strings.ToLower(email)
	return result, nil
}

// hasNamespaceURI 使用 etree 解析后的语义命名空间,兼容默认声明和带前缀声明。
func hasNamespaceURI(element *etree.Element, uri string) bool {
	return element.NamespaceURI() == uri
}

func validateSAMLConditions(conditions *etree.Element, audience string, now time.Time) (time.Time, error) {
	if notBeforeText := conditions.SelectAttrValue("NotBefore", ""); notBeforeText != "" {
		notBefore, parseErr := time.Parse(time.RFC3339, notBeforeText)
		if parseErr != nil {
			return time.Time{}, errors.New("invalid SAML NotBefore")
		}
		if now.Before(notBefore) {
			return time.Time{}, errors.New("SAML assertion is not yet valid")
		}
	}
	notOnOrAfterText := conditions.SelectAttrValue("NotOnOrAfter", "")
	if notOnOrAfterText == "" {
		return time.Time{}, errors.New("SAML NotOnOrAfter is missing")
	}
	notOnOrAfter, parseErr := time.Parse(time.RFC3339, notOnOrAfterText)
	if parseErr != nil {
		return time.Time{}, errors.New("invalid SAML NotOnOrAfter")
	}
	if !now.Before(notOnOrAfter) {
		return time.Time{}, errors.New("SAML assertion has expired")
	}
	for _, restriction := range conditions.FindElements("./AudienceRestriction") {
		for _, item := range restriction.FindElements("./Audience") {
			if strings.TrimSpace(item.Text()) == audience {
				return notOnOrAfter, nil
			}
		}
	}
	return time.Time{}, errors.New("SAML Audience mismatch")
}

func elementsByLocalName(root *etree.Element) []*etree.Element {
	result := []*etree.Element{}
	for _, item := range root.FindElements(".//Assertion") {
		result = append(result, item)
	}
	return result
}

func textOfFirst(root *etree.Element, tag string) string {
	item := root.FindElement("./" + tag)
	if item == nil {
		return ""
	}
	return strings.TrimSpace(item.Text())
}

func attributeValue(attributes map[string][]string, name string) string {
	values := attributes[name]
	if len(values) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(values[0]))
}

func certificateFromPEM(value string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(value)))
	if block == nil || block.Type != "CERTIFICATE" || len(block.Bytes) == 0 {
		return nil, errors.New("SAML certificate PEM is invalid")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse SAML certificate: %w", err)
	}
	return certificate, nil
}

// certificateFromXMLValue 把元数据中的裸 base64 证书还原成 PEM。
func certificateFromXMLValue(value string) (string, error) {
	normalized := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, value)
	der, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return "", fmt.Errorf("decode SAML metadata certificate: %w", err)
	}
	block := &pem.Block{Type: "CERTIFICATE", Bytes: der}
	return string(pem.EncodeToMemory(block)), nil
}

func isEmail(value string) bool {
	at := strings.Index(value, "@")
	return at > 0 && at < len(value)-1 && !strings.Contains(value[at+1:], "@")
}
