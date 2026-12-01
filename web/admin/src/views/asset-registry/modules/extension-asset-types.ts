export type ExtensionSpec = Api.Management.DataSourceSpec | Api.Management.KnowledgeBaseSpec | Api.Management.PluginSpec;

export function isDataSourceSpec(spec: ExtensionSpec): spec is Api.Management.DataSourceSpec {
  return 'query_policy' in spec;
}

export function isKnowledgeBaseSpec(spec: ExtensionSpec): spec is Api.Management.KnowledgeBaseSpec {
  return 'backend' in spec && 'chunking' in spec && 'vector_store' in spec;
}

export function isPluginSpec(spec: ExtensionSpec): spec is Api.Management.PluginSpec {
  return 'runtime' in spec && 'capabilities' in spec;
}

export function createExtensionSpec(assetType: Api.Management.AssetType): ExtensionSpec {
  if (assetType === 'datasource') {
    const spec: Api.Management.DataSourceSpec = {
      type: 'postgresql',
      description: '',
      mode: 'readonly',
      connection: {},
      exposed_tables: [],
      query_policy: { allow_select_only: true, max_rows: 100, timeout_seconds: 5 },
      governance: { data_classification: '', region: '', retention_days: 0 }
    };
    return spec;
  }
  if (assetType === 'knowledge_base') {
    const spec: Api.Management.KnowledgeBaseSpec = {
      description: '',
      backend: 'external',
      retrieval_url: undefined,
      embedding_model_service_id: undefined,
      rerank_model_service_id: undefined,
      chunking: { strategy: 'fixed', max_tokens: 512, overlap_tokens: 64 },
      vector_store: { type: '', collection: '' },
      sources: [],
      governance: { data_classification: '', region: '', retention_days: 0 }
    };
    return spec;
  }
  const spec: Api.Management.PluginSpec = {
    type: 'tool',
    description: '',
    runtime: { type: 'external_http', endpoint: '', timeout_seconds: 5 },
    capabilities: [],
    permissions: { allow_projects: [], deny_actions: [] },
    security: { signed_by: undefined, scan_required: false, license: undefined },
    metering: { billable: false, metric: undefined, cost_center: undefined },
    audit: { log_invocations: true, log_parameters: true, log_results: true }
  };
  return spec;
}

export function extensionSecretFields(assetType: Api.Management.AssetType): string[] {
  if (assetType === 'datasource') return ['password', 'token'];
  return ['api_key', 'token'];
}
