package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/jackc/pgx/v5"
)

const (
	scimUserSchema      = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema      = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimPatchSchema     = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimErrorSchema     = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimContentType     = "application/scim+json"
	scimResourceMaxSize = 1024 * 1024
)

type scimName struct {
	GivenName  *string `json:"givenName,omitempty"`
	FamilyName *string `json:"familyName,omitempty"`
}

type scimUserRequest struct {
	Schemas     []string  `json:"schemas"`
	ID          *string   `json:"id"`
	ExternalID  *string   `json:"externalId"`
	UserName    string    `json:"userName"`
	Active      *bool     `json:"active"`
	Name        *scimName `json:"name"`
	DisplayName *string   `json:"displayName"`
}

type scimUser struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id"`
	ExternalID  string       `json:"externalId,omitempty"`
	UserName    string       `json:"userName"`
	Active      bool         `json:"active"`
	Name        scimName     `json:"name"`
	DisplayName string       `json:"displayName"`
	Meta        scimMetadata `json:"meta"`
}

type scimMetadata struct {
	ResourceType string `json:"resourceType"`
	Location     string `json:"location"`
}

type scimListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

type scimPatchRequest struct {
	Schemas    []string          `json:"schemas"`
	Operations []scimPatchAction `json:"Operations"`
}

type scimPatchAction struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

type scimStoredUser struct {
	ID          uuid.UUID
	Role        string
	Email       string
	Status      string
	DisplayName string
	GivenName   string
	FamilyName  string
	ExternalID  string
	SCIMManaged bool
}

func writeSCIM(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", scimContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeSCIMError(w http.ResponseWriter, status int, scimType, detail string) {
	body := map[string]any{"schemas": []string{scimErrorSchema}, "status": strconv.Itoa(status), "detail": detail}
	if scimType != "" {
		body["scimType"] = scimType
	}
	writeSCIM(w, status, body)
}

func (d ServerDeps) authenticateSCIM(r *http.Request) (uuid.UUID, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return uuid.Nil, false
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" {
		return uuid.Nil, false
	}
	var organizationID uuid.UUID
	err := d.Pool.QueryRow(r.Context(), `
		SELECT t.organization_id FROM scim_tokens t
		WHERE t.token_hash=$1 AND t.revoked_at IS NULL
	`, scimTokenHash(token)).Scan(&organizationID)
	return organizationID, err == nil
}

func (d ServerDeps) SCIMServiceProviderConfig(w http.ResponseWriter, r *http.Request) {
	if !d.requireSCIMOrganization(w, r) {
		return
	}
	base := scimBaseURL(r)
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":          []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"documentationUri": base,
		"patch":            map[string]any{"supported": true},
		"bulk":             map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{"supported": true, "maxResults": 200},
		"changePassword":   map[string]any{"supported": false},
		"sort":             map[string]any{"supported": false},
		"etag":             map[string]any{"supported": false},
		"authenticationSchemes": []any{map[string]any{
			"type": "oauthbearertoken", "name": "OAuth Bearer Token",
			"description": "Organization SCIM access token",
		}},
		"meta": map[string]string{"location": base + "/ServiceProviderConfig", "resourceType": "ServiceProviderConfig"},
	})
}

func (d ServerDeps) SCIMResourceTypes(w http.ResponseWriter, r *http.Request) {
	if !d.requireSCIMOrganization(w, r) {
		return
	}
	base := scimBaseURL(r)
	writeSCIM(w, http.StatusOK, scimListResponse{
		Schemas: []string{scimListSchema}, TotalResults: 2, StartIndex: 1, ItemsPerPage: 2,
		Resources: []any{
			map[string]any{
				"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
				"id":      "User", "name": "User", "endpoint": "/Users",
				"schema": scimUserSchema,
				"meta":   map[string]string{"location": base + "/ResourceTypes/User", "resourceType": "ResourceType"},
			},
			map[string]any{
				"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
				"id":      "Group", "name": "Group", "endpoint": "/Groups",
				"schema": "urn:ietf:params:scim:schemas:core:2.0:Group",
				"meta":   map[string]string{"location": base + "/ResourceTypes/Group", "resourceType": "ResourceType"},
			},
		},
	})
}

