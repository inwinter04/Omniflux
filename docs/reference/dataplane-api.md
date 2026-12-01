# 数据面 API (多协议网关)

Omniflux 数据面提供面向应用程序、Agent 与 **AI 编程客户端（Codex CLI、Claude Code、Gemini CLI）** 的统一多协议接口，支持在客户端协议与上游账号协议（`openai_responses` / `openai_chat` / `anthropic_messages` / `gemini_native`）之间进行多模态请求转换、流式透传、跨协议回退与分级缓存计费。

## 鉴权认证机制

不同协议客户端可按原生习惯传递 `of_` 前缀的 Omniflux API Key：

- **OpenAI / Codex CLI**: `Authorization: Bearer <YOUR_OMNIFLUX_API_KEY>`
- **Anthropic / Claude Code**: `x-api-key: <YOUR_OMNIFLUX_API_KEY>` 或 `Authorization: Bearer <YOUR_OMNIFLUX_API_KEY>`
- **Google Gemini CLI / GenAI SDK**: `x-goog-api-key: <YOUR_OMNIFLUX_API_KEY>` 或查询参数 `?key=<YOUR_OMNIFLUX_API_KEY>`

- API Key 必须以 `of_` 开头；
- 系统根据 Key 对应的组织与项目，严格校验对目标模型服务或资产的调用权限（`read` 查验、`invoke` 执行）；
- 若 Key 被停用或过期，返回 `401`；若所属项目或应用被停用，返回 `403`。被拦截的请求不会进入上游，也不会计入 Token 消耗。

## 核心端点概览

| HTTP 方法与路径 | 功能说明 | 所需权限 |
| :--- | :--- | :---: |
| `GET /v1/models` | 获取当前项目授权可用的全部具体模型（`upstream_model`）及已开启 `expose_router` 的智能路由入口模型（`router_model_id`，`owned_by: "omniflux-router"`） | `read` |
| `GET /v1/quota` | 查询当前 API Key 额度与近 30 天用量（优先预算窗口，可选开启 60s 缓存上游余量，否则返回用量汇总；供 CC Switch 等客户端使用） | `read` |
| `POST /v1/chat/completions` | OpenAI Chat Completions 接口（支持图文多模态、具体模型直选与 SSE 流式保活） | `invoke` |
| `POST /v1/responses` | OpenAI Responses 接口（Codex CLI 主协议，支持具体模型直选、`input_image`、PDF `input_file`、工具调用、Prompt Caching 与 SSE 流式保活；当路由到 `openai_chat` 账号时自动桥接） | `invoke` |
| `POST /v1/responses/compact` | OpenAI Responses 上下文压缩接口 | `invoke` |
| `POST /v1/messages` | Anthropic Messages 接口（Claude Code 主协议，支持 `image`/`document` 多模态、Prompt Caching 读/写计费与 SSE 流式保活） | `invoke` |
| `POST /v1/messages/count_tokens` | Anthropic Token 计数预检（上游不支持时自动降级本地估算） | `invoke` |
| `GET /v1beta/models` | Gemini Native 模型发现接口（具体模型及智能路由服务，`models/{id}` 格式） | `read` |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native 非流式生成接口 | `invoke` |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini Native 流式生成接口（支持 `?alt=sse` 与原生 JSON 数组分块流） | `invoke` |
| `POST /v1beta/models/{model}:countTokens` | Gemini Native Token 计数接口（上游不支持时自动降级本地估算） | `invoke` |
| `POST /v1/embeddings` | 文本向量化接口（兼容 OpenAI Embeddings 协议） | `invoke` |
| `POST /v1/rerank` | 文档重排接口（兼容 Cohere/Jina `/rerank` 请求形态） | `invoke` |
| `POST /v1/audio/speech` | 语音合成接口，返回上游音频字节 | `invoke` |
| `POST /v1/audio/transcriptions` | 语音转写接口，支持 `text` / `json` / `verbose_json` | `invoke` |
| `POST /v1/images/generations` | 图像生成接口，支持 `n`、`size`、`quality` 与 `url` / `b64_json` | `invoke` |
| `POST /v1/files`、`GET /v1/files`、`GET /v1/files/{id}`、`DELETE /v1/files/{id}`、`GET /v1/files/{id}/content` | OpenAI Files 兼容接口；上传使用 `model` 路由提示 | `invoke` |
| `POST /v1/batches`、`GET /v1/batches`、`GET /v1/batches/{id}`、`POST /v1/batches/{id}/cancel`、`DELETE /v1/batches/{id}`、`GET /v1/batches/{id}/results` | OpenAI Batches 兼容接口；创建使用 `model` 路由提示 | `invoke` |
| `GET /v1/prompt-templates` | 获取当前项目被授权的已发布提示词模板列表 | `read` |
| `GET /v1/prompt-templates/{name}` | 读取特定已发布提示词模板的配置详情与变量约束 | `read` |
| `POST /v1/prompt-templates/{name}/render` | 传入变量渲染已发布提示词模板正文（不调用模型） | `invoke` |
| `GET /v1/agents` | 获取当前项目被授权的已发布智能体列表 | `read` |
| `GET /v1/agents/{name}` | 读取特定智能体的配置与发布详情 | `read` |
| `POST /v1/agents/{name}/chat/completions` | 调用 Agent 进行多轮对话交互（会话上下文保持，支持流式） | `invoke` |

