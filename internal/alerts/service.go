package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/inwinter04/omniflux/internal/infra"
	mailx "github.com/inwinter04/omniflux/internal/mail"
	"github.com/inwinter04/omniflux/internal/vault"
)

// Event 是业务侧产生的通知事件;metadata 只能携带脱敏后的字段。
type Event struct {
	OrganizationID uuid.UUID
	EventType      string
	Severity       string
	DedupeKey      string
	Title          string
	Summary        string
	Metadata       map[string]any
}

// Rules 是每个组织的主动告警开关;组织还没有配置行时使用默认规则。
type Rules struct {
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
	UpdatedBy                    *string   `json:"updated_by"`
	UpdatedAt                    time.Time `json:"updated_at"`
}

// Channel 是投递目标;secret 只在服务内部解密,永远不进入 API 响应。
type Channel struct {
	ID             uuid.UUID `json:"id"`
	OrganizationID uuid.UUID `json:"organization_id"`
	Name           string    `json:"name"`
	ChannelType    string    `json:"channel_type"`
	Enabled        bool      `json:"enabled"`
	Target         string    `json:"target"`
	HasSecret      bool      `json:"has_secret"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type outboxItem struct {
	ID          uuid.UUID
	ChannelID   uuid.UUID
	EventType   string
	Severity    string
	DedupeKey   string
	Title       string
	Summary     string
	Metadata    json.RawMessage
	Attempts    int
	MaxAttempts int
	CreatedAt   time.Time

	channel Channel
}

// Service 维护事务性告警 Outbox,并用 PostgreSQL advisory lock 保证多副本只有一个分发者。
type Service struct {
	pool       *pgxpool.Pool
	mailer     mailx.Sender
	masterKey  []byte
	logger     *slog.Logger
	httpClient *http.Client
}

func NewService(pool *pgxpool.Pool, mailer mailx.Sender, masterKey []byte, logger *slog.Logger) *Service {
	return &Service{
		pool:       pool,
		mailer:     mailer,
		masterKey:  masterKey,
		logger:     logger,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

func defaultRules() Rules {
	return Rules{
		BudgetSoftEnabled:            true,
		BudgetHardEnabled:            true,
		ProviderUnhealthyEnabled:     true,
		ProviderUnhealthyConsecutive: 3,
		ProxyFailoverEnabled:         true,
		CircuitBreakerEnabled:        true,
		UpstreamLowBalanceEnabled:    false,
		UpstreamLowBalanceThreshold:  "10.00000000",
		CostAnomalyEnabled:           false,
		CostAnomalyMultiplier:        3.0,
		CostAnomalyMinAmount:         1,
		BudgetForecastEnabled:        true,
		BudgetForecastPercent:        100,
	}
}

// GetRules 读取规则;组织尚未配置时返回默认值,不写入数据库。
func (s *Service) GetRules(ctx context.Context, orgID uuid.UUID) (Rules, error) {
	var rules Rules
	err := s.pool.QueryRow(ctx, `
		SELECT budget_soft_enabled, budget_hard_enabled,
		       provider_unhealthy_enabled, provider_unhealthy_consecutive,
		       proxy_failover_enabled, circuit_breaker_enabled,
		       upstream_low_balance_enabled, upstream_low_balance_threshold::text,
		       cost_anomaly_enabled, cost_anomaly_multiplier::float8,
		       cost_anomaly_min_amount::float8, budget_forecast_enabled,
		       budget_forecast_percent, updated_by::text, updated_at
		FROM alert_rules WHERE organization_id = $1
	`, orgID).Scan(
		&rules.BudgetSoftEnabled, &rules.BudgetHardEnabled,
		&rules.ProviderUnhealthyEnabled, &rules.ProviderUnhealthyConsecutive,
		&rules.ProxyFailoverEnabled, &rules.CircuitBreakerEnabled,
		&rules.UpstreamLowBalanceEnabled, &rules.UpstreamLowBalanceThreshold,
		&rules.CostAnomalyEnabled, &rules.CostAnomalyMultiplier,
		&rules.CostAnomalyMinAmount, &rules.BudgetForecastEnabled,
		&rules.BudgetForecastPercent, &rules.UpdatedBy, &rules.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultRules(), nil
	}
	return rules, err
}

// UpdateRules atomically upserts rules and writes a complete before/after audit snapshot.
func (s *Service) UpdateRules(ctx context.Context, orgID uuid.UUID, rules Rules, updatedBy uuid.UUID) (Rules, error) {
	if rules.ProviderUnhealthyConsecutive < 1 {
		return Rules{}, errors.New("provider unhealthy consecutive must be at least 1")
	}
	if rules.CostAnomalyMultiplier < 1.1 || rules.CostAnomalyMultiplier > 100 ||
		math.IsNaN(rules.CostAnomalyMultiplier) || math.IsInf(rules.CostAnomalyMultiplier, 0) {
		return Rules{}, errors.New("cost anomaly multiplier must be between 1.1 and 100")
	}
	if rules.CostAnomalyMinAmount < 0 ||
		math.IsNaN(rules.CostAnomalyMinAmount) || math.IsInf(rules.CostAnomalyMinAmount, 0) {
		return Rules{}, errors.New("cost anomaly min amount must be non-negative")
	}
	if rules.BudgetForecastPercent < 50 || rules.BudgetForecastPercent > 200 {
		return Rules{}, errors.New("budget forecast percent must be between 50 and 200")
	}
	var updatedByAny any
	if updatedBy != uuid.Nil {
		updatedByAny = updatedBy
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		current := defaultRules()
		err := tx.QueryRow(ctx, `
			SELECT budget_soft_enabled, budget_hard_enabled,
			       provider_unhealthy_enabled, provider_unhealthy_consecutive,
			       proxy_failover_enabled, circuit_breaker_enabled,
			       upstream_low_balance_enabled, upstream_low_balance_threshold::text,
			       cost_anomaly_enabled, cost_anomaly_multiplier::float8,
			       cost_anomaly_min_amount::float8, budget_forecast_enabled,
			       budget_forecast_percent, updated_by::text, updated_at
			FROM alert_rules WHERE organization_id = $1
		`, orgID).Scan(
			&current.BudgetSoftEnabled, &current.BudgetHardEnabled,
			&current.ProviderUnhealthyEnabled, &current.ProviderUnhealthyConsecutive,
			&current.ProxyFailoverEnabled, &current.CircuitBreakerEnabled,
			&current.UpstreamLowBalanceEnabled, &current.UpstreamLowBalanceThreshold,
			&current.CostAnomalyEnabled, &current.CostAnomalyMultiplier,
			&current.CostAnomalyMinAmount, &current.BudgetForecastEnabled,
			&current.BudgetForecastPercent, &current.UpdatedBy, &current.UpdatedAt,
		)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		var updatedAt time.Time
		err = tx.QueryRow(ctx, `
			INSERT INTO alert_rules(
				organization_id, budget_soft_enabled, budget_hard_enabled,
				provider_unhealthy_enabled, provider_unhealthy_consecutive,
				proxy_failover_enabled, circuit_breaker_enabled,
				upstream_low_balance_enabled, upstream_low_balance_threshold,
				cost_anomaly_enabled, cost_anomaly_multiplier,
				cost_anomaly_min_amount, budget_forecast_enabled,
				budget_forecast_percent, updated_by, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,now())
			ON CONFLICT (organization_id) DO UPDATE SET
				budget_soft_enabled = EXCLUDED.budget_soft_enabled,
				budget_hard_enabled = EXCLUDED.budget_hard_enabled,
				provider_unhealthy_enabled = EXCLUDED.provider_unhealthy_enabled,
				provider_unhealthy_consecutive = EXCLUDED.provider_unhealthy_consecutive,
				proxy_failover_enabled = EXCLUDED.proxy_failover_enabled,
				circuit_breaker_enabled = EXCLUDED.circuit_breaker_enabled,
				upstream_low_balance_enabled = EXCLUDED.upstream_low_balance_enabled,
				upstream_low_balance_threshold = EXCLUDED.upstream_low_balance_threshold,
				cost_anomaly_enabled = EXCLUDED.cost_anomaly_enabled,
				cost_anomaly_multiplier = EXCLUDED.cost_anomaly_multiplier,
				cost_anomaly_min_amount = EXCLUDED.cost_anomaly_min_amount,
				budget_forecast_enabled = EXCLUDED.budget_forecast_enabled,
				budget_forecast_percent = EXCLUDED.budget_forecast_percent,
				updated_by = EXCLUDED.updated_by,
				updated_at = now()
			RETURNING updated_at
		`, orgID, rules.BudgetSoftEnabled, rules.BudgetHardEnabled,
			rules.ProviderUnhealthyEnabled, rules.ProviderUnhealthyConsecutive,
			rules.ProxyFailoverEnabled, rules.CircuitBreakerEnabled,
			rules.UpstreamLowBalanceEnabled, rules.UpstreamLowBalanceThreshold,
			rules.CostAnomalyEnabled, rules.CostAnomalyMultiplier,
			rules.CostAnomalyMinAmount, rules.BudgetForecastEnabled,
			rules.BudgetForecastPercent, updatedByAny).Scan(&updatedAt)
		if err != nil {
			return err
		}

		rules.UpdatedBy = ptrOrNil(updatedBy)
		rules.UpdatedAt = updatedAt
		before := rulesAuditState(current)
		after := rulesAuditState(rules)
		_, err = tx.Exec(ctx, `
			INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, before_state, after_state)
			VALUES ($1,$2,'user','alert.rules_updated','alert_rules',$3,$4,$5)
		`, orgID, updatedBy, orgID.String(), mustJSON(before), mustJSON(after))
		return err
	})
	if err != nil {
		return Rules{}, err
	}
	return rules, nil
}

func rulesAuditState(rules Rules) map[string]any {
	return map[string]any{
		"budget_soft_enabled":            rules.BudgetSoftEnabled,
		"budget_hard_enabled":            rules.BudgetHardEnabled,
		"provider_unhealthy_enabled":     rules.ProviderUnhealthyEnabled,
		"provider_unhealthy_consecutive": rules.ProviderUnhealthyConsecutive,
		"proxy_failover_enabled":         rules.ProxyFailoverEnabled,
		"circuit_breaker_enabled":        rules.CircuitBreakerEnabled,
		"upstream_low_balance_enabled":   rules.UpstreamLowBalanceEnabled,
		"upstream_low_balance_threshold": rules.UpstreamLowBalanceThreshold,
		"cost_anomaly_enabled":           rules.CostAnomalyEnabled,
		"cost_anomaly_multiplier":        rules.CostAnomalyMultiplier,
		"cost_anomaly_min_amount":        rules.CostAnomalyMinAmount,
		"budget_forecast_enabled":        rules.BudgetForecastEnabled,
		"budget_forecast_percent":        rules.BudgetForecastPercent,
	}
}

func eventEnabled(rules Rules, eventType string) bool {
	switch eventType {
	case "budget.soft_threshold":
		return rules.BudgetSoftEnabled
	case "budget.hard_exceeded":
		return rules.BudgetHardEnabled
	case "provider.unhealthy":
		return rules.ProviderUnhealthyEnabled
	case "proxy.failover":
		return rules.ProxyFailoverEnabled
	case "circuit_breaker.open":
		return rules.CircuitBreakerEnabled
	case "provider.low_balance":
		return rules.UpstreamLowBalanceEnabled
	case "budget.forecast_exceeded":
		return rules.BudgetForecastEnabled
	case "cost.anomaly_detected":
		return rules.CostAnomalyEnabled
	default:
		return false
	}
}

// Enqueue 依据规则开关与启用渠道写入事务性通知箱;唯一键保证并发探测只保留一条任务。
func (s *Service) Enqueue(ctx context.Context, event Event) error {
	// 入口统一脱敏标题和摘要,防止业务侧误带凭据或正文片段进入投递内容。
	event.Title = SanitizeSensitiveText(event.Title)
	event.Summary = SanitizeSensitiveText(event.Summary)

	if event.OrganizationID == uuid.Nil {
		return errors.New("alert organization is required")
	}
	rules, err := s.GetRules(ctx, event.OrganizationID)
	if err != nil {
		return fmt.Errorf("load alert rules: %w", err)
	}
	if !eventEnabled(rules, event.EventType) {
		return nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, organization_id, name, channel_type, enabled, target,
		       secret_ciphertext IS NOT NULL, created_at, updated_at
		FROM alert_channels
		WHERE organization_id = $1 AND enabled
		ORDER BY created_at, id
	`, event.OrganizationID)
	if err != nil {
		return fmt.Errorf("load alert channels: %w", err)
	}
	channels := make([]Channel, 0)
	for rows.Next() {
		var channel Channel
		var ciphertextExists bool
		if err := rows.Scan(&channel.ID, &channel.OrganizationID, &channel.Name,
			&channel.ChannelType, &channel.Enabled, &channel.Target,
			&ciphertextExists, &channel.CreatedAt, &channel.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		channel.HasSecret = ciphertextExists
		channels = append(channels, channel)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	metadata, err := json.Marshal(metadataWhitelist(event.EventType, event.Metadata))
	if err != nil {
		return fmt.Errorf("encode alert metadata: %w", err)
	}
	for _, channel := range channels {
		_, err := s.pool.Exec(ctx, `
			INSERT INTO alert_outbox(
				id, organization_id, channel_id, event_type, severity, dedupe_key,
				title, summary, metadata
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (channel_id, dedupe_key) DO NOTHING
		`, uuid.New(), event.OrganizationID, channel.ID, event.EventType, event.Severity,
			event.DedupeKey, event.Title, event.Summary, metadata)
		if err != nil {
			return fmt.Errorf("enqueue alert for channel %s: %w", channel.ID, err)
		}
	}
	return nil
}

type deliveryResult int

const (
	deliverySucceeded deliveryResult = iota
	deliveryRetryFailed
	deliveryTerminalFailed
)

type dispatchCounts struct {
	success     int
	retryFailed int
	terminal    int
	persistence int
}

// DispatchPending processes a batch while holding the dispatcher lease.
// failureCount includes retryable and terminal failures; persistence errors return separately.
func (s *Service) DispatchPending(ctx context.Context, batchSize int) (bool, int, int, error) {
	acquired, _, counts, err := s.dispatchPendingDetailed(ctx, batchSize)
	return acquired, counts.success, counts.retryFailed + counts.terminal, err
}

func (s *Service) dispatchPendingDetailed(ctx context.Context, batchSize int) (bool, int, dispatchCounts, error) {
	if batchSize < 1 {
		batchSize = 1
	}
	counts := dispatchCounts{}
	acquired, err := infra.TryWithAdvisoryLock(ctx, s.pool, "alerts:dispatcher", func(leaseCtx context.Context) error {
		rows, err := s.pool.Query(leaseCtx, `
			SELECT o.id, o.channel_id, o.event_type, o.severity, o.dedupe_key,
			       o.title, o.summary, o.metadata::text, o.attempts, o.max_attempts, o.created_at,
			       c.id, c.organization_id, c.name, c.channel_type, c.enabled, c.target,
			       c.secret_ciphertext IS NOT NULL, c.created_at, c.updated_at
			FROM alert_outbox o
			JOIN alert_channels c ON c.id = o.channel_id
			WHERE o.state = 'pending' AND o.next_retry_at <= now()
			ORDER BY o.next_retry_at ASC, o.created_at ASC
			LIMIT $1
		`, batchSize)
		if err != nil {
			return err
		}
		items := []outboxItem{}
		for rows.Next() {
			var item outboxItem
			var channel Channel
			var secretExists bool
			if err := rows.Scan(&item.ID, &item.ChannelID, &item.EventType, &item.Severity,
				&item.DedupeKey, &item.Title, &item.Summary, &item.Metadata, &item.Attempts,
				&item.MaxAttempts, &item.CreatedAt,
				&channel.ID, &channel.OrganizationID, &channel.Name, &channel.ChannelType,
				&channel.Enabled, &channel.Target, &secretExists, &channel.CreatedAt,
				&channel.UpdatedAt); err != nil {
				rows.Close()
				return err
			}
			channel.HasSecret = secretExists
			item.channel = channel
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		for _, item := range items {
			result, persistErr := s.finishDelivery(leaseCtx, item)
			if persistErr != nil {
				counts.persistence++
				return persistErr
			}
			switch result {
			case deliverySucceeded:
				counts.success++
			case deliveryRetryFailed:
				counts.retryFailed++
			case deliveryTerminalFailed:
				counts.terminal++
			}
		}
		return nil
	})
	return acquired, batchSize, counts, err
}

// finishDelivery commits outbox state and terminal audit in one transaction after external I/O.
func (s *Service) finishDelivery(ctx context.Context, item outboxItem) (deliveryResult, error) {
	deliveryErr := s.deliver(ctx, item)
	message := ""
	if deliveryErr != nil {
		message = SanitizeDetail(deliveryErr.Error())
	}
	nextAttempts := item.Attempts + 1
	var result deliveryResult
	var state, auditResult string
	switch {
	case deliveryErr == nil:
		result = deliverySucceeded
		state, auditResult = "sent", "success"
	case nextAttempts >= item.MaxAttempts:
		result = deliveryTerminalFailed
		state, auditResult = "failed", "failure"
	default:
		result = deliveryRetryFailed
		state = "pending"
	}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if deliveryErr == nil {
			if _, err := tx.Exec(ctx, `
				UPDATE alert_outbox
				SET state = 'sent', attempts = attempts + 1, next_retry_at = now(),
				    last_error = NULL, sent_at = now()
				WHERE id = $1
			`, item.ID); err != nil {
				return err
			}
			return writeResultAuditTx(ctx, tx, item, "success", "")
		}
		if state == "failed" {
			if _, err := tx.Exec(ctx, `
				UPDATE alert_outbox
				SET state = 'failed', attempts = $2, last_error = $3, next_retry_at = now()
				WHERE id = $1
			`, item.ID, nextAttempts, message); err != nil {
				return err
			}
			return writeResultAuditTx(ctx, tx, item, auditResult, message)
		}
		_, err := tx.Exec(ctx, `
			UPDATE alert_outbox
			SET attempts = $2, last_error = $3,
			    next_retry_at = now() + make_interval(secs => $4)
			WHERE id = $1
		`, item.ID, nextAttempts, message, retryDelay(nextAttempts).Seconds())
		return err
	})
	return result, err
}