func (d ServerDeps) SCIMSchemas(w http.ResponseWriter, r *http.Request) {
	if !d.requireSCIMOrganization(w, r) {
		return
	}
	userSchema := map[string]any{
		"id": scimUserSchema, "name": "User", "description": "User Account",
		"attributes": []any{
			map[string]any{"name": "userName", "type": "string", "multiValued": false, "required": true, "caseExact": false, "mutability": "readWrite"},
			map[string]any{"name": "externalId", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "readWrite"},
			map[string]any{"name": "active", "type": "boolean", "multiValued": false, "required": false, "mutability": "readWrite"},
			map[string]any{"name": "displayName", "type": "string", "multiValued": false, "required": false, "mutability": "readWrite"},
			map[string]any{"name": "name", "type": "complex", "multiValued": false, "required": false, "mutability": "readWrite", "subAttributes": []any{
				map[string]any{"name": "givenName", "type": "string", "multiValued": false, "mutability": "readWrite"},
				map[string]any{"name": "familyName", "type": "string", "multiValued": false, "mutability": "readWrite"},
			}},
		},
		"meta": map[string]string{"resourceType": "Schema", "location": scimBaseURL(r) + "/Schemas/" + url.PathEscape(scimUserSchema)},
	}
	writeSCIM(w, http.StatusOK, scimListResponse{
		Schemas: []string{scimListSchema}, TotalResults: 1, StartIndex: 1, ItemsPerPage: 1,
		Resources: []any{userSchema},
	})
}

func (d ServerDeps) SCIMGroups(w http.ResponseWriter, r *http.Request) {
	if !d.requireSCIMOrganization(w, r) {
		return
	}
	writeSCIM(w, http.StatusOK, scimListResponse{
		Schemas: []string{scimListSchema}, TotalResults: 0, StartIndex: 1, ItemsPerPage: 0,
		Resources: []any{},
	})
}

func (d ServerDeps) requireSCIMOrganization(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := d.authenticateSCIM(r); ok {
		return true
	}
	writeSCIMError(w, http.StatusUnauthorized, "", "invalid SCIM bearer token")
	return false
}

// SCIMUsers 处理 POST /Users 和 GET /Users;每个请求由 Bearer token 定位组织。
func (d ServerDeps) SCIMUsers(w http.ResponseWriter, r *http.Request) {
	organizationID, ok := d.authenticateSCIM(r)
	if !ok {
		writeSCIMError(w, http.StatusUnauthorized, "", "invalid SCIM bearer token")
		return
	}
	switch r.Method {
	case http.MethodGet:
		d.listSCIMUsers(w, r, organizationID)
	case http.MethodPost:
		d.createSCIMUser(w, r, organizationID)
	default:
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "method is not allowed")
	}
}

// SCIMUser dispatches /Users/{id};SCIM does not use the management response envelope.
func (d ServerDeps) SCIMUser(w http.ResponseWriter, r *http.Request) {
	organizationID, ok := d.authenticateSCIM(r)
	if !ok {
		writeSCIMError(w, http.StatusUnauthorized, "", "invalid SCIM bearer token")
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "invalid user id")
		return
	}
	switch r.Method {
	case http.MethodGet:
		d.getSCIMUser(w, r, organizationID, userID)
	case http.MethodPut:
		d.replaceSCIMUser(w, r, organizationID, userID)
	case http.MethodPatch:
		d.patchSCIMUser(w, r, organizationID, userID)
	case http.MethodDelete:
		d.deactivateSCIMUser(w, r, organizationID, userID)
	default:
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "method is not allowed")
	}
}

func decodeSCIMBody(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, scimResourceMaxSize)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "invalid SCIM request body")
		return false
	}
	return true
}

// decodeSCIMActiveValue 按 RFC 7644 解析 JSON 布尔值,并兼容旧客户端发送的字符串。
func decodeSCIMActiveValue(raw json.RawMessage) (bool, error) {
	var boolValue bool
	if err := json.Unmarshal(raw, &boolValue); err == nil {
		return boolValue, nil
	}
	var stringValue string
	if err := json.Unmarshal(raw, &stringValue); err != nil {
		return false, errSCIMOperationInvalid
	}
	switch strings.TrimSpace(stringValue) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errSCIMOperationInvalid
	}
}

func normalizeSCIMEmail(value string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(value))
	at := strings.Index(email, "@")
	return email, email != "" && at > 0 && at < len(email)-1 && !strings.Contains(email[at+1:], "@")
}

