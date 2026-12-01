-- +goose Up
CREATE TABLE mcp_servers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    transport text NOT NULL CHECK (transport IN ('streamable_http', 'sse')),
    url text NOT NULL,
    auth_type text NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'bearer', 'headers')),
    credentials_ciphertext bytea,
    credential_names text[] NOT NULL DEFAULT '{}',
    allowed_tools jsonb NOT NULL DEFAULT '[]'::jsonb,
    blocked_tools jsonb NOT NULL DEFAULT '[]'::jsonb,
    timeout_seconds int NOT NULL DEFAULT 30 CHECK (timeout_seconds BETWEEN 1 AND 120),
    enabled boolean NOT NULL DEFAULT true,
    last_check_status text CHECK (last_check_status IN ('success', 'failed')),
    last_check_at timestamptz,
    last_check_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name)
);

CREATE TABLE agent_tool_calls (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    run_id uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    session_id uuid NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    server_id uuid REFERENCES mcp_servers(id) ON DELETE SET NULL,
    server_name text NOT NULL,
    tool text NOT NULL,
    external_tool_name text NOT NULL,
    arguments jsonb NOT NULL DEFAULT '{}'::jsonb,
    success boolean NOT NULL,
    result text NOT NULL DEFAULT '',
    error_message text,
    duration_ms int NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX mcp_servers_organization_idx ON mcp_servers(organization_id, updated_at DESC);
CREATE INDEX agent_tool_calls_run_idx ON agent_tool_calls(run_id, created_at, id);

-- +goose Down
DROP TABLE agent_tool_calls;
DROP TABLE mcp_servers;