### Agent MCP 工具调用

绑定 MCP 服务后，`POST /v1/agents/{name}/chat/completions` 会把可用工具转换成模型工具定义。模型发起工具调用时，网关映射到对应 MCP Server 执行工具，把结果作为 tool 消息回填并继续生成，最多执行 8 轮。单次调用超时使用服务配置；超过 32 KB 的结果会截断并标注。外部工具名使用 `<服务名>__<工具名>`，多个服务重名时自动加短摘要。停用、不可达或没有可用工具的服务会被跳过；所有绑定都不可用时 Agent 按未绑定工具运行。工具步骤、脱敏失败原因和 `agent.tool_called` 审计事件会写入运行记录；管理端运行对象通过 `tool_calls` 回看。达到上限时返回 502，数据面 `code=agent_tool_round_limit`、`reason=agent-tool-round-limit-reached`；管理面对应 `code=AGENT_TOOL_ROUND_LIMIT`。


## 多模态、文件与批量接口

以下接口都沿用 API Key 鉴权、模型服务解析、候选回退、熔断、限流、预算、输入内容检查、OTel、指标与用量留痕。

- **Rerank**: `model`、`query`、`documents`（字符串或对象）、`top_n`、`return_documents`；返回 `results[].index / relevance_score`。成本按上游返回的 token 用量与候选单价计算。
- **Speech**: 返回上游音频字节；`Content-Type` 优先使用上游响应头，否则按 `response_format` 推导。字符/秒等非 token 用量不冒充 token；无可靠 token 单价时成本记 0。
- **Transcriptions**: 上传 `file` 与 `model`，支持 `response_format=text/json/verbose_json`。按上游 token 计费；duration-only 用量保留在响应中但不转换成 token。
- **Images**: 支持 `size`、`quality`、`n`、`response_format=url|b64_json`。上游返回图像 token 时按 token 单价计费；无对应 token 用量时成本记 0。
- **Files / Batches**: 请求与响应转发到上游；响应中的 Bifrost 内部字段不透出。上传必须携带 multipart 字段 `model`，batch 创建必须携带 JSON 字段 `model`，其余 files/batches 操作携带 `?model=`。这是 Omniflux 的路由扩展。`/batches/{id}/results` 由 Bifrost 规范化结果逐行输出 NDJSON，不是上游字节级透传。`DELETE /v1/batches/{id}` 当前返回 HTTP 501 与 `error.code=unsupported_operation`，因为 Bifrost 的 OpenAI provider 将批量删除定义为不支持的操作；网关不把它伪装成上游 502。

请求中的文本字段会执行 Guardrail；multipart 只检查并留存文本表单字段，音频与文件内容不写入合规载荷。

## AI 编程客户端接入示例

管理台的 **访问控制 → API Key → 客户端配置** 向导支持直接生成下列配置，并提供 **CC Switch 一键导入**（基于 `ccswitch://v1/import` 协议自动写入网关地址、协议格式与 API Key）。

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

> **粘性会话亲和 (KV Cache Pinning)**：网关会自动提取 `Session-Id`、`X-Session-Id`、`X-Codex-Session-Id`、`Conversation-Id`、`prompt_cache_key` / `previous_response_id` / `metadata.user_id`；当路由策略启用 `session_affinity` 时，同一会话优先固定路由至同优先级组内的同一候选节点以提高缓存命中率，并在节点异常或熔断时自动无缝转移。
>
> **双端适配与智能编排 (`auto_orchestrator`)**：普通模型服务默认只向外暴露各可用候选的具体 `upstream_model`，便于 Codex CLI、Claude Code、CC Switch 与 Dify / Cherry Studio 等工具直接列举并自由切换底层模型；仅需向调用方暴露单一自动编排入口（如 `omniflux/auto`）时开启 `expose_router = true` 并绑定 `auto_orchestrator` 策略。`auto_orchestrator` 默认采用 `adaptive` 模式：短问答按轮动态分流降本，进入多步工具链或长上下文编程会话时自动锁定缓存只升不降。