func loadSCIMUser(ctx context.Context, q rowQuerier, organizationID, userID uuid.UUID) (scimStoredUser, error) {
	var user scimStoredUser
	err := q.QueryRow(ctx, `
		SELECT id, role, email, status, display_name, given_name, family_name, scim_external_id, scim_managed
		FROM users WHERE id=$1 AND organization_id=$2 FOR UPDATE
	`, userID, organizationID).Scan(&user.ID, &user.Role, &user.Email, &user.Status,
		&user.DisplayName, &user.GivenName, &user.FamilyName, &user.ExternalID, &user.SCIMManaged)
	return user, err
}

func newSCIMUserResource(base string, user scimStoredUser) scimUser {
	return scimUser{
		Schemas: []string{scimUserSchema}, ID: user.ID.String(), ExternalID: user.ExternalID,
		UserName: user.Email, Active: user.Status == "active",
		Name:        scimName{GivenName: scimNullableString(user.GivenName), FamilyName: scimNullableString(user.FamilyName)},
		DisplayName: user.DisplayName,
		Meta:        scimMetadata{ResourceType: "User", Location: base + "/Users/" + user.ID.String()},
	}
}

func scimNullableString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func scimNameValues(body scimUserRequest) (displayName, givenName, familyName string) {
	if body.DisplayName != nil {
		displayName = strings.TrimSpace(*body.DisplayName)
	}
	if body.Name != nil {
		if body.Name.GivenName != nil {
			givenName = strings.TrimSpace(*body.Name.GivenName)
		}
		if body.Name.FamilyName != nil {
			familyName = strings.TrimSpace(*body.Name.FamilyName)
		}
	}
	return displayName, givenName, familyName
}

func (d ServerDeps) createSCIMUser(w http.ResponseWriter, r *http.Request, organizationID uuid.UUID) {
	var body scimUserRequest
	if !decodeSCIMBody(w, r, &body) {
		return
	}
	email, validEmail := normalizeSCIMEmail(body.UserName)
	if !validEmail {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "userName must be an email address")
		return
	}
	active := true
	if body.Active != nil {
		active = *body.Active
	}
	status := "active"
	if !active {
		status = "disabled"
	}
	displayName, givenName, familyName := scimNameValues(body)
	externalID := ""
	if body.ExternalID != nil {
		externalID = strings.TrimSpace(*body.ExternalID)
	}
	var userID uuid.UUID
	var currentRole string
	var existingExternal string
	var takeover bool
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(r.Context(), `
			SELECT id, role, scim_external_id FROM users WHERE organization_id=$1 AND lower(email)=$2 FOR UPDATE
		`, organizationID, email).Scan(&userID, &currentRole, &existingExternal)
		if errors.Is(err, pgx.ErrNoRows) {
			var otherID uuid.UUID
			otherErr := tx.QueryRow(r.Context(), `SELECT id FROM users WHERE lower(email)=$1 FOR UPDATE`, email).Scan(&otherID)
			if otherErr == nil {
				return errSCIMEmailConflict
			}
			if !errors.Is(otherErr, pgx.ErrNoRows) {
				return otherErr
			}
			randomPassword, passwordErr := auth.RandomOIDCToken(32)
			if passwordErr != nil {
				return passwordErr
			}
			passwordHash, hashErr := auth.HashPassword(randomPassword)
			if hashErr != nil {
				return hashErr
			}
			userID = uuid.New()
			_, insertErr := tx.Exec(r.Context(), `
				INSERT INTO users(id, organization_id, email, password_hash, role, status,
					display_name, given_name, family_name, scim_external_id, scim_managed)
				VALUES ($1,$2,$3,$4,'viewer',$5,$6,$7,$8,$9,true)
			`, userID, organizationID, email, passwordHash, status, displayName, givenName, familyName, externalID)
			if insertErr != nil {
				return insertErr
			}
			return writeSCIMSystemAuditEvent(r.Context(), tx, organizationID, "scim.user_created", "user", userID.String(), nil,
				map[string]any{"email": email, "external_id": externalID, "status": status})
		}
		if err != nil {
			return err
		}
		if existingExternal == "" || externalID == "" || existingExternal != externalID {
			return errSCIMEmailConflict
		}
		if currentRole == "org_owner" || currentRole == "platform_admin" {
			return errSCIMOwnerProtected
		}
		if _, updateErr := tx.Exec(r.Context(), `
			UPDATE users SET status=$2, display_name=$3, given_name=$4, family_name=$5,
				scim_external_id=$6, scim_managed=true, updated_at=now()
			WHERE id=$1
		`, userID, status, displayName, givenName, familyName, externalID); updateErr != nil {
			return updateErr
		}
		if !active {
			if _, sessionErr := tx.Exec(r.Context(), `
				UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL
			`, userID); sessionErr != nil {
				return sessionErr
			}
		}
		takeover = true
		return writeSCIMSystemAuditEvent(r.Context(), tx, organizationID, "scim.user_updated", "user", userID.String(), nil,
			map[string]any{"email": email, "external_id": externalID, "status": status, "takeover": true})
	})
	if errors.Is(err, errSCIMEmailConflict) {
		writeSCIMError(w, http.StatusConflict, "uniqueness", "userName is already used by another user")
		return
	}
	if err != nil {
		writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user create failed")
		return
	}
	user, err := loadSCIMUserReadOnly(r.Context(), d.Pool, organizationID, userID)
	if err != nil {
		writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user create failed")
		return
	}
	responseStatus := http.StatusCreated
	if takeover {
		responseStatus = http.StatusOK
	}
	writeSCIM(w, responseStatus, newSCIMUserResource(scimBaseURL(r), user))
}

