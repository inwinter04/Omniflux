# Admin API

The admin plane uses server-side session authentication (cookie after login), and data is isolated by organization. The API prefix is `/api/v1`.

For enterprise OIDC sign-in and payload compliance, see the [Enterprise Access & Payload Compliance guide](/en/guides/enterprise-access-compliance).

## Operations

| Endpoint | Description |
| --- | --- |
| `GET /livez` | Process liveness probe |
| `GET /readyz` | Readiness check for PostgreSQL, Redis, and other key dependencies; returns 503 `{"status":"draining"}` during shutdown draining |
| `GET /metrics` | Prometheus metrics, including Go/process, HTTP, data plane, circuit-breaker, config-sync, and account/proxy metrics |
| `GET /admin/` | Admin console |

## Authentication

| Endpoint | Description |
| --- | --- |
| `POST /api/v1/auth/login` | Administrator login |
| `GET /api/v1/auth/registration-options` | Check whether public registration is open |
| `POST /api/v1/auth/register` | Register an account according to system settings; if email verification is required, a verification email is sent first |
| `POST /api/v1/auth/resend-verification` | Resend the public registration verification email; the response does not reveal whether the email exists |
| `POST /api/v1/auth/verify-email` | Consume a one-time verification token, activate the account, and establish a session |
| `POST /api/v1/auth/forgot-password` | Request a password reset email; the response does not reveal whether the email exists |
| `POST /api/v1/auth/reset-password` | Consume a one-time reset token and set a new password |
| `POST /api/v1/auth/accept-invitation` | Consume a one-time invitation token, set a password, activate the account, and establish a session |
| `GET /api/v1/auth/me` | Get the current user's information (including `role`, `roles`, `permissions`, `permissionGroupId`, `permissionGroupName`) |
| `POST /api/v1/auth/logout` | Log out |
| `GET /api/v1/dashboard` | Home page statistics overview |

## Organization Governance

### Organizations

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/organizations` | List organizations (platform administrators see all; others see only the current organization) |
| `POST /api/v1/organizations` | Create an organization (platform administrators only) |
| `PATCH /api/v1/organizations/{id}` | Rename an organization (the slug cannot be changed after creation) |
| `DELETE /api/v1/organizations/{id}` | Delete an organization (platform administrators only; the current organization and organizations with business resources cannot be deleted) |

### Departments

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/departments` | List departments |
| `POST /api/v1/departments` | Create a department |
| `PATCH /api/v1/departments/{id}` | Update a department |
| `DELETE /api/v1/departments/{id}` | Delete a department (rejected if referenced by a project) |

### Projects

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/projects` | List projects |
| `POST /api/v1/projects` | Create a project |
| `PATCH /api/v1/projects/{id}` | Update a project |
| `PATCH /api/v1/projects/{id}/status` | Enable or disable a project; once disabled, its API Keys stop working immediately |
| `DELETE /api/v1/projects/{id}` | Delete a project (rejected if applications, Keys, or usage exist) |

### Applications

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/applications` | List applications |
| `POST /api/v1/applications` | Create an application |
| `PATCH /api/v1/applications/{id}` | Update an application |
| `PATCH /api/v1/applications/{id}/status` | Enable or disable an application; once disabled, its API Keys stop working immediately |
| `DELETE /api/v1/applications/{id}` | Delete an application (rejected if Keys or usage exist) |

## Users & Permission Governance

