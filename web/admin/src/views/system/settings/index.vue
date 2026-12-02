<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { NButton, NCheckbox, NDivider, NForm, NFormItem, NInput, NSelect, NSpace, NSwitch, NTabPane, NTabs, NTag, NTooltip, useMessage } from 'naive-ui';
import type { DataTableColumns, FormInst, FormRules, SelectOption } from 'naive-ui';
import { formatTime, resolveAutoGatewayOrigin } from '@/utils/admin-status';
import {
  fetchAlertChannels,
  fetchAlertDeliveries,
  fetchAlertRules,
  fetchCreateAlertChannel,
  fetchDeleteAlertChannel,
  fetchEmailSettings,
  fetchFXRates,
  fetchOrganizations,
  fetchSyncFXRates,
  fetchSystemSettings,
  fetchTestEmailSettings,
  fetchUpdateEmailSettings,
  fetchUpdateFXRate,
  fetchTestAlertChannel,
  fetchUpdateAlertChannel,
  fetchUpdateAlertRules,
  fetchUpdateFXSettings,
  fetchUpdateSystemSettings
} from '@/service/api';
import { $t } from '@/locales';
import OIDCSettingsPanel from './modules/oidc-settings-panel.vue';
import SAMLSettingsPanel from './modules/saml-settings-panel.vue';
import SCIMSettingsPanel from './modules/scim-settings-panel.vue';
import ComplianceSettingsPanel from './modules/compliance-settings-panel.vue';
import GuardrailSettingsPanel from './modules/guardrail-settings-panel.vue';
import { usePermission } from '@/hooks/common/permission';

defineOptions({
  name: 'SystemSettings'
});

const emailSettings = reactive<Api.Management.EmailSettings>({
  enabled: false,
  smtp_host: '',
  smtp_port: 587,
  smtp_username: '',
  from_address: '',
  from_name: '',
  encryption: 'starttls',
  public_base_url: '',
  has_password: false
});
const smtpPassword = ref('');
const testRecipient = ref('');
const testingEmail = ref(false);

const fxLoaded = ref(false);
const fxSyncing = ref(false);
const fxSaving = ref(false);
const fxSettings = reactive<Api.Management.FXRateSettings>({
  auto_sync_enabled: true,
  sync_interval_hours: 12,
  primary_source: 'frankfurter_ecb',
  fallback_source: 'open_er_api',
  last_synced_at: null,
  last_sync_status: 'never',
  last_sync_source: null,
  last_sync_error: null
});
const fxRates = ref<Api.Management.FXRateEntry[]>([]);
const fxRateModalVisible = ref(false);
const fxEditingRate = reactive<{ currency: string; rate_per_usd: number; manual_override: boolean }>({
  currency: 'CNY',
  rate_per_usd: 7.2,
  manual_override: true
});
const fxSavingRate = ref(false);

const activeTab = ref<'general' | 'mail-fx' | 'alerts' | 'enterprise'>('general');
const encryptionOptions = computed(() => [
  { label: $t('business.smtp-starttls'), value: 'starttls' },
  { label: $t('business.smtp-tls'), value: 'tls' },
  { label: $t('business.smtp-none'), value: 'none' }
]);

const { has } = usePermission();
const canManageAlerts = computed(() => has('org:manage'));
const canManageEnterprise = computed(() => has('org:manage'));

