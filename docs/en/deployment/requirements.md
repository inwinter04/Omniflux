# Requirements & Architecture

Review these infrastructure and hardware recommendations before deploying Omniflux to production.

## Software Prerequisites

| Component | Minimum Version | Recommended Version | Role |
| :--- | :--- | :--- | :--- |
| **Go** | 1.27+ | Latest stable | Building or running from source. |
| **Node.js** | 20+ | 22 LTS | Building the Vue 3 management console. |
| **pnpm** | 10.5+ | 12.18+ | Frontend package manager. |
| **PostgreSQL** | 16+ | 17 (Alpine / Managed RDS) | Primary database for metadata, encrypted keys, and logs. |
| **Redis** | 7.0+ | 8.0+ | Distributed fixed-window rate limits. |
| **Docker** | 20.10+ | Latest Docker CE | Recommended container runtime. |

## Sizing Guidelines

Omniflux's data plane is written in Go, offering high throughput and low memory overhead.

| Workload | Typical RPS | Omniflux Nodes | PostgreSQL Spec | Redis Spec |
| :--- | :--- | :--- | :--- | :--- |
| **Evaluation / Dev** | < 20 RPS | 1 node (1 vCPU, 2GB RAM) | 1 vCPU, 2GB RAM, 20GB SSD | 512MB RAM |
| **Mid-Size Production**| 20 ~ 200 RPS | 2 nodes (2 vCPU, 4GB RAM) | 2 vCPU, 4GB RAM, 100GB SSD | 2GB RAM |
| **High-Throughput** | 200 ~ 2000+ RPS | 3+ nodes (4 vCPU, 8GB RAM) | 4 vCPU, 16GB+ RAM, Read replica | 4GB RAM, HA cluster |

## Recommended Production Topology

Deploy Omniflux within a private VPC behind a reverse proxy:

![Omniflux Recommended Production Topology](/assets/production-topology.en-US.png)

- **Reverse Proxy**: Handles TLS termination and disables buffering (`proxy_buffering off`) for Server-Sent Events (SSE).
- **Single Binary**: Each instance serves both `/v1/*` data plane and `/admin/` console, simplifying horizontal scaling.
- **At-Rest Encryption**: Upstream API keys are encrypted with AES-256-GCM before writing to PostgreSQL.

## Multi-Replica Consistency Requirements

Omniflux supports two or more nodes sharing the same PostgreSQL and Redis. These backing services must remain reachable and shared; do not shard them per node:

- **Provider configuration reload**: Configuration writes atomically increment `config_state.version` and publish PostgreSQL `LISTEN/NOTIFY`; each replica also polls every 5 seconds as a fallback.
- **Maintenance leases**: Proxy probing, account probing, background maintenance, and FX auto-sync use PostgreSQL advisory locks. Only one replica performs the global write or external API call for a cycle, while each replica still refreshes its own metrics.
- **Alert delivery lease**: `alert_outbox` dispatch also uses a PostgreSQL advisory-lock lease, so due `pending` deliveries are processed by only one replica at a time.
- **Proxy switching**: Active-proxy switches for one provider serialize through a transaction-scoped advisory lock and expected-source check. Concurrent switches produce only one `proxy_failover_events` row and atomically bump the config version in the same transaction.
- **Distributed circuit breaking**: Candidate breaker state lives in Redis hashes. Lua scripts atomically maintain failure counts, cooldown transitions, and `half_open_max_calls` probes. If Redis is briefly unavailable, an instance falls back to an equivalent local state machine and exposes a fallback metric; new calls return to shared state after Redis recovers.
