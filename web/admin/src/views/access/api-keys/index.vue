<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { useRoute } from 'vue-router';
import { NButton, NDropdown, NSpace, NTag, NTooltip } from 'naive-ui';
import type { DataTableColumns, DropdownOption, FormInst, FormRules } from 'naive-ui';
import { formatTime, statusTagType, statusText } from '@/utils/admin-status';
import {
  fetchApiKeys,
  fetchApplications,
  fetchCreateApiKey,
  fetchDeleteApiKey,
  fetchProjects,
  fetchUpdateApiKey
} from '@/service/api';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import ClientSetupModal from './modules/client-setup-modal.vue';

defineOptions({
  name: 'AccessApiKeys'
});

const { has } = usePermission();
const canManage = computed(() => has('api_key:manage'));
const route = useRoute();

const loading = ref(true);
const list = ref<Api.Management.ApiKey[]>([]);
const projects = ref<Api.Management.Project[]>([]);
const applications = ref<Api.Management.Application[]>([]);

const showCreate = ref(false);
const creating = ref(false);
const formRef = ref<FormInst | null>(null);
const formModel = reactive({
  name: '',
  project_id: null as string | null,
  application_id: null as string | null,
  expires_at: null as number | null,
  rate_limit_per_min: null as number | null,
  max_concurrency: null as number | null,
  allowed_cidrs: ''
});

const showRateLimit = ref(false);
const submittingRateLimit = ref(false);
const rateLimitFormRef = ref<FormInst | null>(null);
const rateLimitModel = reactive({
  id: '',
  name: '',
  rate_limit_per_min: null as number | null,
  max_concurrency: null as number | null,
  allowed_cidrs: ''
});

const cidrRules = computed<FormRules>(() => ({
  allowed_cidrs: {
    validator: (_rule, value: string) => parseCIDRInput(value).every(isValidCIDRInput),
    message: $t('business.cidr-input-invalid'),
    trigger: 'blur'
  }
}));

const formRules = computed<FormRules>(() => ({
  ...cidrRules.value,
  name: {
    required: true,
    message: $t('business.enter-an-api-key-name'),
    trigger: 'blur'
  },
  project_id: {
    required: true,
    message: $t('business.select-a-project'),
    trigger: 'change'
  },
  application_id: {
    required: true,
    message: $t('business.select-an-application'),
    trigger: 'change'
  }
}));

const createdKey = ref('');
const createdKeyName = ref('');
const showQuickConnect = ref(false);
const quickConnectKey = ref('');
const quickConnectKeyName = ref('');

function openQuickConnect(plaintext = '', keyName = '') {
  quickConnectKey.value = plaintext;
  quickConnectKeyName.value = keyName;
  showQuickConnect.value = true;
}

function handleQuickConnectShowChange(visible: boolean) {
  showQuickConnect.value = visible;
  if (!visible) {
    quickConnectKey.value = '';
    quickConnectKeyName.value = '';
  }
}

function closeCreatedKeyModal() {
  createdKey.value = '';
  createdKeyName.value = '';
}

function openQuickConnectFromCreatedKey() {
  const key = createdKey.value;
  const keyName = createdKeyName.value;
  closeCreatedKeyModal();
  openQuickConnect(key, keyName);
}

const projectOptions = computed(() => projects.value.map(item => ({ label: item.name, value: item.id })));
const applicationOptions = computed(() =>
  applications.value
    .filter(item => item.project_id === formModel.project_id)
    .map(item => ({ label: item.name, value: item.id }))
);

function projectName(id: string) {
  return projects.value.find(item => item.id === id)?.name ?? '-';
}

function applicationName(id: string) {
  return applications.value.find(item => item.id === id)?.name ?? '-';
}

// Key 是否可用不只取决于自身状态:已过期,或所属项目 / 应用被停用时,数据面都会拒绝。
function keyStatus(row: Api.Management.ApiKey): {
  type: ReturnType<typeof statusTagType>;
  text: string;
} {
  if (row.expired) return { type: 'warning', text: $t('business.key-expired') };
  if (row.status === 'active') {
    if (projects.value.find(item => item.id === row.project_id)?.status === 'disabled') {
      return { type: 'warning', text: $t('business.project-disabled') };
    }
    if (applications.value.find(item => item.id === row.application_id)?.status === 'disabled') {
      return { type: 'warning', text: $t('business.application-disabled') };
    }
  }
  return { type: statusTagType(row.status), text: statusText(row.status, 'api_key') };
}

