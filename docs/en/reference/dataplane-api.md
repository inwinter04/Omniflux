# Data Plane API (Multi-Protocol Gateway)

The Omniflux data plane provides a unified **multi-protocol and multimodal gateway** for applications, agents, and **AI coding clients** (**Codex CLI**, **Claude Code**, **Gemini CLI**), supporting cross-protocol translation across `openai_responses`, `openai_chat`, `anthropic_messages`, and `gemini_native` upstreams, streaming pass-through, automatic Responses-to-Chat bridging, and tiered prompt-cache billing.

## Authentication

Clients may authenticate with their native credential header or query format using an `of_`-prefixed Omniflux API key:

- **OpenAI / Codex CLI**: `Authorization: Bearer <YOUR_OMNIFLUX_API_KEY>`
- **Anthropic / Claude Code**: `x-api-key: <YOUR_OMNIFLUX_API_KEY>` or `Authorization: Bearer <YOUR_OMNIFLUX_API_KEY>`
- **Google Gemini CLI / GenAI SDK**: `x-goog-api-key: <YOUR_OMNIFLUX_API_KEY>` or `?key=<YOUR_OMNIFLUX_API_KEY>`

- Keys begin with the prefix `of_`;
- Permissions are enforced according to project authorization (`read` for listings, `invoke` for execution);
- Disabled or expired keys return `401`; disabled projects/applications return `403`. Blocked calls do not reach providers and incur zero cost.

## Endpoints

| Method & Path | Description | Required Permission |
| :--- | :--- | :---: |
| `GET /v1/models` | List authorized concrete `upstream_model` IDs plus any smart-router services with `expose_router=true` (`router_model_id`, `owned_by: "omniflux-router"`) | `read` |
| `GET /v1/quota` | Query API Key quota, budget remaining, optional cached upstream balances, and 30-day usage (used by CC Switch) | `read` |
| `POST /v1/chat/completions` | Chat completions (vision images, direct model routing, SSE keepalive) | `invoke` |
| `POST /v1/responses` | OpenAI Responses API (Codex CLI native protocol: direct model selection, `input_image`, PDF `input_file`, tools, reasoning, prompt caching, SSE keepalive; auto-bridges when routed to `openai_chat` accounts) | `invoke` |
| `POST /v1/responses/compact` | OpenAI Responses context compaction | `invoke` |
| `POST /v1/messages` | Anthropic Messages API (Claude Code native protocol: images, PDFs, cache read/write token reporting, SSE keepalive) | `invoke` |
| `POST /v1/messages/count_tokens` | Anthropic preflight token counting (falls back to local estimation if unsupported upstream) | `invoke` |
| `GET /v1beta/models` | Gemini Native model discovery (`models/{id}` for concrete models and smart routers) | `read` |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native non-streaming content generation | `invoke` |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini Native streaming generation (`?alt=sse` or JSON array chunks) | `invoke` |
| `POST /v1beta/models/{model}:countTokens` | Gemini Native token counting (falls back to local estimation if unsupported upstream) | `invoke` |
| `POST /v1/embeddings` | Text embeddings | `invoke` |
| `POST /v1/rerank` | Cohere/Jina-compatible reranking | `invoke` |
| `POST /v1/audio/speech` | Speech synthesis; returns upstream audio bytes | `invoke` |
| `POST /v1/audio/transcriptions` | Audio transcription; supports `text`, `json`, and `verbose_json` | `invoke` |
| `POST /v1/images/generations` | Image generation; supports `n`, `size`, `quality`, and `url` / `b64_json` | `invoke` |
| `POST /v1/files`, `GET /v1/files`, `GET /v1/files/{id}`, `DELETE /v1/files/{id}`, `GET /v1/files/{id}/content` | OpenAI Files-compatible APIs; upload uses `model` as a routing hint | `invoke` |
| `POST /v1/batches`, `GET /v1/batches`, `GET /v1/batches/{id}`, `POST /v1/batches/{id}/cancel`, `DELETE /v1/batches/{id}`, `GET /v1/batches/{id}/results` | OpenAI Batches-compatible APIs; creation uses `model` as a routing hint | `invoke` |
| `GET /v1/prompt-templates` | List authorized published prompt templates | `read` |
| `GET /v1/prompt-templates/{name}` | Retrieve details for a published prompt template | `read` |
| `POST /v1/prompt-templates/{name}/render` | Render template variables without invoking models | `invoke` |
| `GET /v1/agents` | List authorized published agents | `read` |
| `GET /v1/agents/{name}` | Retrieve details for a published agent | `read` |
| `POST /v1/agents/{name}/chat/completions` | Stateful multi-turn agent conversation | `invoke` |

