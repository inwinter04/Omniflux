<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { useRoute } from 'vue-router';
import {
  NButton,
  NDatePicker,
  NDropdown,
  NInputNumber,
  NPopconfirm,
  NProgress,
  NSelect,
  NSpace,
  NTag,
  NTooltip
} from 'naive-ui';
import type { DataTableColumns, DropdownOption, FormInst, FormRules } from 'naive-ui';
import {
  fetchApiKeys,
  fetchApplications,
  fetchBudgets,
  fetchCreateBudget,
  fetchDeleteBudget,
  fetchProjects,
  fetchUpdateBudget
} from '@/service/api';
import { formatTime } from '@/utils/admin-status';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';

defineOptions({ name: 'ObservabilityBudgets' });
type BudgetFilter = 'all' | 'expiring' | 'nearLimit' | 'exceeded';

const { has } = usePermission();
const canManage = computed(() => has('budget:manage'));
const route = useRoute();
const loading = ref(true);
const list = ref<Api.Management.Budget[]>([]);
const budgetFilter = ref<BudgetFilter>('all');
const projects = ref<Api.Management.Project[]>([]);
const applications = ref<Api.Management.Application[]>([]);
const apiKeys = ref<Api.Management.ApiKey[]>([]);
const showCreate = ref(false);
const showEdit = ref(false);
const submitting = ref(false);
const renewingID = ref<string | null>(null);
const formRef = ref<FormInst | null>(null);
const editFormRef = ref<FormInst | null>(null);
const formModel = reactive({
  scope_type: 'organization',
  scope_id: null as string | null,
  window_range: null as [number, number] | null,
  limit_amount: null as number | null,
  currency: 'USD',
  soft_threshold_percent: null as number | null,
  soft_action: 'alert' as 'alert' | 'downgrade_cost'
});
const editModel = reactive({
  id: '',
  limit_amount: null as number | null,
  soft_threshold_percent: null as number | null,
  soft_action: 'alert' as 'alert' | 'downgrade_cost'
});
const editContext = reactive({
  scope_name: '',
  scope_type: 'organization',
  currency: 'USD',
  spent_amount: '0.00000000',
  reserved_amount: '0.00000000',
  limit_amount: '0.00000000'
});
const softActionOptions = computed(() => [
  { label: $t('business.soft-budget-action-alert'), value: 'alert' },
  { label: $t('business.soft-budget-action-downgrade'), value: 'downgrade_cost' }
]);

function softBudgetFields(threshold: number | null, action: 'alert' | 'downgrade_cost') {
  if (threshold == null) return { soft_threshold_percent: null as number | null };
  return { soft_threshold_percent: threshold, soft_action: action };
}

const formRules = computed<FormRules>(() => ({
  scope_id: { required: true, message: $t('business.select-a-budget-subject'), trigger: 'change' },
  window_range: { type: 'array', required: true, message: $t('business.select-a-time-window'), trigger: 'change' },
  limit_amount: { type: 'number', required: true, message: $t('business.enter-a-budget-limit'), trigger: 'blur' }
}));
const editRules = computed<FormRules>(() => ({
  limit_amount: { type: 'number', required: true, message: $t('business.enter-a-budget-limit'), trigger: 'blur' }
}));
const scopeTypeOptions = computed(() => [
  { label: $t('business.organization'), value: 'organization' },
  { label: $t('business.project'), value: 'project' },
  { label: $t('business.application'), value: 'application' },
  { label: 'API Key', value: 'api_key' }
]);
const scopeOptions = ref<{ label: string; value: string }[]>([]);
const currencyOptions = computed(() => [
  { label: $t('business.usd-us-dollar'), value: 'USD' },
  { label: $t('business.cny-chinese-yuan'), value: 'CNY' },
  { label: $t('business.eur-euro'), value: 'EUR' },
  { label: $t('business.gbp-british-pound'), value: 'GBP' },
  { label: $t('business.jpy-japanese-yen'), value: 'JPY' }
]);

