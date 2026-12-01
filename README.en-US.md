<p align="center">
  <img src="docs/assets/github-banner.svg" alt="Omniflux — All intelligence, one current." width="100%" />
</p>

<p align="center">
  <a href="README.md">简体中文</a> · <a href="README.en-US.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/inwinter04/Omniflux/releases"><img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27+"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue" alt="License: Apache-2.0"></a>
  <img src="https://img.shields.io/badge/PostgreSQL-17-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 17">
  <img src="https://img.shields.io/badge/Redis-8-DC382D?logo=redis&logoColor=white" alt="Redis 8">
</p>

Omniflux is an enterprise AI service control plane that brings model services from multiple providers and private deployments into a governed system for routing, metering, auditing, and observability.

Starting from v0.1.0, Omniflux is in a stabilization phase; breaking changes to configuration, data models, and administrative APIs will be noted in the release notes.

## Screenshots

| Console home | Model services |
| --- | --- |
| [![Omniflux console home](docs/assets/screenshots/home.en-US.png)](docs/assets/screenshots/home.en-US.png) | [![Model services with routed candidates](docs/assets/screenshots/model-services.en-US.png)](docs/assets/screenshots/model-services.en-US.png) |
| **Agent registry** | **Usage report** |
| [![Agent asset management](docs/assets/screenshots/agents.en-US.png)](docs/assets/screenshots/agents.en-US.png) | [![Usage observability report](docs/assets/screenshots/usage.en-US.png)](docs/assets/screenshots/usage.en-US.png) |

## Features

- **Unified model services** — separate business-facing logical models from provider deployments, with plan/region presets, automatic model discovery and batch selection, platform-level proxy governance with shared or provider-specific outbound proxies, organization/department/project grants, independent status controls, and multidimensional health insights.
- **Multi-protocol multimodal gateway** — expose OpenAI Responses/Chat, Anthropic Messages, Gemini Native, Embeddings, reranking, speech, images, and Files/Batches with image/PDF input, tool calls, cross-protocol fallback, and SSE streaming.
- **Response caching** — cache successful multi-protocol responses per model service and TTL, skip upstream on hits with zero-cost metering, and support per-request TTL/bypass, streaming hits, Redis purging, and usage flags.
- **Content Guardrails** — enable per-organization input/output checks for PII redaction, secrets, prompt injection, blocked keywords, and custom regex rules, disabled by default.
- **Balance and cost governance** — record a settlement currency on each candidate, meter and aggregate USD, CNY, and other currencies independently, preserve original balance units, and keep quota-window usage and reset times distinct from monetary balances.
- **Governed routing** — select candidates using hard constraints plus cost, quality, latency, and reliability scores, with conditional rules, retries, circuit breaking, and fallback.
- **Session affinity and orchestration** — pin consecutive requests to a stable candidate to protect KV caches; `auto_orchestrator` moves between cost and capability tiers across session phases.
- **Multi-tenant & fine-grained RBAC governance** — organize departments, projects, applications, users, custom permission group presets, per-user Allow/Deny overrides, zero-permission `pending` guest isolation, and API keys.
- **Metering and attribution** — attribute requests, tokens, and cost to projects, applications, keys, providers, and models.
- **Soft budgets and proactive alerts** — enforce soft thresholds and low-cost preference, and deliver budget, provider, proxy, and circuit events through a transactional Email/Webhook/DingTalk/Feishu/WeCom/Slack outbox.
- **Auditable decisions** — retain administrative actions, sign-in events, and policy decisions.
- **Operational visibility** — liveness/readiness probes, structured logs, Prometheus metrics, and OpenTelemetry traces.
- **Enterprise identity** — enterprise OIDC and SAML 2.0 single sign-on plus SCIM 2.0 user synchronization.
- **Enterprise asset governance** — immutable PromptTemplate versions, publishing, rollback, organization/department/project grants, Markdown editing, real model debugging, multi-model comparison, evaluation sets, AI review (LLM-as-judge), and invocation audits.
- **Extended asset governance** — DataSource, KnowledgeBase, and Plugin assets support immutable versions, publishing, rollback, grants, encrypted secrets, connection tests, and invocation audits; this phase focuses on registry governance without runtime execution.
- **Agent conversation runtime** — pin prompt versions and model settings, with persistent multi-turn sessions, streaming debugging, API-key invocation, version-pinned conversations, run history, and token/cost/latency attribution.
- **MCP tool access** — register remote MCP servers, encrypt credentials, check connectivity and tool catalogs, and run model tool calls inside Agent conversations with audited result replay.
- **Modern admin console** — Vue 3, TypeScript, Naive UI, SoybeanAdmin, and server-backed sessions.

## Architecture

<p align="center">
  <img src="docs/assets/architecture.en-US.png" alt="Omniflux architecture diagram" width="100%" />
</p>

## Quick start

### 1. Start infrastructure

```bash
docker compose up -d
```

### 2. Configure environment variables

