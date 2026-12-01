# Multi-Tenancy & Org Model

In enterprise environments, secure data isolation, hierarchical authorization, and clear cost attribution are paramount. Omniflux implements a structured multi-tenant model.

## Hierarchy Design

Omniflux organizes entities across **Organization → Department → Project → Application → API Key**, alongside Role-Based Access Control (RBAC):

![Omniflux Multi-Tenancy Organization Model](/assets/org-model.en-US.png)

### Entity Roles & Boundaries

| Level | Governance Role | Boundaries & Characteristics |
| :--- | :--- | :--- |
| **Organization** | Top-level tenant boundary | **Absolute data isolation**. Users, API keys, model services, billing, and logs never cross organization boundaries. |
| **Department** | Administrative/business grouping | Organizational cost aggregation unit; used for broad asset permission delegation. |
| **Project** | Core business & control unit | A common unit for budgets and asset authorization; budgets can also target organizations, applications, or API keys. Model services, prompt templates, and Agents can be granted to organizations, departments, or projects. |
| **Application** | Client/service entity | Specific caller service inside a project (e.g. "Customer Service Bot", "Dev Copilot") for granular attribution. |
| **API Key** | Data plane credential | Plaintext shown once upon creation; stored as a salted hash with secret pepper. Supports independent per-minute rate limits. |
| **Users & Roles** | Console access management | Console members manage operations and observe usage, constrained by assignable presets, custom permission groups, and per-user Allow/Deny overrides. |

## Role-Based Access Control (RBAC)

Omniflux provides five assignable built-in presets: `pending`, `viewer`, `developer`, `project_admin`, and `org_admin`. `pending` has no permissions; `viewer` is read-only; `developer` manages keys, prompts, evaluations, and Agents within authorized scopes; `project_admin` has the provider, routing, model-service, asset, key, and budget permissions needed for project governance; `org_admin` has all 32 organization permission nodes.

`org_owner` and `platform_admin` are protected roles with organization-wide and platform-wide authority respectively; they are not assigned through ordinary member assignment APIs.

The console also supports organization-level custom permission groups plus per-user Allow/Deny overrides. Deny wins over Allow during permission resolution.

## Asset Authorization & Scope

Model Services, PromptTemplates, and Agents are governed assets. Permissions are granted to organizations, departments, or projects with two distinct scopes:
- `read`: Allows inspecting metadata and listings (e.g., `GET /v1/models` only shows services with read permissions).
- `invoke`: Allows actual execution (e.g., executing `/v1/chat/completions` or invoking an Agent).

Unauthorized requests receive an immediate HTTP 403 `model_access_denied` error. Such requests **never reach upstream models and incur zero cost**.

## Cascade Controls & Emergency Kill-Switches

To counter credential leaks or budget overruns, Omniflux supports instant, cascading controls:
- **Disable Project**: Invalidates all child API keys immediately (`project_disabled`).
- **Disable Application**: Blocks calls from a specific client (`application_disabled`).
- **Disable Key**: Instantly revokes a compromised key (`api_key_disabled`).

The next data-plane authentication query reads the updated state directly; blocked requests never reach upstream.