function reloadScopeOptions() {
  switch (formModel.scope_type) {
    case 'organization':
      scopeOptions.value = [{ label: $t('business.current-organization'), value: 'organization' }];
      break;
    case 'project':
      scopeOptions.value = projects.value.map(item => ({ label: item.name, value: item.id }));
      break;
    case 'application':
      scopeOptions.value = applications.value.map(item => ({
        label: $t('business.budgetSubjectWithProject', {
          name: item.name,
          project: projects.value.find(p => p.id === item.project_id)?.name ?? '-'
        }),
        value: item.id
      }));
      break;
    case 'api_key':
      scopeOptions.value = apiKeys.value.map(item => ({ label: item.name, value: item.id }));
      break;
  }
}
function scopeTypeText(t: string) {
  return scopeTypeOptions.value.find(item => item.value === t)?.label ?? t;
}
function onScopeTypeChange(value: string) {
  formModel.scope_type = value as typeof formModel.scope_type;
  reloadScopeOptions();
  handleScopeTypeChange();
}
function isActiveWindow(row: Api.Management.Budget) {
  const now = Date.now();
  return now >= new Date(row.window_start).getTime() && now < new Date(row.window_end).getTime();
}
function remainingDays(row: Api.Management.Budget) {
  return Math.ceil((new Date(row.window_end).getTime() - Date.now()) / 86400000);
}
const expiringBudgets = computed(() =>
  list.value.filter(row => isActiveWindow(row) && remainingDays(row) >= 0 && remainingDays(row) <= 7)
);
const exceededBudgets = computed(() => list.value.filter(row => row.exceeded));
function usedWithReserved(row: Api.Management.Budget) {
  return Number(row.spent_amount) + Number(row.reserved_amount);
}
const nearLimitBudgets = computed(() =>
  list.value.filter(
    row => !row.exceeded && Number(row.limit_amount) > 0 && usedWithReserved(row) / Number(row.limit_amount) >= 0.8
  )
);
const filterCards = computed(() => [
  { key: 'all' as BudgetFilter, label: $t('business.budgetFilterAll'), count: list.value.length, emphasis: 'neutral' as 'neutral' | 'amber' | 'rose' },
  { key: 'expiring' as BudgetFilter, label: $t('business.budgetFilterExpiring'), count: expiringBudgets.value.length, emphasis: expiringBudgets.value.length > 0 ? ('amber' as const) : ('neutral' as const) },
  { key: 'nearLimit' as BudgetFilter, label: $t('business.budgetFilterNearLimit'), count: nearLimitBudgets.value.length, emphasis: nearLimitBudgets.value.length > 0 ? ('amber' as const) : ('neutral' as const) },
  { key: 'exceeded' as BudgetFilter, label: $t('business.budgetFilterExceeded'), count: exceededBudgets.value.length, emphasis: exceededBudgets.value.length > 0 ? ('rose' as const) : ('neutral' as const) }
]);
const filteredBudgets = computed(() => {
  switch (budgetFilter.value) {
    case 'expiring': return expiringBudgets.value;
    case 'nearLimit': return nearLimitBudgets.value;
    case 'exceeded': return exceededBudgets.value;
    default: return list.value;
  }
});
const activeFilterLabel = computed(() => filterCards.value.find(item => item.key === budgetFilter.value)?.label ?? $t('business.budgetFilterAll'));
function windowStateText(row: Api.Management.Budget) {
  const now = Date.now();
  if (now < new Date(row.window_start).getTime()) return $t('business.not-started');
  if (now >= new Date(row.window_end).getTime()) return $t('business.ended');
  return $t('business.active');
}
function windowDotClass(row: Api.Management.Budget) {
  const state = windowStateText(row);
  if (state === $t('business.active')) return 'bg-#16a34a';
  if (state === $t('business.not-started')) return 'bg-#64748b';
  return 'bg-#cbd5e1 dark:bg-#52525b';
}
const currencySymbols: Record<string, string> = { USD: '$', CNY: '¥', EUR: '€', GBP: '£', JPY: '¥' };
function currencySymbol(currency: string) { return currencySymbols[currency] ?? `${currency} `; }
function compactNumber(value: number, maximumFractionDigits: number) {
  return new Intl.NumberFormat('en-US', { minimumFractionDigits: 2, maximumFractionDigits }).format(value);
}
function formatSmartCurrency(raw: string | number, currency: string) {
  const value = Number(raw);
  if (!Number.isFinite(value)) return `${currency} ${raw}`;
  const symbol = currencySymbol(currency);
  if (value === 0) return `${symbol}0.00`;
  const abs = Math.abs(value);
  if (abs < 0.01) {
    const formatted = new Intl.NumberFormat('en-US', { minimumFractionDigits: 0, maximumFractionDigits: 8 }).format(value);
    return `${symbol}${formatted}`;
  }
  const fourth = Number(value.toFixed(4).split('.')[1] ?? '0');
  const maximumFractionDigits = fourth % 10 !== 0 || Math.floor(fourth / 10) % 10 !== 0 ? 4 : 2;
  return `${symbol}${compactNumber(value, maximumFractionDigits)}`;
}
function formatExactCurrency(raw: string, currency: string) { return `${currency} ${raw}`; }
function formatUsagePercent(row: Api.Management.Budget) {
  const limit = Number(row.limit_amount);
  return limit <= 0 ? 0 : Math.min(100, (usedWithReserved(row) / limit) * 100);
}
function usagePercentClass(row: Api.Management.Budget) {
  if (row.exceeded) return 'text-#dc2626 dark:text-#f87171';
  if (formatUsagePercent(row) >= 80) return 'text-#d97706 dark:text-#fbbf24';
  return 'text-#16a34a dark:text-#4ade80';
}
function formatCompactDate(input: string) {
  return new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(input));
}
function formatWindowRange(row: Api.Management.Budget) {
  const start = formatCompactDate(row.window_start);
  const end = formatCompactDate(row.window_end);
  if (start.slice(0, 4) === end.slice(0, 4)) {
    const endLabel = new Intl.DateTimeFormat('en-CA', { month: '2-digit', day: '2-digit' }).format(new Date(row.window_end));
    return `${start} — ${endLabel}`;
  }
  return `${start} — ${end}`;
}
function rowMoreOptions(): DropdownOption[] {
  return [
    { label: $t('business.copy'), key: 'copy' },
    { type: 'divider', key: 'divider-danger' },
    { label: $t('business.delete'), key: 'delete', props: { style: { color: '#d03050' } } }
  ];
}
function handleRowMoreAction(key: string | number, row: Api.Management.Budget) {
  if (key === 'copy') { openCopy(row); return; }
  if (key === 'delete') {
    window.$dialog?.warning({
      title: $t('business.delete'),
      content: $t('business.windows-with-settlement-records-cannot'),
      positiveText: $t('common.confirm'),
      negativeText: $t('common.cancel'),
      onPositiveClick: () => handleDelete(row.id)
    });
  }
}

