<script setup lang="ts">
import { h, onMounted, reactive, ref, computed } from 'vue';
import { useRoute } from 'vue-router';
import { NButton, NDatePicker, NDropdown, NPopconfirm, NProgress, NSpace, NTag } from 'naive-ui';
import type { DataTableColumns, DropdownOption, FormInst, FormRules } from 'naive-ui';
import { formatTime } from '@/utils/admin-status';
import {
  fetchApiKeys,
  fetchApplications,
  fetchBudgets,
  fetchCreateBudget,
  fetchDeleteBudget,
  fetchProjects,
  fetchUpdateBudget
} from '@/service/api';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';

defineOptions({
  name: 'ObservabilityBudgets'
});

const { has } = usePermission();
const canManage = computed(() => has('budget:manage'));
const route = useRoute();

const loading = ref(true);
const list = ref<Api.Management.Budget[]>([]);
const budgetFilter = ref<'all' | 'expiring' | 'nearLimit' | 'exceeded'>('all');
const budgetFilterOptions = computed(() => [
  { label: $t('business.budgetFilterAll'), value: 'all' },
  { label: $t('business.budgetFilterExpiring'), value: 'expiring' },
  { label: $t('business.budgetFilterNearLimit'), value: 'nearLimit' },
  { label: $t('business.budgetFilterExceeded'), value: 'exceeded' }
]);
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
  currency: 'USD'
});
const editModel = reactive({
  id: '',
  limit_amount: null as number | null
});

