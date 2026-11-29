# 用户初始化与运维保障

本篇归纳了在生产运维 Omniflux 过程中的核心操作指南，包括离线管理员密码重置、健康探针检测与全链路可观测性配置。

## 初始管理员账号与注册体系

### 1. 自动 Bootstrap
在首次运行且数据库用户表为空时，服务会读取 `OMNIFLUX_BOOTSTRAP_EMAIL` 与 `OMNIFLUX_BOOTSTRAP_PASSWORD` 创建顶级**平台管理员（Platform Admin）**。此后该环境变量将被忽略。

### 2. 公开注册与邀请机制
- **默认关闭注册**：为保障企业安全性，新安装的系统默认关闭自主注册入口。
- **开启自主注册**：平台管理员登录后，可在「系统设置」中开启自主注册，并指定新注册用户的归属组织与默认角色（如“开发者”或“查看者”）。
- **邮件服务集成 (SMTP)**：配置 SMTP 凭据（密码经 AES-256 加密保存）后，系统支持：
  - 发送邮件邀请成员加入组织；
  - 注册邮箱真伪验证；
  - 找回密码与安全链接重置。
- **一次性随机密码**：管理员在后台创建用户时，支持生成高强度随机初始密码，创建成功后界面仅回显一次并提供一键复制按钮。

## 离线重置管理员密码 (Reset Password)

如果管理员遗忘了密码且未配置邮件找回，可使用服务端内置的命令行工具 `reset-password` 进行离线重置。

### 源码环境执行
```bash
go run ./cmd/omniflux reset-password \
  --email admin@example.com \
  --password "NewStrongPassword123456!"
```

### Docker 容器化环境执行
利用正在运行的容器或启一个临时容器直接连接数据库重置：
```bash
docker run --rm \
  -e OMNIFLUX_DATABASE_URL="postgres://user:pass@db-host:5432/omniflux?sslmode=require" \
  omniflux:latest reset-password \
  --email admin@example.com \
  --password "NewStrongPassword123456!"
```

::: tip 命令说明
此命令仅依赖数据库连接串 `OMNIFLUX_DATABASE_URL`，无需启动主 HTTP 服务。新密码与初始密码要求一致，必须为 8–128 位且同时包含字母和数字（首尾不能有空格）。若目标邮箱不存在，命令将明确报错退出。
:::

## 探针检查与容器健康检测

Omniflux 内置了标准的云原生探针端点，适合接入 Kubernetes 或 Docker 容器健康检查：

| 端点路径 | 探针类型 | 说明 |
| :--- | :--- | :--- |
| `GET /livez` | 存活探针 (Liveness) | 检查服务进程是否存活。只要 Web 容器正在响应即返回 200。 |
| `GET /readyz` | 就绪探针 (Readiness) | 正常时检查 PostgreSQL 与 Redis，成功返回 200，依赖故障返回 503；停机摘流后立即返回 503 和 `{"status":"draining"}`，不再执行依赖检查。 |

停机时会先触发上述 draining 状态，再在 `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS`（默认 30 秒）内等待常规请求与 SSE 自然完成。超出窗口的长流会被取消，并以 `interrupted` 完成用量和预算定稿。

## 可信代理与来源 IP 运维

需要安全使用 API Key IP 白名单、登录审计或基于 IP 的管理面限流时，配置 `OMNIFLUX_TRUSTED_PROXIES`。例如应用由本机 Nginx 直连时：

```bash
OMNIFLUX_TRUSTED_PROXIES=127.0.0.1/32
```

同时用防火墙或安全组只允许代理访问 Omniflux 端口。Nginx 必须追加链：

```nginx
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
```

不要原样透传客户端请求中的 `X-Forwarded-For`；该头可能已被客户端伪造。配置为空时保留 legacy 行为，来源 IP 仍可被伪造，排障时应同时核对代理链与 trusted 列表。

## 指标采集与 Prometheus 监控

系统在 `/metrics` 输出以下 Prometheus 指标。HTTP `path` 标签使用 Chi 路由模板，未匹配路由统一为 `unmatched`，不会写入原始 URL path；在端点匹配前被中间件拒绝的请求可能记录父模板（如 `/v1/*`）。

| 指标 | 类型 | 标签 |
| :--- | :--- | :--- |
| `omniflux_http_requests_total` | Counter | `method`, `path`, `status`（三位状态码字符串） |
| `omniflux_http_request_duration_seconds` | Histogram | `method`, `path` |
| `omniflux_dataplane_requests_total` | Counter | `provider`, `state` |
| `omniflux_dataplane_request_duration_seconds` | Histogram | `provider`, `state` |
| `omniflux_dataplane_tokens_total` | Counter | `provider`, `state`, `type`（`input`/`output`/`cached`/`cache_creation`/`reasoning`） |
| `omniflux_dataplane_cost_usd_total` | Counter | `provider`, `state` |
| `omniflux_dataplane_fallbacks_total` | Counter | `protocol`, `from_provider`, `to_provider`, `reason` |
| `omniflux_dataplane_rate_limit_rejected_total` | Counter | `scope`（Key 覆盖阈值为 `api_key`，全局默认阈值为 `global`） |
| `omniflux_dataplane_active_streams` | Gauge | 无；当前已提交且尚未结束的数据面流数量 |
| `omniflux_circuit_breaker_redis_fallback_total` | Counter | `op` |
| `omniflux_provider_account_success_rate_24h` | Gauge | `account_id`, `provider` |
| `omniflux_provider_account_probe_status` | Gauge | `account_id`, `provider` |
| `omniflux_proxy_failovers_total` | Counter | `provider_key`, `trigger` |
| `omniflux_proxy_health_status` | Gauge | `provider_key`, `proxy_id` |
| `omniflux_engine_config_applied_version` | Gauge | 无；当前副本已应用的 Provider 配置版本 |

## 主动告警投递与排障

告警事件覆盖 `budget.soft_threshold`、`budget.hard_exceeded`、`provider.low_balance`、`provider.unhealthy`、`proxy.failover` 和 `circuit_breaker.open`。事件先按组织规则和启用渠道写入 `alert_outbox`，同一渠道与去重键只保留一条任务。

`alert_outbox` 记录有 `pending`、`sent`、`failed` 三种状态；每条投递记录的总尝试上限默认共 5 次（含首次）。投递由 PostgreSQL advisory lock 租约互斥，多副本同一时刻只有一个调度者。失败后从 30 秒开始指数退避，封顶 15 分钟；达到该 outbox 记录的 `max_attempts` 后标记为 `failed`。管理接口 `GET /api/v1/alerts/deliveries` 只返回最新 100 条脱敏记录。

排障时按顺序检查：渠道是否 `enabled`、事件规则是否开启、`alert_outbox` 的 `state`/`attempts`/`next_retry_at`/`last_error`，再对照投递接口结果。Email 要求目标地址可投递；Webhook 必须返回 2xx。配置 Secret 时 Webhook 携带 HMAC-SHA256 签名头。告警通知只包含脱敏运营字段，不包含提示词、响应正文或凭据。
