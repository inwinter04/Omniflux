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

- **Native Multi-Currency**: Model services declare settlement currencies (USD, CNY, etc.). Financial reports preserve native figures without forced conversion inaccuracies.
- **Coding & Token Package Plans**: Clear accounting separation between pay-as-you-go balances and monthly recurring token quotas.

## Budget Enforcement

Organization, project, application, and API-key budgets enforce hard ceilings under concurrent access:
- **Transactional Pre-Reservation**: After routing, Omniflux estimates the most expensive same-currency candidate and locks every active budget window in one transaction. A request is rejected with `budget_exceeded` before upstream dispatch and before usage recording unless every window satisfies `spent + reserved <= limit`.
- **Idempotent Settlement or Release**: Successful requests convert reservations into actual `spent_amount`. Upstream failure, timeout, cancellation, or zero-cost paths release unfinished reservations. The `(budget_window_id, request_id)` uniqueness constraint makes repeated settlement safe.
- **Streaming Interruptions**: When a stream is interrupted after observable tokens are received, Omniflux records and settles those observed tokens. If no billable tokens were observed, the reservation is released.
- **Multi-Replica Safety**: Windows are locked in stable `id` order and reservation/settlement state is committed in the same database transaction, so concurrent requests cannot break the hard limit.

## Distributed Rate Limiting

Built on Redis for high-throughput concurrency protection:
1. **Global Default (`OMNIFLUX_RATE_LIMIT_PER_MIN`)**: Fallback threshold (default 60 req/min).
2. **Per-Key Limits (`rate_limit_per_min`)**: Custom limits assigned to individual API keys.
3. **Enforcement**: Exceeded requests return HTTP 429 `rate_limit_error` without contacting upstreams or consuming tokens.

## Automated Reconciliation

Background tasks continuously scan for dangling `pending` transactions caused by client disconnects or unexpected network termination, resolving unfinalized usage records into consistent states. They also release budget reservations that remain `reserved` for more than one hour after a process crash, returning the amount to available budget.
