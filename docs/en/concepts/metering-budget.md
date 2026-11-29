# Metering, Budgets & Rate Limits

Omniflux provides multi-dimensional attribution, multi-currency cost accounting, and resilient budget cutoff mechanisms.

## 5-Dimensional Metering Model

Every data plane request writes an immutable `usage_records` entry, supporting cross-dimensional analysis:
1. **Organization**: Corporate entity cost distribution.
2. **Department**: Administrative unit billing reports.
3. **Project**: Product and engineering budget tracking.
4. **Application**: Microservice-level usage patterns.
5. **API Key / Provider / Model**: Key-level consumption and vendor ROI evaluation.

Captured metrics include:
- `prompt_tokens`, `completion_tokens`, and `total_tokens`
- `cost` and `currency` (calculated from model price schedules)
- Total round-trip `latency_ms` and streaming `first_token_ms`

## Multi-Currency & Package Plans

- **Native Multi-Currency**: Each candidate records its provider account's settlement currency; one model service can mix currency candidates. Financial reports preserve native figures without forced conversion inaccuracies.
- **Coding & Token Package Plans**: Clear accounting separation between pay-as-you-go balances and monthly recurring token quotas.

## Budget Enforcement

Each budget window is denominated in one currency. Organization, project, application, and API-key budgets enforce hard ceilings under concurrent access:
- **Transactional Pre-Reservation**: After routing, Omniflux estimates the most expensive candidate separately for each currency and locks every active budget window in one transaction. A request is rejected with `budget_exceeded` before upstream dispatch and before usage recording unless every window satisfies `spent + reserved <= limit`.
- **Idempotent Settlement or Release**: Successful requests convert reservations into actual `spent_amount`. Upstream failure, timeout, cancellation, or zero-cost paths release unfinished reservations. The `(budget_window_id, request_id)` uniqueness constraint makes repeated settlement safe.
- **Streaming Interruptions**: When a stream is interrupted after observable tokens are received, Omniflux records and settles those observed tokens. If no billable tokens were observed, the reservation is released.
- **Multi-Replica Safety**: Windows are locked in stable `id` order and reservation/settlement state is committed in the same database transaction, so concurrent requests cannot break the hard limit.

### Soft Budget Alerts and Low-Cost Downgrade

A budget window can configure `soft_threshold_percent` (1-99) and `soft_action`:

- **The same basis as hard limits**: Omniflux evaluates `spent + reserved`; `reserved` is the transactional in-flight reservation made after routing. Decimal comparisons use exact rational arithmetic.
- **Alert only (`alert`)**: After a successful reservation, the window emits `budget.soft_threshold`. The window and threshold form the dedupe key, so concurrent requests cannot enqueue duplicates.
- **Prefer low cost (`downgrade_cost`)**: Before route selection, Omniflux checks the current active-window level. A reached threshold forces `cost_first` weights for that request and records `budget_soft_downgrade` in the decision reason. The final level is checked again after reservation for the alert.
- **Hard overrun events**: When reservation is rejected with `429 budget_exceeded`, the window emits `budget.hard_exceeded`.

Delivery is persisted in the `alert_outbox` transactional outbox. A PostgreSQL advisory-lock lease serializes dispatch across replicas, and the `(channel_id, dedupe_key)` uniqueness adds another duplicate guard. When a Webhook secret is configured, Webhooks are signed with HMAC-SHA256 (`X-Omniflux-Signature`). Notification JSON, email bodies, and audit events carry only sanitized operational fields such as amounts, windows, account IDs, candidate IDs, and failure counts; they never carry prompt text, response bodies, API keys, SMTP passwords, or webhook secrets.

## Distributed Rate Limiting

Built on Redis for high-throughput concurrency protection:
1. **Global Default (`OMNIFLUX_RATE_LIMIT_PER_MIN`)**: Fallback threshold (default 60 req/min).
2. **Per-Key Limits (`rate_limit_per_min`)**: Custom limits assigned to individual API keys.
3. **Enforcement**: Exceeded requests return HTTP 429 `rate_limit_error` without contacting upstreams or consuming tokens.

## Automated Reconciliation

Background tasks continuously scan for dangling `pending` transactions caused by client disconnects or unexpected network termination, resolving unfinalized usage records into consistent states. They also release budget reservations that remain `reserved` for more than one hour after a process crash, returning the amount to available budget.
