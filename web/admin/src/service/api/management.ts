import { translateBackendError } from '@/service/request/backend-error';
import { $t } from '@/locales';
import { request } from '../request';

/** Get projects of the current organization */
export function fetchProjects() {
  return request<Api.Management.Project[]>({ url: '/projects' });
}

/** Get applications of the current organization */
export function fetchApplications() {
  return request<Api.Management.Application[]>({ url: '/applications' });
}

/** Get departments of the current organization */
export function fetchDepartments() {
  return request<Api.Management.Department[]>({ url: '/departments' });
}

/** Get organizations; platform admins see all, others see their own */
export function fetchOrganizations() {
  return request<Api.Management.Organization[]>({ url: '/organizations' });
}

/** Create an organization; requires platform admin */
export function fetchCreateOrganization(params: Api.Management.CreateOrganizationParams) {
  return request<{ id: string }>({
    url: '/organizations',
    method: 'post',
    data: params
  });
}

/** Update organization name; slug is immutable */
export function fetchUpdateOrganization(id: string, params: Api.Management.UpdateOrganizationParams) {
  return request({
    url: `/organizations/${id}`,
    method: 'patch',
    data: params
  });
}

/** Delete an organization; blocked for the current organization and organizations that still have resources */
export function fetchDeleteOrganization(id: string) {
  return request({ url: `/organizations/${id}`, method: 'delete' });
}

/** Create a project under a department */
export function fetchCreateProject(params: Api.Management.CreateProjectParams) {
  return request<{ id: string }>({
    url: '/projects',
    method: 'post',
    data: params
  });
}

/** Delete a project; blocked when related applications, API keys or usage records exist */
export function fetchDeleteProject(id: string) {
  return request({ url: `/projects/${id}`, method: 'delete' });
}

/** Create an application under a project */
export function fetchCreateApplication(params: Api.Management.CreateApplicationParams) {
  return request<{ id: string }>({
    url: '/applications',
    method: 'post',
    data: params
  });
}

/** Delete an application; blocked when related API keys or usage records exist */
export function fetchDeleteApplication(id: string) {
  return request({ url: `/applications/${id}`, method: 'delete' });
}

/** Get platform proxies and selectable provider options */
export function fetchPlatformProxies() {
  return request<Api.Management.PlatformProxyListResult>({
    url: '/proxies'
  });
}

/** Create a platform proxy */
export function fetchCreatePlatformProxy(params: Api.Management.CreatePlatformProxyParams) {
  return request<Api.Management.PlatformProxy>({
    url: '/proxies',
    method: 'post',
    data: params
  });
}

/** Update a platform proxy */
export function fetchUpdatePlatformProxy(id: string, params: Api.Management.UpdatePlatformProxyParams) {
  return request<Api.Management.PlatformProxy>({
    url: `/proxies/${id}`,
    method: 'patch',
    data: params
  });
}

/** Delete a platform proxy */
export function fetchDeletePlatformProxy(id: string) {
  return request({
    url: `/proxies/${id}`,
    method: 'delete'
  });
}

/** List platform plugins registered for the current organization */
export function fetchPlatformPlugins() {
  return request<Api.Management.PlatformPlugin[]>({
    url: '/plugins'
  });
}

/** Install a platform plugin from an .ofp package */
export function fetchCreatePlatformPlugin(file: File) {
  const formData = new FormData();
  formData.append('package', file);
  return request<Api.Management.PlatformPlugin>({
    url: '/plugins',
    method: 'post',
    data: formData,
    headers: { 'Content-Type': 'multipart/form-data' }
  });
}

/** Get a registered platform plugin and its manifest */
export function fetchPlatformPlugin(id: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}`
  });
}

/** Start a platform plugin runtime */
export function fetchStartPlatformPlugin(id: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/start`,
    method: 'post'
  });
}

/** Stop a platform plugin runtime */
export function fetchStopPlatformPlugin(id: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/stop`,
    method: 'post'
  });
}

/** Send an opaque JSON payload to a running platform plugin */
export function fetchInvokePlatformPlugin(id: string, params: Api.Management.PlatformPluginInvokeParams) {
  return request<Api.Management.PlatformPluginInvokeResponse>({
    url: `/plugins/${id}/invoke`,
    method: 'post',
    data: params
  });
}

/** Upgrade a platform plugin package */
export function fetchUpgradePlatformPlugin(id: string, file: File) {
  const formData = new FormData();
  formData.append('package', file);
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/upgrade`,
    method: 'post',
    data: formData,
    headers: { 'Content-Type': 'multipart/form-data' }
  });
}

/** Enable a disabled platform plugin */
export function fetchEnablePlatformPlugin(id: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/enable`,
    method: 'post'
  });
}

/** Disable a platform plugin */
export function fetchDisablePlatformPlugin(id: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/disable`,
    method: 'post'
  });
}

/** Roll a platform plugin back to a stored version */
export function fetchRollbackPlatformPlugin(id: string, version: string) {
  return request<Api.Management.PlatformPlugin>({
    url: `/plugins/${id}/rollback`,
    method: 'post',
    data: { version }
  });
}

/** List stored versions of a platform plugin */
export function fetchPlatformPluginVersions(id: string) {
  return request<Api.Management.PlatformPluginVersion[]>({
    url: `/plugins/${id}/versions`
  });
}