function keyStatusTag(row: Api.Management.ApiKey) {
  const status = keyStatus(row);
  return h(NTag, { type: status.type, size: 'small', round: true }, { default: () => status.text });
}

function renderNameCell(row: Api.Management.ApiKey) {
  return h(NTooltip, null, {
    trigger: () =>
      h('div', { class: 'min-w-0' }, [
        h('div', { class: 'truncate font-medium text-14px text-#1f2937 dark:text-#e5e7eb' }, row.name),
        h('div', { class: 'mt-4px truncate font-mono text-12px text-#64748b dark:text-#94a3b8' }, row.key_prefix)
      ]),
    default: () => row.name
  });
}

function renderOwnerCell(row: Api.Management.ApiKey) {
  return h('div', { class: 'min-w-0' }, [
    h('div', { class: 'truncate text-13px text-#1f2937 dark:text-#e5e7eb' }, applicationName(row.application_id)),
    h('div', { class: 'mt-4px truncate text-12px text-#64748b dark:text-#94a3b8' }, projectName(row.project_id))
  ]);
}

function renderStatusCell(row: Api.Management.ApiKey) {
  const expiryText = row.expires_at ? formatTime(row.expires_at) : $t('business.never-expires');
  return h('div', { class: 'flex flex-col items-start gap-4px' }, [
    keyStatusTag(row),
    h(NTooltip, null, {
      trigger: () =>
        h('div', { class: 'max-w-full truncate text-12px text-#64748b dark:text-#94a3b8' }, expiryText),
      default: () => expiryText
    })
  ]);
}

function renderLastUsedCell(row: Api.Management.ApiKey) {
  const usedText = row.last_used_at ? formatTime(row.last_used_at) : $t('business.never-used');
  return h(NTooltip, null, {
    trigger: () =>
      h('div', { class: 'api-key-last-used truncate text-13px text-#1f2937 dark:text-#e5e7eb' }, usedText),
    default: () => usedText
  });
}

function renderAccessLimitCell(row: Api.Management.ApiKey) {
  const rateText =
    row.rate_limit_per_min != null
      ? $t('business.rate-limit-display', { count: row.rate_limit_per_min })
      : $t('business.rate-limit-default');
  const concurrencyText =
    row.max_concurrency != null
      ? $t('business.concurrency-display', { count: row.max_concurrency })
      : $t('business.concurrency-unlimited');
  return h('div', { class: 'min-w-0' }, [
    h('div', { class: 'truncate text-13px text-#1f2937 dark:text-#e5e7eb' }, rateText),
    h('div', { class: 'mt-4px truncate text-12px text-#64748b dark:text-#94a3b8' }, concurrencyText)
  ]);
}

function renderIpAllowlistCell(row: Api.Management.ApiKey) {
  if (!row.allowed_cidrs?.length) return '—';
  return h(NTooltip, null, {
    trigger: () =>
      h(NTag, { size: 'small', bordered: false, type: 'success' }, {
        default: () => $t('business.cidr-rules', { count: row.allowed_cidrs.length })
      }),
    default: () => h('div', { class: 'max-w-360px whitespace-pre-wrap break-all' }, row.allowed_cidrs.join('\n'))
  });
}

const showDetail = ref(false);
const detailKey = ref<Api.Management.ApiKey | null>(null);

function openDetail(row: Api.Management.ApiKey) {
  detailKey.value = row;
  showDetail.value = true;
}

function adjustRateLimitFromDetail() {
  if (!detailKey.value) return;
  const key = detailKey.value;
  showDetail.value = false;
  openRateLimit(key);
}

function rowMoreOptions(row: Api.Management.ApiKey): DropdownOption[] {
  return [
    {
      label: row.status === 'active' ? $t('business.disable') : $t('business.enable'),
      key: 'toggle-status'
    },
    { type: 'divider', key: 'divider-danger' },
    {
      label: $t('business.delete'),
      key: 'delete',
      props: { style: { color: '#d03050' } }
    }
  ];
}

