<p align="center">
  <img src="docs/assets/github-banner.zh-CN.svg" alt="Omniflux — 万川归流，众智归一。" width="100%" />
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

Omniflux 是一个面向企业的 AI 服务控制平面,用于把分散在多个供应商和私有部署环境中的模型能力,纳入统一的治理、路由、计量、审计与可观测体系。

项目自 v0.1.0 起进入稳定化迭代,配置项、数据模型与管理 API 的破坏性变更将在 Release 说明中标注。

## 界面截图

| 控制台首页 | 模型服务 |
| --- | --- |
| [![Omniflux 控制台首页](docs/assets/screenshots/home.zh-CN.png)](docs/assets/screenshots/home.zh-CN.png) | [![模型服务与候选路由](docs/assets/screenshots/model-services.zh-CN.png)](docs/assets/screenshots/model-services.zh-CN.png) |
| **智能体管理** | **用量报表** |
| [![智能体资产管理](docs/assets/screenshots/agents.zh-CN.png)](docs/assets/screenshots/agents.zh-CN.png) | [![用量观测报表](docs/assets/screenshots/usage.zh-CN.png)](docs/assets/screenshots/usage.zh-CN.png) |

## 特性

- **统一模型服务**:通过逻辑模型服务隔离业务调用与真实上游模型,支持厂商套餐/地区、模型发现与批量选择、平台级代理治理（可为多个模型厂商共用或独立配置出站代理）、组织/部门/项目授权、独立启停和多维健康画像。
- **多协议与多模态网关**:同时接入 OpenAI Responses/Chat、Anthropic Messages、Gemini Native、Embeddings、重排、语音、图像与 Files/Batches,支持图文/PDF 输入、工具调用、跨协议回退与 SSE 流式输出。
- **响应缓存**:模型服务可按 TTL 缓存多协议成功响应,命中请求跳过上游并零成本计量,支持单次 TTL/绕过、流式命中、Redis 清空与用量标记。
- **内容安全 Guardrails**:按组织开启输入/输出检查,支持 PII 脱敏、密钥与提示注入识别、敏感词和自定义正则规则,默认关闭。
- **余额与成本治理**:每个候选记录结算币种,USD、CNY 等多币种成本独立计量和汇总;账户余额保留原币种与单位,套餐限额展示已用/剩余比例和重置时间,避免货币、积分与额度窗口混淆。
- **治理化路由**:基于硬约束、成本、质量、延迟与可靠性评分选择候选模型,支持条件规则、重试、熔断与 fallback,并记录路由决策。
- **会话亲和与智能编排**:连续请求可固定到稳定候选以保护 KV 缓存;`auto_orchestrator` 可按会话阶段在成本与能力档位间弹性编排。
- **多租户与细粒度权限治理**:组织、部门、项目、应用、用户、自定义权限组预设与节点级 Allow/Deny 微调、访客(`pending`)零权限隔离及 API Key 分层管理。
- **计量与归因**:按项目、应用、API Key、Provider 和模型归因请求、Token 与成本。
- **软预算与主动告警**:预算支持软阈值与低成本优选,超限和供应商异常通过 Email/Webhook/钉钉/飞书/企业微信/Slack 事务性通知箱主动投递。
- **审计与决策留痕**:管理操作、登录事件与 PolicyDecision 可追溯。
- **可观测性**:提供 liveness/readiness 探针、结构化日志、Prometheus 业务指标和 OpenTelemetry Trace。
- **企业身份接入**：支持企业 OIDC 与 SAML 2.0 单点登录，以及 SCIM 2.0 用户同步。
- **企业资产治理**:PromptTemplate 支持不可变版本、发布、回滚、组织/部门/项目授权、Markdown 编辑、真实模型调试、多模型对比、测试集评估、AI 评审（LLM-as-judge）与调用审计。
- **扩展资产治理**:DataSource、KnowledgeBase 与 Plugin 支持不可变版本、发布、回滚、授权、加密密钥、连通性测试与调用审计;本期聚焦登记治理,不含运行时执行。
- **Agent 对话运行时**:Agent 固定提示词版本与模型配置,支持多轮会话、流式调试、会话历史、API Key 调用、版本固定、运行记录及 Token/成本/延迟归因。
- **MCP 工具接入**:登记远程 MCP Server、加密保存凭据、检查连通性与工具清单,并在 Agent 对话中完成模型工具调用、结果回填与审计。
- **现代管理台**:基于 Vue 3、TypeScript、Naive UI 和 SoybeanAdmin 的服务端会话管理后台。

## 架构

<p align="center">
  <img src="docs/assets/architecture.zh-CN.png" alt="Omniflux 架构图" width="100%" />
</p>

## 快速开始

### 1. 启动基础设施

```bash
docker compose up -d
```

### 2. 配置环境变量