/** Uninstall a platform plugin and its stored versions */
export function fetchUninstallPlatformPlugin(id: string) {
  return request<{ status: string }>({
    url: `/plugins/${id}`,
    method: 'delete'
  });
}

/** Get registration status and probe plugin health */
export function fetchPlatformPluginStatus(id: string) {
  return request<Api.Management.PlatformPluginStatusResponse>({
    url: `/plugins/${id}/status`
  });
}

/** Probe connectivity through a platform proxy */
export function fetchTestPlatformProxy(id: string) {
  return request<{ results: Api.Management.ProxyTargetProbeResult[] }>({
    url: `/proxies/${id}/test`,
    method: 'post'
  });
}

/** Update proxy failover priority order and binding enablement for a provider */
export function fetchUpdateProviderProxyOrder(
  providerKey: string,
  items: { proxy_id: string; priority: number; enabled: boolean }[]
) {
  return request({
    url: `/proxies/providers/${encodeURIComponent(providerKey)}/order`,
    method: 'put',
    data: { items }
  });
}

/** Manually switch the sticky active proxy for a provider */
export function fetchSwitchProviderProxy(providerKey: string, proxyId: string) {
  return request<Api.Management.ProxyFailoverEvent>({
    url: `/proxies/providers/${encodeURIComponent(providerKey)}/switch`,
    method: 'post',
    data: { proxy_id: proxyId }
  });
}

/** Probe all proxies bound to a provider and evaluate failover */
export function fetchProbeProviderProxies(providerKey: string) {
  return request<Api.Management.PoolProbeSummary>({
    url: `/proxies/providers/${encodeURIComponent(providerKey)}/probe`,
    method: 'post'
  });
}

/** List proxy failover events */
export function fetchProxyFailoverEvents(providerKey?: string, limit = 50) {
  return request<Api.Management.ProxyFailoverEvent[]>({
    url: '/proxies/failover-events',
    params: { ...(providerKey ? { provider_key: providerKey } : {}), limit }
  });
}

/** Get proxy governance failover policy settings */
export function fetchProxyGovernanceSettings() {
  return request<Api.Management.ProxyGovernanceSettings>({
    url: '/proxies/settings'
  });
}

/** Update proxy governance failover policy settings */
export function fetchUpdateProxyGovernanceSettings(params: Api.Management.ProxyGovernanceSettings) {
  return request<Api.Management.ProxyGovernanceSettings>({
    url: '/proxies/settings',
    method: 'patch',
    data: params
  });
}

/** Get provider accounts of the current organization (credentials excluded) */
export function fetchProviderAccounts() {
  return request<Api.Management.ProviderAccount[]>({
    url: '/provider-accounts'
  });
}

/** Get provider-level availability overview */
export function fetchProviderAvailability() {
  return request<Api.Management.ProviderAvailabilityOverview>({
    url: '/provider-accounts/availability'
  });
}

/** Probe all active provider accounts in the current organization */
export function fetchTestAllProviderAccounts() {
  return request<Api.Management.BatchAccountProbeResult>({
    url: '/provider-accounts/test-all',
    method: 'post'
  });
}

/** Get active health check history for a provider account */
export function fetchProviderAccountHealthHistory(id: string, limit = 50) {
  return request<Api.Management.ProviderAccountHealthHistory>({
    url: `/provider-accounts/${id}/health-history`,
    params: { limit }
  });
}

/** Get scheduled provider health check settings */
export function fetchProviderHealthSettings() {
  return request<Api.Management.ProviderHealthSettings>({
    url: '/provider-health/settings'
  });
}

/** Update scheduled provider health check settings */
export function fetchUpdateProviderHealthSettings(params: Api.Management.ProviderHealthSettings) {
  return request<Api.Management.ProviderHealthSettings>({
    url: '/provider-health/settings',
    method: 'patch',
    data: params
  });
}

/** Create a provider account; the API key is encrypted server-side */
export function fetchCreateProviderAccount(params: Api.Management.CreateProviderAccountParams) {
  return request<{ id: string }>({
    url: '/provider-accounts',
    method: 'post',
    data: params
  });
}

/** Delete a provider account */
export function fetchProviderCatalog() {
  return request<Api.Management.ProviderCatalogGroup[]>({
    url: '/provider-catalog'
  });
}

export function fetchProviderBalance(id: string) {
  return request<Api.Management.ProviderBalanceResponse>({
    url: `/provider-accounts/${id}/balance`
  });
}

export function fetchProviderUsageSummaries() {
  return request<Api.Management.ProviderUsageSummariesResponse>({
    url: '/provider-accounts/usage-summaries'
  });
}

export function fetchDeleteProviderAccount(id: string) {
  return request({ url: `/provider-accounts/${id}`, method: 'delete' });
}

/** Get route policies of the current organization */
export function fetchRoutePolicies() {
  return request<Api.Management.RoutePolicy[]>({ url: '/route-policies' });
}

/** Create a route policy */
export function fetchCreateRoutePolicy(params: Api.Management.CreateRoutePolicyParams) {
  return request<{ id: string }>({
    url: '/route-policies',
    method: 'post',
    data: params
  });
}

/** Delete a route policy; blocked when referenced by model services or has decision records */
export function fetchDeleteRoutePolicy(id: string) {
  return request({ url: `/route-policies/${id}`, method: 'delete' });
}

