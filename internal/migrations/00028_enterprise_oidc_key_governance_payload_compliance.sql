-- +goose Up
CREATE TABLE oidc_providers (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    issuer_url TEXT NOT NULL,
    client_id TEXT NOT NULL,
    client_secret_ciphertext BYTEA NOT NULL,
    scopes TEXT NOT NULL DEFAULT 'openid email profile',
    enabled BOOLEAN NOT NULL DEFAULT false,
    auto_provision BOOLEAN NOT NULL DEFAULT true,
    default_role TEXT NOT NULL DEFAULT 'viewer' CHECK (default_role IN ('pending','viewer','developer','project_admin','org_admin')),
    role_claim TEXT NOT NULL DEFAULT 'roles',
    role_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);

CREATE TABLE oidc_identities (
    id UUID PRIMARY KEY,
    provider_id UUID NOT NULL REFERENCES oidc_providers(id) ON DELETE CASCADE,
    subject TEXT NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider_id, subject)
);

CREATE TABLE oidc_auth_states (
    state TEXT PRIMARY KEY,
    provider_id UUID NOT NULL REFERENCES oidc_providers(id) ON DELETE CASCADE,
    nonce TEXT NOT NULL,
    code_verifier TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    browser_binding_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE api_keys
    ADD COLUMN allowed_cidrs TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN max_concurrency INT NULL CHECK (max_concurrency IS NULL OR max_concurrency >= 1);

CREATE TABLE compliance_policies (
    organization_id UUID PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    payload_capture_enabled BOOLEAN NOT NULL DEFAULT false,
    pii_redaction_enabled BOOLEAN NOT NULL DEFAULT true,
    max_payload_bytes INT NOT NULL DEFAULT 16384 CHECK (max_payload_bytes >= 512 AND max_payload_bytes <= 1048576),
    retention_days INT NOT NULL DEFAULT 30 CHECK (retention_days >= 1 AND retention_days <= 3650),
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE usage_payloads (
    request_id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    request_payload TEXT NOT NULL,
    response_payload TEXT NOT NULL,
    redacted BOOLEAN NOT NULL DEFAULT false,
    truncated BOOLEAN NOT NULL DEFAULT false,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_usage_payloads_expires_at ON usage_payloads(expires_at);
CREATE INDEX idx_usage_payloads_org_created ON usage_payloads(organization_id, created_at DESC);

-- +goose Down
DROP TABLE usage_payloads;
DROP TABLE compliance_policies;
ALTER TABLE api_keys DROP COLUMN max_concurrency, DROP COLUMN allowed_cidrs;
DROP TABLE oidc_auth_states;
DROP TABLE oidc_identities;
DROP TABLE oidc_providers;
