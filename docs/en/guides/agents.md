# Agent Runtime

For applications requiring stateful conversations, fixed instructions, and dedicated model configurations, the **Omniflux Agent Runtime** provides an enterprise-ready foundation.

## Architecture

An Omniflux Agent encapsulates three components into a single deployable asset:
1. **Locked Prompt Version** (specific PromptTemplate version);
2. **Bound Model Service** (logical service identifier);
3. **Fixed model parameters** (Temperature, Top P, Max Tokens, Max History Messages).

Agent configurations accept only `temperature` (0-2), `top_p` (greater than 0 through 1), `max_tokens` (0 means unset, maximum 32,768), and `max_history_messages` (default 20; it must be an even number from 2 to 100).

## Session Management

The Agent runtime manages multi-turn conversational history on the server:

1. **First Turn (Session Creation)**:
   - Call `/v1/agents/{name}/chat/completions` with initial `message` and required template `variables`;
   - The response headers provide the pinned version and UUID identifiers:
     - `X-Agent-Session-Id`: Unique session UUID;
     - `X-Agent-Run-Id`: Execution run UUID;
     - `X-Agent-Version` / `X-Agent-Version-Id`: The pinned Agent version number and version UUID.
2. **Subsequent Turns (Session Continuation)**:
   - Pass `session_id` in subsequent request bodies;
   - Server loads historical context; template variables cannot be modified.

## Version Pinning

- **Active Sessions Lock Their Initial Version**: In-flight sessions remain pinned to the Agent version active when the session was created, preventing disruptions during mid-conversation deployments.
- **New Sessions Adopt the Latest Release**: Subsequent sessions automatically use the latest published Agent version.

## API Examples

### 1. Initiate Session (First Turn)
```bash
curl -i -sS http://127.0.0.1:8080/v1/agents/order-assistant/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "message": "Hi, I need help with an order.",
    "variables": {
      "user_id": "U10086",
      "region": "US-West"
    }
  }'
```

Header response:
```http
HTTP/1.1 200 OK
Content-Type: application/json
X-Agent-Session-Id: 7f3c0d18-9f37-4a58-9d5f-9c7f6f6227c1
X-Agent-Run-Id: 0f1e2d3c-4b5a-4c8d-9e0f-112233445566
X-Agent-Version: 3
X-Agent-Version-Id: 5e9f1a2b-3c4d-4e5f-8a9b-0c1d2e3f4a5b
```

### 2. Continue Session
```bash
curl -sS http://127.0.0.1:8080/v1/agents/order-assistant/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "session_id": "7f3c0d18-9f37-4a58-9d5f-9c7f6f6227c1",
    "message": "Order number is 20261126-001. Has it shipped?"
  }'
```

Set `"stream": true` for real-time SSE streaming.