/** Get model services with candidates of the current organization */
export function fetchModelServices() {
  return request<Api.Management.ModelService[]>({ url: '/model-services' });
}

/** Create a model service with candidates */
export function fetchCreateModelService(params: Api.Management.CreateModelServiceParams) {
  return request<{ id: string }>({
    url: '/model-services',
    method: 'post',
    data: params
  });
}

/** Delete a model service with its candidates; blocked when usage records exist */
export function fetchDeleteModelService(id: string) {
  return request({ url: `/model-services/${id}`, method: 'delete' });
}

/** Remove every cached response for a model service */
export function fetchPurgeModelServiceResponseCache(id: string) {
  return request<{ deleted: number }>({
    url: `/model-services/${id}/response-cache`,
    method: 'delete'
  });
}

/** Get MCP servers of the current organization; credentials are never returned */
export function fetchMCPServers() {
  return request<Api.Management.MCPServer[]>({ url: '/mcp/servers' });
}

/** Create an MCP server */
export function fetchCreateMCPServer(params: Api.Management.CreateMCPServerParams) {
  return request<Api.Management.MCPServer>({ url: '/mcp/servers', method: 'post', data: params });
}

/** Get one MCP server; credentials are never returned */
export function fetchMCPServer(id: string) {
  return request<Api.Management.MCPServer>({ url: `/mcp/servers/${id}` });
}

/** Update an MCP server; omitted auth keeps existing credentials */
export function fetchUpdateMCPServer(id: string, params: Api.Management.UpdateMCPServerParams) {
  return request<Api.Management.MCPServer>({ url: `/mcp/servers/${id}`, method: 'patch', data: params });
}

/** Delete an MCP server */
export function fetchDeleteMCPServer(id: string) {
  return request({ url: `/mcp/servers/${id}`, method: 'delete' });
}

/** Check connectivity and list tools visible to this server */
export function fetchCheckMCPServer(id: string) {
  return request<Api.Management.CheckMCPServerResult>({
    url: `/mcp/servers/${id}/check`,
    method: 'post'
  });
}

/** Enable or disable an MCP server */
export function fetchUpdateMCPServerStatus(id: string, enabled: boolean) {
  return request<Api.Management.MCPServer>({
    url: `/mcp/servers/${id}`,
    method: 'patch',
    data: { enabled }
  });
}

/** Get API keys of the current organization (no secret material) */
export function fetchApiKeys() {
  return request<Api.Management.ApiKey[]>({ url: '/api-keys' });
}

/** Create an API key; the plaintext key is returned only once */
export function fetchCreateApiKey(params: Api.Management.CreateApiKeyParams) {
  return request<Api.Management.CreateApiKeyResult>({
    url: '/api-keys',
    method: 'post',
    data: params
  });
}

/** Update API key status and/or per-key rate limit */
export function fetchUpdateApiKey(id: string, params: Api.Management.UpdateApiKeyParams) {
  return request<{ status: string }>({
    url: `/api-keys/${id}`,
    method: 'patch',
    data: params
  });
}

/** Soft delete an API key; authentication stops immediately and it disappears from lists */
export function fetchDeleteApiKey(id: string) {
  return request({ url: `/api-keys/${id}`, method: 'delete' });
}

/** Get usage summary of recent days */
export function fetchUsageSummary(days: number, filters: Api.Management.UsageRecordFilters = {}) {
  return request<Api.Management.UsageSummary>({
    url: `/usage/summary?days=${days}`,
    params: filters
  });
}

/** Get daily usage trend by dimension. */
export function fetchUsageTrend(
  filters: Api.Management.UsageRecordFilters,
  dimension: string,
  days = 7
) {
  return request<{ items: Api.Management.UsageTrendPoint[] }>({
    url: '/usage/trend',
    params: { ...filters, dimension, days }
  });
}

/** Get paged usage records */
export function fetchUsageRecords(page: number, pageSize: number, filters: Api.Management.UsageRecordFilters = {}) {
  return request<Api.Management.Paged<Api.Management.UsageRecord>>({
    url: '/usage/records',
    params: { page, page_size: pageSize, ...filters }
  });
}

/** Export filtered usage records as CSV. */
export async function exportUsageRecords(filters: Api.Management.UsageRecordFilters = {}) {
  const baseURL = import.meta.env.DEV && import.meta.env.VITE_HTTP_PROXY === 'Y' ? '/proxy-default' : import.meta.env.VITE_SERVICE_BASE_URL;
  const params = new URLSearchParams();
  Object.entries(filters).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') params.set(key, String(value));
  });
  const response = await fetch(`${baseURL}/usage/records/export?${params.toString()}`, { credentials: 'include' });
  if (!response.ok) throw new Error('export failed');
  const blob = await response.blob();
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = 'usage-records.csv';
  anchor.click();
  URL.revokeObjectURL(url);
}

/** Get paged audit events */
export function fetchAuditEvents(page: number, pageSize: number, filters: Api.Management.AuditEventFilters = {}) {
  return request<Api.Management.Paged<Api.Management.AuditEvent>>({
    url: '/audit-events',
    params: { page, page_size: pageSize, ...filters }
  });
}

