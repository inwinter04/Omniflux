# Prompt Templates

Prompt engineering often suffers from prompts scattered across codebases without version control or safety boundaries. Omniflux treats prompts as **first-class governed enterprise assets**.

## Core Capabilities

1. **Immutable Versioning**: Every prompt update creates a new incremental version. Published versions are locked to guarantee deterministic inference.
2. **Strict Variable Validation**: Declare typed variables with required constraints and default values.
3. **Safe rollback**: If a newly published prompt misbehaves, copy a selected historical published version into a new published version. History remains immutable, and rollback is not simply moving an old pointer.
4. **Interactive Sandbox**: Experiment with real models and compare parameter responses side-by-side prior to publishing.

## Syntax & Security

Omniflux utilizes a safe, whitelisted subset of **Go Templates**:
- Variable syntax: <code v-text="'{{ .variable_name }}'"></code>
- Arbitrary function execution and reflection are prohibited to eliminate template injection risks.

### Variable Attributes
- **Type**: `string`, `number`, `integer`, `boolean`
- **Required**: Rejects requests missing mandatory parameters
- **Default**: Fallback value when omitted
- **Description**: Documentation for client consumers

## Data Plane Rendering API

The template rendering endpoint formats text and validates schemas without invoking models:

### 1. List Available Published Templates
```bash
curl -sS http://127.0.0.1:8080/v1/prompt-templates \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY"
```

### 2. Render Template Content
```bash
curl -sS http://127.0.0.1:8080/v1/prompt-templates/customer-service/render \
  -H "Authorization: Bearer $OMNIFLUX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "variables": {
      "customer_name": "Alice",
      "issue_type": "Billing"
    }
  }'
```

Returns structured JSON:
```json
{
  "id": "6f1e2d3c-4b5a-4c8d-9e0f-112233445566",
  "name": "customer-service",
  "version_id": "7a8b9c0d-1e2f-4a3b-8c9d-0e1f2a3b4c5d",
  "version": 3,
  "model_service_id": "2b3c4d5e-6f70-4a81-9b2c-3d4e5f6a7b8c",
  "rendered": "You are a customer support agent. Customer Alice submitted a Billing inquiry...",
  "request_id": "9c8b7a6d-5e4f-4c3b-8a29-1f2e3d4c5b6a"
}
```

## Privacy & Audit Safeguards

Audit logs capture execution timestamps, caller identities, and latency. To preserve data privacy, **variable values and rendered text contents are never recorded in audit logs**.
