package httpx

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/alerts"
	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/vault"
)

type alertRulesResponse struct {
	BudgetSoftEnabled            bool      `json:"budget_soft_enabled"`
	BudgetHardEnabled            bool      `json:"budget_hard_enabled"`
	ProviderUnhealthyEnabled     bool      `json:"provider_unhealthy_enabled"`
	ProviderUnhealthyConsecutive int       `json:"provider_unhealthy_consecutive"`
	ProxyFailoverEnabled         bool      `json:"proxy_failover_enabled"`
	CircuitBreakerEnabled        bool      `json:"circuit_breaker_enabled"`
	UpstreamLowBalanceEnabled    bool      `json:"upstream_low_balance_enabled"`
	UpstreamLowBalanceThreshold  string    `json:"upstream_low_balance_threshold"`
	CostAnomalyEnabled           bool      `json:"cost_anomaly_enabled"`
	CostAnomalyMultiplier        float64   `json:"cost_anomaly_multiplier"`
	CostAnomalyMinAmount         float64   `json:"cost_anomaly_min_amount"`
	BudgetForecastEnabled        bool      `json:"budget_forecast_enabled"`
	BudgetForecastPercent        int       `json:"budget_forecast_percent"`
	UpdatedAt                    time.Time `json:"updated_at"`
}

type updateAlertRulesRequest struct {
	BudgetSoftEnabled            *bool    `json:"budget_soft_enabled"`
	BudgetHardEnabled            *bool    `json:"budget_hard_enabled"`
	ProviderUnhealthyEnabled     *bool    `json:"provider_unhealthy_enabled"`
	ProviderUnhealthyConsecutive *int     `json:"provider_unhealthy_consecutive"`
	ProxyFailoverEnabled         *bool    `json:"proxy_failover_enabled"`
	CircuitBreakerEnabled        *bool    `json:"circuit_breaker_enabled"`
	UpstreamLowBalanceEnabled    *bool    `json:"upstream_low_balance_enabled"`
	UpstreamLowBalanceThreshold  *string  `json:"upstream_low_balance_threshold"`
	CostAnomalyEnabled           *bool    `json:"cost_anomaly_enabled"`
	CostAnomalyMultiplier        *float64 `json:"cost_anomaly_multiplier"`
	CostAnomalyMinAmount         *float64 `json:"cost_anomaly_min_amount"`
	BudgetForecastEnabled        *bool    `json:"budget_forecast_enabled"`
	BudgetForecastPercent        *int     `json:"budget_forecast_percent"`
}

type alertChannelResponse struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ChannelType string    `json:"channel_type"`
	Enabled     bool      `json:"enabled"`
	Target      string    `json:"target"`
	HasSecret   bool      `json:"has_secret"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type createAlertChannelRequest struct {
	Name        string `json:"name"`
	ChannelType string `json:"channel_type"`
	Enabled     bool   `json:"enabled"`
	Target      string `json:"target"`
	Secret      string `json:"secret,omitempty"`
}

type updateAlertChannelRequest struct {
	Name    *string `json:"name,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
	Target  *string `json:"target,omitempty"`
	Secret  *string `json:"secret,omitempty"`
}

