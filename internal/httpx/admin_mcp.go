package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/mcpx"
	"github.com/inwinter04/omniflux/internal/vault"
)

type mcpAuthRequest struct {
	Type    string            `json:"type"`
	Token   string            `json:"token,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type mcpServerRequest struct {
	Name           *string         `json:"name,omitempty"`
	Description    *string         `json:"description,omitempty"`
	Transport      *string         `json:"transport,omitempty"`
	URL            *string         `json:"url,omitempty"`
	Auth           *mcpAuthRequest `json:"auth,omitempty"`
	AllowedTools   *[]string       `json:"allowed_tools,omitempty"`
	BlockedTools   *[]string       `json:"blocked_tools,omitempty"`
	TimeoutSeconds *int            `json:"timeout_seconds,omitempty"`
	Enabled        *bool           `json:"enabled,omitempty"`
}

type mcpServerResponse = mcpx.MCPServer

func (d ServerDeps) MCPServers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		d.ListMCPServers(w, r)
	case http.MethodPost:
		d.CreateMCPServer(w, r)
	default:
		adminError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method-not-allowed", nil)
	}
}

func (d ServerDeps) ListMCPServers(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	if d.requirePermission(w, principal, auth.PermAgentRead) != nil {
		return
	}
	result, err := mcpx.NewService(d.Pool, d.MasterKey).ListServers(r.Context(), principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "MCP_SERVER_LIST_FAILED", "failed-to-query-mcp-servers", nil)
		return
	}
	adminOK(w, result)
}

func (d ServerDeps) CreateMCPServer(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	if d.requirePermission(w, principal, auth.PermAgentManage) != nil {
		return
	}
	var body mcpServerRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	request, credential, err := mcpServerRequestValue(body, mcpServerUpdateBase{}, nil, false)
	if err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	// 服务内部仍会校验;这里前置执行，确保请求级错误稳定返回 400 而不是存储失败。
	if err := request.Validate(); err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	ciphertext, names, err := mcpx.CredentialJSON(request.AuthType, credential.Token, credential.Headers)
	if err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	encrypted, err := encryptMCPCredentials(d.MasterKey, ciphertext)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "MCP_SERVER_ENCRYPT_FAILED", "failed-to-encrypt-mcp-credentials", nil)
		return
	}
	item, err := mcpx.NewService(d.Pool, d.MasterKey).CreateServer(r.Context(), principal.OrganizationID, request, encrypted, names)
	if err != nil {
		d.Logger.Warn("create MCP server failed", "error", err)
		writeMCPWriteError(w, err, "MCP_SERVER_CREATE_FAILED", "create-mcp-server-failed")
		return
	}
	_ = writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID, "mcp_server.created", "mcp_server", item.ID, nil, mcpAuditState(item))
	adminOK(w, item)
}

func (d ServerDeps) GetMCPServer(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.mcpContext(w, r, false)
	if !ok {
		return
	}
	item, err := mcpx.NewService(d.Pool, d.MasterKey).GetServer(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writeMCPReadError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) UpdateMCPServer(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.mcpContext(w, r, true)
	if !ok {
		return
	}
	var body mcpServerRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	service := mcpx.NewService(d.Pool, d.MasterKey)
	current, err := service.GetServer(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writeMCPReadError(w, err)
		return
	}
	base := mcpServerUpdateBase{
		Name: current.Name, Description: current.Description, Transport: current.Transport,
		URL: current.URL, AuthType: current.AuthType, AllowedTools: current.AllowedTools,
		BlockedTools: current.BlockedTools, Timeout: current.TimeoutSeconds, Enabled: current.Enabled,
	}
	request, credential, err := mcpServerRequestValue(body, base, nil, true)
	if err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	// PATCH 也会整体重建服务配置；请求字段不合法时必须在写库前返回 400。
	if err := request.Validate(); err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	if body.Auth == nil {
		credential, err = decryptMCPCredential(r.Context(), service, principal.OrganizationID, id)
		if err != nil {
			writeMCPReadError(w, err)
			return
		}
	}
	ciphertext, names, err := mcpx.CredentialJSON(request.AuthType, credential.Token, credential.Headers)
	if err != nil {
		writeMCPBadRequest(w, err)
		return
	}
	encrypted, err := encryptMCPCredentials(d.MasterKey, ciphertext)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "MCP_SERVER_ENCRYPT_FAILED", "failed-to-encrypt-mcp-credentials", nil)
		return
	}
	item, err := service.UpdateServer(r.Context(), principal.OrganizationID, id, request, encrypted, names)
	if err != nil {
		writeMCPWriteError(w, err, "MCP_SERVER_UPDATE_FAILED", "update-mcp-server-failed")
		return
	}
	_ = writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID, "mcp_server.updated", "mcp_server", item.ID, mcpAuditState(current), mcpAuditState(item))
	adminOK(w, item)
}

func (d ServerDeps) DeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.mcpContext(w, r, true)
	if !ok {
		return
	}
	item, err := mcpx.NewService(d.Pool, d.MasterKey).GetServer(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writeMCPReadError(w, err)
		return
	}
	if err := mcpx.NewService(d.Pool, d.MasterKey).DeleteServer(r.Context(), principal.OrganizationID, id); err != nil {
		writeMCPWriteError(w, err, "MCP_SERVER_DELETE_FAILED", "delete-mcp-server-failed")
		return
	}
	_ = writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID, "mcp_server.deleted", "mcp_server", id.String(), mcpAuditState(item), nil)
	adminOK(w, nil)
}

func (d ServerDeps) CheckMCPServer(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.mcpContext(w, r, true)
	if !ok {
		return
	}
	item, tools, err := mcpx.NewService(d.Pool, d.MasterKey).CheckServer(r.Context(), principal.OrganizationID, id)
	if err != nil {
		if _, getErr := mcpx.NewService(d.Pool, d.MasterKey).GetServer(r.Context(), principal.OrganizationID, id); getErr == nil {
			_, _ = d.Pool.Exec(r.Context(), `UPDATE mcp_servers SET last_check_status='failed', last_check_at=now(), last_check_error=$3, updated_at=now() WHERE id=$1 AND organization_id=$2`, id, principal.OrganizationID, sanitizeMCPCheckError(err))
		}
		_ = writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID, "mcp_server.checked", "mcp_server", id.String(), nil, map[string]any{"status": "failed", "reason": sanitizeMCPCheckError(err)})
		adminError(w, http.StatusBadGateway, "MCP_SERVER_CHECK_FAILED", "mcp-server-check-failed", nil, sanitizeMCPCheckError(err))
		return
	}
	_ = writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID, "mcp_server.checked", "mcp_server", id.String(), nil, mcpAuditState(item))
	adminOK(w, map[string]any{"server": item, "tools": tools})
}

func (d ServerDeps) mcpContext(w http.ResponseWriter, r *http.Request, write bool) (principal auth.Principal, id uuid.UUID, ok bool) {
	principal, ok = auth.FromContext(r.Context())
	if !ok {
		return
	}
	if write {
		if d.requirePermission(w, principal, auth.PermAgentManage) != nil {
			return
		}
	} else if d.requirePermission(w, principal, auth.PermAgentRead) != nil {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "MCP_SERVER_ID_INVALID", "invalid-mcp-server-id", nil)
		return principal, uuid.Nil, false
	}
	return principal, id, true
}

type mcpServerUpdateBase struct {
	Name         string
	Description  string
	Transport    string
	URL          string
	AuthType     string
	AllowedTools []string
	BlockedTools []string
	Timeout      int
	Enabled      bool
}

type mcpCredential struct {
	Token   string
	Headers map[string]string
}

func mcpServerRequestValue(body mcpServerRequest, base mcpServerUpdateBase, _ *mcpCredential, partial bool) (mcpx.ServerRequest, mcpCredential, error) {
	request := mcpx.ServerRequest{}
	credential := mcpCredential{}
	if !partial {
		request.Name = derefString(body.Name)
		request.Description = derefString(body.Description)
		request.Transport = derefString(body.Transport)
		request.URL = derefString(body.URL)
		request.AuthType = "none"
		if body.Auth != nil {
			request.AuthType = body.Auth.Type
		}
		request.TimeoutSet = body.TimeoutSeconds != nil
		if request.TimeoutSet {
			request.Timeout = *body.TimeoutSeconds
		}
		request.Enabled = body.Enabled != nil && *body.Enabled
		request.AllowedTools = derefToolList(body.AllowedTools)
		request.BlockedTools = derefToolList(body.BlockedTools)
		if body.Auth != nil {
			credential.Token = body.Auth.Token
			credential.Headers = body.Auth.Headers
			request.Token = credential.Token
			request.Headers = credential.Headers
		}
		return request, credential, nil
	}
	request.Name = valueOr(base.Name, body.Name)
	request.Description = valueOr(base.Description, body.Description)
	request.Transport = valueOr(base.Transport, body.Transport)
	request.URL = valueOr(base.URL, body.URL)
	request.AuthType = base.AuthType
	if body.Auth != nil {
		request.AuthType = body.Auth.Type
		credential.Token = body.Auth.Token
		credential.Headers = body.Auth.Headers
		request.Token = credential.Token
		request.Headers = credential.Headers
	}
	if body.TimeoutSeconds != nil {
		request.TimeoutSet = true
		request.Timeout = *body.TimeoutSeconds
	} else {
		request.TimeoutSet = true
		request.Timeout = base.Timeout
	}
	request.Enabled = base.Enabled
	if body.Enabled != nil {
		request.Enabled = *body.Enabled
	}
	request.AllowedTools = valueOrToolList(base.AllowedTools, body.AllowedTools)
	request.BlockedTools = valueOrToolList(base.BlockedTools, body.BlockedTools)
	request.AllowEmptyCredentials = true
	return request, credential, nil
}

func derefToolList(value *[]string) []string {
	if value == nil {
		return nil
	}
	return *value
}

func valueOrToolList(current []string, value *[]string) []string {
	if value == nil {
		return current
	}
	return *value
}

func valueOr(current string, value *string) string {
	if value != nil {
		return *value
	}
	return current
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func encryptMCPCredentials(masterKey []byte, plaintext []byte) ([]byte, error) {
	if len(plaintext) == 0 {
		return nil, nil
	}
	return vault.Encrypt(masterKey, plaintext)
}

func decryptMCPCredential(ctx context.Context, service *mcpx.Service, organizationID, id uuid.UUID) (mcpCredential, error) {
	item, err := service.GetServer(ctx, organizationID, id)
	if err != nil {
		return mcpCredential{}, err
	}
	if !item.HasCredentials {
		return mcpCredential{}, nil
	}
	// bearer 值在存储层已规范化为 Authorization;读取完整密文需要专用方法。
	authType, credential, err := service.GetCredentials(ctx, organizationID, id)
	if err != nil {
		return mcpCredential{}, err
	}
	_ = authType
	token := credential.Headers["Authorization"]
	credential.Headers = nil
	return mcpCredential{Token: strings.TrimPrefix(token, "Bearer ")}, nil
}

func mcpAuditState(item mcpx.MCPServer) map[string]any {
	return map[string]any{
		"name": item.Name, "transport": item.Transport, "url": item.URL, "auth_type": item.AuthType,
		"has_credentials": item.HasCredentials, "credential_names": item.CredentialNames,
		"allowed_tools": item.AllowedTools, "blocked_tools": item.BlockedTools,
		"timeout_seconds": item.TimeoutSeconds, "enabled": item.Enabled,
		"last_check_status": item.LastCheckStatus,
	}
}

func sanitizeMCPCheckError(err error) string {
	value := err.Error()
	if parsed, parseErr := url.Parse(value); parseErr == nil && parsed.User != nil {
		value = strings.ReplaceAll(value, parsed.User.String(), "[redacted]")
	}
	return value
}

func writeMCPBadRequest(w http.ResponseWriter, err error) {
	adminError(w, http.StatusBadRequest, "MCP_SERVER_INVALID", "mcp-server-request-invalid", nil, err.Error())
}

func writeMCPReadError(w http.ResponseWriter, err error) {
	if errors.Is(err, mcpx.ErrNotFound) {
		adminError(w, http.StatusNotFound, "MCP_SERVER_NOT_FOUND", "mcp-server-does-not-exist", nil)
		return
	}
	adminError(w, http.StatusInternalServerError, "MCP_SERVER_READ_FAILED", "failed-to-query-mcp-server", nil)
}

func writeMCPWriteError(w http.ResponseWriter, err error, code, reason string, detail ...string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "mcp_servers_organization_id_name_key" {
		adminError(w, http.StatusConflict, "MCP_SERVER_NAME_EXISTS", "an-mcp-server-with-the-same", nil)
		return
	}
	if errors.Is(err, mcpx.ErrNotFound) {
		adminError(w, http.StatusNotFound, "MCP_SERVER_NOT_FOUND", "mcp-server-does-not-exist", nil)
		return
	}
	adminError(w, http.StatusInternalServerError, code, reason, nil, detail...)
}
