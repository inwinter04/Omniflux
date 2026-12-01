# DataSource, KnowledgeBase, and Plugin Assets

Omniflux treats **DataSource**, **KnowledgeBase**, and **Plugin** assets together with PromptTemplates and Agents under a unified asset model. They reuse immutable draft versions, publishing, rollback, version diffing, organization/department/project grants, status transitions, and auditing.

## Scope of This Phase

This phase delivers **registration and governance**:

- Data sources and knowledge bases are managed under the Data source and Knowledge base tabs in "Asset center → Data & knowledge"; plugins are created, edited as drafts, published, rolled back, disabled, and archived under the Plugin tab in "Asset center → Tools".
- Configuration is validated by asset type and stored as immutable version snapshots.
- Sensitive call credentials are encrypted separately, stored as current asset values, and excluded from version snapshots.
- Admin grants and auditing are ready first; the gateway does not execute database queries, knowledge retrieval, or plugin calls yet.

## Security Boundaries

| Asset | Registration Focus | Security Principle |
| --- | --- | --- |
| DataSource | Database, HTTP API, object-storage, or REST service connection details, exposed tables, query policy, and data governance | Defaults to `readonly`; `allow_select_only` defaults to true; `password/token` is encrypted and never echoed as plaintext. |
| KnowledgeBase | External retrieval URL, chunking policy, vector store, sources, and referenced model services | The platform governs metadata and authorization while retrieval backends remain replaceable; referenced model services must belong to the organization. |
| Plugin | External HTTP or MCP Server runtime, capability declarations, permissions, security, and metering | Untrusted by default and never run in the gateway process; capabilities must be declared explicitly, and invocation audit settings are fixed at registration. |

A DataSource connection test uses the latest draft and current secrets: PostgreSQL runs `SELECT 1`; HTTP, REST, and object-storage endpoints receive one GET to `base_url`, and status below 500 is considered reachable; MySQL returns "not supported" in this phase. The result is not persisted and only the `asset.connection_tested` audit event is written. HTTP tests carrying a Bearer credential do not follow cross-host redirects.

## Permissions and Auditing

Six new management-plane permission nodes are available: `datasource:read/manage`, `knowledge_base:read/manage`, and `plugin:read/manage`. Read operations require the matching `read` node. Creation, editing, publishing, rollback, status changes, secrets, connection tests, and grant management require the matching `manage` node.

Lifecycle changes, secret field changes, grants, and connection tests are audited. Audit records remain linked to the `asset` resource, and event snapshots include `asset_type`; secret audits record field names but never values.

## Runtime Roadmap

A later phase will connect published versions to data-plane execution: DataSource calls will obey query policies, KnowledgeBase calls will use replaceable retrieval backends, and Plugins will execute declared capabilities in isolated runtimes. The current registry model already pins versions, grants, credentials, and audit boundaries for those paths.
