package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrInvalidExtensionPoint = errors.New("invalid plugin extension point")

type ExtensionResult struct {
	PluginID   uuid.UUID `json:"plugin_id"`
	PluginName string    `json:"plugin_name"`
	Version    string    `json:"version"`
	Output     []byte    `json:"-"`
	Err        error     `json:"-"`
}

type ExtensionInvoker interface {
	InvokeExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string,
		actorUserID *uuid.UUID, actorType string, payload any) ([]ExtensionResult, error)
}

func (s *Service) ListByExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string) ([]Plugin, error) {
	if !validExtensionPoints[ExtensionPoint(point)] {
		return nil, ErrInvalidExtensionPoint
	}
	return s.store.ListByExtensionPoint(ctx, organizationID, point)
}

func (s *Service) InvokeExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string,
	actorUserID *uuid.UUID, actorType string, payload any) ([]ExtensionResult, error) {
	if actorType == "" {
		actorType = "system"
	}
	items, err := s.ListByExtensionPoint(ctx, organizationID, point)
	if err != nil {
		return nil, err
	}
	results := make([]ExtensionResult, 0, len(items))
	for _, item := range items {
		input, err := json.Marshal(map[string]any{
			"extension_point": point,
			"payload":         payload,
		})
		if err != nil {
			return results, fmt.Errorf("encode %s extension input: %w", point, err)
		}
		output, callErr := s.manager.Invoke(ctx, item.ID.String(), input)
		result := ExtensionResult{
			PluginID:   item.ID,
			PluginName: item.Name,
			Version:    item.Version,
			Output:     output.GetOutput(),
			Err:        callErr,
		}
		results = append(results, result)
		if auditErr := writeExtensionInvocationAudit(ctx, s.store.pool, organizationID,
			actorUserID, actorType, point, result); auditErr != nil {
			return results, auditErr
		}
	}
	return results, nil
}

// ExtensionBlockReason 返回第一个插件 block 决策；非 JSON 输出按 continue 处理。
func ExtensionBlockReason(results []ExtensionResult) (string, bool, error) {
	var callErrors []error
	for _, result := range results {
		if result.Err != nil {
			callErrors = append(callErrors, fmt.Errorf("plugin %q: %w", result.PluginName, result.Err))
			continue
		}
		var decision struct {
			Action string `json:"action"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(result.Output, &decision); err != nil {
			continue
		}
		if strings.EqualFold(decision.Action, "block") {
			reason := decision.Reason
			if strings.TrimSpace(reason) == "" {
				reason = "blocked_by_plugin"
			}
			return reason, true, errors.Join(callErrors...)
		}
	}
	return "", false, errors.Join(callErrors...)
}

func writeExtensionInvocationAudit(ctx context.Context, pool *pgxpool.Pool, organizationID uuid.UUID, actorUserID *uuid.UUID,
	actorType, point string, result ExtensionResult) error {
	state := map[string]any{
		"extension_point": point,
		"plugin_name":     result.PluginName,
		"version":         result.Version,
		"success":         result.Err == nil,
	}
	if result.Err != nil {
		state["error"] = result.Err.Error()
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO audit_events(
			organization_id, actor_user_id, actor_type, action, resource_type, resource_id,
			before_state, after_state
		)
		VALUES ($1,$2,$3,'platform_plugin.extension_invoked','platform_plugin',$4,'{}'::jsonb,$5::jsonb)
	`, organizationID, actorUserID, actorType, result.PluginID.String(), stateJSON(state))
	return err
}