| Variable | Required | Description |
| --- | --- | --- |
| `OMNIFLUX_DATABASE_URL` | Yes | PostgreSQL connection string |
| `OMNIFLUX_MASTER_KEY` | Yes | Base64-encoded 32-byte AES key |
| `OMNIFLUX_API_KEY_PEPPER` | Yes | Pepper for API key hashing, at least 32 characters |
| `OMNIFLUX_BOOTSTRAP_EMAIL` | Yes | Initial administrator email |
| `OMNIFLUX_BOOTSTRAP_PASSWORD` | Yes | Initial administrator password, 8–128 characters containing both letters and numbers (no leading/trailing spaces) |

The full variable list (HTTP address, rate limiting, OpenTelemetry) is documented in the [docs site · Quick start](https://inwinter04.github.io/Omniflux/en/deployment/configuration).

The Kubernetes deployment entry is documented in the [docs site · Kubernetes Helm Deployment](https://inwinter04.github.io/Omniflux/en/deployment/kubernetes).

### 3. Start the service

With Docker:

```bash
docker build -t omniflux:latest .
docker run -d -p 8080:8080 \
  -e OMNIFLUX_DATABASE_URL="postgres://user:pass@host:5432/omniflux?sslmode=require" \
  -e OMNIFLUX_MASTER_KEY="<base64-encoded-32-byte-key>" \
  -e OMNIFLUX_API_KEY_PEPPER="<random-pepper-at-least-32-characters>" \
  -e OMNIFLUX_BOOTSTRAP_EMAIL="admin@example.com" \
  -e OMNIFLUX_BOOTSTRAP_PASSWORD="<strong-password>" \
  omniflux:latest
```

Or from source (the admin console build is embedded in the server binary):

```bash
go run ./cmd/omniflux
```

Open the admin console at `http://127.0.0.1:8080/admin/` and sign in with the bootstrap credentials. An empty database is seeded with a platform administrator on first start; never use the sample values in production.

A platform administrator can enable public registration under **System → System Settings** and select its destination organization and default role (defaults to `pending`, a zero-permission state isolated to a notice page until permissions are assigned); public registration is disabled by default. Admin-created accounts support typing a password directly or generating a 16-character random initial password beside the input, with a one-time modal to copy the login URL, account, password, or all credentials, alongside email invitations, public-registration verification, and password resets (SMTP passwords encrypted at rest). Administrators can also manage organization-level **Permission Groups** and per-user **Allow/Deny** permission overrides.

## Data plane API

Business systems call the unified multi-protocol API with an API key:

| Endpoint | Description |
| --- | --- |
| `GET /v1/models` | Authorized concrete models and explicitly exposed smart-router entries |
| `GET /v1/quota` | Query API Key quota and 30-day usage |
| `POST /v1/chat/completions` | OpenAI Chat Completions (multimodal and SSE) |
| `POST /v1/responses` | OpenAI Responses (multimodal, tools, and SSE) |
| `POST /v1/responses/compact` | OpenAI Responses context compaction |
| `POST /v1/messages` | Anthropic Messages (multimodal and SSE) |
| `POST /v1/messages/count_tokens` | Anthropic token-count preflight |
| `GET /v1beta/models` | Gemini Native model discovery |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native non-streaming generation |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini Native streaming generation |
| `POST /v1beta/models/{model}:countTokens` | Gemini Native token counting |
| `POST /v1/embeddings` | Text embeddings |
| `POST /v1/rerank` | Document reranking |
| `POST /v1/audio/speech` | Speech synthesis |
| `POST /v1/audio/transcriptions` | Audio transcription |
| `POST /v1/images/generations` | Image generation |
| `/v1/files` | OpenAI-compatible file upload, lookup, download, and deletion |
| `/v1/batches` | OpenAI-compatible batch create, lookup, cancel, delete, and results |
| `GET /v1/prompt-templates` | List published prompt templates |
| `GET /v1/prompt-templates/{name}` | Retrieve a published prompt template |
| `POST /v1/prompt-templates/{name}/render` | Render a template without invoking a model |
| `GET /v1/agents` | List published agents |
| `GET /v1/agents/{name}` | Retrieve a published agent |
| `POST /v1/agents/{name}/chat/completions` | Run a multi-turn Agent conversation (streaming supported) |

The Admin Console generates multi-protocol client snippets and supports one-click import into CC Switch. Routing applies hard constraints, then priority groups, then cost/quality/latency/reliability scoring with fallback; every call is metered with decision records, budgets and per-key rate limits enforced. See the [docs site · Data plane API](https://inwinter04.github.io/Omniflux/en/reference/dataplane-api).

The full admin API reference is on the [docs site · Admin API](https://inwinter04.github.io/Omniflux/en/reference/admin-api).

## Development

```bash
make infra          # start local PostgreSQL and Redis
make test           # go test -p 1 -race ./...
make vet            # go vet ./...
make build-admin    # build the admin console and sync it into the server
make docs-build     # build the docs site
```

Project layout and frontend development notes: [docs site · Development](https://inwinter04.github.io/Omniflux/en/contributing/development).

## Security notes

- Administrator passwords are hashed with Argon2id.
- Admin sessions are stored server-side; cookies use `HttpOnly` and `SameSite=Strict`.
- Provider credentials and proxy URLs are encrypted at rest with AES-256-GCM.

## License

[Apache-2.0](LICENSE)