## Multimodal, File, and Batch APIs

All new APIs inherit API-key authentication, model-service resolution, candidate fallback, circuit breaking, rate limiting, budgets, input guardrails, OpenTelemetry, metrics, and usage attribution.

- **Rerank**: accepts `model`, `query`, `documents` (strings or objects), `top_n`, and `return_documents`; returns `results[].index / relevance_score`. Cost uses upstream token usage and candidate token prices.
- **Speech**: returns upstream audio bytes. `Content-Type` prefers the upstream response header and otherwise follows `response_format`. Character/second usage is not reported as tokens; cost is 0 when no reliable token price exists.
- **Transcriptions**: uploads `file` plus `model` and supports `response_format=text/json/verbose_json`. Token usage is priced normally; duration-only usage remains response data and is not converted into tokens.
- **Images**: accepts `size`, `quality`, `n`, and `response_format=url|b64_json`. Image-token usage is priced normally; cost is 0 when no token usage is available.
- **Files / Batches**: forwards normalized requests/responses to the upstream without exposing Bifrost internal fields. Upload multipart forms require `model`; batch creation requires JSON `model`; all other files/batches operations require `?model=`. This is an Omniflux routing extension. `/batches/{id}/results` emits Bifrost-normalized results as NDJSON and is not byte-for-byte passthrough. `DELETE /v1/batches/{id}` currently returns HTTP 501 with `error.code=unsupported_operation` because the Bifrost OpenAI provider defines batch deletion as unsupported; it is deliberately not mapped to an upstream 502.

Text fields receive Guardrail checks. For multipart requests, only text form fields are inspected and retained; audio/file bytes are not stored in compliance payloads.

## AI Coding Client Quick Connect

The Admin Console (**Access Control -> API Keys -> Quick Connect**) generates ready-to-use snippets and supports **one-click import into CC Switch** (`ccswitch://v1/import`) with provider name, endpoint, API format, model service, and API key prefilled.

### 1. Codex CLI (`~/.codex/config.toml`)

```toml
model_provider = "omniflux"
model = "coding-pro"

[model_providers.omniflux]
name = "Omniflux Gateway"
base_url = "http://127.0.0.1:8080/v1"
wire_api = "responses"
env_key = "OPENAI_API_KEY"
```

```bash
export OPENAI_API_KEY="$OMNIFLUX_API_KEY"
codex -m coding-pro
```

### 2. Claude Code

```bash
export ANTHROPIC_BASE_URL="http://127.0.0.1:8080"
export ANTHROPIC_AUTH_TOKEN="$OMNIFLUX_API_KEY"
export ANTHROPIC_MODEL="coding-pro"
claude
```

### 3. Gemini CLI

```bash
export GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:8080"
export GEMINI_API_KEY="$OMNIFLUX_API_KEY"
export GEMINI_MODEL="coding-pro"
gemini
```

> **Sticky Session Affinity (KV Cache Pinning)**: The gateway extracts session identifiers from `Session-Id`, `X-Session-Id`, `X-Codex-Session-Id`, `Conversation-Id`, `prompt_cache_key`, `previous_response_id`, or `metadata.user_id`. When `session_affinity` is enabled on a route policy, consecutive turns stay pinned to the same top-tier candidate and automatically fail over when unhealthy or circuit-open.
>
> **Dual-Client Discovery & `auto_orchestrator`**: Ordinary model services expose only active concrete `upstream_model` IDs so CC Switch, Codex CLI, Claude Code, Dify, and Cherry Studio can discover and pick any authorized upstream model directly. Enable `expose_router = true` with an ASCII `router_model_id` (e.g. `omniflux/auto`) and an `auto_orchestrator` policy when callers want one self-routing model endpoint: `adaptive` mode routes short Q&A turns elastically to lower-cost tiers while locking prompt caches upward-only in long coding or multi-tool sessions.

