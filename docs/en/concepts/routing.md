# Dynamic Routing & Auditing

In a multi-model ecosystem, selecting the right provider based on cost, quality, latency, and availability is critical. Omniflux provides a dynamic routing engine with full decision traceability.

## Routing Pipeline

After a request reaches a logical model service, the engine applies the configured hard constraints, priority buckets, scoring, and failover behavior. Cross-protocol candidates can participate in the same route chain.

![Omniflux Routing Pipeline](/assets/routing-pipeline.en-US.png)

### Hard Constraints Filter
Remove candidates that fail policy admission rules:
- **Allowed / Blocked Providers**: Restrict traffic to approved vendors.
- **Allowed / Blocked Upstream Models**: Exclude unapproved model identifiers.
- **Price Ceiling**: Filter out candidates whose blended token unit price exceeds the policy limit.

### Priority Bucketing
Remaining candidates are grouped by `Priority` in ascending order. The engine evaluates the lowest-valued, highest-priority bucket first and moves to lower tiers only when those candidates are unavailable or fail.

### Dynamic Scoring
Within the active priority bucket, the engine combines cost, quality, latency, and reliability using the configured policy weights:

$$\text{Total Score} = w_c \cdot S_{\text{cost}} + w_q \cdot S_{\text{quality}} + w_l \cdot S_{\text{latency}} + w_r \cdot S_{\text{reliability}}$$

- **Quality**: Uses the candidate's configured `quality_score` (0.0-1.0).
- **Cost**: Uses candidate prompt/completion pricing and can normalize through the policy's compare currency.
- **Latency**: Uses recent real first-token and response-time measurements for that provider model.
- **Reliability**: Uses recent success rates together with account health and candidate circuit state.

Under score-driven strategies, ties are resolved by weighted random selection based on each candidate's `weight`. Non-scoring strategies have their own ordering: `weighted` produces a weight-random order, `round_robin` sorts candidate IDs and starts at the rotation offset, and `strict_failover` stably orders candidates by descending weight within the bucket.

### Fallback Chain
Under score-driven strategies, the highest-scoring candidate becomes the primary target, and remaining qualified candidates form an ordered fallback chain. Retryable errors, timeouts, upstream 5xx responses, 429 responses, and configured failover classes move to the next candidate or retry the same candidate according to policy.

## Policy Capabilities and Defaults

- **Strategies**: `auto_orchestrator`, `balanced`, `cost_first`, `quality_first`, `latency_first`, `reliability_first`, `weighted`, `round_robin`, `strict_failover`, and `custom`.
- **Conditional rules**: A matching request context can override the policy target for that request.
- **Retries and circuit breaking**: `fallback_limit` defaults to 3, accepts 0-20, and is the maximum number of candidates retained in the route chain, including the primary; 0 leaves the chain untruncated. Each retained candidate can additionally retry according to `retry_policy.max_retries_per_candidate`, which accepts 0-3. Circuit breakers track candidate failures, cooldowns, and half-open probes.
- **Session affinity**: Enabled by default with a 300-second TTL and the `auto` key strategy; TTL accepts 30-86400 seconds, and key strategies are `auto`, `user_id`, and `header_only`.
- **Auto orchestration**: `auto_orchestrator` defaults to `adaptive`, 8,000 sticky-context tokens, a 32,000-token long-context threshold, and complexity thresholds of 0.22, 0.48, and 0.72.

## Timeout & Streaming Protections

- **Provider timeout (`provider_timeout_ms`)**: Limits a single upstream call; the default is 60,000 ms. On timeout, Omniflux aborts and applies the configured failover behavior.
- **First-token timeout (`first_token_timeout_ms`)**: In streaming requests, if the connection is established but no token arrives within the configured interval, Omniflux aborts and fails over; the default is 45,000 ms.

## Full Decision Tracking

Every routing evaluation is recorded in `policy_decisions` with the request time, matched logical service, hard-constraint exclusions, score details and ordering, conditional rule, affinity hit, orchestration decision, selected primary target, and fallback chain. Inspect complete traces under **Usage & Auditing → Policy Decision Details** in the console.