function handleRowMoreAction(key: string | number, row: Api.Management.ApiKey) {
  if (key === 'toggle-status') {
    if (row.status === 'active') {
      window.$dialog?.warning({
        title: $t('business.disable'),
        content: $t('business.authentication-stops-immediately-after-disabling'),
        positiveText: $t('common.confirm'),
        negativeText: $t('common.cancel'),
        onPositiveClick: () => handleToggleStatus(row, 'disabled')
      });
    } else {
      void handleToggleStatus(row, 'active');
    }
    return;
  }
  if (key === 'delete') {
    window.$dialog?.warning({
      title: $t('business.delete'),
      content: $t('business.after-deletion-this-key-becomes'),
      positiveText: $t('common.confirm'),
      negativeText: $t('common.cancel'),
      onPositiveClick: () => handleDelete(row.id)
    });
  }
}

// 收拢 12 列为 7 个复合列,让 1440px 视口下的表格不需要横向滚动。
const columns = computed<DataTableColumns<Api.Management.ApiKey>>(() => [
  { title: $t('business.name'), key: 'name', width: 150, render: row => renderNameCell(row) },
  {
    title: $t('business.belonging'),
    key: 'owner',
    width: 140,
    render: row => renderOwnerCell(row)
  },
  {
    title: $t('business.status'),
    key: 'status',
    width: 160,
    render: row => renderStatusCell(row)
  },
  {
    title: $t('business.last-used'),
    key: 'last_used_at',
    width: 120,
    render: row => renderLastUsedCell(row)
  },
  {
    title: $t('business.access-limits'),
    key: 'access-limits',
    width: 140,
    render: row => renderAccessLimitCell(row)
  },
  {
    title: $t('business.ip-allowlist'),
    key: 'allowed_cidrs',
    width: 90,
    render: row => renderIpAllowlistCell(row)
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 300,
    render(row) {
      // 详情与接入配置对所有角色开放;限流、启停、删除只给可管理角色。
      const buttons: ReturnType<typeof h>[] = [
        h(
          NButton,
          { size: 'small', quaternary: true, type: 'primary', class: 'px-8px', onClick: () => openQuickConnect('', row.name) },
          { default: () => $t('business.quick-connect') }
        ),
        h(
          NButton,
          { size: 'small', quaternary: true, type: 'primary', class: 'px-8px', onClick: () => openDetail(row) },
          { default: () => $t('business.details') }
        )
      ];
      if (!canManage.value) return h(NSpace, { size: 2, wrap: false }, { default: () => buttons });
      buttons.push(
        h(
          NButton,
          { size: 'small', quaternary: true, type: 'primary', class: 'px-8px', onClick: () => openRateLimit(row) },
          { default: () => $t('business.rate-limit') }
        ),
        h(
          NDropdown,
          {
            trigger: 'click',
            options: rowMoreOptions(row),
            onSelect: key => handleRowMoreAction(key, row)
          },
          {
            default: () => h(NButton, { size: 'small', quaternary: true, class: 'px-8px' }, { default: () => $t('business.more') })
          }
        )
      );
      return h(NSpace, { size: 2, wrap: false }, { default: () => buttons });
    }
  }
]);

async function loadData() {
  loading.value = true;
  try {
    const [keysRes, projectsRes, applicationsRes] = await Promise.all([
      fetchApiKeys(),
      has('org:read') ? fetchProjects() : Promise.resolve({ data: null, error: null }),
      has('org:read') ? fetchApplications() : Promise.resolve({ data: null, error: null })
    ]);
    if (!keysRes.error && keysRes.data) {
      list.value = keysRes.data;
    }
    if (!projectsRes.error && projectsRes.data) {
      projects.value = projectsRes.data;
    }
    if (!applicationsRes.error && applicationsRes.data) {
      applications.value = applicationsRes.data;
    }
  } finally {
    loading.value = false;
  }
}

function openCreate() {
  formModel.name = '';
  formModel.project_id = null;
  formModel.application_id = null;
  formModel.expires_at = null;
  formModel.rate_limit_per_min = null;
  formModel.max_concurrency = null;
  formModel.allowed_cidrs = '';
  showCreate.value = true;
}

