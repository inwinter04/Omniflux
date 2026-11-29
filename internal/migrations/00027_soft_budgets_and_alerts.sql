-- +goose Up
ALTER TABLE budget_windows
    ADD COLUMN soft_threshold_percent INT NULL CHECK (soft_threshold_percent IS NULL OR (soft_threshold_percent >= 1 AND soft_threshold_percent <= 99)),
    ADD COLUMN soft_action TEXT NOT NULL DEFAULT 'alert' CHECK (soft_action IN ('alert', 'downgrade_cost'));

CREATE TABLE alert_channels (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    channel_type TEXT NOT NULL CHECK (channel_type IN ('email', 'webhook')),
    enabled BOOLEAN NOT NULL DEFAULT true,
    target TEXT NOT NULL,
    secret_ciphertext BYTEA,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX alert_channels_org_enabled_idx ON alert_channels(organization_id) WHERE enabled;

CREATE TABLE alert_rules (
    organization_id UUID PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    budget_soft_enabled BOOLEAN NOT NULL DEFAULT true,
    budget_hard_enabled BOOLEAN NOT NULL DEFAULT true,
    provider_unhealthy_enabled BOOLEAN NOT NULL DEFAULT true,
    provider_unhealthy_consecutive INT NOT NULL DEFAULT 3 CHECK (provider_unhealthy_consecutive >= 1),
    proxy_failover_enabled BOOLEAN NOT NULL DEFAULT true,
    circuit_breaker_enabled BOOLEAN NOT NULL DEFAULT true,
    upstream_low_balance_enabled BOOLEAN NOT NULL DEFAULT false,
    upstream_low_balance_threshold NUMERIC(20,8) NOT NULL DEFAULT 10,
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE alert_outbox (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    channel_id UUID NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    dedupe_key TEXT NOT NULL,
    title TEXT NOT NULL,
    summary TEXT NOT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'failed')),
    attempts INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 5,
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error TEXT,
    sent_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (channel_id, dedupe_key)
);

CREATE INDEX idx_alert_outbox_pending ON alert_outbox(state, next_retry_at) WHERE state = 'pending';

-- +goose Down
DROP INDEX IF EXISTS idx_alert_outbox_pending;
DROP TABLE IF EXISTS alert_outbox;
DROP TABLE IF EXISTS alert_rules;
DROP INDEX IF EXISTS alert_channels_org_enabled_idx;
DROP TABLE IF EXISTS alert_channels;
ALTER TABLE budget_windows
    DROP COLUMN IF EXISTS soft_action,
    DROP COLUMN IF EXISTS soft_threshold_percent;
