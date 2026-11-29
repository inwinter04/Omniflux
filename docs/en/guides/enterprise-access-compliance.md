# Enterprise Access & Payload Compliance

## OIDC single sign-on

Open **System Settings → Enterprise Single Sign-On (OIDC)** and add an identity provider with its Issuer, Client ID, Client Secret, and Scopes. Register the callback URL shown in the console with the IdP:

```text
https://your-domain/api/v1/auth/oidc/{provider_id}/callback
```

The login flow uses Discovery, PKCE S256, one-time `state`, `nonce`, and JWKS signature verification. Client Secrets are stored encrypted and never rendered in the console. Leave the secret blank while editing to retain the existing value.

Use one `external-role=system-role` mapping per line. Targets are restricted to `pending`, `viewer`, `developer`, `project_admin`, and `org_admin`; `platform_admin` and `org_owner` are never accepted. Unmatched claims use the default role. Auto-provisioning creates users only in the provider's organization, and existing emails are linked only within that organization. Disabled or locked users cannot sign in through SSO. Standard logout immediately revokes the server-side session.

## API Key IP and concurrency governance

API Key creation and governance support:

- `rate_limit_per_min`: a positive requests-per-minute threshold. Clear it to inherit the global default.
- `max_concurrency`: a positive, cross-replica concurrency limit. Clear it for no limit.
- `allowed_cidrs`: one IP/CIDR per line or comma-separated. Single IPv4 and IPv6 addresses normalize to `/32` and `/128`. Leave empty to allow all source IPs.

The security of `allowed_cidrs` depends on a trusted-proxy boundary. Without `OMNIFLUX_TRUSTED_PROXIES`, the source IP uses the legacy forgeable XFF behavior, so the whitelist cannot defend against untrusted direct access. To use it safely, list only the direct proxy and internal proxies in the chain, block proxy bypass with a firewall, and ensure the outermost proxy appends to the chain instead of passing it through unchanged.

Concurrency leases use Redis and are released when the response finishes. If Redis is unavailable, the service falls back to in-process counters. Leases left by a crashed process expire automatically after five minutes.

## Payload capture and retention

Data-plane Payload capture is **disabled by default**. When enabled per organization under **System Settings → Payload compliance & privacy**, Omniflux stores text request and response bodies only. Authentication headers such as `Authorization` and `x-api-key` are never captured. Streaming responses are assembled into final output text after the stream finishes.

PII redaction is enabled by default for emails, mainland China phone numbers and ID cards, Luhn-valid bank cards, and common Bearer Tokens and API Keys. Payloads are truncated on UTF-8 character boundaries. Prompt and Agent run history applies the same redaction and size policy before persistence.

`retention_days` applies to Payloads and Prompt/Agent run history. The maintenance worker deletes expired data and OIDC login states. Organizations without an explicit policy use the 30-day default.

Viewing a usage Payload requires both `usage:read` and `audit:read`. Every successful view records a `usage.payload_viewed` audit event.