func retryDelay(attempts int) time.Duration {
	delay := 30 * time.Second
	for i := 1; i < attempts; i++ {
		delay *= 2
	}
	if delay > 15*time.Minute {
		return 15 * time.Minute
	}
	return delay
}

func (s *Service) deliver(ctx context.Context, item outboxItem) error {
	switch item.channel.ChannelType {
	case "email":
		return s.deliverEmail(ctx, item)
	case "webhook":
		return s.deliverWebhook(ctx, item)
	case "dingtalk":
		return s.deliverDingTalk(ctx, item)
	case "feishu":
		return s.deliverFeishu(ctx, item)
	case "wecom":
		return s.deliverWeCom(ctx, item)
	case "slack":
		return s.deliverSlack(ctx, item)
	default:
		return fmt.Errorf("unsupported alert channel type: %s", item.channel.ChannelType)
	}
}

const maxAlertIMResponseBytes = 64 * 1024

type alertIMResult struct {
	Errcode    *int   `json:"errcode"`
	Errmsg     string `json:"errmsg"`
	Code       *int   `json:"code"`
	Msg        string `json:"msg"`
	StatusCode *int   `json:"StatusCode"`
}

// alertIMBody 组装四种 IM 机器人共用的告警正文,事件时间使用 outbox 的创建时间。
func alertIMBody(item outboxItem) string {
	var body strings.Builder
	fmt.Fprintf(&body, "**%s**\n", SanitizeSensitiveText(item.Title))
	fmt.Fprintf(&body, "> severity: %s\n", item.Severity)
	fmt.Fprintf(&body, "> event_type: %s\n", item.EventType)
	fmt.Fprintf(&body, "> occurred_at: %s\n\n", item.CreatedAt.Format(time.RFC3339))
	body.WriteString(SanitizeSensitiveText(item.Summary))
	return body.String()
}