function renderObjectCell(row: Api.Management.Budget) {
  const stateText = windowStateText(row);
  return h('div', { class: 'min-w-0' }, [
    h(NTooltip, null, {
      trigger: () => h('div', { class: 'truncate font-medium text-14px text-#1f2937 dark:text-#e5e7eb' }, row.scope_name || '-'),
      default: () => row.scope_name || '-'
    }),
    h('div', { class: 'mt-4px flex items-center gap-6px' }, [
      h(NTag, { size: 'small', bordered: false, class: 'whitespace-nowrap' }, { default: () => scopeTypeText(row.scope_type) }),
      h('span', { class: 'flex items-center gap-4px text-12px text-#64748b dark:text-#94a3b8' }, [
        h('span', { class: `h-6px w-6px rounded-full ${windowDotClass(row)}` }),
        stateText
      ])
    ])
  ]);
}
function renderConsumptionCell(row: Api.Management.Budget) {
  const percentage = formatUsagePercent(row);
  const reservedNumber = Number(row.reserved_amount);
  const reservedText = formatSmartCurrency(row.reserved_amount, row.currency);
  const remainingText = formatSmartCurrency(row.remaining_amount, row.currency);
  const reservedClass = reservedNumber > 0 ? 'text-#d97706 dark:text-#fbbf24' : 'text-#64748b dark:text-#94a3b8';
  const remainingClass = row.exceeded && reservedNumber === 0 ? 'text-#dc2626 dark:text-#f87171' : 'text-#64748b dark:text-#94a3b8';
  return h(NTooltip, null, {
    trigger: () => h('div', { class: 'min-w-0' }, [
      h('div', { class: 'mb-4px flex items-baseline justify-between gap-8px' }, [
        h('div', { class: 'flex items-baseline gap-4px tabular-nums' }, [
          h('span', { class: 'font-medium text-#1f2937 dark:text-#e5e7eb' }, formatSmartCurrency(row.spent_amount, row.currency)),
          h('span', { class: 'text-12px text-#94a3b8' }, `/ ${formatSmartCurrency(row.limit_amount, row.currency)}`)
        ]),
        h('span', { class: `text-13px font-semibold tabular-nums ${usagePercentClass(row)}` }, `${percentage.toFixed(1)}%`)
      ]),
      h(NProgress, {
        type: 'line', percentage, height: 6, borderRadius: 4, showIndicator: false,
        status: row.exceeded ? 'error' : percentage >= 80 ? 'warning' : 'success'
      }),
      h('div', { class: 'mt-4px flex items-center justify-between gap-8px text-12px tabular-nums text-#64748b dark:text-#94a3b8' }, [
        h('span', { class: reservedClass }, `${$t('business.reservedAmount')} ${reservedText}`),
        h('span', { class: remainingClass }, `${$t('business.remainingAmount')} ${remainingText}`)
      ])
    ]),
    default: () => [
      `${$t('business.used')}: ${formatExactCurrency(row.spent_amount, row.currency)}`,
      `${$t('business.reservedAmount')}: ${formatExactCurrency(row.reserved_amount, row.currency)}`,
      `${$t('business.remainingAmount')}: ${formatExactCurrency(row.remaining_amount, row.currency)}`,
      `${$t('business.limit')}: ${formatExactCurrency(row.limit_amount, row.currency)}`
    ].join('\n')
  });
}
function renderSoftPolicyCell(row: Api.Management.Budget) {
  if (row.soft_threshold_percent == null) {
    return h('span', { class: 'text-13px text-#94a3b8' }, $t('business.soft-budget-disabled'));
  }
  const action = row.soft_action === 'downgrade_cost' ? $t('business.soft-budget-action-downgrade') : $t('business.soft-budget-action-alert');
  return h('div', { class: 'flex flex-col items-start gap-4px' }, [
    h(NTag, {
      size: 'small', bordered: false, type: row.soft_action === 'downgrade_cost' ? 'info' : 'default', class: 'whitespace-nowrap'
    }, { default: () => `${row.soft_threshold_percent}% · ${action}` }),
    row.soft_threshold_reached && !row.exceeded
      ? h(NTag, { size: 'small', bordered: false, round: true, type: 'warning', class: 'whitespace-nowrap' }, { default: () => $t('business.soft-budget-reached') })
      : null
  ]);
}
function renderWindowCell(row: Api.Management.Budget) {
  const active = isActiveWindow(row);
  const days = remainingDays(row);
  const daysText = $t('business.remainingDaysValue', { days });
  const daysClass = days <= 3 ? 'text-#dc2626 dark:text-#f87171' : days <= 7 ? 'text-#d97706 dark:text-#fbbf24' : '';
  return h(NTooltip, null, {
    trigger: () => h('div', { class: 'min-w-0' }, [
      h('div', { class: 'whitespace-nowrap text-13px tabular-nums' }, formatWindowRange(row)),
      active
        ? h('div', { class: `mt-4px text-12px tabular-nums ${daysClass || 'text-#64748b dark:text-#94a3b8'}` }, daysText)
        : h('span', { class: 'text-12px text-#94a3b8' }, '-')
    ]),
    default: () => `${formatTime(row.window_start)} — ${formatTime(row.window_end)}`
  });
}
const columns = computed<DataTableColumns<Api.Management.Budget>>(() => [
  { title: $t('business.budget-object'), key: 'budget_object', minWidth: 190, render: renderObjectCell },
  { title: $t('business.budget-consumption'), key: 'budget_consumption', minWidth: 270, render: renderConsumptionCell },
  { title: $t('business.soft-budget-policy'), key: 'soft_budget_policy', width: 210, render: renderSoftPolicyCell },
  { title: $t('business.budget-period-window'), key: 'budget_period_window', width: 190, render: renderWindowCell },
  {
    title: $t('business.actions'), key: 'actions', width: 165, align: 'right', fixed: 'right',
    render(row) {
      if (!canManage.value) return '';
      return h(NSpace, { size: 2, wrap: false, justify: 'end' }, {
        default: () => [
          h(NButton, { size: 'small', quaternary: true, type: 'primary', onClick: () => openEdit(row) }, { default: () => $t('business.budget-adjust') }),
          h(NPopconfirm, { onPositiveClick: () => renewBudget(row) }, {
            trigger: () => h(NButton, { size: 'small', quaternary: true, loading: renewingID.value === row.id }, { default: () => $t('business.renew') }),
            default: () => $t('business.renewBudgetConfirm')
          }),
          h(NDropdown, { trigger: 'click', options: rowMoreOptions(), onSelect: key => handleRowMoreAction(key, row) }, {
            default: () => h(NButton, { size: 'small', quaternary: true }, { default: () => $t('business.budget-more') })
          })
        ]
      });
    }
  }
]);