### Agent MCP tool calls

After MCP servers are bound, `POST /v1/agents/{name}/chat/completions` exposes their effective tools to the model. When the model returns a tool call, Omniflux maps it to the MCP server, executes the tool, adds the result as a tool message, and continues generation for at most 8 tool rounds. Each call uses the server timeout; results above 32 KB are truncated and marked. Model-facing names use `<server>__<tool>` with a short digest when names collide. Disabled, unreachable, or toolless servers are skipped; if no bound server is available, the Agent behaves as though no tools are bound. Tool steps, sanitized failures, and `agent.tool_called` audit events are retained with the run and exposed as `tool_calls` in admin run records. The round limit returns 502 with data-plane `code=agent_tool_round_limit`, `reason=agent-tool-round-limit-reached`; the admin code is `AGENT_TOOL_ROUND_LIMIT`.


## Examples

### 1. Multimodal Vision via `/v1/responses`
```bash
curl -sS http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "coding-pro",
    "input": [{
      "role": "user",
      "content": [
        {"type": "input_text", "text": "Inspect this screenshot and suggest a fix."},
        {"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo..."}
      ]
    }]
  }'
```

### 2. Non-Streaming Chat Completion
```bash
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "general-chat",
    "messages": [
      {"role": "system", "content": "You are a helpful assistant."},
      {"role": "user", "content": "What is an AI control plane?"}
    ],
    "temperature": 0.7
  }'
```

### 3. Streaming Response (SSE)
Once SSE headers are flushed, the gateway clears the HTTP write deadline so long code-generation streams stay open:
```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "general-chat",
    "stream": true,
    "messages": [
      {"role": "user", "content": "Explain quantum computing in three sentences."}
    ]
  }'
```

## Response Cache

After `response_cache` is enabled on a model service, these data-plane endpoints support response caching: `/v1/chat/completions`, `/v1/responses`, `/v1/messages`, `/v1beta/models/{model}:generateContent`, `/v1beta/models/{model}:streamGenerateContent`, and `/v1/embeddings`.

The `X-Omniflux-Cache` response header returns:

- `HIT`: The cached result is returned without an upstream call; `cost=0`, cached usage is reused, and `cache_hit=true`.
- `MISS`: The upstream call succeeded and its response was written to cache.
- `BYPASS`: The request asked to bypass, the upstream failed, Redis was unavailable, or this response must not be cached.
- A model service with response caching disabled does not send this header.

The request body may contain a top-level `cache` field: `"cache": false` bypasses this request and does not write; `"cache": {"ttl": 30}` overrides the TTL for this request (1-86400 seconds). Invalid values return 400 with reason `invalid_cache` or `invalid_cache_ttl`. The field is stripped before forwarding.

The cache key is a SHA-256 of organization ID, model service ID, and the normalized unified request. Stream flags and `stream_options` are excluded; messages/input, system instructions, tools, sampling parameters, response format, and output-affecting passthrough parameters are included. Guardrail blocks on request or response content are not cached; redacted input uses the redacted content in the key. Hits still pass rate limits, concurrency limits, hard-budget checks, and output guardrails; they do not reserve a budget or settle upstream cost.

## Protocol-Native Error Format

Errors are encoded in the inbound protocol's native structure while keeping a stable machine `reason` field and the `X-Request-ID` response header:

- **OpenAI Chat / Responses**: `{"error": {"type": "...", "code": "...", "reason": "...", "message": "...", "request_id": "..."}}`
- **Anthropic Messages**: `{"type": "error", "error": {"type": "invalid_request_error", "code": "...", "reason": "...", "message": "...", "request_id": "..."}}`
- **Gemini Native**: `{"error": {"code": 400, "status": "INVALID_ARGUMENT", "error_code": "...", "reason": "...", "message": "...", "request_id": "..."}}`

### Guardrail errors

A Guardrails block returns 400 with both `code` and `reason` set to `guardrail_blocked`; `params.stage` is `input` or `output`, and `params.check` is `secret`, `prompt_injection`, `blocked_keyword`, or `custom_rule`. A custom-rule match also includes the rule name in `params.rule`. If the Guardrails policy cannot be loaded, Omniflux returns 503 with `code` set to `guardrail_unavailable` and `reason` set to `guardrail_check_failed`.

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