// truncateUTF8Bytes 保证企业微信 markdown 内容不超过官方 4096 字节限制,同时不截断 UTF-8 字符。
func truncateUTF8Bytes(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.ValidString(value[:limit]) {
		limit--
	}
	return value[:limit]
}

func parseAlertIMTarget(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return nil, errors.New("alert channel target must be a valid http or https URL")
	}
	return target, nil
}

func (s *Service) postAlertIM(ctx context.Context, target string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build alert IM request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send alert IM request: %w", err)
	}
	return response, nil
}

func decodeAlertIMResult(response *http.Response) (alertIMResult, error) {
	var result alertIMResult
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAlertIMResponseBytes+1))
	if err != nil {
		return result, fmt.Errorf("read alert IM response: %w", err)
	}
	if len(data) > maxAlertIMResponseBytes {
		return result, errors.New("alert IM response body is too large")
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("decode alert IM response: %w", err)
	}
	return result, nil
}

func (s *Service) deliverDingTalk(ctx context.Context, item outboxItem) error {
	target, err := parseAlertIMTarget(item.channel.Target)
	if err != nil {
		return err
	}
	if item.channel.HasSecret {
		secret, err := s.loadSecret(ctx, item.channel.ID)
		if err != nil {
			return err
		}
		timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha256.New, secret)
		fmt.Fprintf(mac, "%s\n%s", timestamp, secret)
		query := target.Query()
		query.Set("timestamp", timestamp)
		query.Set("sign", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		target.RawQuery = query.Encode()
	}
	body, err := json.Marshal(map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"title": SanitizeSensitiveText(item.Title),
			"text":  alertIMBody(item),
		},
	})
	if err != nil {
		return fmt.Errorf("encode alert dingtalk payload: %w", err)
	}
	response, err := s.postAlertIM(ctx, target.String(), body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("alert dingtalk returned http %d", response.StatusCode)
	}
	result, err := decodeAlertIMResult(response)
	if err != nil {
		return err
	}
	if result.Errcode == nil || *result.Errcode != 0 {
		if result.Errcode == nil {
			return errors.New("alert dingtalk response missing errcode")
		}
		return fmt.Errorf("alert dingtalk failed: errcode=%d errmsg=%q", *result.Errcode, result.Errmsg)
	}
	return nil
}