async function loadData() {
  loading.value = true;
  try {
    const [budgetsRes, projectsRes, applicationsRes, keysRes] = await Promise.all([
      fetchBudgets(),
      has('org:read') ? fetchProjects() : Promise.resolve({ data: null, error: null }),
      has('org:read') ? fetchApplications() : Promise.resolve({ data: null, error: null }),
      has('api_key:read') ? fetchApiKeys() : Promise.resolve({ data: null, error: null })
    ]);
    if (!budgetsRes.error && budgetsRes.data) list.value = budgetsRes.data;
    if (!projectsRes.error && projectsRes.data) projects.value = projectsRes.data;
    if (!applicationsRes.error && applicationsRes.data) applications.value = applicationsRes.data;
    if (!keysRes.error && keysRes.data) apiKeys.value = keysRes.data;
  } finally { loading.value = false; }
}
function openCreate() {
  formModel.scope_type = 'organization';
  formModel.scope_id = 'organization';
  formModel.window_range = null;
  formModel.limit_amount = null;
  formModel.currency = 'USD';
  formModel.soft_threshold_percent = null;
  formModel.soft_action = 'alert';
  reloadScopeOptions();
  showCreate.value = true;
}
function handleScopeTypeChange() { formModel.scope_id = scopeOptions.value[0]?.value ?? null; }
function applyWindowPreset(preset: 'month' | 'next30' | 'quarter') {
  const now = new Date();
  if (preset === 'next30') {
    formModel.window_range = [now.getTime(), now.getTime() + 30 * 86400000];
    return;
  }
  const start = new Date(now.getFullYear(), now.getMonth(), 1);
  let end: Date;
  if (preset === 'month') end = new Date(now.getFullYear(), now.getMonth() + 1, 1);
  else {
    const quarterStartMonth = Math.floor(now.getMonth() / 3) * 3;
    start.setMonth(quarterStartMonth, 1);
    end = new Date(now.getFullYear(), quarterStartMonth + 3, 1);
  }
  formModel.window_range = [start.getTime(), end.getTime()];
}
function openEdit(row: Api.Management.Budget) {
  editModel.id = row.id;
  editModel.limit_amount = Number(row.limit_amount);
  editModel.soft_threshold_percent = row.soft_threshold_percent ?? null;
  editModel.soft_action = row.soft_action;
  editContext.scope_name = row.scope_name;
  editContext.scope_type = row.scope_type;
  editContext.currency = row.currency;
  editContext.spent_amount = row.spent_amount;
  editContext.reserved_amount = row.reserved_amount;
  editContext.limit_amount = row.limit_amount;
  showEdit.value = true;
}
async function handleCreate() {
  await formRef.value?.validate();
  submitting.value = true;
  try {
    const { error } = await fetchCreateBudget({
      scope_type: formModel.scope_type, scope_id: formModel.scope_id!,
      window_start: new Date(formModel.window_range![0]).toISOString(),
      window_end: new Date(formModel.window_range![1]).toISOString(),
      limit_amount: String(formModel.limit_amount), currency: formModel.currency,
      ...softBudgetFields(formModel.soft_threshold_percent, formModel.soft_action)
    });
    if (!error) {
      window.$message?.success($t('business.budget-created'));
      showCreate.value = false;
      await loadData();
    }
  } finally { submitting.value = false; }
}
function openCopy(row: Api.Management.Budget) {
  formModel.scope_type = row.scope_type;
  formModel.scope_id = row.scope_id;
  formModel.currency = row.currency;
  formModel.limit_amount = Number(row.limit_amount);
  formModel.soft_threshold_percent = row.soft_threshold_percent ?? null;
  formModel.soft_action = row.soft_action;
  const start = new Date(row.window_end).getTime();
  const duration = new Date(row.window_end).getTime() - new Date(row.window_start).getTime();
  formModel.window_range = [start, start + duration];
  reloadScopeOptions();
  showCreate.value = true;
}
async function handleUpdate() {
  await editFormRef.value?.validate();
  submitting.value = true;
  try {
    const { error } = await fetchUpdateBudget(editModel.id, {
      limit_amount: String(editModel.limit_amount),
      ...softBudgetFields(editModel.soft_threshold_percent, editModel.soft_action)
    });
    if (!error) {
      window.$message?.success($t('business.budget-limit-adjusted'));
      showEdit.value = false;
      await loadData();
    }
  } finally { submitting.value = false; }
}
async function renewBudget(row: Api.Management.Budget) {
  const start = new Date(row.window_end).getTime();
  const duration = new Date(row.window_end).getTime() - new Date(row.window_start).getTime();
  renewingID.value = row.id;
  try {
    const { error } = await fetchCreateBudget({
      scope_type: row.scope_type, scope_id: row.scope_id,
      window_start: new Date(start).toISOString(),
      window_end: new Date(start + duration).toISOString(),
      limit_amount: row.limit_amount, currency: row.currency,
      ...softBudgetFields(row.soft_threshold_percent ?? null, row.soft_action)
    });
    if (!error) {
      window.$message?.success($t('business.budgetRenewed'));
      await loadData();
    }
  } finally { renewingID.value = null; }
}
async function handleDelete(id: string) {
  const { error } = await fetchDeleteBudget(id);
  if (!error) {
    window.$message?.success($t('business.budget-deleted'));
    await loadData();
  }
}
onMounted(async () => {
  await loadData();
  const budgetID = typeof route.query.budget === 'string' ? route.query.budget : '';
  if (budgetID) {
    const budget = list.value.find(item => item.id === budgetID);
    if (budget) openEdit(budget);
  }
});
</script>

