# 企业接入与 Payload 合规

## OIDC 单点登录

在「系统设置 → 企业单点登录（OIDC）」中新增身份提供方，填写 Issuer、Client ID、Client Secret 与 Scopes，并将页面展示的回调地址配置到 IdP：

```text
https://你的域名/api/v1/auth/oidc/{provider_id}/callback
```

登录流程使用 Discovery、PKCE S256、一次性 `state`、`nonce` 和 JWKS 验签。Client Secret 仅加密保存，管理界面不会回显；编辑时留空即可保留原密钥。

角色映射的每行格式为 `外部角色=系统角色`。目标角色仅支持 `pending`、`viewer`、`developer`、`project_admin`、`org_admin`，不能映射为 `platform_admin` 或 `org_owner`。未匹配时使用默认角色。自动建号只创建当前提供方所属组织的用户；既有邮箱仅在同一组织内绑定。禁用或锁定用户不能通过 SSO 登录，标准登出会立即撤销服务端会话。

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