const alertRules = reactive<Api.Management.AlertRules>({
  budget_soft_enabled: true,
  budget_hard_enabled: true,
  budget_forecast_enabled: true,
  budget_forecast_percent: 100,
  cost_anomaly_enabled: false,
  cost_anomaly_multiplier: 3,
  cost_anomaly_min_amount: 1,
  provider_unhealthy_enabled: true,
  provider_unhealthy_consecutive: 3,
  proxy_failover_enabled: true,
  circuit_breaker_enabled: true,
  upstream_low_balance_enabled: false,
  upstream_low_balance_threshold: '10.00000000'
});
const alertLoaded = ref(false);
const alertSaving = ref(false);
const alertChannels = ref<Api.Management.AlertChannel[]>([]);
const alertDeliveries = ref<Api.Management.AlertDelivery[]>([]);
const alertRefreshing = ref(false);
const testingChannelID = ref<string | null>(null);
const channelModalVisible = ref(false);
const channelSubmitting = ref(false);
const editingChannelID = ref<string | null>(null);
const clearChannelSecret = ref(false);
const channelFormInitialTarget = ref('');
const channelFormRef = ref<FormInst | null>(null);
const channelForm = reactive({
  name: '',
  channel_type: 'webhook' as Api.Management.AlertChannelType,
  enabled: true,
  target: '',
  secret: ''
});
const imChannelTypes = ['dingtalk', 'feishu', 'wecom', 'slack'];
function supportsChannelSecret(channelType: Api.Management.AlertChannelType) {
  return channelType === 'webhook' || channelType === 'dingtalk' || channelType === 'feishu';
}
function channelTypeText(channelType: Api.Management.AlertChannelType) {
  const keyByType: Record<
    Api.Management.AlertChannelType,
    'business.alert-channel-email' | 'business.alert-channel-webhook' | 'business.alertImChannels.type-dingtalk' | 'business.alertImChannels.type-feishu' | 'business.alertImChannels.type-wecom' | 'business.alertImChannels.type-slack'
  > = {
    email: 'business.alert-channel-email',
    webhook: 'business.alert-channel-webhook',
    dingtalk: 'business.alertImChannels.type-dingtalk',
    feishu: 'business.alertImChannels.type-feishu',
    wecom: 'business.alertImChannels.type-wecom',
    slack: 'business.alertImChannels.type-slack'
  };
  return $t(keyByType[channelType]);
}
function channelTargetLabel(channelType: Api.Management.AlertChannelType) {
  return imChannelTypes.includes(channelType)
    ? $t('business.alertImChannels.bot-webhook-target')
    : $t('business.alert-channel-target');
}
function channelTargetPlaceholder(channelType: Api.Management.AlertChannelType) {
  if (channelType === 'dingtalk') return $t('business.alertImChannels.target-placeholder-dingtalk');
  if (channelType === 'feishu') return $t('business.alertImChannels.target-placeholder-feishu');
  if (channelType === 'wecom') return $t('business.alertImChannels.target-placeholder-wecom');
  if (channelType === 'slack') return $t('business.alertImChannels.target-placeholder-slack');
  return $t('business.alert-channel-target-placeholder');
}
const channelTypeOptions = computed(() => [
  { label: $t('business.alert-channel-email'), value: 'email' },
  { label: $t('business.alert-channel-webhook'), value: 'webhook' },
  { label: $t('business.alertImChannels.type-dingtalk'), value: 'dingtalk' },
  { label: $t('business.alertImChannels.type-feishu'), value: 'feishu' },
  { label: $t('business.alertImChannels.type-wecom'), value: 'wecom' },
  { label: $t('business.alertImChannels.type-slack'), value: 'slack' }
]);
const channelFormRules = computed<FormRules>(() => ({
  name: { required: true, message: $t('business.alertImChannels.name-required'), trigger: ['blur', 'change'] },
  target: [
    { required: true, message: $t('business.alertImChannels.target-required'), trigger: ['blur', 'change'] },
    {
      validator: (_rule, value: string) =>
        !imChannelTypes.includes(channelForm.channel_type) || /^https?:\/\/\S+$/i.test(value),
      message: $t('business.alertImChannels.target-url-invalid'),
      trigger: ['blur', 'change']
    }
  ]
}));
const alertRuleCards = computed(() => [
  { key: 'budget_soft_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-budget-soft'), description: $t('business.alert-rule-budget-soft-description') },
  { key: 'budget_hard_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-budget-hard'), description: $t('business.alert-rule-budget-hard-description') },
  {
    key: 'budget_forecast_enabled' as keyof Api.Management.AlertRules,
    title: $t('business.costAlerts.forecastTitle'),
    description: $t('business.costAlerts.forecastDescription', { percent: alertRules.budget_forecast_percent })
  },
  {
    key: 'cost_anomaly_enabled' as keyof Api.Management.AlertRules,
    title: $t('business.costAlerts.anomalyTitle'),
    description: $t('business.costAlerts.anomalyDescription', { multiplier: alertRules.cost_anomaly_multiplier })
  },
  { key: 'provider_unhealthy_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-provider-unhealthy'), description: $t('business.alert-rule-provider-unhealthy-description') },
  { key: 'proxy_failover_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-proxy-failover'), description: $t('business.alert-rule-proxy-failover-description') },
  { key: 'circuit_breaker_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-circuit-breaker'), description: $t('business.alert-rule-circuit-breaker-description') },
  { key: 'upstream_low_balance_enabled' as keyof Api.Management.AlertRules, title: $t('business.alert-rule-upstream-low-balance'), description: $t('business.alert-rule-upstream-low-balance-description') }
]);

const alertStateTagType = (state: string) =>
  state === 'sent' ? 'success' : state === 'failed' ? 'error' : 'warning';
const alertStateText = (state: string) => {
  if (state === 'sent') return $t('business.alert-delivery-sent');
  if (state === 'failed') return $t('business.alert-delivery-failed');
  return $t('business.alert-delivery-pending');
};
function alertChannelTagType(channelType: Api.Management.AlertChannelType): 'success' | 'info' | 'warning' {
  if (channelType === 'webhook') return 'info';
  if (imChannelTypes.includes(channelType)) return 'warning';
  return 'success';
}


function alertEventText(eventType: string) {
  switch (eventType) {
    case 'budget.soft_threshold': return $t('business.alert-event-budget-soft');
    case 'budget.hard_exceeded': return $t('business.alert-event-budget-hard');
    case 'budget.forecast_exceeded': return $t('business.costAlerts.forecastEvent');
    case 'cost.anomaly_detected': return $t('business.costAlerts.anomalyEvent');
    case 'provider.unhealthy': return $t('business.alert-event-provider-unhealthy');
    case 'proxy.failover': return $t('business.alert-event-proxy-failover');
    case 'circuit_breaker.open': return $t('business.alert-event-circuit-open');
    case 'provider.low_balance': return $t('business.alert-event-provider-low-balance');
    case 'alert.test': return $t('business.alert-event-test');
    default: return eventType;
  }
}

function renderAlertEvent(row: Api.Management.AlertDelivery) {
  return h('div', { class: 'min-w-0' }, [
    h('div', { class: 'truncate text-13px font-medium' }, alertEventText(row.event_type)),
    h('div', { class: 'mt-2px truncate font-mono text-11px text-#64748b dark:text-#94a3b8' }, row.event_type)
  ]);
}

const message = useMessage();
const loading = ref(true);
const settingsLoaded = ref(false);
const emailSettingsLoaded = ref(false);
const submitting = ref(false);
const formRef = ref<FormInst | null>(null);
const orgOptions = ref<SelectOption[]>([]);

const settings = reactive<Api.Management.SystemSettings>({
  public_registration_enabled: false,
  registration_organization_id: null,
  registration_role: 'pending',
  email_verification_required: false,
  gateway_base_url: '',
  expose_upstream_balance_to_clients: false,
  scim_base_url: '',
  scim_token_configured: false,
  updated_by: null,
  updated_at: ''
});
const autoGatewayOrigin = resolveAutoGatewayOrigin();