const formRules = computed<FormRules>(() => ({
  scope_id: {
    required: true,
    message: $t('business.select-a-budget-subject'),
    trigger: 'change'
  },
  window_range: {
    type: 'array',
    required: true,
    message: $t('business.select-a-time-window'),
    trigger: 'change'
  },
  limit_amount: {
    type: 'number',
    required: true,
    message: $t('business.enter-a-budget-limit'),
    trigger: 'blur'
  }
}));
const editRules = computed<FormRules>(() => ({
  limit_amount: {
    type: 'number',
    required: true,
    message: $t('business.enter-a-budget-limit'),
    trigger: 'blur'
  }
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
      scopeOptions.value = projects.value.map(item => ({
        label: item.name,
        value: item.id
      }));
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
      scopeOptions.value = apiKeys.value.map(item => ({
        label: item.name,
        value: item.id
      }));
      break;
  }
}

function scopeTypeText(t: string) {
  return scopeTypeOptions.value.find(item => item.value === t)?.label ?? t;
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

// 预算硬上限按已结算金额 + 在途预占计算;近上限统计与进度条使用同一口径。
function usedWithReserved(row: Api.Management.Budget) {
  return Number(row.spent_amount) + Number(row.reserved_amount);
}

const nearLimitBudgets = computed(() =>
  list.value.filter(
    row => !row.exceeded && Number(row.limit_amount) > 0 && usedWithReserved(row) / Number(row.limit_amount) >= 0.8
  )
);

const filteredBudgets = computed(() => {
  switch (budgetFilter.value) {
    case 'expiring':
      return expiringBudgets.value;
    case 'nearLimit':
      return nearLimitBudgets.value;
    case 'exceeded':
      return list.value.filter(row => row.exceeded);
    default:
      return list.value;
  }
});

function windowState(row: Api.Management.Budget) {
  const now = Date.now();
  const start = new Date(row.window_start).getTime();
  const end = new Date(row.window_end).getTime();
  if (now < start) return $t('business.not-started');
  if (now >= end) return $t('business.ended');
  return $t('business.active');
}

function formatAmount(value: string) {
  return value;
}

function rowMoreOptions(): DropdownOption[] {
  return [
    { label: $t('business.copy'), key: 'copy' },
    { type: 'divider', key: 'divider-danger' },
    {
      label: $t('business.delete'),
      key: 'delete',
      props: { style: { color: '#d03050' } }
    }
  ];
}

function handleRowMoreAction(key: string | number, row: Api.Management.Budget) {
  if (key === 'copy') {
    openCopy(row);
    return;
  }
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

// 列顺序把状态、健康等关键信息排在前面:列多于一屏宽度时,这些列在常见窗口下仍然可见,其余列横向滚动查看。
const columns = computed<DataTableColumns<Api.Management.Budget>>(() => [
  {
    title: $t('business.scope'),
    key: 'scope_type',
    width: 105,
    render: row => scopeTypeText(row.scope_type)
  },
  { title: $t('business.subject'), key: 'scope_name', ellipsis: { tooltip: true }, width: 140 },
  {
    title: $t('business.window-status'),
    key: 'window_state',
    width: 110,
    render: row => windowState(row)
  },
  {
    title: $t('business.remainingDays'),
    key: 'remaining_days',
    width: 120,
    render(row) {
      if (!isActiveWindow(row)) return '-';
      const days = remainingDays(row);
      return h(
        NTag,
        { type: days <= 3 ? 'error' : days <= 7 ? 'warning' : 'default', size: 'small', round: true },
        { default: () => $t('business.remainingDaysValue', { days }) }
      );
    }
  },
  {
    title: $t('business.limit'),
    key: 'limit_amount',
    width: 120,
    render: row => `${row.currency} ${formatAmount(row.limit_amount)}`
  },
  {
    title: $t('business.usageProgress'),
    key: 'progress',
    width: 150,
    render(row) {
      const limit = Number(row.limit_amount);
      const used = usedWithReserved(row);
      const percentage = limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0;
      return h('div', { class: 'w-140px' }, [
        h(NProgress, {
          type: 'line',
          percentage,
          showIndicator: false,
          status: row.exceeded ? 'error' : percentage >= 80 ? 'warning' : 'success'
        }),
        h('span', { class: 'text-12px text-#6b7280' }, `${percentage}%`)
      ]);
    }
  },
  {
    title: $t('business.used'),
    key: 'spent_amount',
    width: 120,
    render(row) {
      const type = row.exceeded ? 'error' : 'default';
      return h(
        NTag,
        { type, size: 'small', round: true },
        { default: () => `${row.currency} ${formatAmount(row.spent_amount)}` }
      );
    }
  },
  {
    title: $t('business.reservedAmount'),
    key: 'reserved_amount',
    width: 130,
    render: row => `${row.currency} ${formatAmount(row.reserved_amount)}`
  },
  {
    title: $t('business.remainingAmount'),
    key: 'remaining_amount',
    width: 130,
    render(row) {
      const type = row.exceeded ? 'error' : 'default';
      return h(
        NTag,
        { type, size: 'small', round: true },
        { default: () => `${row.currency} ${formatAmount(row.remaining_amount)}` }
      );
    }
  },
  {
    title: $t('business.start-time'),
    key: 'window_start',
    width: 170,
    render: row => formatTime(row.window_start)
  },
  {
    title: $t('business.end-time'),
    key: 'window_end',
    width: 170,
    render: row => formatTime(row.window_end)
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 230,
    // 操作列固定在右侧:列多于一屏宽度时,行内操作不用横向滚动也能点到。
    fixed: 'right',
    render(row) {
      if (!canManage.value) return '';
      return h(
        NSpace,
        { size: 4 },
        {
          default: () => [
            h(
              NButton,
              {
                size: 'small',
                quaternary: true,
                type: 'primary',
                onClick: () => openEdit(row)
              },
              { default: () => $t('business.adjust-limit') }
            ),
            h(
              NPopconfirm,
              { onPositiveClick: () => renewBudget(row) },
              {
                trigger: () =>
                  h(
                    NButton,
                    {
                      size: 'small',
                      quaternary: true,
                      type: 'primary',
                      loading: renewingID.value === row.id
                    },
                    { default: () => $t('business.renew') }
                  ),
                default: () => $t('business.renewBudgetConfirm')
              }
            ),
            h(
              NDropdown,
              {
                trigger: 'click',
                options: rowMoreOptions(),
                onSelect: key => handleRowMoreAction(key, row)
              },
              {
                default: () => h(NButton, { size: 'small', quaternary: true }, { default: () => $t('business.more') })
              }
            )
          ]
        }
      );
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
    if (!budgetsRes.error && budgetsRes.data) {
      list.value = budgetsRes.data;
    }
    if (!projectsRes.error && projectsRes.data) {
      projects.value = projectsRes.data;
    }
    if (!applicationsRes.error && applicationsRes.data) {
      applications.value = applicationsRes.data;
    }
    if (!keysRes.error && keysRes.data) {
      apiKeys.value = keysRes.data;
    }
  } finally {
    loading.value = false;
  }
}

function openCreate() {
  formModel.scope_type = 'organization';
  formModel.scope_id = 'organization';
  formModel.window_range = null;
  formModel.limit_amount = null;
  formModel.currency = 'USD';
  reloadScopeOptions();
  showCreate.value = true;
}

function handleScopeTypeChange() {
  formModel.scope_id = scopeOptions.value[0]?.value ?? null;
}

function openEdit(row: Api.Management.Budget) {
  editModel.id = row.id;
  editModel.limit_amount = Number(row.limit_amount);
  showEdit.value = true;
}

async function handleCreate() {
  await formRef.value?.validate();
  submitting.value = true;
  try {
    const { error } = await fetchCreateBudget({
      scope_type: formModel.scope_type,
      scope_id: formModel.scope_id!,
      window_start: new Date(formModel.window_range![0]).toISOString(),
      window_end: new Date(formModel.window_range![1]).toISOString(),
      limit_amount: String(formModel.limit_amount),
      currency: formModel.currency
    });
    if (!error) {
      window.$message?.success($t('business.budget-created'));
      showCreate.value = false;
      await loadData();
    }
  } finally {
    submitting.value = false;
  }
}

function openCopy(row: Api.Management.Budget) {
  formModel.scope_type = row.scope_type;
  formModel.scope_id = row.scope_id;
  formModel.currency = row.currency;
  formModel.limit_amount = Number(row.limit_amount);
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
    const { error } = await fetchUpdateBudget(editModel.id, String(editModel.limit_amount));
    if (!error) {
      window.$message?.success($t('business.budget-limit-adjusted'));
      showEdit.value = false;
      await loadData();
    }
  } finally {
    submitting.value = false;
  }
}

async function renewBudget(row: Api.Management.Budget) {
  const start = new Date(row.window_end).getTime();
  const duration = new Date(row.window_end).getTime() - new Date(row.window_start).getTime();
  renewingID.value = row.id;
  try {
    const { error } = await fetchCreateBudget({
      scope_type: row.scope_type,
      scope_id: row.scope_id,
      window_start: new Date(start).toISOString(),
      window_end: new Date(start + duration).toISOString(),
      limit_amount: row.limit_amount,
      currency: row.currency
    });
    if (!error) {
      window.$message?.success($t('business.budgetRenewed'));
      await loadData();
    }
  } finally {
    renewingID.value = null;
  }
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
    <NCard :title="$t('business.budget')" :bordered="false" class="card-wrapper">
      <template #header-extra>
        <NSpace>
          <NButton quaternary type="primary" :loading="loading" @click="loadData">{{ $t('business.refresh') }}</NButton>
          <NButton v-if="canManage" type="primary" @click="openCreate">{{ $t('business.create-budget') }}</NButton>
        </NSpace>
      </template>
      <NAlert type="info" :bordered="false" class="mb-12px">
        {{ $t('business.budgets-set-window-limits-by') }}
      </NAlert>
      <NAlert v-if="expiringBudgets.length" type="warning" :bordered="false" class="mb-12px">
        {{ $t('business.budgetExpiringSoon', { count: expiringBudgets.length }) }}
      </NAlert>
      <NAlert v-if="nearLimitBudgets.length" type="warning" :bordered="false" class="mb-12px">
        {{ $t('business.budgetNearLimitSoon', { count: nearLimitBudgets.length }) }}
      </NAlert>
      <NSpace wrap align="center" class="mb-12px">
        <NSelect v-model:value="budgetFilter" :options="budgetFilterOptions" class="min-w-200px w-220px" />
        <NText depth="3">
          {{ $t('business.budgetFilterCount', { count: filteredBudgets.length, total: list.length }) }}
        </NText>
      </NSpace>
      <NDataTable :columns="columns" :data="filteredBudgets" :loading="loading" :bordered="false" :scroll-x="1350" />
    </NCard>

    <NModal v-model:show="showCreate" preset="card" :title="$t('business.create-budget')" class="w-560px">
      <NForm ref="formRef" :model="formModel" :rules="formRules" label-placement="top">
        <NFormItem :label="$t('business.scope-type')" path="scope_type">
          <NSelect
            v-model:value="formModel.scope_type"
            :options="scopeTypeOptions"
            @update:value="reloadScopeOptions"
          />
        </NFormItem>
        <NFormItem :label="$t('business.budget-subject')" path="scope_id">
          <NSelect
            v-model:value="formModel.scope_id"
            :options="scopeOptions"
            :placeholder="$t('business.select-subject')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.time-window')" path="window_range">
          <NDatePicker v-model:value="formModel.window_range" type="datetimerange" clearable class="w-full" />
        </NFormItem>
        <NFormItem :label="$t('business.currency')" path="currency">
          <NSelect v-model:value="formModel.currency" :options="currencyOptions" />
        </NFormItem>
        <NFormItem :label="$t('business.limit')" path="limit_amount">
          <NInputNumber
            v-model:value="formModel.limit_amount"
            :min="0"
            class="w-full"
            :placeholder="$t('business.maximum-spend-allowed-in-the')"
          >
            <template #prefix>{{ formModel.currency }}</template>
          </NInputNumber>
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showCreate = false">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="submitting" @click="handleCreate">{{ $t('business.create') }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal v-model:show="showEdit" preset="card" :title="$t('business.adjust-budget-limit')" class="w-480px">
      <NForm ref="editFormRef" :model="editModel" :rules="editRules" label-placement="top">
        <NFormItem :label="$t('business.new-limit')" path="limit_amount">
          <NInputNumber v-model:value="editModel.limit_amount" :min="0" class="w-full" />
        </NFormItem>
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
