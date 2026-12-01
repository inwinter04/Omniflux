# 企业接入与 Payload 合规

## OIDC 单点登录

在「系统设置 → 企业单点登录（OIDC）」中新增身份提供方，填写 Issuer、Client ID、Client Secret 与 Scopes，并将页面展示的回调地址配置到 IdP：

```text
https://你的域名/api/v1/auth/oidc/{provider_id}/callback
```

登录流程使用 Discovery、PKCE S256、一次性 `state`、`nonce` 和 JWKS 验签。Client Secret 仅加密保存，管理界面不会回显；编辑时留空即可保留原密钥。

角色映射的每行格式为 `外部角色=系统角色`。目标角色仅支持 `pending`、`viewer`、`developer`、`project_admin`、`org_admin`，不能映射为 `platform_admin` 或 `org_owner`。未匹配时使用默认角色。自动建号只创建当前提供方所属组织的用户；既有邮箱仅在同一组织内绑定。禁用或锁定用户不能通过 SSO 登录，标准登出会立即撤销服务端会话。

## SAML 单点登录

在「系统设置 → SAML 单点登录」新增组织级 SP 配置。可以直接填写 IdP Entity ID、SSO URL 与签名证书，也可以粘贴 IdP 元数据；管理接口 `PUT /api/v1/system/saml-providers/{id}/metadata` 通过 `idp_metadata_xml` 字段提交 XML 并重新解析这三项。需要在 IdP 注册的地址如下：

```text
ACS: https://你的域名/api/v1/auth/saml/{provider_id}/callback
SP Entity ID: 管理接口返回的 sp_entity_id
SP Metadata: https://你的域名/api/v1/auth/saml/{provider_id}/metadata
```

登录使用 HTTP Redirect 绑定发送签名 `AuthnRequest`，回调使用 HTTP POST 绑定。服务端校验 Response 或 Assertion 的 XML 签名、单一 Assertion、Issuer、Conditions、Audience、InResponseTo 和浏览器绑定状态，并记录 Assertion ID 阻止重放。回调 Cookie 在 HTTPS（含可信代理 `X-Forwarded-Proto=https`）下使用 `SameSite=None; Secure`；生产环境必须启用 HTTPS。角色属性与角色映射沿用 OIDC 规则，不能映射为 `platform_admin` 或 `org_owner`。

## SCIM 用户同步

组织管理员（具备 `user:manage`）在「系统设置 → SCIM 用户同步」生成 Bearer Token；明文只在生成响应出现一次，服务端只保存 SHA-256 哈希。重新生成立即吊销旧令牌。IdP 侧基础地址为：

```text
https://你的域名/api/v1/scim/v2
```

当前支持 `ServiceProviderConfig`、`ResourceTypes`、`Schemas`、Users 的创建/查询/PATCH/PUT，`DELETE /Users/{id}` 表示停用；Groups 只返回空集合，本期不同步用户组。`userName` 是全局唯一邮箱，`externalId` 按组织唯一保存，`active=false` 会立即撤销会话。已有同邮箱用户会被接管为 SCIM 管理；邮箱属于其他组织时返回 `409` 与 `scimType=uniqueness`。变更写入 `actor_type=system` 审计事件。SCIM 请求体沿用管理面 1 MiB 上限；本期没有额外限流中间件，请依赖网关或反向代理限流。

## API Key IP 与并发治理

创建或编辑 API Key 时可配置：

- `rate_limit_per_min`：每分钟请求数，必须为正整数；清空后沿用全局默认。
- `max_concurrency`：跨副本共享的最大并发数，必须为正整数；清空表示不限制。
- `allowed_cidrs`：每行或逗号分隔一个 IP/CIDR。单个 IPv4/IPv6 地址分别规范化为 `/32`、`/128`。留空表示不限制来源 IP。

`allowed_cidrs` 的安全性依赖可信代理边界。未配置 `OMNIFLUX_TRUSTED_PROXIES` 时，来源 IP 沿用可被伪造的 XFF 旧行为，白名单不能防御不可信直连。安全使用时只配置直连及链内自有代理，防火墙阻止绕过代理，并确保最外层代理追加而不是原样透传转发链。

并发租约优先存储在 Redis，请求结束后释放；Redis 不可用时降级为当前进程计数。进程异常退出后，Redis 租约会在五分钟后自动过期。

## Payload 留痕与保留期

普通数据面 Payload 留痕**默认关闭**。在「系统设置 → Payload 合规与隐私」中按组织开启后，系统只保存请求与响应文本正文，不保存 `Authorization`、`x-api-key` 等认证请求头。流式响应在结束后汇总最终输出文本。

PII 脱敏默认开启，覆盖邮箱、中国大陆手机号与身份证号、通过 Luhn 校验的银行卡号，以及常见 Bearer Token 和 API Key。内容按 UTF-8 字符边界截断，避免产生乱码。Prompt 与 Agent 运行历史在落库前应用同一脱敏和大小策略。

`retention_days` 同时控制 Payload、Prompt 和 Agent 运行历史的保留期；后台维护任务会删除到期数据和过期 OIDC 登录状态。未配置策略的组织使用 30 天默认值。

查看用量 Payload 需要同时拥有 `usage:read` 与 `audit:read`，每次成功查看都会写入 `usage.payload_viewed` 审计事件。

## 内容安全（Guardrails）

内容安全（Guardrails）按组织配置，默认完全关闭。开启输入检查后，Omniflux 在请求发给上游前检查对话文本，包括工具调用参数；工具定义与图片不在检查范围内。

输入侧支持以下规则：

- PII 脱敏覆盖邮箱、手机号、身份证号和银行卡号；改写后的请求发给上游，开启 Payload 留痕时也保存改写后的请求。
- 密钥检测可设为不处理、脱敏后放行或拦截。
- 提示注入特征可设为不处理、仅记录或拦截。规则只能发现已知模式，可能误报，建议先用仅记录观察；`system`、`developer` 和 `assistant` 文本不做该检查。
- 敏感词按不区分大小写的子串匹配，命中即拦截。
- 自定义正则规则可设置为拦截或脱敏。

管理台中的自定义规则弹窗在点击“确认”时提交后端校验并保存，校验通过后立即生效。正则必须使用 Go RE2 语法，不支持前瞻、后顾和反向引用；不合法时弹窗显示具体错误。输入/输出检查开关、内置检查和敏感词仍由页面底部的保存按钮统一保存。

输出侧只执行敏感词拦截、动作为拦截的自定义规则，以及设为拦截的密钥检测；不执行输出脱敏和提示注入检查。开启输出检查后，流式响应会在生成结束后完成检查并一次性返回；命中时客户端收到 400 而不是模型输出，已产生的上游用量照常计量。

命中拦截规则时，客户端按入口协议收到 400 错误，`reason` 为 `guardrail_blocked`，`params` 标识阶段与检查项。自定义规则命中时还会返回规则名 `rule`，但响应和日志都不包含命中原文。以下为 OpenAI 兼容示例：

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

读取内容安全策略失败时，数据面返回 503，`code` 为 `guardrail_unavailable`，`reason` 为 `guardrail_check_failed`。命中拦截、命中仅记录规则和读取策略失败分别记录 `guardrail request blocked`、`guardrail request flagged` 和 `guardrail policy load failed` 事件，日志不记录命中原文。管理台中的 Agent 与 Prompt 调试不经过数据面 Guardrail。