const roleOptions = computed(() => [
  { label: $t('business.pending-role-recommended'), value: 'pending' },
  { label: $t('business.viewer'), value: 'viewer' },
  { label: $t('business.developer'), value: 'developer' }
]);

const rules = computed<FormRules>(() => ({
  registration_organization_id: {
    required: settings.public_registration_enabled,
    message: $t('business.select-a-registration-organization'),
    trigger: ['blur', 'change']
  },
  registration_role: {
    required: true,
    message: $t('business.select-a-default-registration-role'),
    trigger: ['blur', 'change']
  }
}));

async function loadSettings() {
  const [settingsResult, orgResult, emailResult, fxResult, rulesResult, channelsResult, deliveriesResult] = await Promise.all([
    fetchSystemSettings(),
    fetchOrganizations(),
    fetchEmailSettings(),
    fetchFXRates(),
    fetchAlertRules(),
    fetchAlertChannels(),
    fetchAlertDeliveries()
  ]);

  if (!settingsResult.error && settingsResult.data) {
    Object.assign(settings, settingsResult.data);
    settingsLoaded.value = true;
  }
  if (!emailResult.error && emailResult.data) {
    Object.assign(emailSettings, emailResult.data);
    emailSettingsLoaded.value = true;
  }
  if (!orgResult.error && orgResult.data) {
    orgOptions.value = orgResult.data.map(org => ({ label: org.name, value: org.id }));
  }
  if (!fxResult.error && fxResult.data) {
    Object.assign(fxSettings, fxResult.data.settings);
    fxRates.value = fxResult.data.rates ?? [];
    fxLoaded.value = true;
  }
  if (!rulesResult.error && rulesResult.data) {
    Object.assign(alertRules, rulesResult.data);
    alertLoaded.value = true;
  }
  if (!channelsResult.error && channelsResult.data) {
    alertChannels.value = channelsResult.data;
  }
  if (!deliveriesResult.error && deliveriesResult.data) {
    alertDeliveries.value = deliveriesResult.data;
  }

  loading.value = false;
}

function fxSourceLabel(source: string) {
  switch (source) {
    case 'frankfurter_ecb':
      return 'Frankfurter (ECB)';
    case 'open_er_api':
      return 'Open ER-API';
    case 'manual':
      return $t('business.fx-source-manual');
    default:
      return $t('business.fx-source-builtin');
  }
}

function fxSyncStatusTagType(status: string): 'default' | 'success' | 'warning' | 'error' {
  switch (status) {
    case 'ok':
      return 'success';
    case 'partial':
      return 'warning';
    case 'error':
      return 'error';
    default:
      return 'default';
  }
}

function fxSyncStatusText(status: string) {
  switch (status) {
    case 'ok':
      return $t('business.fx-sync-ok');
    case 'partial':
      return $t('business.fx-sync-partial');
    case 'error':
      return $t('business.fx-sync-error');
    default:
      return $t('business.fx-sync-never');
  }
}

const fxRateColumns = computed<DataTableColumns<Api.Management.FXRateEntry>>(() => [
  { title: $t('business.currency'), key: 'currency', width: 90 },
  {
    title: $t('business.fx-rate-per-usd'),
    key: 'rate_per_usd',
    width: 140,
    render: row => `1 USD = ${Number(row.rate_per_usd).toFixed(4)} ${row.currency}`
  },
  {
    title: $t('business.fx-source'),
    key: 'source',
    width: 160,
    render: row =>
      h(
        NTag,
        { size: 'small', type: row.manual_override ? 'warning' : 'info', bordered: false },
        { default: () => fxSourceLabel(row.source) }
      )
  },
  {
    title: $t('business.fx-effective-date'),
    key: 'effective_date',
    width: 140,
    render: row => row.effective_date || '-'
  },
  {
    title: $t('business.updated-at'),
    key: 'updated_at',
    minWidth: 160,
    render: row => formatTime(row.updated_at)
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 90,
    render: row =>
      h(
        NButton,
        {
          size: 'small',
          quaternary: true,
          disabled: row.currency === 'USD',
          onClick: () => openEditFXRate(row)
        },
        { default: () => $t('business.edit') }
      )
  }
]);

async function reloadAlertData() {
  alertRefreshing.value = true;
  try {
    const [rulesResult, channelsResult, deliveriesResult] = await Promise.all([
      fetchAlertRules(),
      fetchAlertChannels(),
      fetchAlertDeliveries()
    ]);
    if (!rulesResult.error && rulesResult.data) {
      Object.assign(alertRules, rulesResult.data);
      alertLoaded.value = true;
    }
    if (!channelsResult.error && channelsResult.data) alertChannels.value = channelsResult.data;
    if (!deliveriesResult.error && deliveriesResult.data) alertDeliveries.value = deliveriesResult.data;
  } finally {
    alertRefreshing.value = false;
  }
}

async function handleSaveAlertRules() {
  if (!alertLoaded.value) return;
  alertSaving.value = true;
  try {
    const { data, error } = await fetchUpdateAlertRules({
      budget_soft_enabled: alertRules.budget_soft_enabled,
      budget_hard_enabled: alertRules.budget_hard_enabled,
      budget_forecast_enabled: alertRules.budget_forecast_enabled,
      budget_forecast_percent: alertRules.budget_forecast_percent,
      cost_anomaly_enabled: alertRules.cost_anomaly_enabled,
      cost_anomaly_multiplier: alertRules.cost_anomaly_multiplier,
      cost_anomaly_min_amount: alertRules.cost_anomaly_min_amount,
      provider_unhealthy_enabled: alertRules.provider_unhealthy_enabled,
      provider_unhealthy_consecutive: alertRules.provider_unhealthy_consecutive,
      proxy_failover_enabled: alertRules.proxy_failover_enabled,
      circuit_breaker_enabled: alertRules.circuit_breaker_enabled,
      upstream_low_balance_enabled: alertRules.upstream_low_balance_enabled,
      upstream_low_balance_threshold: alertRules.upstream_low_balance_threshold
    });
    if (!error && data) {
      Object.assign(alertRules, data);
      message.success($t('business.alert-rules-saved'));
    }
  } finally {
    alertSaving.value = false;
  }
}