func (d ServerDeps) listSCIMUsers(w http.ResponseWriter, r *http.Request, organizationID uuid.UUID) {
	query := r.URL.Query()
	filter, attribute, value, valid := parseSCIMFilter(query.Get("filter"))
	if !valid {
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", "only userName eq and externalId eq are supported")
		return
	}
	startIndex := 1
	if raw := query.Get("startIndex"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "startIndex must be a positive integer")
			return
		}
		startIndex = parsed
	}
	count := 100
	if raw := query.Get("count"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "count must be a non-negative integer")
			return
		}
		count = parsed
	}
	where := "organization_id = $1"
	args := []any{organizationID}
	if filter {
		where = "organization_id = $1 AND "
		switch attribute {
		case "userName":
			where += "lower(email) = $2"
			args = append(args, strings.ToLower(value))
		case "externalId":
			where += "scim_external_id = $2"
			args = append(args, value)
		}
	}
	var total int
	if err := d.Pool.QueryRow(r.Context(), `SELECT count(*) FROM users WHERE `+where, args...).Scan(&total); err != nil {
		writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user list failed")
		return
	}
	result := scimListResponse{Schemas: []string{scimListSchema}, TotalResults: total, StartIndex: startIndex}
	if count > 0 {
		limit := count
		offset := startIndex - 1
		queryArgs := append(args, limit, offset)
		rows, err := d.Pool.Query(r.Context(), `
			SELECT id, role, email, status, display_name, given_name, family_name, scim_external_id, scim_managed
			FROM users WHERE `+where+` ORDER BY created_at ASC LIMIT $`+strconv.Itoa(len(args)+1)+` OFFSET $`+strconv.Itoa(len(args)+2), queryArgs...)
		if err != nil {
			writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user list failed")
			return
		}
		defer rows.Close()
		for rows.Next() {
			var user scimStoredUser
			if err := rows.Scan(&user.ID, &user.Role, &user.Email, &user.Status, &user.DisplayName,
				&user.GivenName, &user.FamilyName, &user.ExternalID, &user.SCIMManaged); err != nil {
				writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user list failed")
				return
			}
			result.Resources = append(result.Resources, newSCIMUserResource(scimBaseURL(r), user))
		}
		if err := rows.Err(); err != nil {
			writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user list failed")
			return
		}
	}
	result.ItemsPerPage = len(result.Resources)
	writeSCIM(w, http.StatusOK, result)
}

func parseSCIMFilter(raw string) (found bool, attribute, value string, valid bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, "", "", true
	}
	pattern := regexp.MustCompile(`^(userName|externalId)\s+eq\s+"(.*)"$`)
	match := pattern.FindStringSubmatch(trimmed)
	if match == nil {
		return false, "", "", false
	}
	return true, match[1], match[2], true
}

func (d ServerDeps) getSCIMUser(w http.ResponseWriter, r *http.Request, organizationID, userID uuid.UUID) {
	user, err := loadSCIMUserReadOnly(r.Context(), d.Pool, organizationID, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeSCIMError(w, http.StatusNotFound, "", "user does not exist")
		return
	}
	if err != nil {
		writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user read failed")
		return
	}
	writeSCIM(w, http.StatusOK, newSCIMUserResource(scimBaseURL(r), user))
}