function openRateLimit(row: Api.Management.ApiKey) {
  rateLimitModel.id = row.id;
  rateLimitModel.name = row.name;
  rateLimitModel.rate_limit_per_min = row.rate_limit_per_min;
  rateLimitModel.max_concurrency = row.max_concurrency;
  rateLimitModel.allowed_cidrs = row.allowed_cidrs?.join('\n') ?? '';
  showRateLimit.value = true;
}

function parseCIDRInput(value: string) {
  return value
    .split(/[\n,]/)
    .map(item => item.trim())
    .filter(Boolean);
}

function isIPv4Address(value: string) {
  const parts = value.split('.');
  return (
    parts.length === 4 &&
    parts.every(part => /^(0|[1-9]\d{0,2})$/.test(part) && Number(part) <= 255)
  );
}

function isIPv6Address(value: string) {
  if (!value.includes(':') || !/^[0-9A-Fa-f:.]+$/.test(value)) return false;
  const compressed = value.split('::');
  if (compressed.length > 2) return false;
  const groups = compressed.flatMap((part, index) => {
    if (!part) return [];
    const values = part.split(':');
    return compressed.length === 2 || (index === 0 && !value.startsWith(':')) ? values : [];
  });
  if (compressed.length === 1 && (value.startsWith(':') || value.endsWith(':'))) return false;
  if (groups.some(group => !group)) return false;

  let ipv4Groups = 0;
  if (value.includes('.')) {
    const address = value.slice(value.lastIndexOf(':') + 1);
    if (!isIPv4Address(address) || groups[groups.length - 1] !== address) return false;
    groups.pop();
    ipv4Groups = 2;
  }
  if (!groups.every(group => /^[0-9A-Fa-f]{1,4}$/.test(group))) return false;
  const groupCount = groups.length + ipv4Groups;
  return compressed.length === 2 ? groupCount < 8 : groupCount === 8;
}

function isValidCIDRInput(value: string) {
  const parts = value.split('/');
  if (parts.length > 2) return false;
  const bitLength = isIPv4Address(parts[0]) ? 32 : isIPv6Address(parts[0]) ? 128 : 0;
  if (bitLength === 0) return false;
  if (parts.length === 1) return true;
  return /^(0|[1-9]\d*)$/.test(parts[1]) && Number(parts[1]) <= bitLength;
}

async function handleSaveRateLimit() {
  await rateLimitFormRef.value?.validate();
  submittingRateLimit.value = true;
  try {
    const { error } = await fetchUpdateApiKey(rateLimitModel.id, {
      rate_limit_per_min: rateLimitModel.rate_limit_per_min ?? null,
      max_concurrency: rateLimitModel.max_concurrency ?? null,
      allowed_cidrs: parseCIDRInput(rateLimitModel.allowed_cidrs)
    });
    if (!error) {
      window.$message?.success($t('business.rate-limit-threshold-updated'));
      showRateLimit.value = false;
      await loadData();
    }
  } finally {
    submittingRateLimit.value = false;
  }
}

function handleProjectChange() {
  const stillValid = applicationOptions.value.some(item => item.value === formModel.application_id);
  if (!stillValid) {
    formModel.application_id = null;
  }
}

async function handleCreate() {
  await formRef.value?.validate();
  creating.value = true;
  try {
    const { data, error } = await fetchCreateApiKey({
      name: formModel.name.trim(),
      project_id: formModel.project_id!,
      application_id: formModel.application_id!,
      expires_at: formModel.expires_at ? new Date(formModel.expires_at).toISOString() : undefined,
      rate_limit_per_min: formModel.rate_limit_per_min ?? undefined,
      max_concurrency: formModel.max_concurrency ?? undefined,
      allowed_cidrs: parseCIDRInput(formModel.allowed_cidrs)
    });
    if (!error && data) {
      createdKey.value = data.key;
      createdKeyName.value = formModel.name.trim();
      showCreate.value = false;
      await loadData();
    }
  } finally {
    creating.value = false;
  }
}

async function handleCopyKey() {
  await navigator.clipboard.writeText(createdKey.value);
  window.$message?.success($t('business.copied-to-clipboard'));
}