type feishuAlertMessage struct {
	Timestamp string         `json:"timestamp,omitempty"`
	Sign      string         `json:"sign,omitempty"`
	MsgType   string         `json:"msg_type"`
	Content   map[string]any `json:"content"`
}

func (s *Service) deliverFeishu(ctx context.Context, item outboxItem) error {
	target, err := parseAlertIMTarget(item.channel.Target)
	if err != nil {
		return err
	}
	message := feishuAlertMessage{
		MsgType: "text",
		Content: map[string]any{"text": alertIMBody(item)},
	}
	if item.channel.HasSecret {
		secret, err := s.loadSecret(ctx, item.channel.ID)
		if err != nil {
			return err
		}
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		stringToSign := timestamp + "\n" + string(secret)
		mac := hmac.New(sha256.New, []byte(stringToSign))
		mac.Write(nil)
		message.Timestamp = timestamp
		message.Sign = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	body, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode alert feishu payload: %w", err)
	}
	response, err := s.postAlertIM(ctx, target.String(), body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("alert feishu returned http %d", response.StatusCode)
	}
	result, err := decodeAlertIMResult(response)
	if err != nil {
		return err
	}
	codeSucceeded := result.Code != nil && *result.Code == 0
	statusSucceeded := result.StatusCode != nil && *result.StatusCode == 0
	if !codeSucceeded && !statusSucceeded {
		if result.Code != nil {
			return fmt.Errorf("alert feishu failed: code=%d msg=%q", *result.Code, result.Msg)
		}
		if result.StatusCode != nil {
			return fmt.Errorf("alert feishu failed: StatusCode=%d StatusMessage missing", *result.StatusCode)
		}
		return errors.New("alert feishu response missing success code")
	}
	return nil
}

