# 动态路由与决策留痕

在多模型聚合场景下，如何根据成本、质量、网络延迟和可用性，在多个供应商与模型之间选出最优目标？当目标模型突发故障时，如何保证业务不受影响？

Omniflux 实现了动态路由引擎与全链路决策留痕机制。

## 路由决策流水线

请求到达数据面的逻辑模型服务后，路由引擎按当前策略完成硬约束、优先级分组、评分和故障转移。跨协议候选也可进入同一条路由链。

![Omniflux 路由决策流水线](/assets/routing-pipeline.zh-CN.png)

### 硬约束过滤
根据路由策略强制剔除不符合准入条件的候选：
- **供应商黑白名单 (Allowed / Blocked Providers)**：严格限制仅允许调用特定供应商。
- **上游模型限制 (Allowed / Blocked Upstream Models)**：拦截未经准入的模型标识。
- **混合单价上限**：排除千 Token 单价超过策略上限的候选。

### 优先级分组
过滤后的候选按 `Priority` 字段由小到大分组。路由引擎优先在数值最小（最高优先级）的组内选择主候选；只有该组候选不可用或调用失败时，才下沉到次优先级组。

### 综合评分
在同一优先级组内，路由引擎按策略权重计算成本、质量、延迟和可靠性得分：

$$\text{Total Score} = w_c \cdot S_{\text{cost}} + w_q \cdot S_{\text{quality}} + w_l \cdot S_{\text{latency}} + w_r \cdot S_{\text{reliability}}$$

- **质量分**：直接使用候选配置的 `quality_score`（0.0–1.0）。
- **成本分**：基于候选 Prompt / Completion 单价计算；支持策略指定比价币种。
- **延迟分**：取自系统近期对该 Provider 模型的真实首包耗时与平均响应时长。
- **可靠性分**：取自近期成功率统计，并结合账号健康与候选熔断状态。

在评分驱动策略下，得分并列时按候选配置的 `weight` 做加权随机选择。非评分策略另有排序规则：`weighted` 按候选权重随机排序，`round_robin` 按候选 ID 排序并从轮转偏移开始，`strict_failover` 在组内按候选权重降序稳定排序。

### 故障转移链
在评分驱动策略下，综合评分最高的候选作为主候选发起请求，其余合格候选按得分降序组成 Fallback 链。可重试错误、超时、上游 5xx、429 和已配置可切换的失败类型会按策略进入下一候选或同候选重试。

## 策略能力与默认值

- **调度策略**：支持 `auto_orchestrator`、`balanced`、`cost_first`、`quality_first`、`latency_first`、`reliability_first`、`weighted`、`round_robin`、`strict_failover` 和 `custom`。
- **条件规则**：请求上下文命中规则时，可对本次请求调整策略目标。
- **重试与熔断**：`fallback_limit` 默认 3，范围 0–20，表示路由链最多保留的候选数（含主候选）；0 表示不截断链路。每个入选候选还可按 `retry_policy.max_retries_per_candidate` 额外重试，范围 0–3。熔断器按候选维护失败计数、冷却和半开探测。
- **会话亲和**：默认启用，TTL 300 秒，Key 策略 `auto`；TTL 可配置为 30–86400 秒，Key 策略支持 `auto`、`user_id` 和 `header_only`。
- **智能编排**：`auto_orchestrator` 默认 `adaptive`，粘性上下文 8000 Token，长上下文阈值 32000 Token，复杂度阈值依次为 0.22、0.48 和 0.72。

## 超时与流式控制策略

- **Provider 超时 (`provider_timeout_ms`)**：控制向上游单次请求的最大等待时间，默认 60000 毫秒；超时后中断并按策略切换候选。
- **首包超时 (`first_token_timeout_ms`)**：流式场景中若连接建立后在规定毫秒内未收到首个 Token，则判定上游卡顿并切换候选，默认 45000 毫秒。

## 决策全量留痕

Omniflux 会将每次路由评估写入 `policy_decisions`，包含请求时间、匹配的逻辑模型服务、硬约束淘汰原因、评分明细与排序、条件规则、亲和命中、编排决策，以及实际主候选和 Fallback 链路径。可在管理台「调用明细 → 决策详情」中溯源。
