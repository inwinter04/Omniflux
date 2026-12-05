package dataplane

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/inwinter04/omniflux/internal/alerts"
	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/inwinter04/omniflux/internal/fx"
	"github.com/inwinter04/omniflux/internal/plugin"
)

// UpstreamQuotaItem 表示由授权上游供应商账户查询得到的归一化余额或套餐额度窗口。
type UpstreamQuotaItem struct {
	AccountID     string   `json:"account_id"`
	AccountName   string   `json:"account_name"`
	Provider      string   `json:"provider"`
	LabelKey      string   `json:"label_key"`
	Kind          string   `json:"kind"`
	PlanName      string   `json:"plan_name"`
	Remaining     *float64 `json:"remaining"`
	Total         *float64 `json:"total"`
	Used          *float64 `json:"used"`
	Unit          string   `json:"unit"`
	NextResetTime *int64   `json:"next_reset_time,omitempty"`
}

// Deps 是数据面处理器的依赖集合。
type Deps struct {
	Logger                *slog.Logger
	Pool                  *pgxpool.Pool
	Engine                *bifrostx.Engine
	FX                    *fx.Service
	APIKeyPepper          string
	MasterKey             []byte
	BudgetFailOpen        bool
	TrustedProxies        []netip.Prefix
	Alerts                *alerts.Service
	OnTransportError      func(providerKey string)
	QueryUpstreamBalances func(ctx context.Context, orgID, projectID uuid.UUID) ([]UpstreamQuotaItem, error)
	Streams               *StreamTracker
	Extensions            ExtensionInvoker

	rateLimiter   *rateLimiter
	concurrency   *concurrencyLimiter
	breaker       *CandidateBreaker
	affinity      *sessionAffinityStore
	responseCache *responseCacheStore
}

// ExtensionInvoker 是数据面对插件扩展点的最小依赖，避免引入完整插件服务。
type ExtensionInvoker interface {
	InvokeExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string,
		actorUserID *uuid.UUID, actorType string, payload any) ([]plugin.ExtensionResult, error)
}

// SetCircuitOpenAlert 装配熔断开启回调;回调先查候选组织,再写入隔离的告警事件。
func (d *Deps) SetCircuitOpenAlert(service *alerts.Service) {
	if service == nil {
		return
	}
	d.Breaker().OnCircuitOpen = func(ctx context.Context, candidateID string, failures int, cooldownUntil time.Time) {
		candidateUUID, err := uuid.Parse(candidateID)
		if err != nil {
			return
		}
		var orgID uuid.UUID
		err = d.Pool.QueryRow(ctx, `
			SELECT ms.organization_id
			FROM model_candidates mc
			JOIN model_services ms ON ms.id = mc.model_service_id
			WHERE mc.id = $1
		`, candidateUUID).Scan(&orgID)
		if err != nil {
			d.Logger.Warn("query circuit breaker alert organization failed", "candidate_id", candidateID, "error", err)
			return
		}
		event := alerts.Event{
			OrganizationID: orgID,
			EventType:      "circuit_breaker.open",
			Severity:       "critical",
			DedupeKey:      fmt.Sprintf("cb_open:%s:%d", candidateID, cooldownUntil.UnixMilli()),
			Title:          "Model candidate circuit opened",
			Summary: fmt.Sprintf("Candidate %s opened its circuit after %d failures and will cool down until %s.",
				candidateID, failures, cooldownUntil.UTC().Format(time.RFC3339)),
			Metadata: map[string]any{
				"candidate_id": candidateID, "failures": failures,
				"cooldown_until": cooldownUntil.UTC().Format(time.RFC3339),
			},
		}
		if err := service.Enqueue(ctx, event); err != nil {
			d.Logger.Warn("enqueue circuit breaker alert failed", "candidate_id", candidateID, "error", err)
		}
	}
}

// SetRateLimit 配置基础限流、候选短期熔断与粘性会话共享的 Redis 客户端。
func (d *Deps) SetRateLimit(client *redis.Client, limit int) {
	d.rateLimiter = newRateLimiter(client, limit)
	d.concurrency = newConcurrencyLimiter(client)
	d.breaker = NewCandidateBreaker(client)
	d.affinity = newSessionAffinityStore(client)
	d.responseCache = newResponseCacheStore(client, d.Logger)
}

// RateLimit 提供与 SetRateLimit 配套的 API Key 基础限流中间件。
func (d Deps) RateLimit(next http.Handler) http.Handler {
	if d.rateLimiter == nil {
		return next
	}
	return d.rateLimiter.middleware(next)
}

func (d *Deps) Breaker() *CandidateBreaker {
	if d.breaker == nil {
		d.breaker = NewCandidateBreaker(nil)
	}
	return d.breaker
}

func (d *Deps) Affinity() *sessionAffinityStore {
	if d.affinity == nil {
		d.affinity = newSessionAffinityStore(nil)
	}
	return d.affinity
}

func (d *Deps) fxRatesSnapshot() map[string]float64 {
	if d.FX != nil {
		return d.FX.Snapshot()
	}
	return (&fx.Service{}).Snapshot()
}

type apiErrorOptions struct {
	Type      string
	Reason    string
	Param     string
	Params    map[string]any
	Detail    string
	RequestID string
}

type apiErrorObject struct {
	Type      string         `json:"type"`
	Code      string         `json:"code"`
	Reason    string         `json:"reason"`
	Message   string         `json:"message"`
	Param     string         `json:"param,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
	Detail    string         `json:"detail,omitempty"`
	RequestID string         `json:"request_id"`
}

type apiErrorEnvelope struct {
	Error apiErrorObject `json:"error"`
}

func errorTypeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusConflict:
		return "conflict_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusBadGateway:
		return "upstream_error"
	case http.StatusGatewayTimeout:
		return "timeout_error"
	default:
		return "server_error"
	}
}

func newAPIErrorObject(status int, code, message string, options apiErrorOptions) apiErrorObject {
	reason := options.Reason
	if reason == "" {
		reason = code
	}
	requestID := options.RequestID
	if requestID == "" {
		requestID = uuid.NewString()
	}
	errorType := options.Type
	if errorType == "" {
		errorType = errorTypeForStatus(status)
	}
	return apiErrorObject{
		Type:      errorType,
		Code:      code,
		Reason:    reason,
		Message:   message,
		Param:     options.Param,
		Params:    options.Params,
		Detail:    options.Detail,
		RequestID: requestID,
	}
}

func writeErrorObject(w http.ResponseWriter, status int, errObj apiErrorObject) {
	if errObj.RequestID != "" {
		w.Header().Set("X-Request-ID", errObj.RequestID)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiErrorEnvelope{Error: errObj})
}

// apiError 按 OpenAI 兼容格式返回数据面错误并携带稳定 code/reason 与 X-Request-ID。
func apiError(w http.ResponseWriter, status int, code, message string, opts ...apiErrorOptions) {
	var option apiErrorOptions
	if len(opts) > 0 {
		option = opts[0]
	}
	writeErrorObject(w, status, newAPIErrorObject(status, code, message, option))
}

func apiErrorEvent(status int, code, message, requestID string, opts ...apiErrorOptions) []byte {
	var option apiErrorOptions
	if len(opts) > 0 {
		option = opts[0]
	}
	if option.RequestID == "" {
		option.RequestID = requestID
	}
	payload, err := json.Marshal(apiErrorEnvelope{Error: newAPIErrorObject(status, code, message, option)})
	if err != nil {
		return []byte(`{"error":{"type":"server_error","code":"internal_error","reason":"internal_error","message":"Internal error."}}`)
	}
	return payload
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
