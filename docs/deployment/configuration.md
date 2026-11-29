# 环境变量配置指南

Omniflux 遵循标准的 12-Factor 原则，所有运行时行为均由系统环境变量控制。

## 核心环境变量字典

| 变量名 | 必填 | 默认值 | 作用详细说明 |
| :--- | :---: | :--- | :--- |
| `OMNIFLUX_DATABASE_URL` | **是** | - | PostgreSQL 数据库标准连接字符串，例如 `postgres://user:pass@127.0.0.1:5432/omniflux?sslmode=disable` |
| `OMNIFLUX_MASTER_KEY` | **是** | - | **高保密安全项**：Base64 编码的 32 字节（256 位）AES 密钥，用于对称加密落库的 Provider 凭据 |
| `OMNIFLUX_API_KEY_PEPPER` | **是** | - | **高保密安全项**：用于加盐哈希 API Key 的随机字符串，**长度必须至少达到 32 字符** |
| `OMNIFLUX_BOOTSTRAP_EMAIL` | **是** | - | 首次空数据库初始化时的初始管理员登录邮箱 |
| `OMNIFLUX_BOOTSTRAP_PASSWORD`| **是** | - | 初始管理员登录密码，**8–128 位且同时包含字母和数字（首尾不能有空格）** |
| `OMNIFLUX_ENV` | 否 | `development` | 运行环境标识：`development` 或 `production` |
| `OMNIFLUX_HTTP_ADDR` | 否 | `127.0.0.1:8080` | HTTP 服务监听的绑定 IP 与端口号，容器化部署时常设为 `0.0.0.0:8080` |
| `OMNIFLUX_REDIS_ADDR` | 否 | `localhost:6379` | Redis 服务连接地址（主机名:端口） |
| `OMNIFLUX_RATE_LIMIT_PER_MIN`| 否 | `60` | 数据面 API 的全局默认单 Key 限流阈值（次/分钟）；单个 Key 未独立配置时沿用此阈值 |
| `OTEL_EXPORTER_OTLP_ENDPOINT`| 否 | - | OpenTelemetry Trace 的 OTLP/HTTP 上报端点，如 `http://otel-collector:4318`；支持裸 `host:4318`、HTTP/HTTPS 及自定义 trace path |
| `OTEL_SERVICE_NAME` | 否 | `omniflux` | Trace Resource 中的 `service.name` |
| `OMNIFLUX_OTEL_CAPTURE_CONTENT` | 否 | `false` | 当前保留的正文捕获开关；当前版本无论取值如何，Span 始终为 metadata-only，绝不包含提示词、响应正文或凭据 |
| `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS` | 否 | `30` | 停机时等待在途 HTTP/SSE 自然完成的秒数；非整数或 `<=0` 回退为 `30`，大于 `600` 时截断为 `600` |
| `OMNIFLUX_BUDGET_FAIL_OPEN` | 否 | `false` | 预算数据库事务异常时的策略：默认 `false` 严格 fail-closed 并返回 503 `budget_unavailable`；仅显式设为 `true` 时记录警告并放行 |
| `OMNIFLUX_TRUSTED_PROXIES` | 否 | 空 | 可信代理的 IP 或 CIDR，用英文逗号分隔；任一非空项非法时拒绝启动 |

### 可信代理与客户端 IP

`OMNIFLUX_TRUSTED_PROXIES` 默认为空。**升级后未配置时行为不变**：服务继续按旧行为读取 `X-Forwarded-For` 最左项；因此**没有可信代理边界时，API Key `allowed_cidrs` 仍然可以被客户端伪造转发头绕过**。

配置非空后，直连地址必须在列表内才会采信 `X-Forwarded-For`；应用从右往左跳过可信代理，返回第一个不属于可信代理的地址。转发链任一项非法、配置非空但直连不可信时，都使用直连地址。此时 chi `RealIP` 中间件停用，`X-Real-IP` 和 `True-Client-IP` 不再改变客户端 IP。

示例：`OMNIFLUX_TRUSTED_PROXIES=10.0.0.8,192.168.0.0/24,2001:db8::/32`。只列应用直连的代理和链内自有代理，禁止 `0.0.0.0/0`、`::/0` 或过宽私网；还必须用防火墙或安全组阻止绕过代理直连。最外层代理必须**追加**转发链（例如 Nginx 的 `$proxy_add_x_forwarded_for`），不能原样透传客户端发来的头。

## OpenTelemetry 与停机排空

`OTEL_EXPORTER_OTLP_ENDPOINT` 使用 OTLP/HTTP Trace 协议，支持 `http://host:4318`、`https://host:4318`、带 `/v1/traces` 或自定义 path 的 URL，以及默认 insecure 的裸 `host:4318`。服务始终传播 W3C `traceparent`/`tracestate` 与 Baggage；未配置 endpoint 时仍生成本地有效 Trace ID 用于日志关联，但不注册 exporter、不发起外部上报。

HTTP Root Span 名称为 `omniflux.http`，上游候选尝试为 `omniflux.upstream.attempt`。当前版本无论 `OMNIFLUX_OTEL_CAPTURE_CONTENT` 如何设置，Span 始终仅记录路由、候选、状态码、Token 数等元数据，绝不写入 prompt、response 正文、API Key、Authorization、Session Cookie 或代理账号密码；该保留开关不会改变上述 metadata-only 行为。

收到停机信号后，`/readyz` 立即摘流，已建立请求在 `OMNIFLUX_SHUTDOWN_DRAIN_SECONDS` 窗口内继续传输。超时未完成的长流会被取消并完成 interrupted 用量与预算定稿，最后刷新内存中的 Trace。

## 生产安全密钥生成指南

在生产环境中，严禁使用弱口令或演示用字符串。可通过系统原生终端命令生成强随机密钥：

### 1. 生成 32 字节 Base64 的 MASTER_KEY
```bash
# Linux / macOS
openssl rand -base64 32

# Windows PowerShell
[Convert]::ToBase64String((1..32 | ForEach-Object { Get-Random -Minimum 0 -Maximum 256 }))
```

### 2. 生成 32+ 字符随机串的 API_KEY_PEPPER
```bash
# Linux / macOS
openssl rand -hex 24

# Windows PowerShell
-join ((65..90) + (97..122) + (48..57) | Get-Random -Count 40 | ForEach-Object {[char]$_})
```

::: danger 灾难恢复与密钥保管须知
`OMNIFLUX_MASTER_KEY` 是解密数据库中所有 Provider 凭据的唯一钥匙！一旦丢失，数据库中保存的所有外部 API 密钥将永久无法解密。请务必妥善保存在安全的密钥管理系统（如 HashiCorp Vault、AWS KMS 等）中。
:::

## 初始管理员启动守卫逻辑

::: warning 初始管理员启动守卫
`OMNIFLUX_BOOTSTRAP_EMAIL` 与 `OMNIFLUX_BOOTSTRAP_PASSWORD` **仅在数据库用户表完全为空**的首次初始化启动时生效。

一旦数据库中已存在任何用户（包括初始管理员被创建后），后续重启即便修改了这两个环境变量，系统也会自动忽略，并在日志中输出：
`bootstrap skipped, users already exist; bootstrap env vars ignored`

如果忘记管理员密码，请参考 [用户初始化与运维保障](/deployment/operations) 使用离线密码重置工具。
:::
