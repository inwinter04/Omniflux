-- +goose Up
CREATE TABLE saml_providers (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    idp_entity_id TEXT NOT NULL DEFAULT '',
    idp_sso_url TEXT NOT NULL DEFAULT '',
    idp_certificate TEXT NOT NULL DEFAULT '',
    idp_metadata_xml TEXT,
    default_role TEXT NOT NULL DEFAULT 'viewer' CHECK (default_role IN ('pending','viewer','developer','project_admin','org_admin')),
    role_attribute TEXT NOT NULL DEFAULT '',
    role_mapping JSONB NOT NULL DEFAULT '{}'::jsonb,
    auto_provision BOOLEAN NOT NULL DEFAULT true,
    enabled BOOLEAN NOT NULL DEFAULT false,
    sp_entity_id TEXT NOT NULL,
    sp_certificate TEXT NOT NULL,
    sp_private_key_ciphertext BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);

CREATE TABLE saml_identities (
    id UUID PRIMARY KEY,
    provider_id UUID NOT NULL REFERENCES saml_providers(id) ON DELETE CASCADE,
    name_id TEXT NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider_id, name_id)
);

CREATE TABLE saml_auth_states (
    request_id TEXT PRIMARY KEY,
    state TEXT NOT NULL UNIQUE,
    provider_id UUID NOT NULL REFERENCES saml_providers(id) ON DELETE CASCADE,
    browser_binding_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE saml_assertion_ids (
    provider_id UUID NOT NULL REFERENCES saml_providers(id) ON DELETE CASCADE,
    assertion_id TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider_id, assertion_id)
);
CREATE INDEX idx_saml_assertion_ids_expires_at ON saml_assertion_ids(expires_at);

CREATE TABLE scim_tokens (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    token_hash BYTEA NOT NULL UNIQUE,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ
);
CREATE INDEX idx_scim_tokens_org_active ON scim_tokens(organization_id) WHERE revoked_at IS NULL;

ALTER TABLE users
    ADD COLUMN display_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN given_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN family_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN scim_external_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN scim_managed BOOLEAN NOT NULL DEFAULT false;
CREATE UNIQUE INDEX idx_users_org_scim_external_id ON users(organization_id, scim_external_id) WHERE scim_external_id <> '';

-- +goose Down
DROP INDEX IF EXISTS idx_users_org_scim_external_id;
ALTER TABLE users
    DROP COLUMN scim_managed,
    DROP COLUMN scim_external_id,
    DROP COLUMN family_name,
    DROP COLUMN given_name,
    DROP COLUMN display_name;
DROP TABLE scim_tokens;
DROP TABLE saml_assertion_ids;
DROP TABLE saml_auth_states;
DROP TABLE saml_identities;
DROP TABLE saml_providers;