func (s *Service) deliverWeCom(ctx context.Context, item outboxItem) error {
	target, err := parseAlertIMTarget(item.channel.Target)
	if err != nil {
		return err
	}
	content := truncateUTF8Bytes(alertIMBody(item), 4096)
	body, err := json.Marshal(map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": content},
	})
	if err != nil {
		return fmt.Errorf("encode alert wecom payload: %w", err)
	}
	response, err := s.postAlertIM(ctx, target.String(), body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("alert wecom returned http %d", response.StatusCode)
	}
	result, err := decodeAlertIMResult(response)
	if err != nil {
		return err
	}
	if result.Errcode == nil || *result.Errcode != 0 {
		if result.Errcode == nil {
			return errors.New("alert wecom response missing errcode")
		}
		return fmt.Errorf("alert wecom failed: errcode=%d errmsg=%q", *result.Errcode, result.Errmsg)
	}
	return nil
}

func (s *Service) deliverSlack(ctx context.Context, item outboxItem) error {
	target, err := parseAlertIMTarget(item.channel.Target)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"text": alertIMBody(item)})
	if err != nil {
		return fmt.Errorf("encode alert slack payload: %w", err)
	}
	response, err := s.postAlertIM(ctx, target.String(), body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("alert slack returned http %d", response.StatusCode)
	}
	return nil
}