type alertDeliveryResponse struct {
	ID          string     `json:"id"`
	EventType   string     `json:"event_type"`
	Severity    string     `json:"severity"`
	State       string     `json:"state"`
	Attempts    int        `json:"attempts"`
	MaxAttempts int        `json:"max_attempts"`
	ChannelID   string     `json:"channel_id"`
	ChannelName string     `json:"channel_name"`
	LastError   *string    `json:"last_error"`
	SentAt      *time.Time `json:"sent_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

func channelResponse(id, orgID uuid.UUID, name, channelType, target string, enabled bool,
	hasSecret bool, createdAt, updatedAt time.Time) alertChannelResponse {
	return alertChannelResponse{
		ID: id.String(), Name: name, ChannelType: channelType, Enabled: enabled,
		Target: alerts.SanitizeSensitiveText(target), HasSecret: hasSecret, CreatedAt: createdAt, UpdatedAt: updatedAt,
	}
}

// AlertRules returns the effective organization rules, including defaults before first save.
func (d ServerDeps) AlertRules(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requireAnyPermission(w, principal, auth.PermBudgetRead, auth.PermOrgRead) != nil {
		return
	}
	rules, err := d.Alerts.GetRules(r.Context(), principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_RULES_LIST_FAILED", "failed-to-query-alert-rules", nil)
		return
	}
	adminOK(w, alertRulesResponse{
		BudgetSoftEnabled:            rules.BudgetSoftEnabled,
		BudgetHardEnabled:            rules.BudgetHardEnabled,
		ProviderUnhealthyEnabled:     rules.ProviderUnhealthyEnabled,
		ProviderUnhealthyConsecutive: rules.ProviderUnhealthyConsecutive,
		ProxyFailoverEnabled:         rules.ProxyFailoverEnabled,
		CircuitBreakerEnabled:        rules.CircuitBreakerEnabled,
		UpstreamLowBalanceEnabled:    rules.UpstreamLowBalanceEnabled,
		UpstreamLowBalanceThreshold:  rules.UpstreamLowBalanceThreshold,
		CostAnomalyEnabled:           rules.CostAnomalyEnabled,
		CostAnomalyMultiplier:        rules.CostAnomalyMultiplier,
		CostAnomalyMinAmount:         rules.CostAnomalyMinAmount,
		BudgetForecastEnabled:        rules.BudgetForecastEnabled,
		BudgetForecastPercent:        rules.BudgetForecastPercent,
		UpdatedAt:                    rules.UpdatedAt,
	})
}

// UpdateAlertRules replaces the organization's rule set and writes an audited snapshot.
func (d ServerDeps) UpdateAlertRules(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body updateAlertRulesRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	current, err := d.Alerts.GetRules(r.Context(), principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_RULES_UPDATE_FAILED", "failed-to-update-alert-rules", nil)
		return
	}
	next := current
	if body.BudgetSoftEnabled != nil {
		next.BudgetSoftEnabled = *body.BudgetSoftEnabled
	}
	if body.BudgetHardEnabled != nil {
		next.BudgetHardEnabled = *body.BudgetHardEnabled
	}
	if body.ProviderUnhealthyEnabled != nil {
		next.ProviderUnhealthyEnabled = *body.ProviderUnhealthyEnabled
	}
	if body.ProviderUnhealthyConsecutive != nil {
		next.ProviderUnhealthyConsecutive = *body.ProviderUnhealthyConsecutive
	}
	if body.ProxyFailoverEnabled != nil {
		next.ProxyFailoverEnabled = *body.ProxyFailoverEnabled
	}
	if body.CircuitBreakerEnabled != nil {
		next.CircuitBreakerEnabled = *body.CircuitBreakerEnabled
	}
	if body.UpstreamLowBalanceEnabled != nil {
		next.UpstreamLowBalanceEnabled = *body.UpstreamLowBalanceEnabled
	}
	if body.UpstreamLowBalanceThreshold != nil {
		next.UpstreamLowBalanceThreshold = strings.TrimSpace(*body.UpstreamLowBalanceThreshold)
	}
	if body.CostAnomalyEnabled != nil {
		next.CostAnomalyEnabled = *body.CostAnomalyEnabled
	}
	if body.CostAnomalyMultiplier != nil {
		next.CostAnomalyMultiplier = *body.CostAnomalyMultiplier
	}
	if body.CostAnomalyMinAmount != nil {
		next.CostAnomalyMinAmount = *body.CostAnomalyMinAmount
	}
	if body.BudgetForecastEnabled != nil {
		next.BudgetForecastEnabled = *body.BudgetForecastEnabled
	}
	if body.BudgetForecastPercent != nil {
		next.BudgetForecastPercent = *body.BudgetForecastPercent
	}
	if next.ProviderUnhealthyConsecutive < 1 {
		adminError(w, http.StatusBadRequest, "ALERT_RULES_INVALID", "provider-unhealthy-consecutive-must-be-at-least-1", nil)
		return
	}
	if _, err := parseBudgetAmount(next.UpstreamLowBalanceThreshold); err != nil {
		adminError(w, http.StatusBadRequest, "ALERT_RULES_INVALID", "upstream-low-balance-threshold-must-be-a-non-negative-decimal", nil)
		return
	}
	if math.IsNaN(next.CostAnomalyMultiplier) || math.IsInf(next.CostAnomalyMultiplier, 0) ||
		next.CostAnomalyMultiplier < 1.1 || next.CostAnomalyMultiplier > 100 {
		adminError(w, http.StatusBadRequest, "ALERT_RULES_INVALID", "cost-anomaly-multiplier-must-be-between-1.1-and-100", nil)
		return
	}
	minAmount, minErr := parseBudgetAmount(strconv.FormatFloat(next.CostAnomalyMinAmount, 'f', -1, 64))
	if math.IsNaN(next.CostAnomalyMinAmount) || math.IsInf(next.CostAnomalyMinAmount, 0) ||
		minErr != nil || minAmount.Sign() < 0 {
		adminError(w, http.StatusBadRequest, "ALERT_RULES_INVALID", "cost-anomaly-min-amount-must-be-non-negative", nil)
		return
	}
	if next.BudgetForecastPercent < 50 || next.BudgetForecastPercent > 200 {
		adminError(w, http.StatusBadRequest, "ALERT_RULES_INVALID", "budget-forecast-percent-must-be-between-50-and-200", nil)
		return
	}
	saved, err := d.Alerts.UpdateRules(r.Context(), principal.OrganizationID, next, principal.UserID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_RULES_UPDATE_FAILED", "failed-to-update-alert-rules", nil)
		return
	}
	adminOK(w, alertRulesResponse{
		BudgetSoftEnabled:            saved.BudgetSoftEnabled,
		BudgetHardEnabled:            saved.BudgetHardEnabled,
		ProviderUnhealthyEnabled:     saved.ProviderUnhealthyEnabled,
		ProviderUnhealthyConsecutive: saved.ProviderUnhealthyConsecutive,
		ProxyFailoverEnabled:         saved.ProxyFailoverEnabled,
		CircuitBreakerEnabled:        saved.CircuitBreakerEnabled,
		UpstreamLowBalanceEnabled:    saved.UpstreamLowBalanceEnabled,
		UpstreamLowBalanceThreshold:  saved.UpstreamLowBalanceThreshold,
		CostAnomalyEnabled:           saved.CostAnomalyEnabled,
		CostAnomalyMultiplier:        saved.CostAnomalyMultiplier,
		CostAnomalyMinAmount:         saved.CostAnomalyMinAmount,
		BudgetForecastEnabled:        saved.BudgetForecastEnabled,
		BudgetForecastPercent:        saved.BudgetForecastPercent,
		UpdatedAt:                    saved.UpdatedAt,
	})
}

// AlertChannels lists channels for the current organization. Channel secrets never leave the database.
func (d ServerDeps) AlertChannels(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requireAnyPermission(w, principal, auth.PermBudgetRead, auth.PermOrgRead) != nil {
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, name, channel_type, enabled, target, secret_ciphertext IS NOT NULL,
		       created_at, updated_at
		FROM alert_channels
		WHERE organization_id = $1
		ORDER BY created_at DESC, id DESC
	`, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_LIST_FAILED", "failed-to-query-alert-channels", nil)
		return
	}
	defer rows.Close()
	list := []alertChannelResponse{}
	for rows.Next() {
		var id uuid.UUID
		var name, channelType, target string
		var enabled, hasSecret bool
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &name, &channelType, &enabled, &target, &hasSecret, &createdAt, &updatedAt); err != nil {
			d.Logger.Error("scan alert channel failed", "error", err)
			adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_LIST_FAILED", "failed-to-query-alert-channels", nil)
			return
		}
		list = append(list, channelResponse(id, principal.OrganizationID, name, channelType, target, enabled, hasSecret, createdAt, updatedAt))
	}
	if err := rows.Err(); err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_LIST_FAILED", "failed-to-query-alert-channels", nil)
		return
	}
	adminOK(w, list)
}

