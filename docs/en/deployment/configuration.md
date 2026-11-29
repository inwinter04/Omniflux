# Environment Configuration

Omniflux follows 12-Factor principles, configuring all runtime behavior through environment variables.

## Configuration Variables

| Variable | Required | Default | Description |
| :--- | :---: | :--- | :--- |
| `OMNIFLUX_DATABASE_URL` | **Yes** | - | PostgreSQL connection URL (e.g. `postgres://user:pass@host:5432/omniflux?sslmode=require`) |
| `OMNIFLUX_MASTER_KEY` | **Yes** | - | **Critical Secret**: Base64-encoded 32-byte (256-bit) AES key for encrypting stored credentials |
| `OMNIFLUX_API_KEY_PEPPER` | **Yes** | - | **Critical Secret**: Secret salt pepper for API key hashing (**min 32 characters**) |
| `OMNIFLUX_BOOTSTRAP_EMAIL` | **Yes** | - | Initial Platform Admin email on empty database initialization |
| `OMNIFLUX_BOOTSTRAP_PASSWORD`| **Yes** | - | Initial Platform Admin password (**8–128 characters containing both letters and numbers, no leading/trailing spaces**) |
| `OMNIFLUX_ENV` | No | `development` | Environment mode: `development` or `production` |
| `OMNIFLUX_HTTP_ADDR` | No | `127.0.0.1:8080` | Bind IP and port (use `0.0.0.0:8080` for Docker containers) |
| `OMNIFLUX_REDIS_ADDR` | No | `localhost:6379` | Redis host:port connection string |
| `OMNIFLUX_RATE_LIMIT_PER_MIN`| No | `60` | Global default requests/minute rate limit per API key |
| `OTEL_EXPORTER_OTLP_ENDPOINT`| No | - | OTLP/HTTP endpoint for OpenTelemetry traces, such as `http://otel-collector:4318`; supports bare `host:4318`, HTTP/HTTPS, and custom trace paths |
| `OTEL_SERVICE_NAME` | No | `omniflux` | `service.name` in the trace Resource |
| `OMNIFLUX_OTEL_CAPTURE_CONTENT` | No | `false` | Reserved content-capture switch; in the current version, spans are always metadata-only regardless of this setting and never contain prompts, response bodies, or credentials |
| `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS` | No | `30` | Seconds allowed for established HTTP/SSE requests to finish during shutdown; non-integers and values `<=0` fall back to `30`, and values above `600` are clamped to `600` |
| `OMNIFLUX_BUDGET_FAIL_OPEN` | No | `false` | Policy for budget database failures: `false` by default fails closed with 503 `budget_unavailable`; only an explicit `true` logs a warning and allows the request |
| `OMNIFLUX_TRUSTED_PROXIES` | No | empty | Trusted proxy IP addresses/CIDRs separated by commas; any non-empty invalid item rejects startup |

### Trusted proxies and client IP

`OMNIFLUX_TRUSTED_PROXIES` is empty by default. **Upgrading without setting it keeps the existing behavior**: Omniflux continues to read the leftmost `X-Forwarded-For` value. Therefore, **without a trusted-proxy boundary, API Key `allowed_cidrs` can still be bypassed with a forged forwarded header**.

When the value is non-empty, the direct peer must be trusted before `X-Forwarded-For` is accepted. Omniflux walks right-to-left, skips trusted proxies, and returns the first address outside the list. If any chain item is invalid, or the direct peer is not trusted, it uses the direct address. In this mode chi's `RealIP` middleware is disabled, so `X-Real-IP` and `True-Client-IP` no longer change the client IP.

Example: `OMNIFLUX_TRUSTED_PROXIES=10.0.0.8,192.168.0.0/24,2001:db8::/32`. List only the direct proxy and internal proxies in the chain; never use `0.0.0.0/0`, `::/0`, or an overly broad private range. Also use a firewall or security group to prevent bypassing the proxy. The outermost proxy must **append** to the chain (for example, Nginx's `$proxy_add_x_forwarded_for`) and must not pass through a header supplied by the client unchanged.

## OpenTelemetry and Shutdown Draining

`OTEL_EXPORTER_OTLP_ENDPOINT` uses the OTLP/HTTP trace protocol and accepts `http://host:4318`, `https://host:4318`, URLs with `/v1/traces` or a custom path, and a bare `host:4318` (insecure by default). W3C `traceparent`/`tracestate` and Baggage propagation is always enabled. Without an endpoint, the service still creates valid local trace IDs for log correlation but registers no exporter and makes no external trace uploads.

The HTTP root span is `omniflux.http`; each upstream candidate attempt is `omniflux.upstream.attempt`. In the current version, spans always contain only routing, candidate, status, token-count, and other metadata regardless of `OMNIFLUX_OTEL_CAPTURE_CONTENT`. They never include prompts, response bodies, API keys, Authorization headers, session cookies, or proxy credentials; this reserved switch does not change the metadata-only behavior.

On a shutdown signal, `/readyz` immediately stops advertising readiness while established requests continue for up to `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS`. Longer streams are then cancelled and finalized as interrupted, including usage and budget settlement, before buffered traces are flushed.

## Secret Generation Examples

Generate cryptographically secure secrets in your terminal:

### 1. MASTER_KEY (32-byte Base64)
```bash
# Linux / macOS
openssl rand -base64 32

# Windows PowerShell
[Convert]::ToBase64String((1..32 | ForEach-Object { Get-Random -Minimum 0 -Maximum 256 }))
```

### 2. API_KEY_PEPPER (32+ chars)
```bash
# Linux / macOS
openssl rand -hex 24

# Windows PowerShell
-join ((65..90) + (97..122) + (48..57) | Get-Random -Count 40 | ForEach-Object {[char]$_})
```

::: danger Security Warning
`OMNIFLUX_MASTER_KEY` is required to decrypt stored upstream credentials. If lost, existing provider accounts cannot be recovered. Back up this key in a secure vault (e.g. AWS Secrets Manager, HashiCorp Vault).
:::

## Bootstrap Safeguard

::: warning Bootstrap Protection
`OMNIFLUX_BOOTSTRAP_EMAIL` and `OMNIFLUX_BOOTSTRAP_PASSWORD` are processed **only when the database has zero existing users**.

Once initialized, subsequent restarts ignore these variables and log:
`bootstrap skipped, users already exist; bootstrap env vars ignored`

To reset an administrator password, refer to [Bootstrap & Operations](/en/deployment/operations).
:::