const alertChannelColumns = computed<DataTableColumns<Api.Management.AlertChannel>>(() => [
  { title: $t('business.name'), key: 'name', minWidth: 150, ellipsis: { tooltip: true } },
  {
    title: $t('business.type'),
    key: 'channel_type',
    width: 100,
    render: row => h(NTag, { size: 'small', bordered: false, type: alertChannelTagType(row.channel_type), round: true }, {
      default: () => channelTypeText(row.channel_type)
    })
  },
  { title: $t('business.alert-channel-target'), key: 'target', minWidth: 230, ellipsis: { tooltip: true } },
  {
    title: $t('business.ui.alertChannelSecretStatus'),
    key: 'has_secret',
    width: 150,
    render: row => supportsChannelSecret(row.channel_type)
      ? h(NTag, { size: 'small', bordered: false, type: row.has_secret ? 'success' : 'default', round: true }, {
          default: () => (row.has_secret ? $t('business.alert-channel-secret-configured') : $t('business.alert-channel-secret-unconfigured'))
        })
      : '-'
  },
  {
    title: $t('business.status'),
    key: 'enabled',
    width: 90,
    render: row => h(NTag, { size: 'small', bordered: false, type: row.enabled ? 'success' : 'default', round: true }, {
      default: () => (row.enabled ? $t('business.enabled') : $t('business.disabled'))
    })
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 185,
    align: 'right',
    fixed: 'right',
    render: row => h(NSpace, { size: 2, wrap: false, justify: 'end' }, {
      default: () => [
        h(NButton, { size: 'small', quaternary: true, type: 'primary', loading: testingChannelID.value === row.id, disabled: !canManageAlerts.value, onClick: () => handleTestAlertChannel(row) }, { default: () => $t('business.alert-channel-test') }),
        h(NButton, { size: 'small', quaternary: true, disabled: !canManageAlerts.value, onClick: () => openEditAlertChannel(row) }, { default: () => $t('business.edit') }),
        h(NButton, { size: 'small', quaternary: true, type: 'error', disabled: !canManageAlerts.value, onClick: () => handleDeleteAlertChannel(row) }, { default: () => $t('business.delete') })
      ]
    })
  }
]);

const alertDeliveryColumns = computed<DataTableColumns<Api.Management.AlertDelivery>>(() => [
  { title: $t('business.alert-delivery-event'), key: 'event_type', minWidth: 190, render: renderAlertEvent },
  { title: $t('business.alert-channel'), key: 'channel_name', width: 140, ellipsis: { tooltip: true } },
  {
    title: $t('business.status'),
    key: 'state',
    width: 95,
    render: row => h(NTag, { size: 'small', type: alertStateTagType(row.state), round: true }, { default: () => alertStateText(row.state) })
  },
  { title: $t('business.alert-delivery-attempts'), key: 'attempts', width: 105, render: row => h('span', { class: 'tabular-nums' }, `${row.attempts} / ${row.max_attempts}`) },
  { title: $t('business.alert-delivery-error'), key: 'last_error', minWidth: 220, ellipsis: { tooltip: true }, render: row => row.last_error || '-' },
  { title: $t('business.updated-at'), key: 'created_at', width: 165, render: row => formatTime(row.created_at) }
]);

function setAlertLowBalanceThreshold(value: number | null) {
  alertRules.upstream_low_balance_threshold = String(value ?? 0);
}

function handleChannelTypeChange(value: string) {
  channelForm.channel_type = value as Api.Management.AlertChannelType;
  channelForm.secret = '';
  clearChannelSecret.value = false;
}

function openCreateAlertChannel() {
  editingChannelID.value = null;

  channelForm.name = '';
  channelForm.channel_type = 'webhook';
  channelForm.enabled = true;
  channelForm.target = '';
  channelForm.secret = '';
  channelFormInitialTarget.value = '';
  clearChannelSecret.value = false;
  channelModalVisible.value = true;
}

function openEditAlertChannel(row: Api.Management.AlertChannel) {
  editingChannelID.value = row.id;
  channelForm.name = row.name;
  channelForm.channel_type = row.channel_type;
  channelForm.enabled = row.enabled;
  channelForm.target = row.target;
  channelFormInitialTarget.value = row.target;
  channelForm.secret = '';
  clearChannelSecret.value = false;
  channelModalVisible.value = true;
}