func (s *Service) deliverEmail(ctx context.Context, item outboxItem) error {
	recipients, err := parseEmailTargets(item.channel.Target)
	if err != nil {
		return err
	}
	for _, recipient := range recipients {
		message := mailx.Message{
			To:      recipient,
			Subject: item.Title,
			Text:    item.Summary,
			HTML:    emailHTML(item.Title, item.Summary),
		}
		if err := s.mailer.Send(ctx, message); err != nil {
			return fmt.Errorf("send alert email: %w", err)
		}
	}
	return nil
}

func parseEmailTargets(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	targets := make([]string, 0, len(parts))
	for _, part := range parts {
		address := strings.TrimSpace(part)
		if address == "" {
			return nil, errors.New("alert email target contains an empty recipient")
		}
		parsed, err := netmail.ParseAddress(address)
		if err != nil || parsed.Address == "" {
			return nil, fmt.Errorf("invalid alert email recipient %q", SanitizeSensitiveText(address))
		}
		targets = append(targets, parsed.Address)
	}
	if len(targets) == 0 {
		return nil, errors.New("alert email target is empty")
	}
	return targets, nil
}

func emailHTML(title, summary string) string {
	return "<html><body><h1>" + html.EscapeString(title) + "</h1><pre style=\"white-space:pre-wrap\">" +
		html.EscapeString(summary) + "</pre></body></html>"
}

type webhookPayload struct {
	ID        string          `json:"id"`
	EventType string          `json:"event_type"`
	Severity  string          `json:"severity"`
	Title     string          `json:"title"`
	Summary   string          `json:"summary"`
	Metadata  json.RawMessage `json:"metadata"`
	CreatedAt time.Time       `json:"created_at"`
}