### Users

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/users` | List users (requires `user:read`; platform administrators can filter by `organization_id`) |
| `POST /api/v1/users` | Create a user (requires `user:manage`; supports specifying `role` or `permission_group_id`; platform administrators can specify the owning organization) |
| `GET /api/v1/users/invite-options` | Check whether email invitations are available (requires `user:manage`) |
| `POST /api/v1/users/invite` | Create a pending user and send a one-time email invitation (supports `role` or `permission_group_id`) |
| `POST /api/v1/users/{id}/invitation/resend` | Resend the invitation to a pending user and invalidate the old link |
| `DELETE /api/v1/users/{id}/invitation` | Revoke the invitation of a pending user |
| `PATCH /api/v1/users/{id}` | Update role / status / password / owning organization |

`POST /api/v1/users` passwords must be 8–128 characters containing both letters and numbers (no leading or trailing spaces); alternatively submit `generate_password: true` for the server to generate a 16-character readable initial password via `crypto/rand` (returned only once in `generated_password` with `Cache-Control: no-store`, never stored in plaintext or written to audit logs). The console provides a generate button beside the password field and shows a one-time credentials modal upon creation with one-click copy for the login URL, account, initial password, or all credentials.

### Permission Catalog, Permission Groups & Per-User Overrides

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/permissions/catalog` | Query all 7 modules / 32 permission nodes and 5 system presets (`pending` / `viewer` / `developer` / `project_admin` / `org_admin`) |
| `GET /api/v1/permission-groups` | List organization-level custom permission groups (platform administrators can filter by `organization_id`) |
| `POST /api/v1/permission-groups` | Create a custom permission group (requires `permission_group:manage`; cannot exceed the operator's own effective permissions) |
| `PATCH /api/v1/permission-groups/{id}` | Update a custom permission group's name, description, and permission nodes |
| `DELETE /api/v1/permission-groups/{id}` | Delete an unused custom permission group (returns `409` if still assigned to members) |
| `GET /api/v1/users/{id}/permissions` | View a member's assigned preset/permission group, per-user Allow/Deny overrides, and effective permissions |
| `PUT /api/v1/users/{id}/permissions` | Update a member's role/preset or custom permission group and configure per-user node-level Allow/Deny overrides |

Effective permissions are resolved in real time as `base permissions (custom permission group first, otherwise role preset) + per-user allow - per-user deny`, with `Deny` taking precedence over `Allow`. `org_owner` and `platform_admin` always retain full administrative permissions; modifying your own or a higher-privileged protected account's permissions is forbidden, as is granting permission nodes you do not possess.

## System Settings

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/system/settings` | Get public registration, unified gateway URL, client quota exposure settings, and current-organization SCIM status (platform administrators only) |
| `PATCH /api/v1/system/settings` | Update public registration, owning organization, default role, email verification, unified gateway URL, and client quota settings (platform administrators only) |

Both `GET` and `PATCH /api/v1/system/settings` responses include `scim_base_url` and `scim_token_configured`; the URL is derived from the current request, and the flag reports whether the current organization has an unrevoked SCIM token.

### Enterprise identity (SAML / SCIM)

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/auth/saml-providers` | Read enabled SAML provider IDs and display names for the login page |
| `GET /api/v1/auth/saml/{id}/login` | Start a signed AuthnRequest and browser binding |
| `POST /api/v1/auth/saml/{id}/callback` | Consume the IdP Response and establish a session |
| `GET /api/v1/auth/saml/{id}/metadata` | Return SP metadata XML |
| `GET /api/v1/system/saml-providers` | List SAML configuration for the current organization (platform administrators only; the SP private key is never returned) |
| `POST /api/v1/system/saml-providers` | Create configuration and generate the SP certificate/key (platform administrators only) |
| `PATCH /api/v1/system/saml-providers/{id}` | Update IdP and role settings (platform administrators only) |
| `GET /api/v1/system/saml-providers/{id}/metadata` | Read saved IdP metadata |
| `PUT /api/v1/system/saml-providers/{id}/metadata` | Upload and parse IdP metadata (JSON `idp_metadata_xml` field, 1 MiB maximum) |
| `DELETE /api/v1/system/saml-providers/{id}` | Delete a SAML provider (platform administrators only) |
| `POST /api/v1/scim/tokens` | Generate the organization SCIM token (`user:manage`; plaintext appears once and the response uses `Cache-Control: no-store`) |
| `DELETE /api/v1/scim/tokens` | Revoke the organization SCIM token (`user:manage`) |

SAML responses include ACS, SP metadata URL, `sp_entity_id`, and `sp_certificate`; `idp_metadata_xml` is not repeated in list responses. The SCIM v2 base URL is `/api/v1/scim/v2` with Bearer authentication. See the enterprise access guide for User mapping, errors, the empty Groups collection, and audit behavior.
| `GET /api/v1/system/gateway-info` | Get the unified gateway base URL configured in system settings (accessible to any authenticated user; empty means auto-detect) |
| `GET /api/v1/system/email/settings` | Get the email service configuration; the SMTP password is returned only as a saved/not-saved flag (platform administrators only) |
| `PATCH /api/v1/system/email/settings` | Update SMTP, sender, and public access URL settings (platform administrators only) |
| `POST /api/v1/system/email/test` | Send a test email using the saved configuration (platform administrators only) |
| `GET /api/v1/system/fx-rates` | Get FX synchronization settings and cached exchange rates |
| `PATCH /api/v1/system/fx-rates/settings` | Update auto-sync toggle and sync interval hours (1–168, platform administrators only) |
| `PUT /api/v1/system/fx-rates/{currency}` | Update a non-USD currency exchange rate and manual override flag (platform administrators only) |
| `POST /api/v1/system/fx-rates/sync` | Trigger an immediate FX rate pull from Frankfurter (ECB) and Open ER-API (platform administrators only) |
| `GET /api/v1/system/guardrail-policy` | Get the organization Guardrails policy (requires `audit:read` or `org:read`) |
| `PATCH /api/v1/system/guardrail-policy` | Partially update the organization Guardrails policy (requires `org:manage`) |

`PATCH /api/v1/system/settings` submits the full configuration: `public_registration_enabled`, `registration_organization_id`, `registration_role`, `email_verification_required`, optional `gateway_base_url` (leave blank to auto-detect on the console), and optional `expose_upstream_balance_to_clients` (default `false`; when enabled and no budget window applies, `GET /v1/quota` returns cached 60s upstream provider balance/quota windows). The organization may be empty only when public registration is disabled. Public registration is disabled by default. Before enabling it, you must select an existing organization and a default role of `pending` (default, zero-permission until assigned) / `viewer` / `developer`; each IP may submit at most 5 registrations per minute. When email verification is disabled, a session is established immediately after successful registration; when enabled, a pending account is created and an email is sent first, and a session is established only after verification. These operations are recorded as audit events `system.settings_updated`, `user.self_registered`, `email.verification_sent`, and `auth.email_verified`.

Email tokens are generated by the server with `crypto/rand`, hashed with HMAC-SHA256 before storage, and only the hash and expiry are stored. Verification, invitation, and password reset each use their own one-time token; resending invalidates the old token, and revoking an invitation immediately invalidates the current link.

`GET /api/v1/system/guardrail-policy` returns the organization's Guardrails policy; an organization without a stored row receives the disabled defaults. `PATCH /api/v1/system/guardrail-policy` updates only submitted fields, preserves omitted fields, and returns the complete policy after success. `input_enabled`, `output_enabled`, and `pii_redaction` are booleans; `secret_action` accepts `off`, `redact`, or `block`; `prompt_injection_action` accepts `off`, `flag`, or `block`. `blocked_keywords` accepts at most 500 entries, each 1-100 characters after trimming. `custom_rules` accepts at most 100 entries, each with `name`, `pattern`, and `action`; the name is 1-100 characters, the regex is 1-500 characters and compilable, and the action accepts `block` or `redact`. The response also includes `updated_by` and `updated_at`. A successful update records the `guardrail.policy_updated` audit event.

| Status | `code` | `reason` | Scenario |
| --- | --- | --- | --- |
| 400 | `GUARDRAIL_SECRET_ACTION_INVALID` | `secret-action-must-be-off-redact-or-block` | Invalid secret-detection action |
| 400 | `GUARDRAIL_INJECTION_ACTION_INVALID` | `prompt-injection-action-must-be-off-flag-or-block` | Invalid prompt-injection action |
| 400 | `GUARDRAIL_KEYWORDS_INVALID` | `blocked-keywords-must-have-at-most-500-entries-of-1-to-100-characters` | Invalid keyword count or length |
| 400 | `GUARDRAIL_RULES_INVALID` | `custom-rules-must-have-valid-name-pattern-and-action` | Invalid custom-rule count, name, regex, or action |
| 403 | `PERMISSION_DENIED` | `organization-read-permission-is-required` | Reading requires `audit:read` or `org:read` |
| 403 | `PERMISSION_DENIED` | `permission-denied` | Updating requires `org:manage` |
| 500 | `GUARDRAIL_POLICY_READ_FAILED` | `failed-to-query-guardrail-policy` | Policy read failed |
| 500 | `GUARDRAIL_POLICY_UPDATE_FAILED` | `failed-to-update-guardrail-policy` | Policy update failed |

For `GUARDRAIL_RULES_INVALID`, the response returns `params.rule` with the name of the invalid rule; this parameter is omitted when the rule count limit is exceeded. `detail` contains the specific reason, and regex compilation failures return the original Go regexp error text.

## Budgets

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/budgets` | List budget windows |
| `POST /api/v1/budgets` | Create a budget window |
| `PATCH /api/v1/budgets/{id}` | Adjust the budget limit |
| `DELETE /api/v1/budgets/{id}` | Delete a budget window |

For organization-level budgets, `scope_id` may be omitted or set to `organization`; the server uses the current organization ID. Budgets also support `project`, `application`, and `api_key` scopes.

Creation and responses include `soft_threshold_percent` (1-99; send `null` to clear it) and `soft_action` (`alert` or `downgrade_cost` when a threshold is configured). For PATCH, omitting `soft_action` preserves its current value; explicit `null` first clears it, normalizes it to `alert` while a threshold remains, and can leave an empty string when no threshold remains, so a response may contain `soft_action: ""`. Explicit `null` for `soft_threshold_percent` clears the threshold and resets the action to `alert`. When a threshold is configured and the action is omitted, `alert` is the default.

## Proactive Alerts

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/alerts/rules` | Get the organization's effective alert rules (defaults before first save) |
| `PATCH /api/v1/alerts/rules` | Update the alert-rule snapshot and write an audit record |
| `GET /api/v1/alerts/channels` | List alert channels; secrets are never returned |
| `POST /api/v1/alerts/channels` | Create an Email, Webhook, DingTalk, Feishu, WeCom, or Slack channel |
| `PATCH /api/v1/alerts/channels/{id}` | Update a channel; omitting the secret keeps it, and an empty string clears it |
| `DELETE /api/v1/alerts/channels/{id}` | Delete a channel and its outbox rows |
| `POST /api/v1/alerts/channels/{id}/test` | Make a real delivery attempt and return sanitized failure details |
| `GET /api/v1/alerts/deliveries` | List the latest 100 sanitized delivery records |

`channel_type` accepts `email`, `webhook`, `dingtalk`, `feishu`, `wecom`, and `slack`. An Email target can contain comma-separated valid addresses; the other channel types require an HTTP/HTTPS bot webhook URL. A signing secret is available only for `webhook`, `dingtalk`, and `feishu`; `wecom` and `slack` reject a non-empty secret with `400 ALERT_CHANNEL_SECRET_UNSUPPORTED`. Secrets are encrypted at rest, and the API exposes only `has_secret`. Unsigned DingTalk and Feishu bots must use a custom keyword on the bot side, and that keyword must contain `Omniflux`.

Alert rules support `cost_anomaly_enabled` (default `false`), `cost_anomaly_multiplier` (default `3.0`, range 1.1-100), `cost_anomaly_min_amount` (default `1`, range >=0), `budget_forecast_enabled` (default `true`), and `budget_forecast_percent` (default `100`, range 50-200). Omitting a field on PATCH preserves its value. Validation failures return `code=ALERT_RULES_INVALID` with `cost-anomaly-multiplier-must-be-between-1.1-and-100`, `cost-anomaly-min-amount-must-be-non-negative`, or `budget-forecast-percent-must-be-between-50-and-200`.

Two new events are available: `budget.forecast_exceeded` and `cost.anomaly_detected`, both with `warning` severity. Budget forecast detection considers active budget windows and uses the same enforcement amount as budget checks (`spent_amount + reserved_amount`). It notifies when `elapsed >= 10%` and `projected = used / elapsed` reaches `limit * budget_forecast_percent / 100`; one notification is deduplicated per window and UTC day. Cost anomaly detection is evaluated independently by organization and `cost_currency`, without FX conversion. It notifies when today's UTC successful-usage cost reaches the minimum amount and the average of the prior 7 complete UTC days with positive cost multiplied by the configured multiplier; at least 3 positive baseline days are required, and one notification is deduplicated per organization, currency, and UTC day. Metadata contains the evaluated amounts, thresholds, and the top three projects and model services by today's cost.

## Model Access

### Platform Proxies

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/proxies` | List proxy nodes, per-provider failover pools, policy settings, and provider options (platform administrators only) |
| `POST /api/v1/proxies` | Create a platform proxy with provider bindings and priorities (platform administrators only) |
| `PATCH /api/v1/proxies/{id}` | Update a platform proxy and its provider bindings (platform administrators only) |
| `DELETE /api/v1/proxies/{id}` | Delete a platform proxy and reconcile affected providers (platform administrators only) |
| `POST /api/v1/proxies/{id}/test` | Probe connectivity through a proxy node |
| `PUT /api/v1/proxies/providers/{providerKey}/order` | Update failover priority order and binding enablement for a provider pool |
| `POST /api/v1/proxies/providers/{providerKey}/switch` | Manually switch the sticky active proxy for a provider |
| `POST /api/v1/proxies/providers/{providerKey}/probe` | Probe all proxies in a provider pool and evaluate failover |
| `GET /api/v1/proxies/failover-events` | List proxy failover and switch history events |
| `GET /api/v1/proxies/settings` | Get proxy governance failover policy settings |
| `PATCH /api/v1/proxies/settings` | Update proxy failover policy (probe intervals, thresholds, cooldown, sticky/auto-soak failback) |

### Provider Accounts

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/provider-catalog` | Provider catalog, grouped by model vendor / cloud platform (including official `openai`, `anthropic`, `gemini`) / third-party service / custom; each entry includes `default_protocol`, plan, and region variants |
| `GET /api/v1/provider-accounts` | List provider accounts (including `api_protocol`, active probe state, 24h heartbeat bar, active proxy summary, and 24h passive statistics) |
| `GET /api/v1/provider-accounts/availability` | Provider-level availability overview, 24h heartbeat bars, and scheduled check policy |
| `GET /api/v1/provider-accounts/usage-summaries` | Batch balance/plan quota summaries for provider accounts that support automatic queries |
| `POST /api/v1/provider-accounts/test-all` | Probe all active provider accounts in the current organization and persist results |
| `POST /api/v1/provider-accounts` | Create a provider account (credentials are stored encrypted; specify `api_protocol` such as `openai_responses`, `openai_chat`, `anthropic_messages`, `gemini_native`, `azure_openai`, `bedrock`, or `vertex`; OpenAI/Anthropic/Gemini/compatible accounts isolate `base_url` and protocol per account) |
| `PATCH /api/v1/provider-accounts/{id}` | Update a provider account (supports updating `api_protocol`, name, endpoint, and rotating the API Key; leave API Key blank to keep it unchanged) |
| `PATCH /api/v1/provider-accounts/{id}/status` | Enable or disable an account and refresh the upstream engine |
| `GET /api/v1/provider-accounts/{id}/models` | Fetch the upstream model list using the saved credentials, and fill in known input/output prices from models.dev; plan accounts return zero prices with `pricing_kind=plan` |
| `GET /api/v1/provider-accounts/{id}/balance` | Query supported account balances and plan quotas. Responses separate `balances` from `plan_quotas`; providers without automatic support return `quota_support=unsupported` |
| `POST /api/v1/provider-accounts/{id}/test` | Manual connectivity and credential probe (persists check history and updates health state) |
| `GET /api/v1/provider-accounts/{id}/health-history` | Query 24h/7d availability, avg/P95 latency, and recent check records for an account |
| `GET /api/v1/provider-health/settings` | Get scheduled provider health check settings |
| `PATCH /api/v1/provider-health/settings` | Update scheduled provider health check settings (platform administrators only) |
| `DELETE /api/v1/provider-accounts/{id}` | Delete a provider account |

The console lets you select discovered models and carry them into the new model service form, where price, quality score, priority, and weight can be adjusted before saving. There is no unified automatic upstream source for the quality score, so a neutral default of 0.5 is used.

### Route Policies

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/route-policies` | List route policies with bound model services and 24h traffic/fallback/TTFT stats |
| `POST /api/v1/route-policies` | Create a route policy (10 strategies including `auto_orchestrator`, compare currency, 4D weights, conditional rules, retry policy, circuit breaker, and `session_affinity`) |
| `PATCH /api/v1/route-policies/{id}` | Update policy fields (omitted fields preserved; increments `version`) |
| `PATCH /api/v1/route-policies/{id}/status` | Enable or disable a route policy (returns 409 `POLICY_IN_USE` while bound to model services) |
| `POST /api/v1/route-policies/{id}/clone` | Clone an existing route policy |
| `POST /api/v1/route-policies/simulate` | Zero-cost router Dry-Run simulator (supports draft params, FX normalization, conditional rules, failover trace) |
| `POST /api/v1/route-policies/{id}/playground` | Execute a live route playground call (`source=route_playground`) and record decision trail |
| `GET /api/v1/route-policies/{id}/overview` | Policy overview with baseline cost savings, hit share, and per-model performance |
| `GET /api/v1/route-policies/{id}/metrics` | Real-time policy metrics (TTFT P50/P95, OTPS, RPM/TPM, time series, error distribution) |
| `GET /api/v1/route-policies/{id}/decisions` | Paginated policy decisions with `decision_detail` and `attempt_trail` |
| `DELETE /api/v1/route-policies/{id}` | Delete a route policy |

Route policies support 10 scheduling modes (`auto_orchestrator`, `balanced`, `cost_first`, `quality_first`, `latency_first`, `reliability_first`, `weighted`, `round_robin`, `strict_failover`, `custom`) plus `session_affinity` (`enabled`, `ttl_seconds`, `key_strategy`: `auto`/`user_id`/`header_only`) and `orchestrator_config` (`session_mode`: `adaptive`/`per_turn`/`sticky_upgrade`, `sticky_context_tokens`, `long_context_threshold`, `thresholds`, and optional four-tier `tiers`); `model_candidates` also support `context_window`, `capabilities` (`vision`, `tools`, `reasoning`, `json_mode`, `streaming`, `prompt_caching`, `responses_api`, `pdf_input`), `tags`, optional tiered pricing (`cache_read_cost_per_million`, `cache_write_cost_per_million`), and mixed settlement currencies within one model service.

### Model Services

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/model-services` | List model services (including `expose_router`, `router_model_id`, `response_cache`, and candidates) |
| `POST /api/v1/model-services` | Create a model service and its candidates (supports `expose_router`, `router_model_id`, and `response_cache`) |
| `PATCH /api/v1/model-services/{id}` | Update a model service (candidates are upserted by stable key; removed candidates keep their history; an omitted `response_cache` remains unchanged) |
| `PATCH /api/v1/model-services/{id}/status` | Enable or disable a model service |
| `PATCH /api/v1/model-candidates/{id}/status` | Enable or disable a single candidate model |
| `GET /api/v1/model-candidates/{id}` | Look up the model service a candidate belongs to, used for audit resource navigation |
| `GET /api/v1/model-services/{id}/grants` | List organization/department/project grants of a model service |
| `POST /api/v1/model-services/{id}/grants` | Add or update a grant; supports `read` and `invoke` |
| `DELETE /api/v1/model-services/{id}/grants/{grantID}` | Revoke a grant |
| `DELETE /api/v1/model-services/{id}/response-cache` | Synchronously purge a model service response cache, return `deleted`, and write an audit event |
| `DELETE /api/v1/model-services/{id}` | Delete a model service |

A model service accepts `response_cache` (`{"enabled":false,"ttl_seconds":600}`; `ttl_seconds` is 1-86400). When enabled, the data plane returns cached results for identical requests within the TTL and exposes `X-Omniflux-Cache: HIT/MISS/BYPASS`. A cache hit records `cost=0` and `cache_hit=true`. The purge endpoint requires `model_service:manage` and synchronously deletes keys with Redis `SCAN`.

Model services default to `expose_router = false` so ordinary provider groups only expose their active concrete `upstream_model` IDs via `GET /v1/models` and `GET /v1beta/models` (internal or localized group names are never leaked as callable model IDs). Only services explicitly marked `expose_router = true` with a valid ASCII `router_model_id` (e.g. `omniflux/auto`) appear as an additional smart-router entry (`owned_by: "omniflux-router"`). Invalid IDs return 400 `SERVICE_ROUTER_MODEL_ID_INVALID` and organization duplicates return 409 `SERVICE_ROUTER_MODEL_ID_EXISTS`. By default, a model service is created with an organization-level `read + invoke` grant; after the organization grant is revoked, it can be opened only to specific departments or projects. `read` governs `GET /v1/models`, and `invoke` governs chat, embeddings, and agent execution; the project that owns the API Key determines the visible scope. Account and service lists additionally return the success rate, average latency, last call, number of available candidates, and health status for the last 24 hours; no traffic is marked "unverified", which is not the same as healthy.

Each model candidate records its provider account's settlement currency, and one model service may mix candidates with different currencies. Costs are written to usage in the actual settlement currency and aggregated by currency; mixed-currency requests reserve budgets separately per currency, using the most expensive chain candidate in each currency. The public price catalog provides only USD reference prices, and other currencies are not converted automatically. Account balances keep the vendor's original currency and unit, with no implicit exchange-rate conversion. The balance API separates monetary balances and plan windows through `balances` and `plan_quotas`. The vendor catalog exposes `pricing_kind`, `quota_kind`, and `quota_support`. Providers without automatic quota support return an unsupported status instead of fabricated usage.

Usage summaries and details cover business API calls, prompt debugging, and agent debugging, and distinguish them by `source`: `api`, `prompt_debug`, `agent_debug`. With multiple currencies, `cost_currency=MIXED` and the amount for each currency is returned separately in `costs`, with no cross-currency summing.

### API Keys

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/api-keys` | List API Keys; `expired` means enabled but past its validity period (the data plane rejects such Keys) |
| `POST /api/v1/api-keys` | Create an API Key (plaintext is returned only once; a Key-level rate limit can be set) |
| `PATCH /api/v1/api-keys/{id}` | Update status and Key-level rate limit; omitted fields stay unchanged, and passing `null` for `rate_limit_per_min` clears the limit |
| `DELETE /api/v1/api-keys/{id}` | Soft-delete an API Key |

## Enterprise Assets

Asset types are `prompt_template`, `agent`, `datasource`, `knowledge_base`, and `plugin`. Assets are always isolated by organization; creating and updating produces an immutable draft version, which becomes the current version only after publishing. Updates and rollbacks must carry `expected_version` to prevent concurrent overwrites; a rollback copies a previously published version as a new version and does not modify history. DataSource, KnowledgeBase, and Plugin assets provide registration, versioning, authorization, and audit governance in this phase; gateway query, retrieval, and plugin execution are not enabled yet. Asset list and detail responses include an optional `subtype`: DataSource uses `spec.type`, KnowledgeBase uses `spec.backend`, and Plugin uses `spec.type`; PromptTemplates and Agents omit the field. `subtype` is a stable identifier only; the admin console maps it to localized labels.

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/assets?type={assetType}` | List assets, optionally filtered by type |
| `POST /api/v1/assets` | Create an asset with draft v1 |
| `GET /api/v1/assets/{id}` | Asset details, latest configuration, and version chain |
| `PATCH /api/v1/assets/{id}` | Save a new draft version |
| `POST /api/v1/assets/{id}/publish` | Publish the latest draft |
| `POST /api/v1/assets/{id}/rollback` | Roll back and produce a new published version |
| `PATCH /api/v1/assets/{id}/status` | Disable, re-enable, or archive an asset |
| `PUT /api/v1/assets/{id}/secrets` | Replace only the sensitive fields present in the request; omitted fields are retained and empty strings are deleted |
| `POST /api/v1/assets/{id}/test-connection` | Test DataSource connectivity; the result is not persisted |
| `GET /api/v1/assets/{id}/versions/{versionID}` | Get a version's configuration snapshot |
| `GET /api/v1/assets/{id}/versions/diff?from=...&to=...` | Get a unified diff between two versions |
| `POST /api/v1/assets/{id}/render` | Render an admin-side preview using a specified version |
| `POST /api/v1/assets/{id}/run` | Run against a real model; a single model supports SSE streaming, multiple models run a comparison |
| `GET /api/v1/assets/{id}/runs` | List the latest 100 prompt model run records |
| `GET /api/v1/assets/{id}/agent/sessions` | List the current administrator's Agent debug sessions |
| `POST /api/v1/assets/{id}/agent/chat` | Send an Agent message; supports non-streaming and `started/delta/result/error` SSE events; invalid input returns 400 (404 if the session or version does not exist), `code` is an uppercase error code, `reason` is a kebab-case identifier, and the English explanation is in `detail` |
| `GET /api/v1/assets/{id}/agent/runs` | List the latest 100 Agent run records |
| `GET /api/v1/assets/{id}/agent/sessions/{sessionID}` | Get a session's configuration and full message history |
| `DELETE /api/v1/assets/{id}/agent/sessions/{sessionID}` | Delete the current administrator's debug session and its messages |
| `GET /api/v1/assets/{id}/evaluation-sets` | List evaluation sets and test cases |
| `POST /api/v1/assets/{id}/evaluation-sets` | Create an evaluation set (1-50 cases) |
| `DELETE /api/v1/assets/{id}/evaluation-sets/{setID}` | Delete an evaluation set, keeping historical runs |
| `PATCH /api/v1/assets/{id}/evaluation-sets/{setID}` | Edit an evaluation set's name, description, and full case set |
| `GET /api/v1/evaluation-sets` | Organization-level evaluation set governance list, including owning template, run count, match rate, and latest run |
| `POST /api/v1/assets/{id}/evaluate` | Batch-run an evaluation set and output a summary of match rate, cost, and latency |
| `POST /api/v1/assets/{id}/evaluation-runs/{groupID}/quality-score` | Apply the AI review average score for a model service in an evaluation group to matched candidate quality scores |
| `GET /api/v1/assets/{id}/grants` | List effective grants |
| `POST /api/v1/assets/{id}/grants` | Add or update organization/department/project grants |
| `DELETE /api/v1/assets/{id}/grants/{grantID}` | Revoke a grant |

`asset_grants.actions` supports `read` and `invoke`. The data plane resolves grants by the project that owns the API Key; `read` governs configuration reads, and `invoke` governs rendering or Agent calls; admin-side write operations are controlled by RBAC. Archiving is irreversible, and all lifecycle and grant changes are written to the audit log.


New asset types use dedicated RBAC nodes: `datasource:read/manage`, `knowledge_base:read/manage`, and `plugin:read/manage`. Draft saves validate required fields, enums, URLs, numeric ranges, and KnowledgeBase model-service references by asset type. Validation failures return `ASSET_CONFIG_INVALID` with a kebab-case `reason` and the field in `params.field`.

DataSource `spec.type` accepts `postgresql`, `mysql`, `http_api`, `object_storage`, and `rest_service`; `mode` defaults to `readonly`. Database `host`, `port`, `database`, and `username`, plus HTTP/object-store `base_url` and `bucket`, are stored in version content. `query_policy.max_rows` defaults to 100 (1-10000), and `timeout_seconds` defaults to 5 seconds (1-60). KnowledgeBase `backend` is fixed to `external`; optional `retrieval_url`, `embedding_model_service_id`, `rerank_model_service_id`, chunking, vector store, sources, and governance fields are supported, and referenced model services must exist in the organization. Plugin `runtime.type` accepts `external_http` and `mcp_server`, `endpoint` must be HTTP/HTTPS, and `capabilities` accept only forms such as `network:host`, `secret:name:read/write`, `model:invoke`, and `database:name:readonly`.

Sensitive fields are not part of immutable versions. DataSource accepts `password/token`, while KnowledgeBase and Plugin accept `api_key/token`. Secrets are stored as current asset values, rollback restores only the non-sensitive `spec`, and details return sorted `secret_fields`. Connection tests read the latest draft and current secrets: PostgreSQL runs `SELECT 1`; HTTP/REST/object-storage makes one GET to `base_url`, with status below 500 considered reachable; MySQL returns `supported:false`. Only `token` is used as a Bearer value in this phase; other credentials are stored but not interpreted. Redirects are not followed for credentialed requests, and results and audit records contain no secrets.
An Agent configuration includes `prompt_template_id`, `prompt_version_id`, `model_service_id`, optional generation parameters, and `max_history_messages`. Each session pins the Agent version and initial variables at creation time, and later messages reuse these settings; admin-side sessions are isolated by the user who created them. Run records store the request/response, tokens, cost, latency, and errors; audit metadata does not store message or variable contents.

Model debugging uses the existing model service routing, fallback, timeout, and price configuration. A single streaming run returns `started/delta/result/error` SSE events; a comparison covers at most 4 models. Run records store the version, tokens, cost, latency, provider, schema validation, and errors. `output_schema` is a standard JSON Schema with external references disallowed; model output is validated again on the server.

Batch evaluation supports the deterministic rules `exact`, `contains`, and `regex` plus `judge` AI review; the evaluation request accepts `judge_model_service_id`, and the response includes score, review reason, review errors, summary scoring, per-service scores, and review-call cost. The write-back endpoint locates candidates by `provider + upstream_model`, applies `score / 5` to `quality_score`, writes an audit event for each candidate, and returns `updated_candidates` and `unresolved_runs`. A run covers at most 50 cases and 4 models with limited execution concurrency. Results can be used to compare match rate, cost, and latency; they do not represent human or model subjective scoring in open-ended semantics.

### MCP servers

MCP servers are organization-scoped remote resources. Only `streamable_http` and `sse` are supported; `stdio` is not accepted. Read access requires `agent:read`; writes and connectivity checks require `agent:manage`.

| Method | Path | Description |
| --- | --- | --- |
| `GET /api/v1/mcp/servers` | | List MCP servers |
| `POST /api/v1/mcp/servers` | | Create an MCP server |
| `GET /api/v1/mcp/servers/{id}` | | Get an MCP server |
| `PATCH /api/v1/mcp/servers/{id}` | | Update configuration; omitting `auth` keeps credentials and empty credential fields clear them; omitting `allowed_tools` / `blocked_tools` or passing null preserves them, while `[]` clears them |
| `DELETE /api/v1/mcp/servers/{id}` | | Delete an MCP server |
| `POST /api/v1/mcp/servers/{id}/check` | | Run initialize and tools/list and update the latest check |

Fields include `id`, an organization-unique `name`, `description`, `transport`, `url`, `auth`, `allowed_tools`, `blocked_tools`, `timeout_seconds` (1-120, default 30), `enabled`, and the latest check result. `auth.type` accepts `none|bearer|headers`. The API returns only `has_credentials` and `credential_names`; token and header values are never returned. Blocked tools are excluded from check results and cannot execute at runtime.

Lifecycle and check actions are audited as `mcp_server.created`, `mcp_server.updated`, `mcp_server.deleted`, and `mcp_server.checked`.

Agent specs accept an optional field:

```json
{
  "mcp_tools": [
    {"server_id": "uuid", "tools": ["*"]}
  ]
}
```

Use `["*"]` for every effective tool on a server or list real tool names. Draft saves validate that the server belongs to the organization. Disabled servers can be saved but are skipped at runtime. Debug SSE adds `tool_call` and `tool_result` while preserving `started`, `delta`, `result`, and `error`. Agent chat responses and run-history items include `tool_calls` records matching the `agent_tool_calls` table. The 8-round limit returns `AGENT_TOOL_ROUND_LIMIT` / `agent-tool-round-limit-reached`.

### Platform plugin runtime

Platform plugins are separate from Plugin assets in enterprise assets. `platform_plugins` represents one logical plugin. `name` is the logical identity within an organization, while `version` is a release version; version history is stored in `plugin_versions` and is unique by `plugin_id + version`. The returned `id` is a platform-generated internal primary key UUID, not plugin identity, and developers must not declare `id` in a manifest. Installing the same `name` again conflicts; use upgrade for a new release. `current_version` stores the current release string. Reads require `plugin:read`; installation, lifecycle changes, and invocation require `plugin:manage`.

| Method | Path | Description |
| --- | --- | --- |
| `GET /api/v1/plugins` | | List platform plugins |
| `POST /api/v1/plugins` | | Upload an `.ofp` plugin package; the body is `multipart/form-data` with a `package` field |
| `GET /api/v1/plugins/{id}` | | Get a platform plugin |
| `POST /api/v1/plugins/{id}/start` | | Start or connect a plugin |
| `POST /api/v1/plugins/{id}/stop` | | Stop a plugin |
| `POST /api/v1/plugins/{id}/enable` | | Enable a disabled plugin |
| `POST /api/v1/plugins/{id}/disable` | | Disable a plugin and stop its runtime |
| `POST /api/v1/plugins/{id}/upgrade` | | Upload a new `.ofp` version; the body is `multipart/form-data` with a `package` field |
| `GET /api/v1/plugins/{id}/versions` | | List versions available for rollback |
| `POST /api/v1/plugins/{id}/rollback` | | Roll back; the body is `{"version": "1.0.0"}` |
| `DELETE /api/v1/plugins/{id}` | | Uninstall a plugin and its version history |
| `POST /api/v1/plugins/{id}/invoke` | | Invoke a plugin; the body is `{"input": <opaque-json-value>}` |
| `GET /api/v1/plugins/{id}/status` | | Return status and probe health |

Developers declare only `name` and `version` in a manifest; a top-level `id` is rejected. `extension_points` accept `pre_chat`, `post_chat`, `guardrail`, `route`, and `audit`; each declaration requires its mapped permission. `ui_extensions` are structured declarations using the `page`, `panel`, `form`, `table`, `action`, and `menu` types with `slot`, `title`, `description`, `component`, `props`, and `order`. The admin console renders these declarations with built-in templates only and never loads plugin frontend code. Extension calls write `platform_plugin.extension_invoked`; lifecycle actions write `platform_plugin.installed`, `upgraded`, `disabled`, `enabled`, `rolled_back`, and `uninstalled`.

User-visible text fields in `ui_extensions` accept either a string or a `{"default":"...","zh-CN":"..."}` object. The admin console selects the current locale and falls back to `default`. This covers `title`, `description`, `props.text`, `props.button_text`, form labels, placeholders, option labels, table column titles, menu labels, and localized text objects in table rows. Protocol values, field keys, input payloads, and invocation results are never translated automatically.

Plugin packages use the unified `.ofp` extension. The package is a zip archive and must contain `plugin.json` or `plugin.yaml`. `runtime.type` accepts `binary` and `jar`: the host starts the packaged executable for `binary`, and runs the packaged JAR with `java -jar` for `jar`. The host assigns a random port and passes it to the plugin process through `OMNIFLUX_PLUGIN_PORT`; the plugin must serve the contract gRPC service on that port. Every successful invocation writes a `platform_plugin.invoked` audit event. Invocation payloads remain opaque bytes, and JSON byte fields in the admin API use base64 encoding.


## Usage and Audit

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/usage/summary` | Usage summary; supports the same filters as details (including `protocol`), and aggregates by model / service / provider / `by_protocol` / route policy / error type / project / app / key / department / status / source alongside `cache_hits` and `total_cache_creation_tokens` |
| `GET /api/v1/usage/records` | Paginated usage details; supports filtering by project / application / Key / model / status / source / `protocol` / time and includes `cache_hit`, `cache_creation_tokens`, and `protocol` |
| `GET /api/v1/usage/trend` | Daily aggregated trend; supports the dimensions overview / model / model service / project / project+application / project+model service / project+model service+application / department+project / department+project+application / department+project+model service / department+project+model service+application / application / API Key / provider / department / status / source / route policy / error type |
| `GET /api/v1/usage/records/export` | Export usage details as CSV using the current filters (25 columns including `protocol`, `cache_creation_tokens`, and `cache_hit`) |
| `GET /api/v1/audit-events` | Paginated audit events; supports filtering by identity / action / resource type (exact match) / result / time, and includes the affected resource's name and whether it still exists (`resource_exists`); `action` uses contains matching |
| `GET /api/v1/audit-events/export` | Export audit events as CSV with `audit:read`; filters match the list endpoint, output columns are fixed as id, created_at, actor_type, actor_name, action, resource_type, resource_id, result, ip_address, user_agent, request_id, before_state, after_state, and the limit is 50,000 rows |
| `GET /api/v1/audit-events/{id}` | Audit event details |

The audit list returns, for each event, `resource_name` (the name of the affected resource) and `resource_exists` (whether the resource still exists; a soft-deleted API Key counts as nonexistent): if the resource still exists, the current name is used; if deleted, the name recorded in the audit snapshot is used. For grant events, whether the owning model service / asset still exists is what counts. Delete operations write the deleted resource's name into the pre-change snapshot (for budget records, the owning scope and quota), and grant changes record the owning model service or asset.

## Error Format

Admin plane errors return only machine-readable fields, not localized text:

```json
{
  "code": "ORG_NOT_FOUND",
  "reason": "organization-does-not-exist",
  "params": {},
  "detail": ""
}
```

| Field | Description |
| --- | --- |
| `code` | Stable, coarse-grained error code |
| `reason` | Stable, fine-grained reason; the console frontend renders text in the current language from it |
| `params` | Structured error parameters, e.g. retry seconds, field name, version number |
| `detail` | Optional technical detail or raw upstream error; not to be used as UI text |

The console frontend renders its Chinese/English text only from `reason` and `params`; do not rely on natural language returned by the backend.
