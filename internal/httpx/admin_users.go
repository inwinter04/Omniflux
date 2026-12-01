package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/inwinter04/omniflux/internal/auth"
)

// 可分配的角色:org_owner 只在 bootstrap 产生,不允许通过用户管理授予。
var assignableRoles = map[string]bool{
	"org_admin": true, "project_admin": true, "developer": true, "viewer": true, "pending": true,
}

type userResponse struct {
	ID                  string  `json:"id"`
	Email               string  `json:"email"`
	DisplayName         string  `json:"display_name"`
	GivenName           string  `json:"given_name"`
	FamilyName          string  `json:"family_name"`
	SCIMManaged         bool    `json:"scim_managed"`
	Role                string  `json:"role"`
	PermissionGroupID   *string `json:"permission_group_id"`
	PermissionGroupName *string `json:"permission_group_name"`
	OverrideCount       int64   `json:"override_count"`
	Status              string  `json:"status"`
	LastUsedAt          *string `json:"last_login_at"`
	CreatedAt           string  `json:"created_at"`
}

type createUserRequest struct {
	Email             string `json:"email"`
	Password          string `json:"password"`
	GeneratePassword  bool   `json:"generate_password"`
	Role              string `json:"role"`
	PermissionGroupID string `json:"permission_group_id"`
	OrganizationID    string `json:"organization_id"`
}

type createUserResponse struct {
	ID                string `json:"id"`
	GeneratedPassword string `json:"generated_password,omitempty"`
}

type updateUserRequest struct {
	Role           *string `json:"role"`
	Status         *string `json:"status"`
	Password       *string `json:"password"`
	OrganizationID *string `json:"organization_id"`
}

func timeStringPtr(src any) (*string, error) {
	switch v := src.(type) {
	case nil:
		return nil, nil
	case time.Time:
		s := v.Format(time.RFC3339)
		return &s, nil
	default:
		return nil, fmt.Errorf("unexpected time type %T", src)
	}
}