async function handleSaveAlertChannel() {
  try {
    await channelFormRef.value?.validate();
  } catch {
    return;
  }
  channelSubmitting.value = true;
  try {
    const secret = channelForm.secret.trim();
    let error: unknown;
    if (editingChannelID.value) {
      const target = channelForm.target.trim();
      const patch: Api.Management.UpdateAlertChannelParams = {
        name: channelForm.name.trim(),
        enabled: channelForm.enabled
      };
      if (target !== channelFormInitialTarget.value) patch.target = target;
      if (supportsChannelSecret(channelForm.channel_type)) {
        if (clearChannelSecret.value) patch.secret = '';
        else if (secret) patch.secret = secret;
      }
      const result = await fetchUpdateAlertChannel(editingChannelID.value, patch);
      error = result.error;
      if (!error) message.success($t('business.alert-channel-updated'));
    } else {
      const payload: Api.Management.CreateAlertChannelParams = {
        name: channelForm.name.trim(),
        channel_type: channelForm.channel_type,
        enabled: channelForm.enabled,
        target: channelForm.target.trim()
      };
      if (supportsChannelSecret(channelForm.channel_type) && secret) payload.secret = secret;
      const result = await fetchCreateAlertChannel(payload);
      error = result.error;
      if (!error) message.success($t('business.alert-channel-created'));
    }
    if (!error) {
      channelModalVisible.value = false;
      await reloadAlertData();
    }
  } finally {
    channelSubmitting.value = false;
  }
}
function handleDeleteAlertChannel(row: Api.Management.AlertChannel) {
  window.$dialog?.warning({
    title: $t('business.delete'),
    content: $t('business.alert-channel-delete-confirm', { name: row.name }),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      const { error } = await fetchDeleteAlertChannel(row.id);
      if (!error) {
        message.success($t('business.alert-channel-deleted'));
        await reloadAlertData();
      }
    }
  });
}

async function handleTestAlertChannel(row: Api.Management.AlertChannel) {
  testingChannelID.value = row.id;
  try {
    const { error } = await fetchTestAlertChannel(row.id);
    if (!error) message.success($t('business.alert-channel-tested'));
  } finally {
    testingChannelID.value = null;
  }
}

function openEditFXRate(row: Api.Management.FXRateEntry) {
  fxEditingRate.currency = row.currency;
  fxEditingRate.rate_per_usd = Number(row.rate_per_usd);
  fxEditingRate.manual_override = row.manual_override;
  fxRateModalVisible.value = true;
}

async function handleSaveFXSettings() {
  fxSaving.value = true;
  try {
    const { data, error } = await fetchUpdateFXSettings({
      auto_sync_enabled: fxSettings.auto_sync_enabled,
      sync_interval_hours: fxSettings.sync_interval_hours
    });
    if (!error && data) {
      Object.assign(fxSettings, data);
      message.success($t('business.fx-settings-saved'));
    }
  } finally {
    fxSaving.value = false;
  }
}

async function handleSyncFXRates() {
  fxSyncing.value = true;
  try {
    const { data, error } = await fetchSyncFXRates();
    if (!error && data) {
      Object.assign(fxSettings, data.settings);
      fxRates.value = data.rates ?? [];
      message.success($t('business.fx-sync-completed'));
    }
  } finally {
    fxSyncing.value = false;
  }
}

async function handleSaveFXRate() {
  fxSavingRate.value = true;
  try {
    const { data, error } = await fetchUpdateFXRate(fxEditingRate.currency, {
      rate_per_usd: fxEditingRate.rate_per_usd,
      manual_override: fxEditingRate.manual_override
    });
    if (!error && data) {
      fxRateModalVisible.value = false;
      const idx = fxRates.value.findIndex(item => item.currency === data.currency);
      if (idx >= 0) fxRates.value[idx] = data;
      message.success($t('business.fx-rate-updated'));
    }
  } finally {
    fxSavingRate.value = false;
  }
}

async function handleSave() {
  if (!settingsLoaded.value) {
    message.error($t('business.settings-load-failed'));
    return;
  }
  await formRef.value?.validate();
  submitting.value = true;

  const { error, data } = await fetchUpdateSystemSettings({
    public_registration_enabled: settings.public_registration_enabled,
    registration_organization_id: settings.registration_organization_id,
    email_verification_required: settings.email_verification_required,
    registration_role: settings.registration_role,
    gateway_base_url: settings.gateway_base_url.trim(),
    expose_upstream_balance_to_clients: settings.expose_upstream_balance_to_clients
  });
  submitting.value = false;

  if (!error && data) {
    Object.assign(settings, data);
    message.success($t('business.system-settings-saved'));
  }
}

async function handleSaveEmailSettings() {
  if (!emailSettingsLoaded.value) {
    message.error($t('business.settings-load-failed'));
    return;
  }
  if (!emailSettings.enabled && settings.email_verification_required) {
    message.error($t('business.disable-email-verification-first'));
    return;
  }
  submitting.value = true;
  const { error, data } = await fetchUpdateEmailSettings({
    enabled: emailSettings.enabled,
    smtp_host: emailSettings.smtp_host,
    smtp_port: emailSettings.smtp_port,
    smtp_username: emailSettings.smtp_username,
    smtp_password: smtpPassword.value || undefined,
    from_address: emailSettings.from_address,
    from_name: emailSettings.from_name,
    encryption: emailSettings.encryption,
    public_base_url: emailSettings.public_base_url
  });
  submitting.value = false;
  if (!error && data) {
    Object.assign(emailSettings, data);
    smtpPassword.value = '';
    message.success($t('business.email-settings-saved'));
  }
}

async function handleTestEmail() {
  if (!emailSettingsLoaded.value || !emailSettings.enabled) {
    return;
  }
  testingEmail.value = true;
  const { error } = await fetchTestEmailSettings(testRecipient.value);
  testingEmail.value = false;
  if (!error) {
    message.success($t('business.test-email-sent'));
  }
}

onMounted(loadSettings);
</script>