/** Export filtered audit events as CSV. */
export async function exportAuditEvents(filters: Api.Management.AuditEventFilters = {}) {
  const baseURL = import.meta.env.DEV && import.meta.env.VITE_HTTP_PROXY === 'Y' ? '/proxy-default' : import.meta.env.VITE_SERVICE_BASE_URL;
  const params = new URLSearchParams();
  Object.entries(filters).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') params.set(key, String(value));
  });
  const response = await fetch(`${baseURL}/audit-events/export?${params.toString()}`, { credentials: 'include' });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    const message = body?.reason
      ? translateBackendError(body.reason, body.params, body.detail)
      : $t('backendError.requestFailed');
    window.$message?.error(message);
    throw new Error(message);
  }
  const blob = await response.blob();
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = 'audit-events.csv';
  anchor.click();
  URL.revokeObjectURL(url);
}

/** Update project name */
export function fetchUpdateProject(id: string, params: Api.Management.UpdateProjectParams) {
  return request({ url: `/projects/${id}`, method: 'patch', data: params });
}

/** Update application name */
export function fetchUpdateApplication(id: string, params: Api.Management.UpdateApplicationParams) {
  return request({ url: `/applications/${id}`, method: 'patch', data: params });
}

/** Update provider account name/region/base URL */
export function fetchUpdateProviderAccount(id: string, params: Api.Management.UpdateProviderAccountParams) {
  return request({
    url: `/provider-accounts/${id}`,
    method: 'patch',
    data: params
  });
}

/** Update route policy name and scheduling params */
export function fetchUpdateRoutePolicy(id: string, params: Api.Management.UpdateRoutePolicyParams) {
  return request({
    url: `/route-policies/${id}`,
    method: 'patch',
    data: params
  });
}

/** Update model service and upsert candidates by stable key; removed candidates are retired */
export function fetchUpdateModelService(id: string, params: Api.Management.UpdateModelServiceParams) {
  return request({
    url: `/model-services/${id}`,
    method: 'patch',
    data: params
  });
}

/** Get budget windows of the current organization */
export function fetchBudgets() {
  return request<Api.Management.Budget[]>({ url: '/budgets' });
}

/** Create a budget window */
export function fetchCreateBudget(params: Api.Management.CreateBudgetParams) {
  return request<{ id: string }>({
    url: '/budgets',
    method: 'post',
    data: params
  });
}

/** Update budget limit and soft-budget policy */
export function fetchUpdateBudget(id: string, params: Api.Management.UpdateBudgetParams) {
  return request({
    url: `/budgets/${id}`,
    method: 'patch',
    data: params
  });
}

/** Get active alert rules with defaults when the organization has not saved them yet */
export function fetchAlertRules() {
  return request<Api.Management.AlertRules>({ url: '/alerts/rules' });
}

/** Update alert rules */
export function fetchUpdateAlertRules(params: Api.Management.UpdateAlertRulesParams) {
  return request<Api.Management.AlertRules>({
    url: '/alerts/rules',
    method: 'patch',
    data: params
  });
}

/** Get alert notification channels; secrets are represented only by has_secret */
export function fetchAlertChannels() {
  return request<Api.Management.AlertChannel[]>({ url: '/alerts/channels' });
}

/** Create an alert notification channel */
export function fetchCreateAlertChannel(params: Api.Management.CreateAlertChannelParams) {
  return request<{ id: string }>({
    url: '/alerts/channels',
    method: 'post',
    data: params
  });
}

/** Update an alert notification channel */
export function fetchUpdateAlertChannel(id: string, params: Api.Management.UpdateAlertChannelParams) {
  return request({
    url: `/alerts/channels/${id}`,
    method: 'patch',
    data: params
  });
}

/** Delete an alert notification channel */
export function fetchDeleteAlertChannel(id: string) {
  return request({ url: `/alerts/channels/${id}`, method: 'delete' });
}

/** Send a real test delivery to an alert notification channel */
export function fetchTestAlertChannel(id: string) {
  return request({ url: `/alerts/channels/${id}/test`, method: 'post' });
}

/** Get the latest alert delivery records */
export function fetchAlertDeliveries() {
  return request<Api.Management.AlertDelivery[]>({ url: '/alerts/deliveries' });
}

/** Delete a budget window; blocked when settlement records exist */
export function fetchDeleteBudget(id: string) {
  return request({ url: `/budgets/${id}`, method: 'delete' });
}

/** Create a department; requires org admin */
export function fetchCreateDepartment(params: Api.Management.CreateDepartmentParams) {
  return request<{ id: string }>({
    url: '/departments',
    method: 'post',
    data: params
  });
}

/** Update department name */
export function fetchUpdateDepartment(id: string, params: Api.Management.CreateDepartmentParams) {
  return request({ url: `/departments/${id}`, method: 'patch', data: params });
}

/** Delete a department; blocked when projects reference it */
export function fetchDeleteDepartment(id: string) {
  return request({ url: `/departments/${id}`, method: 'delete' });
}

/** Get users of the current organization; requires org owner. Platform admins may pass another organization id */
export function fetchUsers(organizationId?: string) {
  const query = organizationId ? `?organization_id=${organizationId}` : '';
  return request<Api.Management.User[]>({ url: `/users${query}` });
}