// Users 返回当前组织用户列表;需要 user:read 权限。
func (d ServerDeps) Users(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermUserRead) != nil {
		return
	}
	// platform_admin 可通过 organization_id 参数查看任意组织的用户;默认只看自己组织。
	listOrgID := principal.OrganizationID
	if isPlatformAdmin(principal) {
		if orgParam := r.URL.Query().Get("organization_id"); orgParam != "" {
			parsed, err := uuid.Parse(orgParam)
			if err != nil {
				adminError(w, http.StatusBadRequest, "USER_ORG_INVALID", "invalid-organization-id-t4rbtt", nil)
				return
			}
			listOrgID = parsed
		}
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT u.id, u.email, u.display_name, u.given_name, u.family_name, u.scim_managed, u.role, u.permission_group_id, pg.name,
		       (SELECT count(*) FROM user_permission_overrides o WHERE o.user_id = u.id) AS override_count,
		       u.status, u.last_login_at, u.created_at
		FROM users u
		LEFT JOIN permission_groups pg ON pg.id = u.permission_group_id
		WHERE u.organization_id = $1
		ORDER BY u.created_at ASC
	`, listOrgID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "USER_LIST_FAILED", "failed-to-query-users", nil)
		return
	}
	defer rows.Close()
	list := []userResponse{}
	for rows.Next() {
		var item userResponse
		var id uuid.UUID
		var groupID uuid.NullUUID
		var groupName *string
		var lastLoginSrc, createdSrc any
		if err := rows.Scan(&id, &item.Email, &item.DisplayName, &item.GivenName, &item.FamilyName, &item.SCIMManaged, &item.Role, &groupID, &groupName, &item.OverrideCount, &item.Status, &lastLoginSrc, &createdSrc); err != nil {
			adminError(w, http.StatusInternalServerError, "USER_LIST_FAILED", "failed-to-query-users", nil)
			return
		}
		item.ID = id.String()
		if groupID.Valid {
			gid := groupID.UUID.String()
			item.PermissionGroupID = &gid
			item.PermissionGroupName = groupName
		}
		lastLogin, err := timeStringPtr(lastLoginSrc)
		if err != nil {
			adminError(w, http.StatusInternalServerError, "USER_LIST_FAILED", "failed-to-query-users", nil)
			return
		}
		created, err := timeStringPtr(createdSrc)
		if err != nil {
			adminError(w, http.StatusInternalServerError, "USER_LIST_FAILED", "failed-to-query-users", nil)
			return
		}
		item.LastUsedAt = lastLogin
		item.CreatedAt = *created
		list = append(list, item)
	}
	adminOK(w, list)
}

// CreateUser 在当前组织创建管理员/成员账号;需要 user:manage 权限。
func (d ServerDeps) CreateUser(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermUserManage) != nil {
		return
	}
	var body createUserRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || !strings.Contains(email, "@") {
		adminError(w, http.StatusBadRequest, "USER_EMAIL_INVALID", "invalid-email-format", nil)
		return
	}
	password := body.Password
	if body.GeneratePassword {
		if password != "" {
			adminError(w, http.StatusBadRequest, "USER_PASSWORD_MODE_INVALID", "provide-either-password-or-generate-password", nil)
			return
		}
		generated, generateErr := auth.GeneratePassword()
		if generateErr != nil {
			adminError(w, http.StatusInternalServerError, "USER_CREATE_FAILED", "failed-to-create-the-user", nil)
			return
		}
		password = generated
	} else if err := auth.ValidatePassword(password); err != nil {
		adminError(w, http.StatusBadRequest, "USER_PASSWORD_WEAK", "password-policy-unsatisfied", nil)
		return
	}

	// platform_admin 可把新用户直接归属到任意组织;其余角色只能在当前组织创建。
	targetOrgID, targetOrgOK := d.inviteTargetOrganization(w, r, principal, strings.TrimSpace(body.OrganizationID))
	if !targetOrgOK {
		return
	}

	role := strings.TrimSpace(body.Role)
	var permissionGroupID any
	var groupIDStr string
	groupIDParam := strings.TrimSpace(body.PermissionGroupID)
	if groupIDParam != "" {
		parsedGroupID, parseErr := uuid.Parse(groupIDParam)
		if parseErr != nil {
			adminError(w, http.StatusBadRequest, "PERMISSION_GROUP_ID_INVALID", "invalid-permission-group-id", nil)
			return
		}
		var groupPerms []string
		if err := d.Pool.QueryRow(r.Context(), `
			SELECT permissions FROM permission_groups WHERE id = $1 AND organization_id = $2
		`, parsedGroupID, targetOrgID).Scan(&groupPerms); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				adminError(w, http.StatusBadRequest, "PERMISSION_GROUP_NOT_FOUND", "permission-group-does-not-exist", nil)
				return
			}
			adminError(w, http.StatusInternalServerError, "USER_CREATE_FAILED", "failed-to-create-the-user", nil)
			return
		}
		if !ensureWithinPrincipalPermissions(w, principal, auth.NormalizePermissions(groupPerms)) {
			return
		}
		role = "viewer"
		permissionGroupID = parsedGroupID
		groupIDStr = parsedGroupID.String()
	} else {
		if !assignableRoles[role] {
			adminError(w, http.StatusBadRequest, "USER_ROLE_INVALID", "roles-support-only-org-admin-project", nil)
			return
		}
		if !ensureWithinPrincipalPermissions(w, principal, auth.PresetPermissions(role)) {
			return
		}
	}

	var count int
	if err := d.Pool.QueryRow(r.Context(), `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&count); err != nil {
		adminError(w, http.StatusInternalServerError, "USER_CREATE_FAILED", "failed-to-create-the-user", nil)
		return
	}
	if count > 0 {
		adminError(w, http.StatusConflict, "USER_EMAIL_EXISTS", "this-email-is-already-registered", nil)
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "USER_CREATE_FAILED", "failed-to-create-the-user", nil)
		return
	}
	userID := uuid.New()
	auditAfter := map[string]any{"email": email, "role": role}
	if groupIDStr != "" {
		auditAfter["permission_group_id"] = groupIDStr
	}
	err = d.execWithAudit(r.Context(), `
		INSERT INTO users(id, organization_id, email, password_hash, role, permission_group_id)
		VALUES ($1,$2,$3,$4,$5,$6)
	`, []any{userID, targetOrgID, email, hash, role, permissionGroupID},
		targetOrgID, principal.UserID, "user.created", "user", userID.String(),
		nil, auditAfter)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "USER_CREATE_FAILED", "failed-to-create-the-user", nil)
		return
	}
	response := createUserResponse{ID: userID.String()}
	if body.GeneratePassword {
		response.GeneratedPassword = password
		w.Header().Set("Cache-Control", "no-store")
	}
	adminOK(w, response)
}