<template>
  <div class="flex flex-col gap-16px">
    <NCard :title="$t('business.system-settings')" :bordered="false" class="card-wrapper">
    <template #header-extra>
      <NText depth="3">{{ $t('business.updated-at') }}: {{ formatTime(settings.updated_at) }}</NText>
    </template>
    <NSpin :show="loading">
      <NTabs v-model:value="activeTab" type="line" size="large" animated>
        <NTabPane name="general" :tab="$t('business.settings-tab-general')">
          <div class="max-w-860px">
            <div class="mb-16px">
              <div class="text-15px font-semibold">{{ $t('business.general-access-section') }}</div>
              <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.general-access-description') }}</div>
            </div>
            <NForm ref="formRef" :model="settings" :rules="rules" label-placement="left" label-width="180" label-align="left">
              <NFormItem :label="$t('business.enable-public-registration')" path="registration_organization_id">
                <div class="w-full">
                  <NSwitch v-model:value="settings.public_registration_enabled" />
                  <NSelect
                    v-model:value="settings.registration_organization_id"
                    :options="orgOptions"
                    :placeholder="$t('business.select-a-registration-organization')"
                    clearable
                    class="mt-8px"
                  />
                  <NText depth="3" class="mt-4px block text-12px">{{ $t('business.public-registration-description') }}</NText>
                </div>
              </NFormItem>
              <NFormItem :label="$t('business.default-registration-role')" path="registration_role">
                <NSelect v-model:value="settings.registration_role" :options="roleOptions" :placeholder="$t('business.select-a-default-registration-role')" />
              </NFormItem>
              <NFormItem :label="$t('business.require-email-verification')" path="email_verification_required">
                <div class="w-full">
                  <NSwitch v-model:value="settings.email_verification_required" :disabled="!emailSettings.enabled" />
                  <NText depth="3" class="mt-4px block text-12px">{{ $t('business.email-verification-hint') }}</NText>
                </div>
              </NFormItem>
              <NFormItem :label="$t('business.gateway-base-url')" path="gateway_base_url">
                <div class="w-full">
                  <NInput
                    v-model:value="settings.gateway_base_url"
                    clearable
                    :placeholder="$t('business.gateway-base-url-placeholder', { origin: autoGatewayOrigin })"
                  />
                  <NText depth="3" class="mt-4px block text-12px">{{ $t('business.gateway-base-url-hint') }}</NText>
                </div>
              </NFormItem>
              <NFormItem :label="$t('business.expose-upstream-balance-to-clients')" path="expose_upstream_balance_to_clients">
                <div class="w-full">
                  <NSwitch v-model:value="settings.expose_upstream_balance_to_clients" />
                  <NText depth="3" class="mt-4px block text-12px">{{ $t('business.expose-upstream-balance-to-clients-hint') }}</NText>
                </div>
              </NFormItem>
            </NForm>
            <div class="mt-16px flex items-center justify-end gap-12px">
              <NText depth="3" class="text-12px">{{ $t('business.updated-at') }}: {{ formatTime(settings.updated_at) }}</NText>
              <NButton type="primary" :loading="submitting" :disabled="!settingsLoaded" @click="handleSave">{{ $t('business.save') }}</NButton>
            </div>
          </div>
        </NTabPane>

        <NTabPane name="mail-fx" :tab="$t('business.settings-tab-mail-fx')">
          <div class="mb-16px flex items-center justify-between">
            <div>
              <div class="text-15px font-semibold">{{ $t('business.email-service') }}</div>
              <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.email-service-description') }}</div>
            </div>
            <NSwitch v-model:value="emailSettings.enabled" />
          </div>
          <NForm :model="emailSettings" label-placement="left" label-width="150" label-align="left" class="max-w-860px">
            <div class="grid grid-cols-1 gap-x-16px md:grid-cols-2">
              <NFormItem :label="$t('business.smtp-server')">
                <NInput v-model:value="emailSettings.smtp_host" placeholder="smtp.example.com" />
              </NFormItem>
              <NFormItem :label="$t('business.smtp-port')">
                <NInputNumber v-model:value="emailSettings.smtp_port" :min="1" :max="65535" class="w-full" />
              </NFormItem>
              <NFormItem :label="$t('business.smtp-encryption')">
                <NSelect v-model:value="emailSettings.encryption" :options="encryptionOptions" />
              </NFormItem>
              <NFormItem :label="$t('business.smtp-account')">
                <NInput v-model:value="emailSettings.smtp_username" :placeholder="$t('business.optional-username')" />
              </NFormItem>
              <NFormItem :label="$t('business.sender')">
                <NInput v-model:value="emailSettings.from_name" :placeholder="$t('business.sender-name')" />
              </NFormItem>
              <NFormItem :label="$t('business.sender-address')">
                <NInput v-model:value="emailSettings.from_address" placeholder="omniflux@example.com" />
              </NFormItem>
              <NFormItem :label="$t('business.smtp-password')">
                <NInput
                  v-model:value="smtpPassword"
                  type="password"
                  show-password-on="click"
                  :placeholder="emailSettings.has_password ? $t('business.password-saved-leave-blank') : $t('business.optional-password')"
                />
              </NFormItem>
              <NFormItem :label="$t('business.public-base-url')">
                <NInput v-model:value="emailSettings.public_base_url" placeholder="https://example.com" />
              </NFormItem>
            </div>
          </NForm>
          <div class="mb-20px flex flex-wrap items-center justify-end gap-8px rounded-8px border border-#e5e7eb bg-#f8fafc px-12px py-10px dark:border-#2d2d35 dark:bg-#18181c">
            <NInput v-model:value="testRecipient" :placeholder="$t('business.test-recipient')" class="min-w-220px w-240px" />
            <NButton :disabled="!emailSettingsLoaded || !emailSettings.enabled || !testRecipient" :loading="testingEmail" @click="handleTestEmail">
              {{ $t('business.send-test-email') }}
            </NButton>
            <NButton type="primary" :loading="submitting" :disabled="!emailSettingsLoaded || (!emailSettings.enabled && settings.email_verification_required)" @click="handleSaveEmailSettings">
              {{ $t('business.save') }}
            </NButton>
          </div>

          <NDivider />
          <div class="mb-12px flex flex-wrap items-center justify-between gap-12px">
            <div>
              <div class="text-15px font-semibold">{{ $t('business.fx-rates') }}</div>
              <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.fx-rates-description') }}</div>
            </div>
            <div class="flex flex-wrap items-center gap-8px">
              <NTag size="small" :type="fxSyncStatusTagType(fxSettings.last_sync_status)" round>{{ fxSyncStatusText(fxSettings.last_sync_status) }}</NTag>
              <NText depth="3" class="text-12px">{{ fxSettings.last_synced_at ? formatTime(fxSettings.last_synced_at) : '-' }}</NText>
              <NSpace align="center" :size="8"><NText>{{ $t('business.fx-auto-sync') }}</NText><NSwitch v-model:value="fxSettings.auto_sync_enabled" /></NSpace>
              <NInputNumber v-model:value="fxSettings.sync_interval_hours" :min="1" :max="168" size="small" class="w-100px" />
              <NButton size="small" :loading="fxSaving" :disabled="!fxLoaded" @click="handleSaveFXSettings">{{ $t('business.save') }}</NButton>
              <NButton size="small" type="primary" secondary :loading="fxSyncing" :disabled="!fxLoaded" @click="handleSyncFXRates">{{ $t('business.fx-sync-now') }}</NButton>
            </div>
          </div>
          <NAlert v-if="fxSettings.last_sync_error" type="warning" :bordered="false" class="mb-12px">{{ fxSettings.last_sync_error }}</NAlert>
          <NDataTable :columns="fxRateColumns" :data="fxRates" size="small" :bordered="false" :scroll-x="780" />
        </NTabPane>

        <NTabPane name="alerts" :tab="$t('business.settings-tab-alerts')">
          <div class="mb-12px flex flex-wrap items-center justify-between gap-12px">
            <div>
              <div class="text-15px font-semibold">{{ $t('business.alert-rules') }}</div>
              <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.alert-rules-description') }}</div>
            </div>
            <NButton size="small" type="primary" :loading="alertSaving" :disabled="!alertLoaded || !canManageAlerts" @click="handleSaveAlertRules">
              {{ $t('business.save-rules') }}
            </NButton>
          </div>
          <div class="grid grid-cols-1 gap-12px md:grid-cols-2">
            <div v-for="rule in alertRuleCards" :key="rule.key" class="rounded-8px border border-#e5e7eb bg-#fafbfc p-14px dark:border-#2d2d35 dark:bg-#18181c">
              <div class="flex items-start justify-between gap-12px">
                <div class="min-w-0">
                  <div class="text-14px font-medium">{{ rule.title }}</div>
                  <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ rule.description }}</div>
                </div>
                <NSwitch v-model:value="alertRules[rule.key]" :disabled="!canManageAlerts" />
              </div>
              <div
                v-if="rule.key === 'budget_forecast_enabled'"
                class="mt-10px flex items-center gap-8px text-13px"
                :class="alertRules.budget_forecast_enabled ? '' : 'opacity-50'"
              >
                <span class="whitespace-nowrap">{{ $t('business.costAlerts.forecastPercentLabel') }}</span>
                <NInputNumber
                  v-model:value="alertRules.budget_forecast_percent"
                  :min="50"
                  :max="200"
                  :step="1"
                  :precision="0"
                  size="small"
                  class="w-100px"
                  :disabled="!alertRules.budget_forecast_enabled || !canManageAlerts"
                />
                <span class="whitespace-nowrap">{{ $t('business.costAlerts.forecastPercentSuffix') }}</span>
              </div>
              <div
                v-if="rule.key === 'cost_anomaly_enabled'"
                class="mt-10px flex flex-wrap items-center gap-x-12px gap-y-8px text-13px"
                :class="alertRules.cost_anomaly_enabled ? '' : 'opacity-50'"
              >
                <span class="whitespace-nowrap">{{ $t('business.costAlerts.anomalyMultiplierLabel') }}</span>
                <NInputNumber
                  v-model:value="alertRules.cost_anomaly_multiplier"
                  :min="1.1"
                  :max="100"
                  :step="0.1"
                  :precision="2"
                  size="small"
                  class="w-100px"
                  :disabled="!alertRules.cost_anomaly_enabled || !canManageAlerts"
                />
                <span class="whitespace-nowrap">{{ $t('business.costAlerts.anomalyMinAmountLabel') }}</span>
                <NInputNumber
                  v-model:value="alertRules.cost_anomaly_min_amount"
                  :min="0"
                  size="small"
                  class="w-110px"
                  :disabled="!alertRules.cost_anomaly_enabled || !canManageAlerts"
                />
              </div>
              <div
                v-if="rule.key === 'provider_unhealthy_enabled'"
                class="mt-10px flex items-center gap-8px text-13px"
                :class="alertRules.provider_unhealthy_enabled ? '' : 'opacity-50'"
              >
                <span>{{ $t('business.alert-consecutive-label') }}</span>
                <NInputNumber v-model:value="alertRules.provider_unhealthy_consecutive" :min="1" size="small" class="w-96px" :disabled="!alertRules.provider_unhealthy_enabled || !canManageAlerts" />
                <span>{{ $t('business.alert-consecutive-suffix') }}</span>
              </div>
              <div
                v-if="rule.key === 'upstream_low_balance_enabled'"
                class="mt-10px flex items-center gap-8px text-13px"
                :class="alertRules.upstream_low_balance_enabled ? '' : 'opacity-50'"
              >
                <span>{{ $t('business.alert-low-balance-label') }}</span>
                <NInputNumber
                  :value="Number(alertRules.upstream_low_balance_threshold || 0)"
                  :min="0"
                  size="small"
                  class="w-130px"
                  :disabled="!alertRules.upstream_low_balance_enabled || !canManageAlerts"
                  @update:value="setAlertLowBalanceThreshold"
                />
                <span>{{ $t('business.alert-low-balance-suffix') }}</span>
              </div>
            </div>
          </div>

          <NDivider />
          <div class="mb-12px flex flex-wrap items-center justify-between gap-12px">
            <div class="flex items-center gap-8px">
              <span class="text-15px font-semibold">{{ $t('business.alert-channels') }}</span>
              <NTag size="small" round :bordered="false">{{ alertChannels.length }}</NTag>
            </div>
            <NSpace>
              <NButton size="small" :loading="alertRefreshing" @click="reloadAlertData">{{ $t('business.refresh') }}</NButton>
              <NButton v-if="canManageAlerts" size="small" type="primary" @click="openCreateAlertChannel">{{ $t('business.create-alert-channel') }}</NButton>
            </NSpace>
          </div>
          <NDataTable :columns="alertChannelColumns" :data="alertChannels" size="small" :bordered="false" :scroll-x="1020" />

          <NDivider />
          <div class="mb-12px flex items-center justify-between gap-12px">
            <span class="text-15px font-semibold">{{ $t('business.alert-deliveries') }}</span>
            <NButton size="small" :loading="alertRefreshing" @click="reloadAlertData">{{ $t('business.refresh') }}</NButton>
          </div>
          <NDataTable :columns="alertDeliveryColumns" :data="alertDeliveries" size="small" :bordered="false" :scroll-x="920" />
        </NTabPane>

        <NTabPane name="enterprise" :tab="$t('business.settings-tab-enterprise')">
          <NSpace vertical :size="16">
            <OIDCSettingsPanel />
            <SAMLSettingsPanel v-if="canManageEnterprise" />
            <SCIMSettingsPanel v-if="canManageEnterprise" />
            <ComplianceSettingsPanel />
          </NSpace>
        </NTabPane>

        <NTabPane name="guardrails" :tab="$t('business.settings-tab-guardrails')">
          <GuardrailSettingsPanel />
        </NTabPane>
      </NTabs>
    </NSpin>

    <NModal v-model:show="channelModalVisible" preset="card" :title="editingChannelID ? $t('business.edit-alert-channel') : $t('business.create-alert-channel')" class="w-560px">
      <NForm ref="channelFormRef" :model="channelForm" :rules="channelFormRules" label-placement="top">
        <NFormItem :label="$t('business.name')" path="name">
          <NInput v-model:value="channelForm.name" :placeholder="$t('business.alert-channel-name-placeholder')" />
        </NFormItem>
        <NFormItem :label="$t('business.type')">
          <NSelect
            v-model:value="channelForm.channel_type"
            :options="channelTypeOptions"
            :disabled="Boolean(editingChannelID)"
            @update:value="handleChannelTypeChange"
          />
        </NFormItem>
        <NFormItem :label="channelTargetLabel(channelForm.channel_type)" path="target">
          <NInput v-model:value="channelForm.target" :placeholder="channelTargetPlaceholder(channelForm.channel_type)" />
        </NFormItem>
        <NFormItem :label="$t('business.ui.enableThisAlertChannel')">
          <NSwitch
            v-model:value="channelForm.enabled"
            :aria-label="$t('business.ui.enableThisAlertChannel')"
          />
        </NFormItem>
        <NFormItem
          v-if="supportsChannelSecret(channelForm.channel_type)"
          :label="channelForm.channel_type === 'webhook' ? $t('business.alert-channel-secret') : $t('business.alertImChannels.signing-secret')"
          :feedback="channelForm.channel_type === 'dingtalk' || channelForm.channel_type === 'feishu' ? $t('business.alertImChannels.signing-secret-hint') : undefined"
        >
          <NInput
            v-model:value="channelForm.secret"
            type="password"
            show-password-on="click"
            :placeholder="editingChannelID && !clearChannelSecret ? (channelForm.channel_type === 'webhook' ? $t('business.alert-channel-secret-keep-placeholder') : $t('business.alertImChannels.secret-keep-placeholder')) : $t('business.optional-password')"
          />
        </NFormItem>
        <NFormItem v-if="supportsChannelSecret(channelForm.channel_type) && editingChannelID">
          <NCheckbox v-model:checked="clearChannelSecret" class="shrink-0 whitespace-nowrap">
            {{ $t('business.alert-channel-clear-secret') }}
          </NCheckbox>
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="channelModalVisible = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="channelSubmitting" :disabled="!channelForm.name || !channelForm.target" @click="handleSaveAlertChannel">
            {{ $t('business.save') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal v-model:show="fxRateModalVisible" preset="card" :title="$t('business.fx-edit-rate-title', { currency: fxEditingRate.currency })" class="max-w-440px">
      <NForm label-placement="top">
        <NFormItem :label="$t('business.fx-rate-per-usd')">
          <NInputNumber v-model:value="fxEditingRate.rate_per_usd" :min="0.0001" :precision="6" class="w-full" />
        </NFormItem>
        <NFormItem :label="$t('business.fx-manual-override')">
          <NSpace align="center" :size="8">
            <NSwitch v-model:value="fxEditingRate.manual_override" />
            <NText depth="3" class="text-12px">{{ $t('business.fx-manual-override-hint') }}</NText>
          </NSpace>
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="fxRateModalVisible = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="fxSavingRate" @click="handleSaveFXRate">{{ $t('common.confirm') }}</NButton>
        </NSpace>
      </template>
    </NModal>
    </NCard>
  </div>
</template>
<style scoped></style>
