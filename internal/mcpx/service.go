package mcpx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/maximhq/bifrost/core/mcp"
	"github.com/maximhq/bifrost/core/schemas"

	"github.com/inwinter04/omniflux/internal/vault"
)

const MaxToolResultBytes = 32 * 1024

type Service struct {
	pool      *pgxpool.Pool
	masterKey []byte
}

type Credentials struct {
	Headers map[string]string `json:"headers,omitempty"`
}

type serverRecord struct {
	ID         uuid.UUID
	Name       string
	AuthType   string
	Transport  string
	URL        string
	Timeout    int
	Enabled    bool
	Ciphertext []byte
	Allowed    []string
	Blocked    []string
}

type MCPServer struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Transport       string     `json:"transport"`
	URL             string     `json:"url"`
	AuthType        string     `json:"auth_type"`
	HasCredentials  bool       `json:"has_credentials"`
	CredentialNames []string   `json:"credential_names"`
	AllowedTools    []string   `json:"allowed_tools"`
	BlockedTools    []string   `json:"blocked_tools"`
	TimeoutSeconds  int        `json:"timeout_seconds"`
	Enabled         bool       `json:"enabled"`
	LastCheckStatus string     `json:"last_check_status"`
	LastCheckAt     *time.Time `json:"last_check_at"`
	LastCheckError  string     `json:"last_check_error"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type MCPServerTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type ServerRequest struct {
	AllowEmptyCredentials bool
	Name                  string
	Description           string
	Transport             string
	URL                   string
	AuthType              string
	Token                 string
	Headers               map[string]string
	AllowedTools          []string
	BlockedTools          []string
	TimeoutSet            bool
	Timeout               int
	Enabled               bool
}

type ToolResult struct {
	ServerID         string
	ServerName       string
	Tool             string
	ExternalToolName string
	Arguments        string
	Result           string
	Success          bool
	Error            string
	DurationMS       int
}

type RunTools struct {
	manager   *mcp.MCPManager
	external  map[string]toolRoute
	timeout   map[string]time.Duration
	sensitive []string
}

type toolRoute struct {
	ServerID   string
	ServerName string
	Internal   string
	Tool       string
	Definition schemas.ChatTool
}

func NewService(pool *pgxpool.Pool, masterKey []byte) *Service {
	return &Service{pool: pool, masterKey: masterKey}
}

func (r *ServerRequest) Validate() error {
	if strings.TrimSpace(r.Name) == "" || len([]rune(r.Name)) > 120 {
		return errors.New("name must be between 1 and 120 characters")
	}
	if r.Transport != "streamable_http" && r.Transport != "sse" {
		return errors.New("transport must be streamable_http or sse")
	}
	parsed, err := url.Parse(r.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("url must be an http or https URL")
	}
	if r.AuthType != "none" && r.AuthType != "bearer" && r.AuthType != "headers" {
		return errors.New("auth type must be none, bearer, or headers")
	}
	if r.AuthType == "bearer" && !r.AllowEmptyCredentials && strings.TrimSpace(r.Token) == "" {
		return errors.New("bearer token is required")
	}
	if r.AuthType == "headers" && !r.AllowEmptyCredentials && len(r.Headers) == 0 {
		return errors.New("headers authentication requires at least one header")
	}
	for name, value := range r.Headers {
		if strings.TrimSpace(name) == "" || value == "" {
			return errors.New("credential header names and values must not be empty")
		}
	}
	if r.TimeoutSet && (r.Timeout < 1 || r.Timeout > 120) {
		return errors.New("timeout seconds must be between 1 and 120")
	}
	if err := validateToolList(r.AllowedTools); err != nil {
		return fmt.Errorf("allowed tools: %w", err)
	}
	return validateToolList(r.BlockedTools)
}

func validateToolList(values []string) error {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			return errors.New("tool names must be non-empty and unique")
		}
		seen[value] = true
	}
	return nil
}

func CredentialJSON(authType, token string, headers map[string]string) ([]byte, []string, error) {
	credential := make(map[string]string)
	if authType == "bearer" {
		value := strings.TrimSpace(token)
		if value == "" {
			return nil, nil, errors.New("bearer token is required")
		}
		if !strings.HasPrefix(strings.ToLower(value), "bearer ") {
			value = "Bearer " + value
		}
		credential["Authorization"] = value
	} else {
		for name, value := range headers {
			name = strings.TrimSpace(name)
			if name == "" || value == "" {
				return nil, nil, errors.New("credential header names and values must not be empty")
			}
			credential[name] = value
		}
	}
	if len(credential) == 0 {
		// 无凭据时密文为 NULL;credential_names 显式传空数组,避免驱动把 nil slice 编码成 NULL。
		return nil, []string{}, nil
	}
	raw, err := json.Marshal(Credentials{Headers: credential})
	if err != nil {
		return nil, nil, err
	}
	return raw, credentialNames(credential), nil
}

func credentialNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

const serverColumns = `id, name, description, transport, url, auth_type, credentials_ciphertext, credential_names,
	allowed_tools, blocked_tools, timeout_seconds, enabled, last_check_status, last_check_at, last_check_error,
	created_at, updated_at`

func serverFromRow(scan func(dest ...any) error) (serverRecord, MCPServer, error) {
	var record serverRecord
	var item MCPServer
	var allowed, blocked json.RawMessage
	var status, checkError *string
	err := scan(&item.ID, &item.Name, &item.Description, &item.Transport, &item.URL, &item.AuthType,
		&record.Ciphertext, &item.CredentialNames, &allowed, &blocked, &item.TimeoutSeconds, &item.Enabled,
		&status, &item.LastCheckAt, &checkError, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return record, item, err
	}
	if status != nil {
		item.LastCheckStatus = *status
	}
	if checkError != nil {
		item.LastCheckError = *checkError
	}
	item.HasCredentials = len(record.Ciphertext) > 0
	parsedID, _ := uuid.Parse(item.ID)
	record.ID, record.Name, record.AuthType, record.Transport, record.URL, record.Timeout, record.Enabled = parsedID, item.Name, item.AuthType, item.Transport, item.URL, item.TimeoutSeconds, item.Enabled
	if err := json.Unmarshal(allowed, &item.AllowedTools); err != nil {
		return record, item, err
	}
	if err := json.Unmarshal(blocked, &item.BlockedTools); err != nil {
		return record, item, err
	}
	record.Allowed, record.Blocked = item.AllowedTools, item.BlockedTools
	return record, item, nil
}

func (s *Service) ListServers(ctx context.Context, organizationID uuid.UUID) ([]MCPServer, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+serverColumns+` FROM mcp_servers WHERE organization_id=$1 ORDER BY updated_at DESC`, organizationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []MCPServer{}
	for rows.Next() {
		_, item, err := serverFromRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Service) GetServer(ctx context.Context, organizationID, id uuid.UUID) (MCPServer, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+serverColumns+` FROM mcp_servers WHERE organization_id=$1 AND id=$2`, organizationID, id)
	_, item, err := serverFromRow(row.Scan)
	return item, err
}

func (s *Service) CreateServer(ctx context.Context, organizationID uuid.UUID, request ServerRequest, ciphertext []byte, names []string) (MCPServer, error) {
	if err := request.Validate(); err != nil {
		return MCPServer{}, err
	}
	names = normalizeCredentialNames(names)
	id := uuid.New()
	timeout := 30
	if request.TimeoutSet {
		timeout = request.Timeout
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mcp_servers(id, organization_id, name, description, transport, url, auth_type,
			credentials_ciphertext, credential_names, allowed_tools, blocked_tools, timeout_seconds, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb,$11::jsonb,$12,$13)
	`, id, organizationID, strings.TrimSpace(request.Name), request.Description, request.Transport, request.URL,
		request.AuthType, nullableBytes(ciphertext), names, toolListJSON(request.AllowedTools),
		toolListJSON(request.BlockedTools), timeout, request.Enabled)
	if err != nil {
		return MCPServer{}, err
	}
	return s.GetServer(ctx, organizationID, id)
}