/** Create a user; requires org owner */
export function fetchCreateUser(params: Api.Management.CreateUserParams) {
  return request<Api.Management.CreateUserResult>({
    url: '/users',
    method: 'post',
    data: params
  });
}

/** Update user role/status or reset password; requires org owner */
export function fetchUpdateUser(id: string, params: Api.Management.UpdateUserParams) {
  return request({ url: `/users/${id}`, method: 'patch', data: params });
}

/** Test provider account connectivity with its stored credential */
export function fetchTestProviderAccount(id: string) {
  return request<Api.Management.ProviderTestResult>({
    url: `/provider-accounts/${id}/test`,
    method: 'post'
  });
}

/** Get one audit event with before/after states */
export function fetchAuditEventDetail(id: string) {
  return request<Api.Management.AuditEventDetail>({
    url: `/audit-events/${id}`
  });
}

/** Get home dashboard overview stats */
export function fetchDashboard() {
  return request<Api.Management.Dashboard>({ url: '/dashboard' });
}

/** List organization-scoped enterprise assets */
export function fetchAssets(type?: Api.Management.AssetType) {
  return request<Api.Management.Asset[]>({
    url: '/assets',
    params: type ? { type } : undefined
  });
}

export function fetchAssetDetail<S = Api.Management.PromptSpec>(id: string) {
  return request<Api.Management.AssetDetail<S>>({ url: `/assets/${id}` });
}

export function fetchCreateAsset<S = Api.Management.PromptSpec>(params: Api.Management.CreateAssetParams<S>) {
  return request<{ id: string; version_id: string; version: number }>({
    url: '/assets',
    method: 'post',
    data: params
  });
}

export function fetchUpdateAsset<S = Api.Management.PromptSpec>(
  id: string,
  params: Api.Management.UpdateAssetParams<S>
) {
  return request<{ version_id: string; version: number }>({
    url: `/assets/${id}`,
    method: 'patch',
    data: params
  });
}

export function fetchPublishAsset(id: string, versionId: string) {
  return request({
    url: `/assets/${id}/publish`,
    method: 'post',
    data: { version_id: versionId }
  });
}

export function fetchRollbackAsset(id: string, versionId: string, expectedVersion: number) {
  return request<{ version_id: string; version: number }>({
    url: `/assets/${id}/rollback`,
    method: 'post',
    data: { version_id: versionId, expected_version: expectedVersion }
  });
}