| 变量 | 必填 | 说明 |
| --- | --- | --- |
| `OMNIFLUX_DATABASE_URL` | 是 | PostgreSQL 连接串 |
| `OMNIFLUX_MASTER_KEY` | 是 | Base64 编码的 32 字节 AES 密钥 |
| `OMNIFLUX_API_KEY_PEPPER` | 是 | API Key 哈希 pepper,至少 32 字符 |
| `OMNIFLUX_BOOTSTRAP_EMAIL` | 是 | 初始管理员邮箱 |
| `OMNIFLUX_BOOTSTRAP_PASSWORD` | 是 | 初始管理员密码，8–128 位且同时包含字母和数字（首尾不能有空格） |

完整变量列表(监听地址、限流、OpenTelemetry 等)见[文档站 · 快速开始](https://inwinter04.github.io/Omniflux/deployment/configuration)。

Kubernetes 部署入口见[文档站 · Kubernetes Helm 部署](https://inwinter04.github.io/Omniflux/deployment/kubernetes)。

### 3. 启动服务

使用 Docker:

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

或使用源码(管理台构建产物已内嵌,无需先构建前端):

```bash
go run ./cmd/omniflux
```

打开管理台 `http://127.0.0.1:8080/admin/`,用初始邮箱与密码登录。空数据库首次启动会自动创建平台管理员,请勿在生产环境使用示例值。

平台管理员可在「系统管理 → 系统设置」开放注册并指定归属组织与默认角色（默认 `pending`，零权限待管理员分配后生效；无权限用户登录后仅可见待授权提示页，无法访问业务数据）；公开注册默认关闭。后台创建账号时可在密码框旁一键生成 16 位随机初始密码或直接输入密码，创建成功后展示一次性凭据弹窗并支持一键复制登录地址、账号、密码或全量凭据；同时也支持邮件邀请、公开注册邮箱验证与密码重置（SMTP 密码加密保存），以及在「权限组」与「用户 → 配置权限」中基于内置预设或组织级自定义权限组完成节点级 Allow/Deny 治理。

## 数据面 API

业务系统使用 API Key 调用统一多协议接口:

| 接口 | 说明 |
| --- | --- |
| `GET /v1/models` | 可用具体模型与显式开启的智能路由入口 |
| `GET /v1/quota` | 查询当前 API Key 额度与近 30 天用量 |
| `POST /v1/chat/completions` | OpenAI Chat Completions(支持多模态与 SSE) |
| `POST /v1/responses` | OpenAI Responses(支持多模态、工具与 SSE) |
| `POST /v1/responses/compact` | OpenAI Responses 上下文压缩 |
| `POST /v1/messages` | Anthropic Messages(支持多模态与 SSE) |
| `POST /v1/messages/count_tokens` | Anthropic Token 计数预检 |
| `GET /v1beta/models` | Gemini Native 模型发现 |
| `POST /v1beta/models/{model}:generateContent` | Gemini Native 非流式生成 |
| `POST /v1beta/models/{model}:streamGenerateContent` | Gemini Native 流式生成 |
| `POST /v1beta/models/{model}:countTokens` | Gemini Native Token 计数 |
| `POST /v1/embeddings` | 文本向量化接口 |
| `POST /v1/rerank` | 文档重排接口 |
| `POST /v1/audio/speech` | 语音合成接口 |
| `POST /v1/audio/transcriptions` | 语音转写接口 |
| `POST /v1/images/generations` | 图像生成接口 |
| `/v1/files` | OpenAI Files 兼容上传、查询、下载与删除 |
| `/v1/batches` | OpenAI Batches 兼容创建、查询、取消、删除与结果读取 |
| `GET /v1/prompt-templates` | 已发布提示词模板列表 |
| `GET /v1/prompt-templates/{name}` | 读取已发布提示词模板详情 |
| `POST /v1/prompt-templates/{name}/render` | 渲染提示词模板(不调用模型) |
| `GET /v1/agents` | 已发布智能体列表 |
| `GET /v1/agents/{name}` | 读取已发布智能体详情 |
| `POST /v1/agents/{name}/chat/completions` | 调用 Agent 多轮对话(支持流式) |

管理台的 API Key 客户端配置可生成多协议接入示例，并支持 CC Switch 一键导入。路由按候选配置执行:硬约束过滤 → 优先级分组 → 成本/质量/延迟/可靠性评分 → fallback;每次调用写入用量与决策留痕,预算与限流按 Key 生效。详见[文档站 · 数据面 API](https://inwinter04.github.io/Omniflux/reference/dataplane-api)。

完整管理面接口清单见[文档站 · 管理面 API](https://inwinter04.github.io/Omniflux/reference/admin-api)。

## 开发

```bash
make infra          # 启动本地 PostgreSQL 与 Redis
make test           # go test -p 1 -race ./...
make vet            # go vet ./...
make build-admin    # 构建管理台并同步到服务端
make docs-build     # 构建文档站
```

项目结构与前端开发说明见[文档站 · 开发](https://inwinter04.github.io/Omniflux/contributing/development)。

## 安全说明

- 管理员密码使用 Argon2id 哈希。
- 管理台会话保存在服务端,Cookie 使用 `HttpOnly` 与 `SameSite=Strict`。
- Provider 凭据与代理地址使用 AES-256-GCM 加密存储。

## License

[Apache-2.0](LICENSE)