func (s *Service) UpdateServer(ctx context.Context, organizationID, id uuid.UUID, request ServerRequest, ciphertext []byte, names []string) (MCPServer, error) {
	if err := request.Validate(); err != nil {
		return MCPServer{}, err
	}
	names = normalizeCredentialNames(names)
	timeout := 30
	if request.TimeoutSet {
		timeout = request.Timeout
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE mcp_servers SET name=$3, description=$4, transport=$5, url=$6, auth_type=$7,
			credentials_ciphertext=$8, credential_names=$9, allowed_tools=$10::jsonb,
			blocked_tools=$11::jsonb, timeout_seconds=$12, enabled=$13, updated_at=now()
		WHERE id=$1 AND organization_id=$2
	`, id, organizationID, strings.TrimSpace(request.Name), request.Description, request.Transport, request.URL,
		request.AuthType, nullableBytes(ciphertext), names, toolListJSON(request.AllowedTools),
		toolListJSON(request.BlockedTools), timeout, request.Enabled)
	if err != nil {
		return MCPServer{}, err
	}
	if tag.RowsAffected() == 0 {
		return MCPServer{}, ErrNotFound
	}
	return s.GetServer(ctx, organizationID, id)
}

func (s *Service) DeleteServer(ctx context.Context, organizationID, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM mcp_servers WHERE id=$1 AND organization_id=$2`, id, organizationID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

var ErrNotFound = errors.New("mcp server not found")

func normalizeCredentialNames(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

func toolListJSON(values []string) string {
	if values == nil {
		return "[]"
	}
	raw, _ := json.Marshal(values)
	return string(raw)
}

func nullableBytes(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

func (s *Service) record(ctx context.Context, organizationID, id uuid.UUID) (serverRecord, Credentials, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+serverColumns+` FROM mcp_servers WHERE organization_id=$1 AND id=$2`, organizationID, id)
	item, _, err := serverFromRow(row.Scan)
	if err != nil {
		return serverRecord{}, Credentials{}, err
	}
	var credential Credentials
	if len(item.Ciphertext) > 0 {
		plaintext, err := vault.Decrypt(s.masterKey, item.Ciphertext)
		if err != nil {
			return serverRecord{}, Credentials{}, err
		}
		if err := json.Unmarshal(plaintext, &credential); err != nil {
			return serverRecord{}, Credentials{}, err
		}
	}
	return item, credential, nil
}

func (s *Service) clientConfig(item serverRecord, credential Credentials) (*schemas.MCPClientConfig, error) {
	clientID := "s" + strings.ReplaceAll(item.ID.String(), "-", "")
	config := &schemas.MCPClientConfig{
		ID: clientID, Name: clientID, ConnectionType: schemas.MCPConnectionTypeHTTP,
		ConnectionString: schemas.NewSecretVar(item.URL), AuthType: schemas.MCPAuthTypeHeaders,
		ToolsToExecute: schemas.WhiteList{"*"},
	}
	if item.Transport == "sse" {
		config.ConnectionType = schemas.MCPConnectionTypeSSE
	} else {
		// manager 按 Agent 请求隔离，HTTP 连接在这一次运行内复用，避免每次工具执行重新拨号。
		config.NeedsSessionStickiness = schemas.Ptr(true)
	}
	for name, value := range credential.Headers {
		if config.Headers == nil {
			config.Headers = make(map[string]schemas.SecretVar)
		}
		config.Headers[name] = *schemas.NewSecretVar(value)
	}
	effective, err := effectiveTools(item.Allowed, item.Blocked)
	if err != nil {
		return nil, err
	}
	if len(effective) < len(item.Allowed) || len(item.Blocked) > 0 {
		config.ToolsToExecute = schemas.WhiteList(effective)
	}
	return config, nil
}

func effectiveTools(allowed, blocked []string) ([]string, error) {
	if len(blocked) == 0 {
		return []string{"*"}, nil
	}
	if len(allowed) == 0 {
		// 白名单没有 deny 语法;blocked 由外层名称映射在执行前强制拒绝。
		return []string{"*"}, nil
	}
	blockedSet := setOf(blocked)
	result := make([]string, 0, len(allowed))
	for _, name := range allowed {
		if !blockedSet[name] {
			result = append(result, name)
		}
	}
	return result, nil
}

func setOf(values []string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}

func toolsFromDiscovery(manager *mcp.MCPManager, ctx context.Context, clientID string, allowed, blocked []string) ([]MCPServerTool, map[string]schemas.ChatTool, error) {
	installed := manager.GetToolsForClient(ctx, clientID)
	if len(installed) == 0 {
		return nil, nil, errors.New("server returned no tools")
	}
	allowedSet := setOf(allowed)
	blockedSet := setOf(blocked)
	prefix := clientID + "-"
	result := make([]MCPServerTool, 0, len(installed))
	for internal, tool := range installed {
		name := strings.TrimPrefix(internal, prefix)
		if blockedSet[name] || (len(allowedSet) > 0 && !allowedSet[name]) || tool.Function == nil || tool.Function.Name == "" {
			continue
		}
		schema, _ := json.Marshal(tool.Function.Parameters)
		description := ""
		if tool.Function.Description != nil {
			description = *tool.Function.Description
		}
		result = append(result, MCPServerTool{Name: name, Description: description, InputSchema: json.RawMessage(schema)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	if len(result) == 0 {
		return nil, nil, errors.New("server has no allowed tools")
	}
	return result, installed, nil
}

func (s *Service) CheckServer(ctx context.Context, organizationID, id uuid.UUID) (MCPServer, []MCPServerTool, error) {
	item, credential, err := s.record(ctx, organizationID, id)
	if err != nil {
		return MCPServer{}, nil, err
	}
	config, err := s.clientConfig(item, credential)
	if err != nil {
		return MCPServer{}, nil, err
	}
	managerConfig := schemas.MCPConfig{ToolManagerConfig: &schemas.MCPToolManagerConfig{
		ToolExecutionTimeout: schemas.Duration(time.Duration(item.Timeout) * time.Second), MaxAgentDepth: 1,
	}}
	manager := mcp.NewMCPManager(context.WithoutCancel(ctx), managerConfig, nil, nil, nil)
	defer func() { _ = manager.Cleanup() }()
	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(item.Timeout)*time.Second)
	defer cancel()
	if err := manager.AddClient(checkCtx, config); err != nil {
		return MCPServer{}, nil, err
	}
	tools, _, err := toolsFromDiscovery(manager, checkCtx, config.ID, item.Allowed, item.Blocked)
	if err != nil {
		return MCPServer{}, nil, err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE mcp_servers SET last_check_status='success', last_check_at=now(), last_check_error=NULL, updated_at=now() WHERE id=$1 AND organization_id=$2`, id, organizationID); err != nil {
		return MCPServer{}, nil, err
	}
	updated, err := s.GetServer(ctx, organizationID, id)
	return updated, tools, err
}

type Binding struct {
	ServerID string
	Tools    []string
}

func (s *Service) PrepareRun(ctx context.Context, organizationID uuid.UUID, bindings []Binding) (*RunTools, error) {
	if len(bindings) == 0 {
		return &RunTools{}, nil
	}
	// 单个 manager 可能绑定多个服务；Bifrost 只支持一个全局工具超时，实际服务超时由 Execute 的 callCtx 再收紧。
	managerConfig := schemas.MCPConfig{ToolManagerConfig: &schemas.MCPToolManagerConfig{
		ToolExecutionTimeout: schemas.Duration(120 * time.Second), MaxAgentDepth: 1,
	}}
	manager := mcp.NewMCPManager(context.WithoutCancel(ctx), managerConfig, nil, nil, nil)
	run := &RunTools{manager: manager, external: make(map[string]toolRoute), timeout: make(map[string]time.Duration)}
	for _, binding := range bindings {
		serverID, err := uuid.Parse(binding.ServerID)
		if err != nil {
			continue
		}
		item, credential, err := s.record(ctx, organizationID, serverID)
		if err != nil || !item.Enabled {
			continue
		}
		config, err := s.clientConfig(item, credential)
		if err != nil {
			continue
		}
		connectCtx, cancel := context.WithTimeout(ctx, time.Duration(item.Timeout)*time.Second)
		err = manager.AddClient(connectCtx, config)
		cancel()
		if err != nil {
			continue
		}
		tools, installed, err := toolsFromDiscovery(manager, ctx, config.ID, item.Allowed, item.Blocked)
		if err != nil {
			continue
		}
		display := displayName(item.Name, item.ID)
		selected := setOf(binding.Tools)
		for _, tool := range tools {
			wanted := len(selected) == 1 && selected["*"]
			if !wanted {
				wanted = selected[tool.Name]
			}
			if !wanted {
				continue
			}
			internal := config.ID + "-" + tool.Name
			if installed[internal].Function == nil {
				continue
			}
			external := externalToolName(display, tool.Name, internal)
			for run.external[external].Internal != "" {
				external = display + "__" + checksum(internal)
			}
			run.external[external] = toolRoute{
				ServerID: item.ID.String(), ServerName: item.Name, Internal: internal, Tool: tool.Name,
				Definition: cloneChatTool(installed[internal], external),
			}
			run.timeout[external] = time.Duration(item.Timeout) * time.Second
			for _, secret := range credential.Headers {
				if secret != "" {
					run.sensitive = append(run.sensitive, secret)
				}
			}
		}
	}
	if len(run.external) == 0 {
		_ = manager.Cleanup()
		return &RunTools{}, nil
	}
	return run, nil
}

func displayName(name string, id uuid.UUID) string {
	result := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, name)
	if result == "" || len(result) > 64 {
		result = id.String()[:8]
	}
	return result
}

func externalToolName(serverName, toolName, internal string) string {
	cleanTool := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, toolName)
	if cleanTool == "" {
		cleanTool = "tool"
	}
	name := serverName + "__" + cleanTool
	if len(name) > 128 {
		name = serverName + "__" + checksum(internal)
	}
	return name
}

func (r *RunTools) Tools() []schemas.ChatTool {
	if r == nil || len(r.external) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.external))
	for name := range r.external {
		names = append(names, name)
	}
	sort.Strings(names)
	tools := make([]schemas.ChatTool, 0, len(names))
	for _, name := range names {
		tools = append(tools, r.external[name].Definition)
	}
	return tools
}

func (r *RunTools) Execute(ctx context.Context, externalName, arguments string) ToolResult {
	if r == nil || r.manager == nil {
		return ToolResult{Success: false, Error: "tool is unavailable"}
	}
	route, ok := r.external[externalName]
	if !ok {
		return ToolResult{Success: false, Error: "tool is not allowed"}
	}
	result := ToolResult{ServerID: route.ServerID, ServerName: route.ServerName, Tool: route.Tool,
		ExternalToolName: externalName, Arguments: arguments}
	timeout := r.timeout[externalName]
	start := time.Now()
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	message, bifrostErr := r.manager.ExecuteChatTool(schemas.NewBifrostContext(callCtx, schemas.NoDeadline), &schemas.ChatAssistantMessageToolCall{
		ID:       schemas.Ptr("omniflux-mcp-call"),
		Function: schemas.ChatAssistantMessageToolCallFunction{Name: schemas.Ptr(route.Internal), Arguments: arguments},
	})
	result.DurationMS = int(time.Since(start).Milliseconds())
	if bifrostErr != nil {
		result.Success = false
		result.Error = sanitizeSensitiveText(bifrostMessage(bifrostErr), r.sensitive)
		return result
	}
	result.Success = true
	result.Result = truncateToolResult(chatMessageText(message))
	return result
}

func (r *RunTools) Cleanup() error {
	if r == nil || r.manager == nil {
		return nil
	}
	return r.manager.Cleanup()
}

func cloneChatTool(tool schemas.ChatTool, name string) schemas.ChatTool {
	if tool.Function == nil {
		return schemas.ChatTool{Type: schemas.ChatToolTypeFunction,
			Function: &schemas.ChatToolFunction{Name: name}}
	}
	function := *tool.Function
	function.Name = name
	tool.Function = &function
	return tool
}

func chatMessageText(message *schemas.ChatMessage) string {
	if message == nil || message.Content == nil || message.Content.ContentStr == nil {
		return ""
	}
	return *message.Content.ContentStr
}

func truncateToolResult(value string) string {
	if len(value) <= MaxToolResultBytes {
		return value
	}
	return value[:MaxToolResultBytes] + "\n\n[tool result truncated at 32 KB]"
}

func sanitizeSensitiveText(value string, sensitive []string) string {
	replacements := make([]string, 0, len(sensitive)*2)
	for _, item := range sensitive {
		replacements = append(replacements, item, "[redacted]")
	}
	return strings.NewReplacer(replacements...).Replace(value)
}

func bifrostMessage(err *schemas.BifrostError) string {
	if err == nil {
		return "tool execution failed"
	}
	if err.Error != nil && err.Error.Message != "" {
		return err.Error.Message
	}
	return err.GetErrorString()
}

func checksum(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:8]
}

// GetCredentials 解密存储凭据，仅在管理端保留未提供 auth 的 PATCH 语义时使用。
func (s *Service) GetCredentials(ctx context.Context, organizationID, id uuid.UUID) (string, Credentials, error) {
	record, credential, err := s.record(ctx, organizationID, id)
	if err != nil {
		return "", Credentials{}, err
	}
	return record.AuthType, credential, nil
}
