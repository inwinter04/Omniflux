# 计量计费、预算与限流

对企业来说，AI 基础设施不仅要“跑得通”，更要“算得清、控得住”。Omniflux 内置了精细化计量归因、多币种成本对账与高性能防穿透预算限流机制。

## 细粒度计量归因模型

每次数据面请求完成（无论是成功还是部分失败），系统都会生成一条不可篡改的 `usage_records` 计量记录。

Omniflux 支持从五个核心维度进行多角度归因交叉分析：
1. **组织 (Organization)**：核算法人主体或事业部的综合成本。
2. **部门 (Department)**：输出月度行政成本账单。
3. **项目 (Project)**：监控研发业务线的立项专项预算。
4. **应用 (Application)**：精准归因具体微服务或机器人的用量峰谷。
5. **API Key / Provider / 模型**：评估单 Key 消耗水平以及各供应商的成本效益。

每条计量记录完整记录：
- `prompt_tokens`（输入 Token 数量）
- `completion_tokens`（输出 Token 数量）
- `total_tokens`（总 Token 数量）
- `cost` 与 `currency`（根据计费模型计算的实际成本金额与币种）
- `latency_ms`（请求总耗时）及 `first_token_ms`（流式首包耗时）

## 多币种与套餐混合结算

企业接入的模型厂商常涉及不同货币体系（如国内厂商使用 CNY，海外厂商使用 USD）。

- **多币种独立账单**：每个候选按供应商账号记录结算币种；同一模型服务可混用不同币种候选，账单统计时不强制暴力折算，保持各币种账目独立。
- **套餐模式（Coding / Token Plan）支持**：针对包含周期包月、按月重置额度的特定套餐，管理台支持展示套餐已用量与剩余用量，清晰区分“按量计费余额”与“周期包额度”。

## 预算熔断风控 (Budget Control)

Omniflux 支持组织、项目、应用和 API Key 级别的预算窗口；每个窗口声明一种币种（如“本月组织预算上限 ¥5000”）。

### 预算核算机制（事务性预扣）
- **请求前事务预扣**：路由链确定后，系统按币种分别取链上最贵候选成本估算本次调用，并在数据库事务中锁定组织/项目/应用/API Key 命中的活跃预算窗口。只要任一窗口满足 `spent + reserved <= limit` 不成立，请求立即返回 `429 budget_exceeded`，且不会写入用量记录。
- **结束后幂等结算/释放**：请求成功按实际成本将预占转为 `spent_amount`；上游失败、超时、取消或零成本路径会把未结算预占释放为 `reserved_amount = 0`。结算路径依赖 `(budget_window_id, request_id)` 唯一约束，重复调用不会二次扣费。
- **流式中断按观测 Token 结算**：客户端断开或上游中断时，若已收到可用 Token 快照，系统先写入 `interrupted` 用量和真实成本，再结算对应预算；没有可计费 Token 时释放预占。
- **多副本并发安全**：预算窗口按稳定 `id` 顺序加锁，预占与结算都在数据库事务内完成，因此并发或多副本部署不会穿透硬上限。

### 软预算预警与低成本降级

预算窗口可配置 `soft_threshold_percent`（1–99）和 `soft_action`：

- **判定口径与硬上限一致**：使用 `spent + reserved`，其中 `reserved` 是请求路由后、结算前的事务性预占。数据库和响应都会用同一 `math/big.Rat` 精确口径判断是否触及阈值。
- **仅主动预警（`alert`）**：预扣成功后按窗口和阈值生成 `budget.soft_threshold`，相同窗口与阈值使用唯一去重键，不会因为并发请求重复入队。
- **低成本优选（`downgrade_cost`）**：路由选择前先读取活跃窗口当前水位；已触及阈值时本次路由强制使用 `cost_first` 权重，决策原因记录 `budget_soft_downgrade`。预扣成功后再复核最终水位并发预警。
- **硬超限事件**：预扣拦截并返回 `429 budget_exceeded` 时，窗口会生成 `budget.hard_exceeded`。

主动告警投递走 `alert_outbox` 事务性通知箱。多副本使用 PostgreSQL advisory lock 租约调度，`channel_id + dedupe_key` 唯一约束进一步防重。配置 Webhook Secret 时，Webhook 使用 HMAC-SHA256 签名（`X-Omniflux-Signature`）；通知 JSON、邮件正文和审计事件只携带金额、窗口、账号、候选、连续失败次数等脱敏运营字段，不携带提示词、响应正文、API Key、SMTP 密码或 Webhook Secret。

## 分布式窗口限流 (Rate Limiting)

为了保护上游厂商配额以及防止客户端异常循环调用，Omniflux 基于 Redis 构建了多层限频防护：

1. **全局默认限流 (`OMNIFLUX_RATE_LIMIT_PER_MIN`)**：系统默认兜底阈值（默认 60 次/分钟）。
2. **API Key 自定义限流 (`rate_limit_per_min`)**：在为核心系统或批处理任务签发 API Key 时，可针对单个 Key 设置独立的频控速率。
3. **限频阻断行为**：当某个 Key 在 1 分钟固定窗口内请求数超标，网关直接返回标准 HTTP 429 `rate_limit_error`，请求**不进入上游模型，亦不计入 Token 消耗**。

## 异常对账与运维任务 (Reconciliation)

在极端生产场景下（如上游模型生成到一半发生网络中断、Omniflux 服务实例突发异常重启等），可能存在处于 `pending` 状态的在途请求。

Omniflux 内部运行定时对账任务：
- 扫描超时的悬挂用量事务，依据已有数据包完成状态补齐或安全判定为失败定稿；
- 扫描超过 1 小时仍处于 `reserved` 的预算预占并批量释放，防止进程崩溃后长期占用可用预算；
- 保证账目的一致性与准确性，杜绝“幽灵扣费”与账目不平。
