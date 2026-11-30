-- +goose Up
CREATE TABLE guardrail_policies (
    organization_id UUID PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    input_enabled BOOLEAN NOT NULL DEFAULT false,
    output_enabled BOOLEAN NOT NULL DEFAULT false,
    pii_redaction BOOLEAN NOT NULL DEFAULT false,
    secret_action TEXT NOT NULL DEFAULT 'off' CHECK (secret_action IN ('off', 'redact', 'block')),
    prompt_injection_action TEXT NOT NULL DEFAULT 'off' CHECK (prompt_injection_action IN ('off', 'flag', 'block')),
    blocked_keywords JSONB NOT NULL DEFAULT '[]',
    custom_rules JSONB NOT NULL DEFAULT '[]',
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE guardrail_policies;