export function fetchUpdateAssetStatus(id: string, status: Api.Management.AssetStatus) {
  return request({
    url: `/assets/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchAssetVersion(id: string, versionId: string) {
  return request<Api.Management.AssetVersion>({
    url: `/assets/${id}/versions/${versionId}`
  });
}

export function fetchAssetDiff(id: string, from: string, to: string) {
  return request<Api.Management.AssetDiff>({
    url: `/assets/${id}/versions/diff`,
    params: { from, to }
  });
}

export function fetchRenderAssetPreview(id: string, versionId: string, variables: Record<string, unknown>) {
  return request<Api.Management.PromptRenderResult>({
    url: `/assets/${id}/render`,
    method: 'post',
    data: { version_id: versionId, variables }
  });
}

export function fetchAssetGrants(id: string) {
  return request<Api.Management.AssetGrant[]>({ url: `/assets/${id}/grants` });
}

export function fetchUpsertAssetGrant(id: string, params: Api.Management.UpsertAssetGrantParams) {
  return request<{ id: string }>({
    url: `/assets/${id}/grants`,
    method: 'post',
    data: params
  });
}

export function fetchRevokeAssetGrant(id: string, grantId: string) {
  return request({ url: `/assets/${id}/grants/${grantId}`, method: 'delete' });
}

/** Replace only the secret fields present in the request */
export function fetchUpdateAssetSecrets(id: string, params: Api.Management.UpdateAssetSecretsParams) {
  return request<Api.Management.AssetSecretFields>({
    url: `/assets/${id}/secrets`,
    method: 'put',
    data: params
  });
}

/** Test a registered datasource by using its saved draft config and secrets */
export function fetchTestAssetConnection(id: string) {
  return request<Api.Management.AssetConnectionTestResult>({
    url: `/assets/${id}/test-connection`,
    method: 'post'
  });
}

export function fetchRunPrompt(id: string, params: Api.Management.RunPromptParams) {
  return request<Api.Management.RunPromptResult>({
    url: `/assets/${id}/run`,
    method: 'post',
    data: params
  });
}

export function fetchPromptRunHistory(id: string) {
  return request<Api.Management.PromptRun[]>({ url: `/assets/${id}/runs` });
}

export function fetchPromptEvaluationSets(id: string) {
  return request<Api.Management.EvaluationSet[]>({
    url: `/assets/${id}/evaluation-sets`
  });
}

export function fetchCreatePromptEvaluationSet(id: string, params: Api.Management.CreateEvaluationSetParams) {
  return request<{ id: string }>({
    url: `/assets/${id}/evaluation-sets`,
    method: 'post',
    data: params
  });
}

export function fetchDeletePromptEvaluationSet(id: string, setId: string) {
  return request({
    url: `/assets/${id}/evaluation-sets/${setId}`,
    method: 'delete'
  });
}

export function fetchEvaluatePrompt(
  id: string,
  params: {
    version_id: string;
    evaluation_set_id: string;
    model_service_ids?: string[];
    judge_model_service_id?: string;
  }
) {
  return request<Api.Management.EvaluationRunResult>({
    url: `/assets/${id}/evaluate`,
    method: 'post',
    data: params
  });
}

export function fetchApplyEvaluationQualityScore(assetId: string, groupId: string, modelServiceId: string) {
  return request<Api.Management.ApplyEvaluationQualityScoreResult>({
    url: `/assets/${assetId}/evaluation-runs/${groupId}/quality-score`,
    method: 'post',
    data: { model_service_id: modelServiceId }
  });
}

interface StreamPromptCallbacks {
  onDelta: (delta: string) => void;
  onResult: (result: Api.Management.PromptRun) => void;
  onError: (result: Api.Management.PromptRun) => void;
}

export async function streamPromptRun(
  id: string,
  params: Api.Management.RunPromptParams,
  callbacks: StreamPromptCallbacks,
  signal?: AbortSignal
) {
  const baseURL = import.meta.env.DEV && import.meta.env.VITE_HTTP_PROXY === 'Y' ? '/proxy-default' : import.meta.env.VITE_SERVICE_BASE_URL;
  const response = await fetch(`${baseURL}/assets/${id}/run`, {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(params),
    signal
  });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(
      body?.reason
        ? translateBackendError(body.reason, body.params, body.detail)
        : $t('business.model-run-request-failed')
    );
  }
  const reader = response.body?.getReader();
  if (!reader) throw new Error($t('business.the-current-browser-does-not'));
  const decoder = new TextDecoder();
  let buffer = '';
  const processBlock = (block: string) => {
    let event = '';
    let data = '';
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim();
      if (line.startsWith('data:')) data += line.slice(5).trim();
    }
    if (!data) return;
    const payload = JSON.parse(data);
    if (event === 'delta') callbacks.onDelta(payload.delta);
    if (event === 'result') callbacks.onResult(payload);
    if (event === 'error') callbacks.onError(payload);
  };
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const blocks = buffer.split('\n\n');
    buffer = blocks.pop() ?? '';
    for (const block of blocks) processBlock(block);
  }
  buffer += decoder.decode();
  if (buffer.trim()) processBlock(buffer);
}

export function fetchAllPromptEvaluationSets() {
  return request<Api.Management.EvaluationSetOverview[]>({
    url: '/evaluation-sets'
  });
}

export function fetchUpdatePromptEvaluationSet(
  assetId: string,
  setId: string,
  params: Api.Management.CreateEvaluationSetParams
) {
  return request({
    url: `/assets/${assetId}/evaluation-sets/${setId}`,
    method: 'patch',
    data: params
  });
}

export function fetchAgentSessions(id: string) {
  return request<Api.Management.AgentSession[]>({
    url: `/assets/${id}/agent/sessions`
  });
}

export function fetchAgentSession(id: string, sessionId: string) {
  return request<{
    session: Api.Management.AgentSession;
    messages: Api.Management.AgentMessage[];
  }>({
    url: `/assets/${id}/agent/sessions/${sessionId}`
  });
}

export function fetchDeleteAgentSession(id: string, sessionId: string) {
  return request({
    url: `/assets/${id}/agent/sessions/${sessionId}`,
    method: 'delete'
  });
}

export function fetchAgentRuns(id: string) {
  return request<Api.Management.AgentRun[]>({
    url: `/assets/${id}/agent/runs`
  });
}

interface StreamAgentCallbacks {
  onStarted: (value: { run_id: string; session_id: string; version: number }) => void;
  onDelta: (delta: string) => void;
  onToolCall?: (event: Api.Management.AgentToolEvent) => void;
  onToolResult?: (event: Api.Management.AgentToolEvent) => void;
  onResult: (result: Api.Management.AgentRun) => void;
  onError: (message: string) => void;
}

export async function streamAgentChat(
  id: string,
  params: Api.Management.AgentChatParams,
  callbacks: StreamAgentCallbacks,
  signal?: AbortSignal
) {
  const baseURL = import.meta.env.DEV && import.meta.env.VITE_HTTP_PROXY === 'Y' ? '/proxy-default' : import.meta.env.VITE_SERVICE_BASE_URL;
  const response = await fetch(`${baseURL}/assets/${id}/agent/chat`, {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(params),
    signal
  });
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(
      body?.reason
        ? translateBackendError(body.reason, body.params, body.detail)
        : $t('business.agent-run-request-failed')
    );
  }
  const reader = response.body?.getReader();
  if (!reader) throw new Error($t('business.the-current-browser-does-not'));
  const decoder = new TextDecoder();
  let buffer = '';
  const processBlock = (block: string) => {
    let event = '';
    const dataLines: string[] = [];
    for (const line of block.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim();
      if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart());
    }
    if (!dataLines.length) return;
    const payload = JSON.parse(dataLines.join('\n'));
    if (event === 'started') callbacks.onStarted(payload);
    if (event === 'delta') callbacks.onDelta(payload.delta);
    if (event === 'tool_call') callbacks.onToolCall?.(payload);
    if (event === 'tool_result') callbacks.onToolResult?.(payload);
    if (event === 'result') callbacks.onResult(payload);
    if (event === 'error') callbacks.onError(payload.error || $t('business.agent-run-failed'));
  };
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const blocks = buffer.split('\n\n');
    buffer = blocks.pop() ?? '';
    for (const block of blocks) processBlock(block);
  }
  buffer += decoder.decode();
  if (buffer.trim()) processBlock(buffer);
}

export function fetchProviderModels(id: string) {
  return request<Api.Management.ProviderModelsResponse>({
    url: `/provider-accounts/${id}/models`
  });
}

export function fetchUpdateProviderAccountStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/provider-accounts/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchUpdateModelServiceStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/model-services/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchModelCandidate(id: string) {
  return request<{ model_service_id: string }>({
    url: `/model-candidates/${id}`
  });
}

export function fetchUpdateModelCandidateStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/model-candidates/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchUpdateProjectStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/projects/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchUpdateApplicationStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/applications/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchUpdateRoutePolicyStatus(id: string, status: 'active' | 'disabled') {
  return request({
    url: `/route-policies/${id}/status`,
    method: 'patch',
    data: { status }
  });
}

export function fetchModelServiceGrants(id: string) {
  return request<Api.Management.ModelServiceGrant[]>({
    url: `/model-services/${id}/grants`
  });
}

export function fetchUpsertModelServiceGrant(id: string, params: Api.Management.UpsertAssetGrantParams) {
  return request<{ id: string }>({
    url: `/model-services/${id}/grants`,
    method: 'post',
    data: params
  });
}

export function fetchRevokeModelServiceGrant(id: string, grantId: string) {
  return request({
    url: `/model-services/${id}/grants/${grantId}`,
    method: 'delete'
  });
}

/** Get platform system settings; requires platform admin */
export function fetchSystemSettings() {
  return request<Api.Management.SystemSettings>({ url: '/system/settings' });
}

/** Update platform system settings; requires platform admin */
export function fetchUpdateSystemSettings(params: Api.Management.UpdateSystemSettingsParams) {
  return request<Api.Management.SystemSettings>({
    url: '/system/settings',
    method: 'patch',
    data: params
  });
}

/** Get unified gateway base URL configured in system settings (empty means auto-detect) */
export function fetchGatewayInfo() {
  return request<Api.Management.GatewayInfo>({ url: '/system/gateway-info' });
}

/** Get SMTP and email-link settings; the password is never returned */
export function fetchEmailSettings() {
  return request<Api.Management.EmailSettings>({ url: '/system/email/settings' });
}

/** Update SMTP and email-link settings */
export function fetchUpdateEmailSettings(params: Api.Management.UpdateEmailSettingsParams) {
  return request<Api.Management.EmailSettings>({
    url: '/system/email/settings',
    method: 'patch',
    data: params
  });
}

/** Send a test email using the saved settings */
export function fetchTestEmailSettings(to: string) {
  return request<{ status: string }>({
    url: '/system/email/test',
    method: 'post',
    data: { to }
  });
}

/** Get whether email invitation is available */
export function fetchInviteOptions() {
  return request<{ email_enabled: boolean }>({ url: '/users/invite-options' });
}

/** Invite a user by email; the recipient sets the password through an email link */
export function fetchInviteUser(params: Api.Management.InviteUserParams) {
  return request<{ status: string }>({
    url: '/users/invite',
    method: 'post',
    data: params
  });
}

export function fetchResendUserInvitation(id: string) {
  return request<{ status: string }>({
    url: `/users/${id}/invitation/resend`,
    method: 'post'
  });
}

export function fetchRevokeUserInvitation(id: string) {
  return request<{ status: string }>({
    url: `/users/${id}/invitation`,
    method: 'delete'
  });
}

export function fetchPermissionCatalog() {
  return request<Api.Management.PermissionCatalog>({ url: '/permissions/catalog' });
}

export function fetchPermissionGroups(organizationId?: string) {
  return request<Api.Management.PermissionGroup[]>({
    url: '/permission-groups',
    params: organizationId ? { organization_id: organizationId } : undefined
  });
}

export function fetchCreatePermissionGroup(params: Api.Management.SavePermissionGroupParams) {
  return request<{ id: string }>({
    url: '/permission-groups',
    method: 'post',
    data: params
  });
}

export function fetchUpdatePermissionGroup(id: string, params: Api.Management.SavePermissionGroupParams) {
  return request({
    url: `/permission-groups/${id}`,
    method: 'patch',
    data: params
  });
}

export function fetchDeletePermissionGroup(id: string) {
  return request({
    url: `/permission-groups/${id}`,
    method: 'delete'
  });
}

export function fetchUserPermissions(id: string) {
  return request<Api.Management.UserPermissionsDetail>({
    url: `/users/${id}/permissions`
  });
}

export function fetchUpdateUserPermissions(id: string, params: Api.Management.UpdateUserPermissionsParams) {
  return request({
    url: `/users/${id}/permissions`,
    method: 'put',
    data: params
  });
}

export function fetchFXRates() {
  return request<Api.Management.FXRatesPayload>({ url: '/system/fx-rates' });
}

export function fetchUpdateFXSettings(params: { auto_sync_enabled: boolean; sync_interval_hours: number }) {
  return request<Api.Management.FXRateSettings>({
    url: '/system/fx-rates/settings',
    method: 'patch',
    data: params
  });
}

export function fetchUpdateFXRate(currency: string, params: { rate_per_usd: number; manual_override?: boolean }) {
  return request<Api.Management.FXRateEntry>({
    url: `/system/fx-rates/${currency}`,
    method: 'put',
    data: params
  });
}

export function fetchSyncFXRates() {
  return request<Api.Management.FXRatesPayload>({
    url: '/system/fx-rates/sync',
    method: 'post'
  });
}

export function fetchCloneRoutePolicy(id: string, name?: string) {
  return request<{ id: string; name: string }>({
    url: `/route-policies/${id}/clone`,
    method: 'post',
    data: name ? { name } : undefined
  });
}

export function fetchSimulateRoutePolicy(params: Api.Management.SimulateRoutePolicyParams) {
  return request<Api.Management.SimulateRoutePolicyResult>({
    url: '/route-policies/simulate',
    method: 'post',
    data: params
  });
}

export function fetchPlaygroundRoutePolicy(id: string, params: Api.Management.PlaygroundRoutePolicyParams) {
  return request<Api.Management.PlaygroundRoutePolicyResult>({
    url: `/route-policies/${id}/playground`,
    method: 'post',
    data: params
  });
}

export function fetchRoutePolicyOverview(
  id: string,
  params?: { days?: number; model_service_id?: string | null; source?: string | null; baseline_candidate_id?: string | null }
) {
  return request<Api.Management.RoutePolicyOverview>({
    url: `/route-policies/${id}/overview`,
    params
  });
}

export function fetchRoutePolicyMetrics(
  id: string,
  params?: { days?: number; model_service_id?: string | null; source?: string | null; upstream_models?: string }
) {
  return request<Api.Management.RoutePolicyMetrics>({
    url: `/route-policies/${id}/metrics`,
    params
  });
}

export function fetchRoutePolicyDecisions(
  id: string,
  params?: {
    page?: number;
    page_size?: number;
    state?: string | null;
    fallback_only?: boolean;
    source?: string | null;
    model_service_id?: string | null;
  }
) {
  return request<Api.Management.RoutePolicyDecisionsPage>({
    url: `/route-policies/${id}/decisions`,
    params
  });
}


export function fetchPublicOIDCProviders() {
  return request<Api.Management.PublicOIDCProvider[]>({ url: '/auth/oidc/providers' });
}

export function fetchOIDCProviders() {
  return request<Api.Management.OIDCProvider[]>({ url: '/system/oidc-providers' });
}

export function fetchCreateOIDCProvider(params: Api.Management.OIDCProviderParams) {
  return request<{ id: string }>({ url: '/system/oidc-providers', method: 'post', data: params });
}

export function fetchUpdateOIDCProvider(id: string, params: Api.Management.OIDCProviderParams) {
  return request({ url: `/system/oidc-providers/${id}`, method: 'patch', data: params });
}

export function fetchDeleteOIDCProvider(id: string) {
  return request({ url: `/system/oidc-providers/${id}`, method: 'delete' });
}

export function fetchPublicSAMLProviders() {
  return request<Api.Management.PublicSAMLProvider[]>({ url: '/auth/saml-providers' });
}

export function fetchSAMLProviders() {
  return request<Api.Management.SAMLProvider[]>({ url: '/system/saml-providers' });
}

export function fetchCreateSAMLProvider(params: Api.Management.SAMLProviderParams) {
  return request<{ id: string }>({ url: '/system/saml-providers', method: 'post', data: params });
}

export function fetchUpdateSAMLProvider(id: string, params: Api.Management.SAMLProviderParams) {
  return request({ url: `/system/saml-providers/${id}`, method: 'patch', data: params });
}

export function fetchDeleteSAMLProvider(id: string) {
  return request({ url: `/system/saml-providers/${id}`, method: 'delete' });
}

export function fetchSAMLProviderMetadata(id: string) {
  return request<Api.Management.SAMLProviderMetadata>({
    url: `/system/saml-providers/${id}/metadata`
  });
}

export function fetchUpdateSAMLProviderMetadata(id: string, params: Api.Management.SAMLProviderMetadata) {
  return request({ url: `/system/saml-providers/${id}/metadata`, method: 'put', data: params });
}

export function fetchGenerateSCIMToken() {
  return request<Api.Management.SCIMTokenResult>({ url: '/scim/tokens', method: 'post' });
}

export function fetchRevokeSCIMToken() {
  return request({ url: '/scim/tokens', method: 'delete' });
}

export function fetchCompliancePolicy() {
  return request<Api.Management.CompliancePolicy>({ url: '/system/compliance-policy' });
}

export function fetchUpdateCompliancePolicy(params: Api.Management.UpdateCompliancePolicyParams) {
  return request<Api.Management.CompliancePolicy>({ url: '/system/compliance-policy', method: 'patch', data: params });
}

export function fetchGuardrailPolicy() {
  return request<Api.Management.GuardrailPolicy>({ url: '/system/guardrail-policy' });
}

export function fetchUpdateGuardrailPolicy(params: Api.Management.UpdateGuardrailPolicyParams) {
  return request<Api.Management.GuardrailPolicy>({ url: '/system/guardrail-policy', method: 'patch', data: params });
}

export function fetchUsagePayload(requestID: string) {
  return request<Api.Management.UsagePayload>({ url: `/usage/records/${encodeURIComponent(requestID)}/payload` });
}