## 调用示例实战

### 1. Responses API 多模态图像理解

```bash
curl -sS http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "coding-pro",
    "input": [{
      "role": "user",
      "content": [
        {"type": "input_text", "text": "请分析这张报错截图并给出修复建议"},
        {"type": "input_image", "image_url": "data:image/png;base64,iVBORw0KGgo..."}
      ]
    }]
  }'
```

### 2. 标准对话 (非流式 Chat Completions)

```bash
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "general-chat",
    "messages": [
      {"role": "system", "content": "你是一名严谨的助手。"},
      {"role": "user", "content": "什么是控制平面？"}
    ],
    "temperature": 0.7
  }'
```

### 3. 流式响应 (Server-Sent Events)

设置 `"stream": true`，服务端将在响应头设置 `Content-Type: text/event-stream` 并关闭写超时限制，确保长代码生成与多步工具调用流不被中断：

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "general-chat",
    "stream": true,
    "messages": [
      {"role": "user", "content": "请用五句话介绍量子计算。"}
    ]
  }'
```

## 响应缓存

模型服务开启 `response_cache` 后，以下数据面接口支持响应缓存：`/v1/chat/completions`、`/v1/responses`、`/v1/messages`、`/v1beta/models/{model}:generateContent`、`/v1beta/models/{model}:streamGenerateContent` 与 `/v1/embeddings`。

响应头 `X-Omniflux-Cache` 返回：

- `HIT`: 直接返回缓存结果，不调用上游，`cost=0`，usage 使用缓存值，`cache_hit=true`。
- `MISS`: 本次成功调用上游并写入缓存。
- `BYPASS`: 请求要求绕过、上游失败、Redis 不可用或其他本次不应缓存的场景。
- 未开启缓存的模型服务不返回该响应头。

请求体可携带顶层 `cache` 字段：`"cache": false` 表示本次绕过且不写入；`"cache": {"ttl": 30}` 为单次覆盖 TTL（1–86400 秒）。非法值返回 400，`reason` 为 `invalid_cache` 或 `invalid_cache_ttl`。该字段会先从转发请求中剥离。

缓存键使用组织 ID、模型服务 ID 与规范化后的统一请求计算 SHA-256；流式标志和 `stream_options` 不参与键，消息、输入、系统指令、工具、采样参数、响应格式与透传输出参数参与键。请求与响应内容安全拦截不写缓存，输入脱敏后按脱敏内容计算键。命中仍执行限流、并发限制、硬预算校验和输出内容安全检查；命中不做预算预占，也不结算上游成本。

## 按协议适配的错误响应与机器字段

网关根据客户端入口协议返回对应的原生错误信封，同时所有错误响应均携带稳定的 `reason` 字段与 `X-Request-ID` 响应头：

- **OpenAI Chat / Responses (`/v1/chat/completions`, `/v1/responses`)**:
```json
{
  "error": {
    "type": "invalid_request_error",
    "code": "invalid_request",
    "reason": "missing_model",
    "message": "The model parameter is required.",
    "param": "model",
    "params": {},
    "request_id": "req_01JXXXXXXXXXXXX"
  }
}
```
- **Anthropic Messages (`/v1/messages`)**:
```json
{
  "type": "error",
  "error": {
    "type": "invalid_request_error",
    "code": "invalid_request",
    "reason": "missing_model",
    "message": "The model parameter is required.",
    "request_id": "req_01JXXXXXXXXXXXX"
  }
}
```
- **Gemini Native (`/v1beta/models/...`)**:
```json
{
  "error": {
    "code": 400,
    "status": "INVALID_ARGUMENT",
    "error_code": "invalid_request",
    "reason": "missing_model",
    "message": "The model parameter is required.",
    "request_id": "req_01JXXXXXXXXXXXX"
  }
}
```

### Guardrail 错误

内容安全拦截返回 400，`code` 与 `reason` 均为 `guardrail_blocked`；`params.stage` 取 `input` 或 `output`，`params.check` 取 `secret`、`prompt_injection`、`blocked_keyword` 或 `custom_rule`。命中自定义规则时，`params` 还包含规则名 `rule`。读取内容安全策略失败返回 503，`code` 为 `guardrail_unavailable`，`reason` 为 `guardrail_check_failed`。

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