func (d ServerDeps) replaceSCIMUser(w http.ResponseWriter, r *http.Request, organizationID, userID uuid.UUID) {
	var body scimUserRequest
	if !decodeSCIMBody(w, r, &body) {
		return
	}
	email, validEmail := normalizeSCIMEmail(body.UserName)
	if !validEmail {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "userName must be an email address")
		return
	}
	active := true
	if body.Active != nil {
		active = *body.Active
	}
	displayName, givenName, familyName := scimNameValues(body)
	externalID := ""
	if body.ExternalID != nil {
		externalID = strings.TrimSpace(*body.ExternalID)
	}
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		user, err := loadSCIMUser(r.Context(), tx, organizationID, userID)
		if err != nil {
			return err
		}
		if user.Role == "org_owner" || user.Role == "platform_admin" {
			return errSCIMOwnerProtected
		}
		if email != user.Email {
			var otherID uuid.UUID
			otherErr := tx.QueryRow(r.Context(), `SELECT id FROM users WHERE lower(email)=$1 AND id<>$2 FOR UPDATE`, email, userID).Scan(&otherID)
			if otherErr == nil {
				return errSCIMEmailConflict
			}
			if !errors.Is(otherErr, pgx.ErrNoRows) {
				return otherErr
			}
		}
		return applySCIMUserChange(r.Context(), tx, organizationID, user, email, active, displayName, givenName, familyName, externalID)
	})
	d.writeSCIMMutationResult(w, r, organizationID, userID, err)
}

func (d ServerDeps) patchSCIMUser(w http.ResponseWriter, r *http.Request, organizationID, userID uuid.UUID) {
	var body scimPatchRequest
	if !decodeSCIMBody(w, r, &body) {
		return
	}
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		user, err := loadSCIMUser(r.Context(), tx, organizationID, userID)
		if err != nil {
			return err
		}
		if user.Role == "org_owner" || user.Role == "platform_admin" {
			return errSCIMOwnerProtected
		}
		email, active, displayName, givenName, familyName, externalID := user.Email, user.Status == "active",
			user.DisplayName, user.GivenName, user.FamilyName, user.ExternalID
		for _, operation := range body.Operations {
			if !strings.EqualFold(operation.Op, "replace") {
				return errSCIMOperationUnsupported
			}
			path := strings.ToLower(strings.TrimSpace(operation.Path))
			switch path {
			case "active":
				parsedActive, activeErr := decodeSCIMActiveValue(operation.Value)
				if activeErr != nil {
					return activeErr
				}
				active = parsedActive
			case "username":
				var value string
				if stringErr := json.Unmarshal(operation.Value, &value); stringErr != nil {
					return errSCIMOperationInvalid
				}
				var normalizeErr bool
				email, normalizeErr = normalizeSCIMEmail(value)
				if !normalizeErr {
					return errSCIMOperationInvalid
				}
			case "displayname":
				var value string
				if stringErr := json.Unmarshal(operation.Value, &value); stringErr != nil {
					return errSCIMOperationInvalid
				}
				displayName = strings.TrimSpace(value)
			case "externalid":
				var value string
				if stringErr := json.Unmarshal(operation.Value, &value); stringErr != nil {
					return errSCIMOperationInvalid
				}
				externalID = strings.TrimSpace(value)
			case "name.givenname":
				var value string
				if stringErr := json.Unmarshal(operation.Value, &value); stringErr != nil {
					return errSCIMOperationInvalid
				}
				givenName = strings.TrimSpace(value)
			case "name.familyname":
				var value string
				if stringErr := json.Unmarshal(operation.Value, &value); stringErr != nil {
					return errSCIMOperationInvalid
				}
				familyName = strings.TrimSpace(value)
			default:
				return errSCIMOperationUnsupported
			}
		}
		if email != user.Email {
			var otherID uuid.UUID
			otherErr := tx.QueryRow(r.Context(), `SELECT id FROM users WHERE lower(email)=$1 AND id<>$2 FOR UPDATE`, email, userID).Scan(&otherID)
			if otherErr == nil {
				return errSCIMEmailConflict
			}
			if !errors.Is(otherErr, pgx.ErrNoRows) {
				return otherErr
			}
		}
		return applySCIMUserChange(r.Context(), tx, organizationID, user, email, active, displayName, givenName, familyName, externalID)
	})
	d.writeSCIMMutationResult(w, r, organizationID, userID, err)
}