async function handleToggleStatus(row: Api.Management.ApiKey, status: 'active' | 'disabled') {
  const { error } = await fetchUpdateApiKey(row.id, { status });
  if (!error) {
    window.$message?.success(status === 'active' ? $t('business.api-key-enabled') : $t('business.api-key-disabled'));
    await loadData();
  }
}

async function handleDelete(id: string) {
  const { error } = await fetchDeleteApiKey(id);
  if (!error) {
    window.$message?.success($t('business.api-key-deleted'));
    await loadData();
  }
}

onMounted(async () => {
  await loadData();
  const keyID = typeof route.query.key === 'string' ? route.query.key : '';
  if (keyID) {
    const key = list.value.find(item => item.id === keyID);
    if (key) openDetail(key);
  }
});
</script>

<template>
  <div class="min-h-full bg-#f6f7f9 p-4px dark:bg-#101014">
    <NCard title="API Key" :bordered="false" class="card-wrapper">
      <template #header-extra>
        <NSpace>
          <NButton quaternary type="primary" :loading="loading" @click="loadData">{{ $t('business.refresh') }}</NButton>
          <NButton
            v-if="canManage"
            type="primary"
            :disabled="projectOptions.length === 0 || applications.length === 0"
            @click="openCreate"
          >
            {{
              projectOptions.length === 0 || applications.length === 0
                ? $t('business.projectsAndApplicationsRequired')
                : $t('business.create-api-key')
            }}
          </NButton>
        </NSpace>
      </template>
      <NDataTable :columns="columns" :data="list" :loading="loading" :bordered="false" :scroll-x="1100" table-layout="fixed" />
    </NCard>

    <NModal v-model:show="showCreate" preset="card" :title="$t('business.create-api-key')" class="w-560px max-w-[calc(100vw-32px)]">
      <NForm ref="formRef" :model="formModel" :rules="formRules" label-placement="top">
        <NFormItem :label="$t('business.name')" path="name">
          <NInput v-model:value="formModel.name" :placeholder="$t('business.for-example-order-service')" />
        </NFormItem>
        <NFormItem :label="$t('business.project')" path="project_id">
          <NSelect
            v-model:value="formModel.project_id"
            :options="projectOptions"
            :placeholder="$t('business.select-project')"
            @update:value="handleProjectChange"
          />
        </NFormItem>
        <NFormItem :label="$t('business.application')" path="application_id">
          <NSelect
            v-model:value="formModel.application_id"
            :options="applicationOptions"
            :disabled="!formModel.project_id"
            :placeholder="$t('business.select-a-project-first')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.expires-at')" path="expires_at">
          <NDatePicker
            v-model:value="formModel.expires_at"
            type="datetime"
            clearable
            :placeholder="$t('business.optional-leave-blank-for-no')"
            class="w-full"
          />
        </NFormItem>
        <NFormItem :label="$t('business.rate-limit-minute')" path="rate_limit_per_min">
          <NInputNumber
            v-model:value="formModel.rate_limit_per_min"
            :min="1"
            clearable
            class="w-full"
            :placeholder="$t('business.optional-leave-blank-to-use')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.max-concurrency')" path="max_concurrency">
          <NInputNumber
            v-model:value="formModel.max_concurrency"
            :min="1"
            clearable
            class="w-full"
            :placeholder="$t('business.unrestricted')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.allowed-cidrs')" path="allowed_cidrs">
          <NInput
            v-model:value="formModel.allowed_cidrs"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 4 }"
            :placeholder="$t('business.cidr-input-example')"
          />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showCreate = false">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="creating" @click="handleCreate">{{ $t('business.create') }}</NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal
      :show="createdKey !== ''"
      preset="card"
      :title="$t('business.api-key-created')"
      class="w-560px"
      :mask-closable="false"
    >
      <NAlert type="warning" :bordered="false" class="mb-12px">{{ $t('business.save-it-now-this-plaintext') }}</NAlert>
      <NInput :value="createdKey" readonly type="textarea" :autosize="{ minRows: 3 }" />
      <template #footer>
        <NSpace justify="end">
          <NButton secondary type="primary" @click="openQuickConnectFromCreatedKey">
            {{ $t('business.quick-connect') }}
          </NButton>
          <NButton @click="handleCopyKey">{{ $t('business.copy') }}</NButton>
          <NButton type="primary" @click="closeCreatedKeyModal">{{ $t('business.i-have-saved-it') }}</NButton>
        </NSpace>
      </template>
    </NModal>
    <ClientSetupModal
      :show="showQuickConnect"
      :api-key="quickConnectKey"
      :key-name="quickConnectKeyName"
      @update:show="handleQuickConnectShowChange"
    />
    <NModal v-model:show="showRateLimit" preset="card" :title="$t('business.key-governance')" class="w-480px max-w-[calc(100vw-32px)]">
      <NForm ref="rateLimitFormRef" :model="rateLimitModel" :rules="cidrRules" label-placement="top">
        <NFormItem :label="$t('business.name')">
          <NInput :value="rateLimitModel.name" disabled />
        </NFormItem>
        <NFormItem :label="$t('business.rate-limit-minute')" path="rate_limit_per_min">
          <NInputNumber
            v-model:value="rateLimitModel.rate_limit_per_min"
            :min="1"
            clearable
            class="w-full"
            :placeholder="$t('business.leave-blank-to-use-the')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.max-concurrency')" path="max_concurrency">
          <NInputNumber
            v-model:value="rateLimitModel.max_concurrency"
            :min="1"
            clearable
            class="w-full"
            :placeholder="$t('business.unrestricted')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.allowed-cidrs')" path="allowed_cidrs">
          <NInput
            v-model:value="rateLimitModel.allowed_cidrs"
            type="textarea"
            :autosize="{ minRows: 3, maxRows: 6 }"
            :placeholder="$t('business.cidr-input-example')"
          />
        </NFormItem>
        <NAlert type="info" :bordered="false">{{ $t('business.the-threshold-takes-effect-immediately') }}</NAlert>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showRateLimit = false">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="submittingRateLimit" @click="handleSaveRateLimit">
            {{ $t('business.save') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>

    <NDrawer v-model:show="showDetail" :width="520" placement="right">
      <NDrawerContent :title="$t('business.api-key-detail')" closable>
        <NDescriptions v-if="detailKey" :column="1" bordered size="small" label-placement="left">
          <NDescriptionsItem :label="$t('business.name')">{{ detailKey.name }}</NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.prefix')">{{ detailKey.key_prefix }}</NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.project')">
            {{ projectName(detailKey.project_id) }}
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.application')">
            {{ applicationName(detailKey.application_id) }}
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.status')">
            <NTag :type="keyStatus(detailKey).type" size="small" round>{{ keyStatus(detailKey).text }}</NTag>
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.expires-at')">
            {{ detailKey.expires_at ? formatTime(detailKey.expires_at) : $t('business.never-expires') }}
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.rate-limit-minute')">
            {{ detailKey.rate_limit_per_min != null ? detailKey.rate_limit_per_min : $t('business.use-global-default') }}
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.max-concurrency')">
            {{ detailKey.max_concurrency ?? $t('business.unrestricted') }}
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.allowed-cidrs')">
            <span class="whitespace-pre-wrap break-all">{{ detailKey.allowed_cidrs?.join('\n') || $t('business.unrestricted') }}</span>
          </NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.last-used')">{{ formatTime(detailKey.last_used_at) }}</NDescriptionsItem>
          <NDescriptionsItem :label="$t('business.created-at')">{{ formatTime(detailKey.created_at) }}</NDescriptionsItem>
        </NDescriptions>
        <template #footer>
          <NSpace justify="end">
            <NButton @click="showDetail = false">{{ $t('business.close') }}</NButton>
            <NButton v-if="canManage && detailKey" type="primary" @click="adjustRateLimitFromDetail">
              {{ $t('business.adjust-rate-limit') }}
            </NButton>
          </NSpace>
        </template>
      </NDrawerContent>
    </NDrawer>
  </div>
</template>

<style>
/* 窄视口保留固定列宽，同时让长时间值换行，不用省略号吞掉关键时间。 */
@media (max-width: 1023px) {
  .api-key-last-used {
    white-space: normal !important;
    overflow: visible !important;
    text-overflow: clip !important;
    overflow-wrap: anywhere;
  }
}
</style>
