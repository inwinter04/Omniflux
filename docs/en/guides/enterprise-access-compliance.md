# Enterprise Access & Payload Compliance

## OIDC single sign-on

Open **System Settings → Enterprise Single Sign-On (OIDC)** and add an identity provider with its Issuer, Client ID, Client Secret, and Scopes. Register the callback URL shown in the console with the IdP:

```text
https://your-domain/api/v1/auth/oidc/{provider_id}/callback
```

The login flow uses Discovery, PKCE S256, one-time `state`, `nonce`, and JWKS signature verification. Client Secrets are stored encrypted and never rendered in the console. Leave the secret blank while editing to retain the existing value.

Use one `external-role=system-role` mapping per line. Targets are restricted to `pending`, `viewer`, `developer`, `project_admin`, and `org_admin`; `platform_admin` and `org_owner` are never accepted. Unmatched claims use the default role. Auto-provisioning creates users only in the provider's organization, and existing emails are linked only within that organization. Disabled or locked users cannot sign in through SSO. Standard logout immediately revokes the server-side session.

## SAML single sign-on

Configure an organization-level SP under **System Settings → SAML single sign-on**. Enter the IdP Entity ID, SSO URL, and signing certificate, or paste IdP metadata. `PUT /api/v1/system/saml-providers/{id}/metadata` submits XML in the `idp_metadata_xml` field and re-parses those three values. Register the following values with the IdP:

```text
ACS: https://your-domain/api/v1/auth/saml/{provider_id}/callback
SP Entity ID: sp_entity_id returned by the management API
SP Metadata: https://your-domain/api/v1/auth/saml/{provider_id}/metadata
```

Login sends a signed `AuthnRequest` with HTTP Redirect binding; the callback uses HTTP POST binding. Omniflux validates the XML signature on the Response or Assertion, the single Assertion, Issuer, Conditions, Audience, InResponseTo, browser-bound state, and Assertion ID replay protection. The callback browser cookie uses `SameSite=None; Secure` over HTTPS (including a trusted proxy with `X-Forwarded-Proto=https`). Production deployments must use HTTPS. Role attributes and mappings follow the OIDC rules and cannot map to `platform_admin` or `org_owner`.

## SCIM user synchronization

An organization administrator with `user:manage` generates a Bearer token under **System Settings → SCIM user synchronization**. The plaintext token appears only once in the creation response; Omniflux stores only its SHA-256 hash. Regenerating immediately revokes the old token. The IdP base URL is:

```text
https://your-domain/api/v1/scim/v2
```

This release supports `ServiceProviderConfig`, `ResourceTypes`, `Schemas`, and User create/read/PATCH/PUT. `DELETE /Users/{id}` deactivates the user. Groups returns an empty collection; group synchronization is out of scope. `userName` is a globally unique email, `externalId` is unique within the organization, and `active=false` immediately revokes sessions. An existing email is taken over as SCIM-managed; an email owned by another organization returns `409` with `scimType=uniqueness`. Changes are audited with `actor_type=system`. SCIM bodies use the 1 MiB management limit; this release adds no extra rate-limit middleware, so enforce limits at your gateway or reverse proxy.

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

## Content safety (Guardrails)

Content safety (Guardrails) is configured per organization and is disabled by default. When input checking is enabled, Omniflux checks conversation text before sending a request upstream, including tool-call arguments; tool definitions and images are outside its scope.

Input checking supports the following rules:

- PII redaction covers emails, phone numbers, ID-card numbers, and bank-card numbers. Omniflux sends the redacted request upstream and, when Payload capture is enabled, stores the redacted request.
- Secret detection can be set to no action, redact and allow, or block.
- Prompt-injection patterns can be set to no action, flag only, or block. Rules detect only known patterns and can produce false positives, so start with flag-only observation. Omniflux skips this check for `system`, `developer`, and `assistant` text.
- Blocked keywords use case-insensitive substring matching, and every match blocks the request.
- Custom regex rules can block or redact a match.

In the admin console, the custom-rule modal submits rules to the backend for validation and saves them when Confirm is clicked; validated rules take effect immediately. A regex must use Go RE2 syntax, which does not support lookahead, lookbehind, or backreferences. If it is invalid, the modal shows the specific error. Input/output checking switches, built-in checks, and blocked keywords are still saved together by the Save button at the bottom of the page.

Output checking performs only blocked-keyword blocking, custom rules whose action is block, and secret detection set to block; it does not redact output or check for prompt injection. With output checking enabled, Omniflux inspects a streaming response after generation finishes and returns it once; a match returns 400 instead of the model output, while upstream usage already incurred is still metered.

When a blocking rule matches, the client receives a 400 error in the inbound protocol envelope. The `reason` is `guardrail_blocked`, and `params` identify the stage and check. A custom-rule match also returns the `rule` name, but neither the response nor logs contain the matched text. The following example uses the OpenAI-compatible envelope:

```json
{
  "error": {
    "type": "invalid_request_error",
    "code": "guardrail_blocked",
    "reason": "guardrail_blocked",
    "message": "Request blocked by input guardrail.",
    "params": {
      "stage": "input",
      "check": "secret"
    },
    "request_id": "req_01JXXXXXXXXXXXX"
  }
}
```

If the Guardrails policy cannot be loaded, the data plane returns 503 with `code` set to `guardrail_unavailable` and `reason` set to `guardrail_check_failed`. Omniflux records `guardrail request blocked`, `guardrail request flagged`, and `guardrail policy load failed` for blocking matches, flag-only matches, and policy load failures respectively; logs never contain matched text. Agent and Prompt debugging in the admin console do not pass through data-plane Guardrails.