func validateAlertChannelTarget(channelType, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	if channelType == "email" {
		for _, part := range strings.Split(target, ",") {
			address, err := mail.ParseAddress(strings.TrimSpace(part))
			if err != nil || address.Address == "" {
				return false
			}
		}
		return true
	}
	if channelType == "webhook" || channelType == "dingtalk" || channelType == "feishu" ||
		channelType == "wecom" || channelType == "slack" {
		parsed, err := url.Parse(target)
		return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
	}
	return false
}

// alertChannelSecretSupported 表示该渠道机器人支持加签;企业微信和 Slack 官方协议不提供加签参数。
func alertChannelSecretSupported(channelType string) bool {
	return channelType == "webhook" || channelType == "dingtalk" || channelType == "feishu"
}

// CreateAlertChannel stores the target and optionally an encrypted webhook signing secret.
func (d ServerDeps) CreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body createAlertChannelRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.ChannelType = strings.TrimSpace(body.ChannelType)
	body.Target = strings.TrimSpace(body.Target)
	if body.Name == "" || !validateAlertChannelTarget(body.ChannelType, body.Target) {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID", "alert-channel-name-or-target-is-invalid", nil)
		return
	}
	if !alertChannelSecretSupported(body.ChannelType) && body.Secret != "" {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_SECRET_UNSUPPORTED", "secret-is-not-supported-for-this-channel-type", nil)
		return
	}
	channelID := uuid.New()
	var ciphertext []byte
	if body.Secret != "" {
		encrypted, err := vault.Encrypt(d.MasterKey, []byte(body.Secret))
		if err != nil {
			adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_CREATE_FAILED", "failed-to-create-the-alert-channel", nil)
			return
		}
		ciphertext = encrypted
	}
	err := pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO alert_channels(id, organization_id, name, channel_type, enabled, target, secret_ciphertext)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
		`, channelID, principal.OrganizationID, body.Name, body.ChannelType, body.Enabled,
			body.Target, ciphertext); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
			"alert.channel_created", "alert_channel", channelID.String(), nil, map[string]any{
				"name": body.Name, "channel_type": body.ChannelType,
				"enabled": body.Enabled, "has_secret": body.Secret != "",
				"target": alerts.SanitizeSensitiveText(body.Target),
			})
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_CREATE_FAILED", "failed-to-create-the-alert-channel", nil)
		return
	}
	adminOK(w, map[string]string{"id": channelID.String()})
}

// UpdateAlertChannel modifies metadata; omitted secret keeps it, empty string clears it.
func (d ServerDeps) UpdateAlertChannel(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body updateAlertChannelRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	channelID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID_ID", "invalid-alert-channel-id", nil)
		return
	}
	var oldName, channelType, oldTarget string
	var oldEnabled, oldHasSecret bool
	err = d.Pool.QueryRow(r.Context(), `
		SELECT name, channel_type, enabled, target, secret_ciphertext IS NOT NULL
		FROM alert_channels WHERE id = $1 AND organization_id = $2
	`, channelID, principal.OrganizationID).Scan(&oldName, &channelType, &oldEnabled, &oldTarget, &oldHasSecret)
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "ALERT_CHANNEL_NOT_FOUND", "alert-channel-does-not-exist-or-does", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_UPDATE_FAILED", "failed-to-update-the-alert-channel", nil)
		return
	}

	if !alertChannelSecretSupported(channelType) && body.Secret != nil && *body.Secret != "" {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_SECRET_UNSUPPORTED", "secret-is-not-supported-for-this-channel-type", nil)
		return
	}

	newName, newEnabled, newTarget := oldName, oldEnabled, oldTarget
	if body.Name != nil {
		newName = strings.TrimSpace(*body.Name)
	}
	if body.Enabled != nil {
		newEnabled = *body.Enabled
	}
	sanitizedExistingTarget := alerts.SanitizeSensitiveText(oldTarget)
	if body.Target != nil {
		submittedTarget := strings.TrimSpace(*body.Target)
		// 前端只能拿到脱敏后的 target;未实际修改时必须保留数据库原始 URL。
		if submittedTarget != sanitizedExistingTarget {
			if !validateAlertChannelTarget(channelType, submittedTarget) {
				adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID", "alert-channel-name-or-target-is-invalid", nil)
				return
			}
			newTarget = submittedTarget
		}
	}
	if newName == "" {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID", "alert-channel-name-or-target-is-invalid", nil)
		return
	}

	var ciphertext []byte
	hasSecret := oldHasSecret
	if body.Secret != nil {
		if *body.Secret == "" {
			hasSecret = false
		} else {
			encrypted, encErr := vault.Encrypt(d.MasterKey, []byte(*body.Secret))
			if encErr != nil {
				adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_UPDATE_FAILED", "failed-to-update-the-alert-channel", nil)
				return
			}
			ciphertext = encrypted
			hasSecret = true
		}
	}

	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		replaceSecret := body.Secret != nil && *body.Secret != ""
		clearSecret := body.Secret != nil && *body.Secret == ""
		if _, err := tx.Exec(r.Context(), `
			UPDATE alert_channels
			SET name = $3, enabled = $4, target = $5,
			    secret_ciphertext = CASE
			      WHEN $6 THEN $7
			      WHEN $8 THEN NULL
			      ELSE secret_ciphertext
			    END,
			    updated_at = now()
			WHERE id = $1 AND organization_id = $2
		`, channelID, principal.OrganizationID, newName, newEnabled, newTarget,
			replaceSecret, ciphertext, clearSecret); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
			"alert.channel_updated", "alert_channel", channelID.String(), map[string]any{
				"name": oldName, "enabled": oldEnabled,
				"target": alerts.SanitizeSensitiveText(oldTarget), "has_secret": oldHasSecret,
			}, map[string]any{
				"name": newName, "enabled": newEnabled,
				"target": alerts.SanitizeSensitiveText(newTarget), "has_secret": hasSecret,
			})
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_UPDATE_FAILED", "failed-to-update-the-alert-channel", nil)
		return
	}

	adminOK(w, nil)
}

// DeleteAlertChannel removes the channel and cascades to its outbox rows.
func (d ServerDeps) DeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	channelID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID_ID", "invalid-alert-channel-id", nil)
		return
	}
	var name, channelType, target string
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `
			DELETE FROM alert_channels WHERE id = $1 AND organization_id = $2
			RETURNING name, channel_type, target
		`, channelID, principal.OrganizationID).Scan(&name, &channelType, &target); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
			"alert.channel_deleted", "alert_channel", channelID.String(), map[string]any{
				"name": name, "channel_type": channelType,
				"target": alerts.SanitizeSensitiveText(target),
			}, nil)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "ALERT_CHANNEL_NOT_FOUND", "alert-channel-does-not-exist-or-does", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_CHANNEL_DELETE_FAILED", "failed-to-delete-the-alert-channel", nil)
		return
	}
	adminOK(w, nil)
}

// TestAlertChannel performs a real delivery attempt and returns the actual error when it fails.
func (d ServerDeps) TestAlertChannel(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	channelID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "ALERT_CHANNEL_INVALID_ID", "invalid-alert-channel-id", nil)
		return
	}
	if err := d.Alerts.SendTestChannel(r.Context(), principal.OrganizationID, channelID, principal.UserID); err != nil {
		adminError(w, http.StatusBadGateway, "ALERT_CHANNEL_TEST_FAILED", "alert-channel-test-delivery-failed", nil, alerts.SanitizeDetail(err.Error()))
		return
	}
	adminOK(w, nil)
}

// AlertDeliveries returns the latest 100 outbox rows with sanitized delivery metadata only.
func (d ServerDeps) AlertDeliveries(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requireAnyPermission(w, principal, auth.PermBudgetRead, auth.PermOrgRead) != nil {
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT o.id, o.event_type, o.severity, o.state, o.attempts, o.max_attempts,
		       o.channel_id, c.name, o.last_error, o.sent_at, o.created_at
		FROM alert_outbox o
		JOIN alert_channels c ON c.id = o.channel_id
		WHERE o.organization_id = $1
		ORDER BY o.created_at DESC
		LIMIT 100
	`, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_DELIVERY_LIST_FAILED", "failed-to-query-alert-deliveries", nil)
		return
	}
	defer rows.Close()
	list := []alertDeliveryResponse{}
	for rows.Next() {
		var item alertDeliveryResponse
		var id, channelID uuid.UUID
		var lastError *string
		if err := rows.Scan(&id, &item.EventType, &item.Severity, &item.State, &item.Attempts,
			&item.MaxAttempts, &channelID, &item.ChannelName, &lastError, &item.SentAt, &item.CreatedAt); err != nil {
			d.Logger.Error("scan alert delivery failed", "error", err)
			adminError(w, http.StatusInternalServerError, "ALERT_DELIVERY_LIST_FAILED", "failed-to-query-alert-deliveries", nil)
			return
		}
		item.ID = id.String()
		item.ChannelID = channelID.String()
		if lastError != nil {
			sanitized := alerts.SanitizeDetail(*lastError)
			lastError = &sanitized
		}
		item.LastError = lastError
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		adminError(w, http.StatusInternalServerError, "ALERT_DELIVERY_LIST_FAILED", "failed-to-query-alert-deliveries", nil)
		return
	}
	adminOK(w, list)
}

// mustAuditJSON marshals known-safe snapshot fields; malformed values cannot leak because they never include secrets.
func mustAuditJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return data
}
