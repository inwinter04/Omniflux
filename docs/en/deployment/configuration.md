# Environment Configuration

Omniflux follows 12-Factor principles, configuring all runtime behavior through environment variables.

## Configuration Variables

| Variable | Required | Default | Description |
| :--- | :---: | :--- | :--- |
| `OMNIFLUX_DATABASE_URL` | **Yes** | - | PostgreSQL connection URL (e.g. `postgres://user:pass@host:5432/omniflux?sslmode=require`) |
| `OMNIFLUX_MASTER_KEY` | **Yes** when provider is `static` or default | - | **Critical Secret**: Base64-encoded 32-byte (256-bit) AES key for encrypting stored credentials |
| `OMNIFLUX_MASTER_KEY_PROVIDER` | No | `static` | Master-key provider: `static`, `vault_transit`, or `aws_kms`; non-static values require complete external KMS configuration |
| `OMNIFLUX_MASTER_KEY_CIPHERTEXT` | **Yes** for external providers | - | Provider ciphertext, always Base64-encoded; the plaintext data key exists only in process memory |
| `OMNIFLUX_VAULT_ADDR` | **Yes** for `vault_transit` | - | HashiCorp Vault address, such as `https://vault.internal:8200` |
| `OMNIFLUX_VAULT_TOKEN` | Choose one for `vault_transit` | - | Vault request token; cannot be combined with `OMNIFLUX_VAULT_TOKEN_ENV` |
| `OMNIFLUX_VAULT_TOKEN_ENV` | Choose one for `vault_transit` | - | Name of the environment variable that holds the Vault token; that variable must not be empty |
| `OMNIFLUX_TRANSIT_KEY_NAME` | **Yes** for `vault_transit` | - | Vault Transit key name used for decrypt and wrap |
| `OMNIFLUX_AWS_KMS_KEY_ID` | No at startup; **Yes** for wrap | - | AWS KMS key ID, key ARN, alias name, or alias ARN; credentials and region use the AWS SDK default chain |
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


## External KMS Master Key Hosting

`OMNIFLUX_MASTER_KEY_PROVIDER` defaults to `static`. That path continues to read the Base64 `OMNIFLUX_MASTER_KEY` directly and keeps existing behavior unchanged. With `vault_transit` or `aws_kms`, startup decrypts a 32-byte data key through the external KMS; the key is used only in memory and is not written to configuration, the database, or logs. Missing configuration, invalid Base64, a failed KMS call, or a plaintext result that is not exactly 32 bytes exits startup without falling back to static mode.

### Vault Transit Example

```bash
OMNIFLUX_MASTER_KEY_PROVIDER=vault_transit
OMNIFLUX_VAULT_ADDR=https://vault.internal:8200
OMNIFLUX_VAULT_TOKEN_ENV=OMNIFLUX_VAULT_TRANSIT_TOKEN
OMNIFLUX_TRANSIT_KEY_NAME=omniflux-master
OMNIFLUX_MASTER_KEY_CIPHERTEXT=<Base64>
```

Alternatively, set `OMNIFLUX_VAULT_TOKEN` directly, but do not set both token variables at the same time. Generate the ciphertext with:

```bash
omniflux master-key wrap
```

The command writes only `OMNIFLUX_MASTER_KEY_CIPHERTEXT=<Base64>` to stdout. Vault Transit returns a `vault:v1:...` string, and Omniflux Base64-encodes that complete string; therefore the environment value uses double encoding.

### AWS KMS Example

```bash
OMNIFLUX_MASTER_KEY_PROVIDER=aws_kms
OMNIFLUX_AWS_KMS_KEY_ID=alias/omniflux-master
OMNIFLUX_MASTER_KEY_CIPHERTEXT=<Base64>
```

`OMNIFLUX_AWS_KMS_KEY_ID` is optional at startup; when present it is passed as `DecryptInput.KeyId`. Credentials, region, and IAM sessions are resolved by the AWS SDK default chain. For generation, set the key ID and run `omniflux master-key wrap`; the `GenerateDataKey` `CiphertextBlob` is Base64-encoded to stdout.

### Rotation and Recovery

::: danger Key Rotation Safety
Changing the data key makes all provider credentials, proxy addresses, SMTP passwords, and alert secrets previously encrypted with the old data key permanently undecryptable. Before rotation, retain the old `OMNIFLUX_MASTER_KEY_CIPHERTEXT`, the old static master key, and usable versions/backups of the Vault Transit key or AWS KMS key. Validate recovery in an isolated environment before changing production. Every replica must share the same ciphertext, PostgreSQL, and Redis.
:::

GCP KMS and Azure Key Vault are not supported in this release; both are future directions.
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
`OMNIFLUX_MASTER_KEY` is required in static mode to decrypt stored upstream credentials. If lost, existing provider accounts cannot be recovered. External KMS mode must also retain the old ciphertext and key material as described above. Back up this key in a secure vault (e.g. AWS Secrets Manager, HashiCorp Vault).
:::

## Bootstrap Safeguard

::: warning Bootstrap Protection
`OMNIFLUX_BOOTSTRAP_EMAIL` and `OMNIFLUX_BOOTSTRAP_PASSWORD` are processed **only when the database has zero existing users**.

Once initialized, subsequent restarts ignore these variables and log:
`bootstrap skipped, users already exist; bootstrap env vars ignored`

To reset an administrator password, refer to [Bootstrap & Operations](/en/deployment/operations).
:::