// UpdateUser 修改角色/状态/重置密码;org_owner 账号不可修改,也不能禁用自己或改自己的角色。
func (d ServerDeps) UpdateUser(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermUserManage) != nil {
		return
	}
	var body updateUserRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "USER_ID_INVALID", "invalid-user-id", nil)
		return
	}
	var targetOrgID *uuid.UUID
	if body.OrganizationID != nil {
		if !isPlatformAdmin(principal) {
			adminError(w, http.StatusForbidden, "PERMISSION_DENIED", "only-platform-admins-can-change-a", nil)
			return
		}
		parsed, err := uuid.Parse(*body.OrganizationID)
		if err != nil {
			adminError(w, http.StatusBadRequest, "USER_ORG_INVALID", "invalid-organization-id-t4rbtt", nil)
			return
		}
		var orgCount int
		if err := d.Pool.QueryRow(r.Context(), `SELECT count(*) FROM organizations WHERE id = $1`, parsed).Scan(&orgCount); err != nil || orgCount == 0 {
			adminError(w, http.StatusBadRequest, "USER_ORG_NOT_FOUND", "target-organization-does-not-exist", nil)
			return
		}
		targetOrgID = &parsed
	}
	if userID == principal.UserID && body.Status != nil && *body.Status != "active" {
		adminError(w, http.StatusBadRequest, "USER_SELF_DISABLE", "you-cannot-disable-your-own-account", nil)
		return
	}
	if userID == principal.UserID && body.Role != nil {
		adminError(w, http.StatusBadRequest, "USER_SELF_ROLE", "you-cannot-change-your-own-role", nil)
		return
	}
	if body.Role != nil {
		role := strings.TrimSpace(*body.Role)
		if !assignableRoles[role] {
			adminError(w, http.StatusBadRequest, "USER_ROLE_INVALID", "roles-support-only-org-admin-project", nil)
			return
		}
		body.Role = &role
		if !ensureWithinPrincipalPermissions(w, principal, auth.PresetPermissions(role)) {
			return
		}
	}
	if body.Status != nil && *body.Status != "active" && *body.Status != "disabled" {
		adminError(w, http.StatusBadRequest, "USER_STATUS_INVALID", "status-supports-only-active-or-disabled", nil)
		return
	}
	if body.Password != nil {
		if err := auth.ValidatePassword(*body.Password); err != nil {
			adminError(w, http.StatusBadRequest, "USER_PASSWORD_WEAK", "password-policy-unsatisfied", nil)
			return
		}
	}
	var hash any
	if body.Password != nil {
		newHash, hashErr := auth.HashPassword(*body.Password)
		if hashErr != nil {
			adminError(w, http.StatusInternalServerError, "USER_UPDATE_FAILED", "failed-to-update-the-user", nil)
			return
		}
		hash = newHash
	}

	// 读取、校验和写入放在同一事务并锁定用户行,避免组织迁移并发时使用过期归属。
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		var current struct {
			Role       string
			Status     string
			OrgID      uuid.UUID
			GroupID    uuid.NullUUID
			GroupPerms []string
		}
		var queryErr error
		if isPlatformAdmin(principal) {
			queryErr = tx.QueryRow(r.Context(), `
				SELECT u.role, u.status, u.organization_id, u.permission_group_id, COALESCE(pg.permissions, '{}'::text[])
				FROM users u
				LEFT JOIN permission_groups pg ON pg.id = u.permission_group_id
				WHERE u.id = $1 FOR UPDATE OF u
			`, userID).Scan(&current.Role, &current.Status, &current.OrgID, &current.GroupID, &current.GroupPerms)
		} else {
			queryErr = tx.QueryRow(r.Context(), `
				SELECT u.role, u.status, u.organization_id, u.permission_group_id, COALESCE(pg.permissions, '{}'::text[])
				FROM users u
				LEFT JOIN permission_groups pg ON pg.id = u.permission_group_id
				WHERE u.id = $1 AND u.organization_id = $2 FOR UPDATE OF u
			`, userID, principal.OrganizationID).Scan(&current.Role, &current.Status, &current.OrgID, &current.GroupID, &current.GroupPerms)
		}
		if errors.Is(queryErr, pgx.ErrNoRows) {
			return pgx.ErrNoRows
		}
		if queryErr != nil {
			return queryErr
		}
		if (current.Role == "org_owner" || current.Role == "platform_admin") && !isPlatformAdmin(principal) {
			return errOwnerProtected
		}
		if userID != principal.UserID && !isPlatformAdmin(principal) && principal.Role != "org_owner" {
			curAllow, curDeny, loadErr := loadUserOverrides(r.Context(), tx, userID)
			if loadErr != nil {
				return loadErr
			}
			curEffective := permissionMapToSlice(auth.ResolveEffectivePermissions(current.Role, current.GroupPerms, current.GroupID.Valid, curAllow, curDeny))
			if !withinPrincipalPermissions(principal, curEffective) {
				return errPermissionEscalation
			}
		}

		newRole, newStatus := current.Role, current.Status
		if body.Role != nil {
			newRole = *body.Role
		}
		if body.Status != nil {
			newStatus = *body.Status
		}
		auditOrgID := current.OrgID
		if targetOrgID != nil {
			auditOrgID = *targetOrgID
		}

		clearGroup := body.Role != nil
		var tag pgconn.CommandTag
		var execErr error
		if isPlatformAdmin(principal) {
			tag, execErr = tx.Exec(r.Context(), `
				UPDATE users SET
					role = COALESCE($2, role),
					permission_group_id = CASE WHEN $6 THEN NULL ELSE permission_group_id END,
					status = COALESCE($3, status),
					password_hash = COALESCE($4, password_hash),
					organization_id = COALESCE($5, organization_id),
					updated_at = now(), failed_login_count = 0, locked_until = NULL
				WHERE id = $1
			`, userID, body.Role, body.Status, hash, targetOrgID, clearGroup)
		} else {
			tag, execErr = tx.Exec(r.Context(), `
				UPDATE users SET
					role = COALESCE($3, role),
					permission_group_id = CASE WHEN $6 THEN NULL ELSE permission_group_id END,
					status = COALESCE($4, status),
					password_hash = COALESCE($5, password_hash),
					updated_at = now(), failed_login_count = 0, locked_until = NULL
				WHERE id = $1 AND organization_id = $2
			`, userID, principal.OrganizationID, body.Role, body.Status, hash, clearGroup)
		}
		if execErr != nil {
			return execErr
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		if body.Password != nil || (body.Status != nil && *body.Status == "disabled") {
			if _, err := tx.Exec(r.Context(), `
				UPDATE sessions SET revoked_at = now()
				WHERE user_id = $1 AND revoked_at IS NULL
			`, userID); err != nil {
				return err
			}
		}
		return writeAuditEvent(r.Context(), tx, auditOrgID, principal.UserID, "user.updated", "user", userID.String(),
			map[string]any{"role": current.Role, "status": current.Status, "password_reset": false},
			map[string]any{"role": newRole, "status": newStatus, "password_reset": body.Password != nil})
	})
	if errors.Is(err, errOwnerProtected) {
		adminError(w, http.StatusForbidden, "USER_OWNER_PROTECTED", "the-organization-owner-account-cannot-be", nil)
		return
	}
	if errors.Is(err, errPermissionEscalation) {
		adminError(w, http.StatusForbidden, "PERMISSION_ESCALATION_DENIED", "permission-escalation-denied", nil)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "USER_NOT_FOUND", "user-does-not-exist-or-does", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "USER_UPDATE_FAILED", "failed-to-update-the-user", nil)
		return
	}
	adminOK(w, nil)
}

var errOwnerProtected = errors.New("organization owner protected")
