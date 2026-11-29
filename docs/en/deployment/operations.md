# Bootstrap & Operations

Operational guides for administrator credentials, health probes, and Prometheus metrics.

## Bootstrap & Account Governance

- **Automatic Bootstrap**: Initializes the Platform Admin account upon first run if the database is empty.
- **Registration**: Closed by default. Platform Admins can enable public registration with a default assigned organization and role (Developer or Viewer).
- **SMTP Integration**: Configurable email integration for team invitations, email verification, and password resets.
- **One-Time Passwords**: Generated initial passwords are shown once in the console UI with a copy button.

## Offline Administrator Password Reset

Reset admin credentials via the CLI if email recovery is unavailable:

### From Source
```bash
go run ./cmd/omniflux reset-password \
  --email admin@example.com \
  --password "NewStrongPassword123456!"
```

### Using Docker
```bash
docker run --rm \
  -e OMNIFLUX_DATABASE_URL="postgres://user:pass@host:5432/omniflux?sslmode=require" \
  omniflux:latest reset-password \
  --email admin@example.com \
  --password "NewStrongPassword123456!"
```

Requires only `OMNIFLUX_DATABASE_URL`. Passwords must be 8–128 characters containing both letters and numbers (no leading or trailing spaces).

## Health Probes

| Endpoint | Probe Type | Description |
| :--- | :--- | :--- |
| `GET /livez` | Liveness | Returns 200 as long as the HTTP process is responsive. |
| `GET /readyz` | Readiness | Normally checks PostgreSQL and Redis and returns 200 when ready or 503 on dependency failure. During shutdown draining, it immediately returns 503 with `{"status":"draining"}` without checking dependencies. |

Shutdown sets the draining state first, then allows established HTTP requests and SSE streams to finish within `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS` (30 seconds by default). Streams that exceed the window are cancelled and finalized as `interrupted`, including usage and budget settlement.

## Trusted proxies and source-IP operations

Configure `OMNIFLUX_TRUSTED_PROXIES` when you need to safely use API Key IP whitelists, login auditing, or IP-based management-plane rate limiting. If local Nginx connects directly to Omniflux, use:

```bash
OMNIFLUX_TRUSTED_PROXIES=127.0.0.1/32
```

Also allow only the proxy to reach the Omniflux port through a firewall or security group. Nginx must append to the chain:

```nginx
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
```

Do not pass through the client's `X-Forwarded-For` unchanged; that header may already have been forged by the client. An empty value keeps the legacy behavior, where the source IP can still be forged. When troubleshooting, inspect both the proxy chain and the trusted list.

## Prometheus Metrics

Scrape Prometheus metrics at `/metrics`. The HTTP `path` label is the Chi route template, with `unmatched` for unmatched routes; raw URL paths are never used. Requests rejected by middleware before endpoint matching can use a parent template such as `/v1/*`.

| Metric | Type | Labels |
| :--- | :--- | :--- |
| `omniflux_http_requests_total` | Counter | `method`, `path`, `status` (three-digit status string) |
| `omniflux_http_request_duration_seconds` | Histogram | `method`, `path` |
| `omniflux_dataplane_requests_total` | Counter | `provider`, `state` |
| `omniflux_dataplane_request_duration_seconds` | Histogram | `provider`, `state` |
| `omniflux_dataplane_tokens_total` | Counter | `provider`, `state`, `type` (`input`/`output`/`cached`/`cache_creation`/`reasoning`) |
| `omniflux_dataplane_cost_usd_total` | Counter | `provider`, `state` |
| `omniflux_dataplane_fallbacks_total` | Counter | `protocol`, `from_provider`, `to_provider`, `reason` |
| `omniflux_dataplane_rate_limit_rejected_total` | Counter | `scope` (`api_key` for a key override, `global` for the global default) |
| `omniflux_dataplane_active_streams` | Gauge | None; current committed data-plane streams that have not finished |
| `omniflux_circuit_breaker_redis_fallback_total` | Counter | `op` |
| `omniflux_provider_account_success_rate_24h` | Gauge | `account_id`, `provider` |
| `omniflux_provider_account_probe_status` | Gauge | `account_id`, `provider` |
| `omniflux_proxy_failovers_total` | Counter | `provider_key`, `trigger` |
| `omniflux_proxy_health_status` | Gauge | `provider_key`, `proxy_id` |
| `omniflux_engine_config_applied_version` | Gauge | None; provider configuration version applied by this replica |

## Alert Delivery and Troubleshooting

Alert events cover `budget.soft_threshold`, `budget.hard_exceeded`, `provider.low_balance`, `provider.unhealthy`, `proxy.failover`, and `circuit_breaker.open`. Events are first written to `alert_outbox` for enabled channels that pass organization rules; a channel and dedupe key retain only one task.

Outbox rows have `pending`, `sent`, and `failed` states; each delivery row has a default total-attempt limit of five attempts, including the first. A PostgreSQL advisory-lock lease serializes dispatch so only one replica dispatches at a time. Failures retry with exponential backoff starting at 30 seconds and capped at 15 minutes; reaching that outbox record's `max_attempts` marks the row `failed`. `GET /api/v1/alerts/deliveries` returns only the latest 100 sanitized records.

When troubleshooting, check in order: whether the channel is `enabled`, whether the event rule is enabled, the outbox `state`/`attempts`/`next_retry_at`/`last_error`, and then the delivery API result. Email requires deliverable recipients; a Webhook must return 2xx. With a secret configured, the Webhook carries an HMAC-SHA256 signature header. Notifications contain only sanitized operational fields, never prompt text, response bodies, or credentials.
