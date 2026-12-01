-- +goose Up
-- +goose StatementBegin
ALTER TABLE model_services
    ADD COLUMN response_cache jsonb NOT NULL
        DEFAULT '{"enabled":false,"ttl_seconds":600}'::jsonb
        CHECK (
            jsonb_typeof(response_cache->'enabled') = 'boolean'
            AND jsonb_typeof(response_cache->'ttl_seconds') = 'number'
            AND char_length(response_cache->>'ttl_seconds') BETWEEN 1 AND 5
            AND response_cache->>'ttl_seconds' ~ '^[0-9]+$'
            AND (response_cache->>'ttl_seconds')::int BETWEEN 1 AND 86400
        );

ALTER TABLE usage_records
    ADD COLUMN cache_hit boolean NOT NULL DEFAULT false;

CREATE OR REPLACE VIEW reporting_usage_records AS
SELECT id, request_id, organization_id, project_id, application_id, api_key_id,
       model_service_id, model_candidate_id, state, status_code, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, source,
       route_policy_id, error_type, error_message,
       cache_creation_tokens, protocol, cache_hit
FROM usage_records
UNION ALL
SELECT id, id AS request_id, organization_id, NULL::uuid, NULL::uuid, NULL::uuid,
       model_service_id, NULL::uuid, status, NULL::int, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, 'prompt_debug'::text AS source,
       NULL::uuid, NULL::text, NULL::text,
       0::bigint AS cache_creation_tokens, 'openai_chat'::text AS protocol, false AS cache_hit
FROM prompt_runs
UNION ALL
SELECT id, id AS request_id, organization_id, NULL::uuid, NULL::uuid, NULL::uuid,
       model_service_id, NULL::uuid, status, NULL::int, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, 'agent_debug'::text AS source,
       NULL::uuid, NULL::text, NULL::text,
       0::bigint AS cache_creation_tokens, 'openai_chat'::text AS protocol, false AS cache_hit
FROM agent_runs WHERE actor_type = 'user';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP VIEW IF EXISTS reporting_usage_records;

CREATE VIEW reporting_usage_records AS
SELECT id, request_id, organization_id, project_id, application_id, api_key_id,
       model_service_id, model_candidate_id, state, status_code, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, source,
       route_policy_id, error_type, error_message,
       cache_creation_tokens, protocol
FROM usage_records
UNION ALL
SELECT id, id AS request_id, organization_id, NULL::uuid, NULL::uuid, NULL::uuid,
       model_service_id, NULL::uuid, status, NULL::int, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, 'prompt_debug'::text AS source,
       NULL::uuid, NULL::text, NULL::text,
       0::bigint AS cache_creation_tokens, 'openai_chat'::text AS protocol
FROM prompt_runs
UNION ALL
SELECT id, id AS request_id, organization_id, NULL::uuid, NULL::uuid, NULL::uuid,
       model_service_id, NULL::uuid, status, NULL::int, provider, upstream_model,
       input_tokens, output_tokens, cached_tokens, reasoning_tokens, cost, cost_currency,
       first_token_ms, total_ms, created_at, 'agent_debug'::text AS source,
       NULL::uuid, NULL::text, NULL::text,
       0::bigint AS cache_creation_tokens, 'openai_chat'::text AS protocol
FROM agent_runs WHERE actor_type = 'user';

ALTER TABLE usage_records
    DROP COLUMN IF EXISTS cache_hit;

ALTER TABLE model_services
    DROP COLUMN IF EXISTS response_cache;
-- +goose StatementEnd