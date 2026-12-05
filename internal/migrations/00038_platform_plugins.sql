-- +goose Up
CREATE TABLE platform_plugins (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name text NOT NULL,
    current_version text NOT NULL,
    status text NOT NULL DEFAULT 'stopped' CHECK (status IN ('stopped', 'running', 'failed', 'disabled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);

CREATE INDEX platform_plugins_organization_idx ON platform_plugins(organization_id, updated_at DESC);

CREATE TABLE plugin_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    plugin_id uuid NOT NULL REFERENCES platform_plugins(id) ON DELETE CASCADE,
    version text NOT NULL,
    package_name text NOT NULL,
    package_size bigint NOT NULL CHECK (package_size > 0),
    package_sha256 text NOT NULL,
    package_data bytea NOT NULL,
    manifest jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (plugin_id, version)
);

CREATE INDEX plugin_versions_plugin_idx ON plugin_versions(plugin_id, created_at DESC);

-- +goose Down
DROP TABLE plugin_versions;
DROP TABLE platform_plugins;