func (s *Service) deliverWebhook(ctx context.Context, item outboxItem) error {
	target, err := url.Parse(item.channel.Target)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return errors.New("alert webhook target must be a valid http or https URL")
	}
	var metadataInput map[string]any
	if len(item.Metadata) > 0 {
		if err := json.Unmarshal(item.Metadata, &metadataInput); err != nil {
			return fmt.Errorf("decode alert webhook metadata: %w", err)
		}
	}
	metadata, err := json.Marshal(metadataWhitelist(item.EventType, metadataInput))
	if err != nil {
		return fmt.Errorf("encode alert webhook payload: %w", err)
	}
	body, err := json.Marshal(webhookPayload{
		ID: item.ID.String(), EventType: item.EventType, Severity: item.Severity,
		Title: SanitizeSensitiveText(item.Title), Summary: SanitizeSensitiveText(item.Summary),
		Metadata: metadata, CreatedAt: item.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("encode alert webhook payload: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build alert webhook request: %w", err)
	}
	timestamp := time.Now().Unix()
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Omniflux-Event", item.EventType)
	request.Header.Set("X-Omniflux-Delivery", item.ID.String())
	request.Header.Set("X-Omniflux-Timestamp", fmt.Sprintf("%d", timestamp))
	if item.channel.HasSecret {
		secret, err := s.loadSecret(ctx, item.channel.ID)
		if err != nil {
			return err
		}
		mac := hmac.New(sha256.New, secret)
		fmt.Fprintf(mac, "%d.", timestamp)
		mac.Write(body)
		request.Header.Set("X-Omniflux-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	response, err := s.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("send alert webhook: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("alert webhook returned http %d", response.StatusCode)
	}
	return nil
}

func (s *Service) loadSecret(ctx context.Context, channelID uuid.UUID) ([]byte, error) {
	var ciphertext []byte
	if err := s.pool.QueryRow(ctx, `
		SELECT secret_ciphertext FROM alert_channels WHERE id = $1 AND secret_ciphertext IS NOT NULL
	`, channelID).Scan(&ciphertext); err != nil {
		return nil, fmt.Errorf("load alert channel secret: %w", err)
	}
	secret, err := vault.Decrypt(s.masterKey, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decrypt alert channel secret: %w", err)
	}
	return secret, nil
}

// SendTestChannel 立即投递测试通知,并把本次结果写入投递历史;审计只记录结果,不记录渠道密钥。
func (s *Service) SendTestChannel(ctx context.Context, orgID, channelID, actorUserID uuid.UUID) error {
	var channel Channel
	var secretExists bool
	err := s.pool.QueryRow(ctx, `
		SELECT id, organization_id, name, channel_type, enabled, target,
		       secret_ciphertext IS NOT NULL, created_at, updated_at
		FROM alert_channels WHERE id = $1 AND organization_id = $2
	`, channelID, orgID).Scan(&channel.ID, &channel.OrganizationID, &channel.Name,
		&channel.ChannelType, &channel.Enabled, &channel.Target, &secretExists,
		&channel.CreatedAt, &channel.UpdatedAt)
	if err != nil {
		return err
	}
	if !channel.Enabled {
		return errors.New("alert channel is disabled")
	}
	channel.HasSecret = secretExists
	item := outboxItem{
		ID: uuid.New(), ChannelID: channel.ID, EventType: "alert.test",
		Severity: "info", DedupeKey: "test:" + uuid.NewString(),
		Title: "Omniflux alert test", Summary: "This is a test alert from Omniflux.",
		Metadata: json.RawMessage(`{"source":"admin_test"}`), MaxAttempts: 1,
		CreatedAt: time.Now().UTC(), channel: channel,
	}
	deliveryErr := s.deliver(ctx, item)
	state := "sent"
	message := ""
	if deliveryErr != nil {
		state = "failed"
		message = SanitizeDetail(deliveryErr.Error())
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var lastError *string
		if message != "" {
			lastError = &message
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO alert_outbox(
				id, organization_id, channel_id, event_type, severity, dedupe_key,
				title, summary, metadata, state, attempts, max_attempts,
				next_retry_at, last_error, sent_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,1,now(),$11,
				CASE WHEN $10 = 'sent' THEN now() ELSE NULL END)
		`, item.ID, orgID, item.ChannelID, item.EventType, item.Severity, item.DedupeKey,
			item.Title, item.Summary, item.Metadata, state, lastError); err != nil {
			return err
		}
		result := "success"
		if deliveryErr != nil {
			result = "failure"
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO audit_events(organization_id, actor_user_id, actor_type, action, resource_type, resource_id, result, after_state)
			VALUES ($1,$2,'user','alert.channel_tested','alert_channel',$3,$4,$5)
		`, orgID, actorUserID, channelID.String(), result, mustJSON(map[string]any{
			"channel_id": channelID.String(), "channel_type": channel.ChannelType,
			"target": SanitizeSensitiveText(channel.Target),
		}))
		return err
	})
	if err != nil {
		return err
	}
	return deliveryErr
}
func writeResultAuditTx(ctx context.Context, tx pgx.Tx, item outboxItem, result, lastError string) error {
	action := "alert.sent"
	if result != "success" {
		action = "alert.failed"
	}
	detail := map[string]any{
		"channel_id": item.ChannelID.String(), "event_type": item.EventType,
		"dedupe_key": item.DedupeKey,
	}
	if lastError != "" {
		detail["error"] = lastError
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events(organization_id, actor_type, action, resource_type, resource_id, result, after_state)
		VALUES ($1,'system',$2,'alert_outbox',$3,$4,$5)
	`, item.channel.OrganizationID, action, item.ID.String(), result, mustJSON(detail))
	return err
}

var urlPattern = regexp.MustCompile(`(?i)\b(?:https?|socks5h?)://[^\s<>"']+`)
var sensitiveQueryParamPattern = regexp.MustCompile(
	`(?i)^(api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|auth|authorization|key|password|secret|token)$`)

// SanitizeDetail is the unified redaction entry point for errors and logs.
func SanitizeDetail(raw string) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	cleaned = SanitizeSensitiveText(cleaned)
	runes := []rune(cleaned)
	if len(runes) > 300 {
		return string(runes[:297]) + "..."
	}
	return cleaned
}

func sanitizeURLsString(raw string) string {
	return urlPattern.ReplaceAllStringFunc(raw, func(match string) string {
		parsed, err := url.Parse(match)
		if err != nil {
			return "[redacted-url]"
		}
		parsed.User = nil
		query := parsed.Query()
		for key := range query {
			if sensitiveQueryParamPattern.MatchString(key) {
				query.Set(key, "***")
			}
		}
		parsed.RawQuery = query.Encode()
		return parsed.String()
	})
}

// SanitizeSensitiveText redacts labeled credentials and URL-sensitive parameters.
func SanitizeSensitiveText(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	cleaned = sanitizeURLsString(cleaned)
	cleaned = sensitiveValuePattern.ReplaceAllString(cleaned, "${1}=[REDACTED]")
	runes := []rune(cleaned)
	if len(runes) > 500 {
		return string(runes[:497]) + "..."
	}
	return cleaned
}

var sensitiveValuePattern = regexp.MustCompile(
	`(?i)\b(api[_-]?key|apikey|password|secret|token|prompt|messages?|response|content)\s*[:=]\s*[^\r\n;]+`)

var metadataAllowed = map[string]map[string]bool{
	"budget.soft_threshold": {
		"scope_type": true, "limit": true, "spent": true, "reserved": true,
		"currency": true, "threshold_percent": true, "soft_action": true,
	},
	"budget.hard_exceeded": {
		"scope_type": true, "limit": true, "spent": true, "reserved": true,
		"currency": true, "estimated": true,
	},
	"provider.unhealthy": {
		"account_id": true, "provider": true,
		"consecutive_failures": true, "reason": true,
	},
	"proxy.failover": {
		"provider": true, "event_id": true, "from_proxy": true,
		"to_proxy": true, "trigger_reason": true,
	},
	"circuit_breaker.open": {
		"candidate_id": true, "failures": true, "cooldown_until": true,
	},
	"provider.low_balance": {
		"account_id": true, "provider": true, "remaining": true,
		"unit": true, "threshold": true,
	},
	"budget.forecast_exceeded": {
		"scope_type": true, "scope_name": true, "limit": true, "spent": true,
		"projected": true, "percent": true, "currency": true, "window_end": true,
	},
	"cost.anomaly_detected": {
		"currency": true, "today_cost": true, "baseline_avg": true,
		"multiplier": true, "top_projects": true, "top_model_services": true,
	},
	"alert.test": {"source": true},
}

// metadataWhitelist extracts only whitelisted scalar fields and cost-alert ranking arrays.
func metadataWhitelist(eventType string, input map[string]any) map[string]any {
	allowed := metadataAllowed[eventType]
	out := make(map[string]any)
	for key, value := range input {
		if allowed == nil || !allowed[key] {
			continue
		}
		switch typed := value.(type) {
		case string:
			out[key] = SanitizeSensitiveText(typed)
		case bool:
			out[key] = typed
		case int:
			out[key] = typed
		case int64:
			out[key] = typed
		case float64:
			out[key] = typed
		case []map[string]any:
			items := make([]map[string]any, 0, len(typed))
			for _, item := range typed {
				items = append(items, whitelistMetadataItem(item))
			}
			out[key] = items
		case []any:
			// JSONB 解码后的榜单数组是 []any；逐项确认对象类型后再按同一规则清洗。
			items := make([]map[string]any, 0, len(typed))
			for _, rawItem := range typed {
				item, ok := rawItem.(map[string]any)
				if !ok {
					continue
				}
				items = append(items, whitelistMetadataItem(item))
			}
			out[key] = items
		}
	}
	return out
}

// whitelistMetadataItem 清洗成本告警榜单子对象;字符串脱敏,标量保留,其他类型丢弃。
func whitelistMetadataItem(item map[string]any) map[string]any {
	clean := make(map[string]any, len(item))
	for itemKey, itemValue := range item {
		switch nestedValue := itemValue.(type) {
		case string:
			clean[itemKey] = SanitizeSensitiveText(nestedValue)
		case bool, int, int64, float64:
			clean[itemKey] = nestedValue
		}
	}
	return clean
}

func orEmptyObject(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}

func mustJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return data
}

func ptrOrNil(value uuid.UUID) *string {
	if value == uuid.Nil {
		return nil
	}
	text := value.String()
	return &text
}

// Start launches the dispatch loop asynchronously and returns immediately.
func (s *Service) Start(ctx context.Context) {
	go s.run(ctx)
}

func (s *Service) run(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			acquired, _, _, err := s.DispatchPending(ctx, 20)
			if err != nil && ctx.Err() == nil {
				s.logger.Warn("alert dispatch failed", "error", err)
			}
			if !acquired && ctx.Err() == nil {
				s.logger.Debug("alert dispatcher lease not acquired")
			}
		}
	}
}
