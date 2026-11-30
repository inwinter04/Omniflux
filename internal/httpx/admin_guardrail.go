package httpx

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/guardrail"
)

type updateGuardrailPolicyRequest struct {
	InputEnabled          *bool                   `json:"input_enabled"`
	OutputEnabled         *bool                   `json:"output_enabled"`
	PIIRedaction          *bool                   `json:"pii_redaction"`
	SecretAction          *string                 `json:"secret_action"`
	PromptInjectionAction *string                 `json:"prompt_injection_action"`
	BlockedKeywords       *[]string               `json:"blocked_keywords"`
	CustomRules           *[]guardrail.CustomRule `json:"custom_rules"`
}

func (d ServerDeps) GuardrailPolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	if !principal.HasPermission(auth.PermAuditRead) && !principal.HasPermission(auth.PermOrgRead) {
		adminError(w, http.StatusForbidden, "PERMISSION_DENIED", "organization-read-permission-is-required", nil)
		return
	}
	policy, err := guardrail.LoadPolicy(r.Context(), d.Pool, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "GUARDRAIL_POLICY_READ_FAILED", "failed-to-query-guardrail-policy", nil)
		return
	}
	adminOK(w, policy)
}

func (d ServerDeps) UpdateGuardrailPolicy(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermOrgManage) != nil {
		return
	}
	var body updateGuardrailPolicyRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	current, err := guardrail.LoadPolicy(r.Context(), d.Pool, principal.OrganizationID)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "GUARDRAIL_POLICY_UPDATE_FAILED", "failed-to-update-guardrail-policy", nil)
		return
	}
	updated := current
	if body.InputEnabled != nil {
		updated.InputEnabled = *body.InputEnabled
	}
	if body.OutputEnabled != nil {
		updated.OutputEnabled = *body.OutputEnabled
	}
	if body.PIIRedaction != nil {
		updated.PIIRedaction = *body.PIIRedaction
	}
	if body.SecretAction != nil {
		updated.SecretAction = *body.SecretAction
	}
	if body.PromptInjectionAction != nil {
		updated.PromptInjectionAction = *body.PromptInjectionAction
	}
	if body.BlockedKeywords != nil {
		updated.BlockedKeywords = *body.BlockedKeywords
	}
	if body.CustomRules != nil {
		updated.CustomRules = *body.CustomRules
	}
	updated = updated.Normalized()
	if validationErr := guardrail.Validate(updated); validationErr != nil {
		// 自定义规则错误携带规则名和技术细节，前端才能准确定位并提示当前语言的业务原因。
		var params map[string]any
		if validationErr.Rule != "" {
			params = map[string]any{"rule": validationErr.Rule}
		}
		adminError(w, http.StatusBadRequest, validationErr.Code, validationErr.Reason, params, validationErr.Detail)
		return
	}
	blockedKeywords, err := json.Marshal(updated.BlockedKeywords)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "GUARDRAIL_POLICY_UPDATE_FAILED", "failed-to-update-guardrail-policy", nil)
		return
	}
	customRules, err := json.Marshal(updated.CustomRules)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "GUARDRAIL_POLICY_UPDATE_FAILED", "failed-to-update-guardrail-policy", nil)
		return
	}
	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO guardrail_policies(organization_id, input_enabled, output_enabled, pii_redaction, secret_action,
				prompt_injection_action, blocked_keywords, custom_rules, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (organization_id) DO UPDATE SET input_enabled=EXCLUDED.input_enabled,
				output_enabled=EXCLUDED.output_enabled, pii_redaction=EXCLUDED.pii_redaction,
				secret_action=EXCLUDED.secret_action, prompt_injection_action=EXCLUDED.prompt_injection_action,
				blocked_keywords=EXCLUDED.blocked_keywords, custom_rules=EXCLUDED.custom_rules,
				updated_by=EXCLUDED.updated_by, updated_at=now()
		`, principal.OrganizationID, updated.InputEnabled, updated.OutputEnabled, updated.PIIRedaction,
			updated.SecretAction, updated.PromptInjectionAction, blockedKeywords, customRules,
			principal.UserID); err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID, "guardrail.policy_updated",
			"guardrail_policy", principal.OrganizationID.String(), guardrailAuditState(current), guardrailAuditState(updated))
	})
	if err != nil {
		adminError(w, http.StatusInternalServerError, "GUARDRAIL_POLICY_UPDATE_FAILED", "failed-to-update-guardrail-policy", nil)
		return
	}
	d.GuardrailPolicy(w, r)
}

func guardrailAuditState(policy guardrail.Policy) map[string]any {
	return map[string]any{"input_enabled": policy.InputEnabled, "output_enabled": policy.OutputEnabled,
		"pii_redaction": policy.PIIRedaction, "secret_action": policy.SecretAction,
		"prompt_injection_action": policy.PromptInjectionAction, "blocked_keywords": policy.BlockedKeywords,
		"custom_rules": policy.CustomRules}
}