<template>
  <div class="min-h-full bg-#f6f7f9 p-4px dark:bg-#101014">
    <NCard :bordered="false" class="card-wrapper">
      <template #header>
        <div class="flex items-center gap-8px">
          <span class="text-18px font-semibold">{{ $t('business.budget') }}</span>
          <NTooltip>
            <template #trigger>
              <NButton size="tiny" quaternary circle class="text-#64748b">{{ $t('business.budget-info-symbol') }}</NButton>
            </template>
            {{ $t('business.budget-mechanism-info') }}
          </NTooltip>
        </div>
      </template>
      <template #header-extra>
        <NSpace>
          <NButton quaternary type="primary" :loading="loading" @click="loadData">{{ $t('business.refresh') }}</NButton>
          <NButton v-if="canManage" type="primary" @click="openCreate">{{ $t('business.create-budget') }}</NButton>
        </NSpace>
      </template>
      <div class="mb-16px grid grid-cols-2 gap-12px lg:grid-cols-4">
        <button
          v-for="card in filterCards"
          :key="card.key"
          type="button"
          class="cursor-pointer rounded-8px border px-16px py-12px text-left transition-all"
          :class="[
            budgetFilter === card.key ? 'border-primary bg-primary/5' : 'border-#e5e7eb bg-white hover:border-#94a3b8 dark:border-#2d2d35 dark:bg-#16161a dark:hover:border-#52525b',
            card.emphasis === 'amber' && card.count > 0 ? 'text-#d97706 dark:text-#fbbf24' : '',
            card.emphasis === 'rose' && card.count > 0 ? 'text-#e11d48 dark:text-#fb7185' : ''
          ]"
          @click="budgetFilter = card.key"
        >
          <div class="text-12px text-#64748b dark:text-#94a3b8">{{ card.label }}</div>
          <div class="mt-6px text-22px font-semibold tabular-nums">{{ card.count }}</div>
        </button>
      </div>
      <div
        v-if="budgetFilter !== 'all'"
        class="mb-12px flex items-center justify-between gap-12px rounded-8px border border-#e5e7eb px-12px py-8px text-13px dark:border-#2d2d35"
      >
        <span class="text-#64748b dark:text-#94a3b8">
          {{ $t('business.budget-filter-active', { name: activeFilterLabel, count: filteredBudgets.length, total: list.length }) }}
        </span>
        <NButton size="tiny" quaternary type="primary" @click="budgetFilter = 'all'">{{ $t('business.budget-view-all') }}</NButton>
      </div>
      <NDataTable
        :columns="columns"
        :data="filteredBudgets"
        :loading="loading"
        :bordered="false"
        :scroll-x="960"
        :row-key="(row: Api.Management.Budget) => row.id"
      />
    </NCard>

    <NModal v-model:show="showCreate" preset="card" :title="$t('business.create-budget')" class="w-600px max-w-[92vw]">
      <NForm ref="formRef" :model="formModel" :rules="formRules" label-placement="top">
        <div class="grid grid-cols-1 gap-x-16px sm:grid-cols-2">
          <NFormItem :label="$t('business.scope-type')" path="scope_type">
            <NSelect v-model:value="formModel.scope_type" :options="scopeTypeOptions" @update:value="onScopeTypeChange" />
          </NFormItem>
          <NFormItem :label="$t('business.budget-subject')" path="scope_id">
            <NSelect v-model:value="formModel.scope_id" :options="scopeOptions" :placeholder="$t('business.select-subject')" />
          </NFormItem>
        </div>
        <NFormItem :label="$t('business.time-window')" path="window_range">
          <div class="w-full">
            <NDatePicker v-model:value="formModel.window_range" type="datetimerange" clearable class="w-full" />
            <div class="mt-6px flex gap-6px">
              <NButton size="tiny" secondary class="flex-1 whitespace-nowrap" @click="applyWindowPreset('month')">{{ $t('business.budget-preset-month') }}</NButton>
              <NButton size="tiny" secondary class="flex-1 whitespace-nowrap" @click="applyWindowPreset('next30')">{{ $t('business.budget-preset-30-days') }}</NButton>
              <NButton size="tiny" secondary class="flex-1 whitespace-nowrap" @click="applyWindowPreset('quarter')">{{ $t('business.budget-preset-quarter') }}</NButton>
            </div>
          </div>
        </NFormItem>
        <div class="grid grid-cols-1 gap-x-16px sm:grid-cols-2">
          <NFormItem :label="$t('business.currency')" path="currency">
            <NSelect v-model:value="formModel.currency" :options="currencyOptions" />
          </NFormItem>
          <NFormItem :label="$t('business.limit')" path="limit_amount">
            <NInputNumber v-model:value="formModel.limit_amount" :min="0" class="w-full" :placeholder="$t('business.budget-limit-placeholder')">
              <template #prefix>{{ currencySymbol(formModel.currency) }}</template>
            </NInputNumber>
          </NFormItem>
        </div>
        <div class="rounded-8px border border-#e5e7eb bg-#f8fafc p-14px dark:border-#2d2d35 dark:bg-#18181c">
          <div class="mb-12px text-14px font-medium">{{ $t('business.soft-budget-optional') }}</div>
          <div class="grid grid-cols-1 gap-x-16px sm:grid-cols-2">
            <NFormItem :label="$t('business.soft-budget-threshold')" path="soft_threshold_percent">
              <NInputNumber
                v-model:value="formModel.soft_threshold_percent"
                :min="1"
                :max="99"
                clearable
                class="w-full"
                :placeholder="$t('business.soft-budget-threshold-short-placeholder')"
              >
                <template #suffix>%</template>
              </NInputNumber>
            </NFormItem>
            <NFormItem :label="$t('business.soft-budget-action')">
              <NSelect v-model:value="formModel.soft_action" :options="softActionOptions" :disabled="formModel.soft_threshold_percent == null" />
            </NFormItem>
          </div>
          <div class="text-12px text-#64748b dark:text-#94a3b8">
            <template v-if="formModel.soft_threshold_percent == null">{{ $t('business.soft-budget-hint-empty') }}</template>
            <template v-else-if="formModel.soft_action === 'downgrade_cost'">{{ $t('business.soft-budget-hint-downgrade') }}</template>
            <template v-else>{{ $t('business.soft-budget-hint-alert') }}</template>
          </div>
        </div>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showCreate = false">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="submitting" @click="handleCreate">{{ $t('business.create') }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal v-model:show="showEdit" preset="card" :title="$t('business.adjust-limit')" class="w-520px max-w-[92vw]">
      <div class="mb-16px rounded-8px border border-#e5e7eb bg-#f8fafc px-14px py-10px text-13px dark:border-#2d2d35 dark:bg-#18181c">
        {{ $t('business.budget-edit-context', {
          subject: editContext.scope_name,
          spent: formatSmartCurrency(editContext.spent_amount, editContext.currency),
          reserved: formatSmartCurrency(editContext.reserved_amount, editContext.currency),
          limit: formatSmartCurrency(editContext.limit_amount, editContext.currency)
        }) }}
      </div>
      <NForm ref="editFormRef" :model="editModel" :rules="editRules" label-placement="top">
        <NFormItem :label="$t('business.new-limit')" path="limit_amount">
          <NInputNumber v-model:value="editModel.limit_amount" :min="0" class="w-full">
            <template #prefix>{{ currencySymbol(editContext.currency) }}</template>
          </NInputNumber>
        </NFormItem>
        <div class="rounded-8px border border-#e5e7eb bg-#f8fafc p-14px dark:border-#2d2d35 dark:bg-#18181c">
          <div class="mb-12px text-14px font-medium">{{ $t('business.soft-budget-optional') }}</div>
          <div class="grid grid-cols-1 gap-x-16px sm:grid-cols-2">
            <NFormItem :label="$t('business.soft-budget-threshold')" path="soft_threshold_percent">
              <NInputNumber
                v-model:value="editModel.soft_threshold_percent"
                :min="1"
                :max="99"
                clearable
                class="w-full"
                :placeholder="$t('business.soft-budget-threshold-short-placeholder')"
              >
                <template #suffix>%</template>
              </NInputNumber>
            </NFormItem>
            <NFormItem :label="$t('business.soft-budget-action')">
              <NSelect v-model:value="editModel.soft_action" :options="softActionOptions" :disabled="editModel.soft_threshold_percent == null" />
            </NFormItem>
          </div>
          <div class="text-12px text-#64748b dark:text-#94a3b8">
            <template v-if="editModel.soft_threshold_percent == null">{{ $t('business.soft-budget-hint-empty') }}</template>
            <template v-else-if="editModel.soft_action === 'downgrade_cost'">{{ $t('business.soft-budget-hint-downgrade') }}</template>
            <template v-else>{{ $t('business.soft-budget-hint-alert') }}</template>
          </div>
        </div>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showEdit = false">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="submitting" @click="handleUpdate">{{ $t('business.save') }}</NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>
<style scoped></style>