func applySCIMUserChange(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, before scimStoredUser,
	email string, active bool, displayName, givenName, familyName, externalID string,
) error {
	status := "active"
	if !active {
		status = "disabled"
	}
	if _, err := tx.Exec(ctx, `
		UPDATE users SET email=$2, status=$3, display_name=$4, given_name=$5, family_name=$6,
			scim_external_id=$7, scim_managed=true, updated_at=now()
		WHERE id=$1
	`, before.ID, email, status, displayName, givenName, familyName, externalID); err != nil {
		return err
	}
	if before.Status == "active" && status == "disabled" {
		if _, err := tx.Exec(ctx, `
			UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL
		`, before.ID); err != nil {
			return err
		}
	}
	action := "scim.user_updated"
	if before.Status == "active" && status == "disabled" {
		action = "scim.user_deactivated"
	}
	return writeSCIMSystemAuditEvent(ctx, tx, organizationID, action, "user", before.ID.String(),
		map[string]any{"email": before.Email, "status": before.Status, "display_name": before.DisplayName,
			"given_name": before.GivenName, "family_name": before.FamilyName, "external_id": before.ExternalID},
		map[string]any{"email": email, "status": status, "display_name": displayName,
			"given_name": givenName, "family_name": familyName, "external_id": externalID})
}

func (d ServerDeps) deactivateSCIMUser(w http.ResponseWriter, r *http.Request, organizationID, userID uuid.UUID) {
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		user, err := loadSCIMUser(r.Context(), tx, organizationID, userID)
		if err != nil {
			return err
		}
		if user.Role == "org_owner" || user.Role == "platform_admin" {
			return errSCIMOwnerProtected
		}
		if user.Status == "disabled" {
			return nil
		}
		if _, updateErr := tx.Exec(r.Context(), `
			UPDATE users SET status='disabled', scim_managed=true, updated_at=now() WHERE id=$1
		`, userID); updateErr != nil {
			return updateErr
		}
		if _, sessionErr := tx.Exec(r.Context(), `
			UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL
		`, userID); sessionErr != nil {
			return sessionErr
		}
		return writeSCIMSystemAuditEvent(r.Context(), tx, organizationID, "scim.user_deactivated", "user", userID.String(),
			map[string]any{"email": user.Email, "status": user.Status}, map[string]any{"email": user.Email, "status": "disabled"})
	})
	if err != nil {
		d.writeSCIMMutationResult(w, r, organizationID, userID, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d ServerDeps) writeSCIMMutationResult(w http.ResponseWriter, r *http.Request, organizationID, userID uuid.UUID, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeSCIMError(w, http.StatusNotFound, "", "user does not exist")
	case errors.Is(err, errSCIMOwnerProtected):
		writeSCIMError(w, http.StatusForbidden, "", "organization owner cannot be managed by SCIM")
	case errors.Is(err, errSCIMEmailConflict):
		writeSCIMError(w, http.StatusConflict, "uniqueness", "userName is already used by another user")
	case errors.Is(err, errSCIMOperationUnsupported):
		writeSCIMError(w, http.StatusBadRequest, "invalidPath", "only replace of active, name, displayName, externalId and userName is supported")
	case errors.Is(err, errSCIMOperationInvalid):
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "invalid patch operation value")
	case err != nil:
		writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user update failed")
	default:
		user, loadErr := loadSCIMUserReadOnly(r.Context(), d.Pool, organizationID, userID)
		if loadErr != nil {
			writeSCIMError(w, http.StatusInternalServerError, "", "SCIM user update failed")
			return
		}
		writeSCIM(w, http.StatusOK, newSCIMUserResource(scimBaseURL(r), user))
	}
}

func loadSCIMUserReadOnly(ctx context.Context, q rowQuerier, organizationID, userID uuid.UUID) (scimStoredUser, error) {
	var user scimStoredUser
	err := q.QueryRow(ctx, `
		SELECT id, role, email, status, display_name, given_name, family_name, scim_external_id, scim_managed
		FROM users WHERE id=$1 AND organization_id=$2
	`, userID, organizationID).Scan(&user.ID, &user.Role, &user.Email, &user.Status,
		&user.DisplayName, &user.GivenName, &user.FamilyName, &user.ExternalID, &user.SCIMManaged)
	return user, err
}

var (
	errSCIMEmailConflict        = errors.New("SCIM email conflict")
	errSCIMOwnerProtected       = errors.New("SCIM owner is protected")
	errSCIMSelfManagement       = errors.New("SCIM cannot manage itself")
	errSCIMOperationUnsupported = errors.New("SCIM operation unsupported")
	errSCIMOperationInvalid     = errors.New("SCIM operation invalid")
)
