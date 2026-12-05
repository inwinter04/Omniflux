<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue';
import {
  NAlert,
  NButton,
  NCard,
  NDataTable,
  NDescriptions,
  NDescriptionsItem,
  NEmpty,
  NForm,
  NFormItem,
  NInput,
  NModal,
  NSpace,
  NTag,
  NText,
  NUpload
} from 'naive-ui';
import type { DataTableColumns, UploadFileInfo } from 'naive-ui';
import {
  fetchCreatePlatformPlugin,
  fetchInvokePlatformPlugin,
  fetchPlatformPluginStatus,
  fetchPlatformPluginVersions,
  fetchPlatformPlugins,
  fetchRollbackPlatformPlugin,
  fetchStartPlatformPlugin,
  fetchStopPlatformPlugin,
  fetchUninstallPlatformPlugin,
  fetchUpgradePlatformPlugin
} from '@/service/api';
import { $t } from '@/locales';
import { formatTime } from '@/utils/admin-status';
import PluginUIExtensions from '@/components/plugins/PluginUIExtensions.vue';

defineOptions({ name: 'SystemPlugins' });

const loading = ref(true);
const list = ref<Api.Management.PlatformPlugin[]>([]);
const searchKeyword = ref('');
const busyPluginId = ref('');

const showInstall = ref(false);
const submitting = ref(false);
const packageFile = ref<File | null>(null);
const packageFileList = ref<UploadFileInfo[]>([]);

const detail = ref<Api.Management.PlatformPlugin | null>(null);
const showDetail = ref(false);
const versions = ref<Api.Management.PlatformPluginVersion[]>([]);
const versionsLoading = ref(false);

const showUpgrade = ref(false);
const upgradeFile = ref<File | null>(null);
const upgradeFileList = ref<UploadFileInfo[]>([]);

const healthPlugin = ref<Api.Management.PlatformPlugin | null>(null);
const healthValue = ref('');
const showHealth = ref(false);

const invokePlugin = ref<Api.Management.PlatformPlugin | null>(null);
const showInvoke = ref(false);
const invokeInput = ref('');
const invokeOutput = ref('');
const invokeSubmitting = ref(false);

const filteredList = computed(() => {
  const keyword = searchKeyword.value.trim().toLowerCase();
  if (!keyword) return list.value;
  return list.value.filter(
    item =>
      item.name.toLowerCase().includes(keyword) ||
      item.version.toLowerCase().includes(keyword) ||
      item.runtime_type.toLowerCase().includes(keyword) ||
      item.package_name.toLowerCase().includes(keyword)
  );
});

const versionColumns = computed<DataTableColumns<Api.Management.PlatformPluginVersion>>(() => [
  {
    title: $t('business.plugin.version'),
    key: 'version',
    width: 100,
    render: row =>
      h(NSpace, { size: 4, align: 'center' }, {
        default: () => [
          row.version,
          detail.value?.version === row.version
            ? h(NTag, { size: 'tiny', type: 'info', round: true }, { default: () => $t('business.plugin.currentVersion') })
            : null
        ]
      })
  },
  { title: $t('business.plugin.packageName'), key: 'package_name', minWidth: 160, ellipsis: { tooltip: true } },
  {
    title: $t('business.plugin.packageSize'),
    key: 'package_size',
    width: 100,
    render: row => formatPackageSize(row.package_size)
  },
  {
    title: $t('business.plugin.createdAt'),
    key: 'created_at',
    width: 160,
    render: row => formatTime(row.created_at)
  },
  {
    title: $t('business.plugin.actions'),
    key: 'actions',
    width: 110,
    render: row =>
      h(
        NButton,
        {
          size: 'small',
          quaternary: true,
          type: 'warning',
          disabled: detail.value?.version === row.version || busyPluginId.value !== '',
          onClick: () => handleRollback(row.version)
        },
        { default: () => $t('business.plugin.rollback') }
      )
  }
]);

const columns = computed<DataTableColumns<Api.Management.PlatformPlugin>>(() => [
  {
    title: $t('business.plugin.name'),
    key: 'name',
    minWidth: 180,
    render: row => h('span', { class: 'font-medium' }, row.name)
  },
  { title: $t('business.plugin.version'), key: 'version', width: 110 },
  {
    title: $t('business.plugin.runtimeType'),
    key: 'runtime_type',
    width: 110,
    render: row => h(NTag, { size: 'small', round: true, type: 'info' }, { default: () => runtimeTypeText(row.runtime_type) })
  },
  {
    title: $t('business.plugin.packageName'),
    key: 'package_name',
    minWidth: 180,
    render: row => h('span', { class: 'break-all' }, row.package_name)
  },
  {
    title: $t('business.plugin.packageSize'),
    key: 'package_size',
    width: 110,
    render: row => formatPackageSize(row.package_size)
  },
  {
    title: $t('business.plugin.status'),
    key: 'status',
    width: 100,
    render: row => h(NTag, { size: 'small', round: true, type: pluginStatusTagType(row.status) }, { default: () => pluginStatusText(row.status) })
  },
  {
    title: $t('business.plugin.updatedAt'),
    key: 'updated_at',
    width: 160,
    render: row => formatTime(row.updated_at)
  },
  {
    title: $t('business.plugin.actions'),
    key: 'actions',
    width: 330,
    fixed: 'right',
    render: row =>
      h(NSpace, { size: 4 }, {
        default: () => [
          h(NButton, { size: 'small', quaternary: true, type: 'primary', onClick: () => openDetail(row) }, { default: () => $t('business.plugin.detail') }),
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'success',
              disabled: busyPluginId.value !== '' || row.status === 'running',
              loading: busyPluginId.value === row.id,
              onClick: () => handleStart(row)
            },
            { default: () => $t('business.plugin.start') }
          ),
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'warning',
              disabled: busyPluginId.value !== '' || row.status !== 'running',
              loading: busyPluginId.value === row.id,
              onClick: () => handleStop(row)
            },
            { default: () => $t('business.plugin.stop') }
          ),
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'info',
              disabled: busyPluginId.value !== '',
              loading: busyPluginId.value === row.id,
              onClick: () => handleHealth(row)
            },
            { default: () => $t('business.plugin.health') }
          ),
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'primary',
              disabled: busyPluginId.value !== '' || row.status !== 'running',
              onClick: () => openInvoke(row)
            },
            { default: () => $t('business.plugin.invoke') }
          )
        ]
      })
  }
]);

function runtimeTypeText(runtimeType: Api.Management.PlatformPluginRuntime['type']) {
  return runtimeType === 'binary' ? $t('business.plugin.runtimeBinary') : $t('business.plugin.runtimeJar');
}

function pluginStatusText(status: Api.Management.PlatformPluginStatus) {
  if (status === 'running') return $t('business.plugin.running');
  if (status === 'failed') return $t('business.plugin.failed');
  if (status === 'disabled') return $t('business.plugin.disabled');
  return $t('business.plugin.stopped');
}

function pluginStatusTagType(status: Api.Management.PlatformPluginStatus) {
  if (status === 'running') return 'success';
  if (status === 'failed') return 'error';
  if (status === 'disabled') return 'warning';
  return 'default';
}

function healthText(value: string) {
  if (value === 'ok') return $t('business.plugin.healthOk');
  if (value === 'unreachable') return $t('business.plugin.healthUnreachable');
  return $t('business.plugin.healthUnknown');
}

function healthTagType(value: string) {
  if (value === 'ok') return 'success';
  if (value === 'unreachable') return 'error';
  return 'default';
}

function formatPackageSize(size: number) {
  if (size >= 1024 * 1024) return `${(size / 1024 / 1024).toFixed(2)} MB`;
  if (size >= 1024) return `${(size / 1024).toFixed(1)} KB`;
  return `${size} B`;
}

async function loadData() {
  loading.value = true;
  try {
    const { data } = await fetchPlatformPlugins();
    if (data) list.value = data;
  } finally {
    loading.value = false;
  }
}

async function loadVersions(pluginId: string) {
  versionsLoading.value = true;
  try {
    const { data } = await fetchPlatformPluginVersions(pluginId);
    if (data) versions.value = data;
  } finally {
    versionsLoading.value = false;
  }
}

function openInstall() {
  packageFile.value = null;
  packageFileList.value = [];
  showInstall.value = true;
}

function handlePackageFileChange(options: { fileList: UploadFileInfo[] }) {
  packageFileList.value = options.fileList.slice(-1);
  const file = packageFileList.value[0]?.file;
  if (!file) {
    packageFile.value = null;
    return;
  }
  if (!file.name.toLowerCase().endsWith('.ofp')) {
    packageFile.value = null;
    packageFileList.value = [];
    window.$message?.warning($t('business.plugin.ofpOnly'));
    return;
  }
  packageFile.value = file;
}

async function handleInstall() {
  if (!packageFile.value) {
    window.$message?.warning($t('business.plugin.packageRequired'));
    return;
  }
  submitting.value = true;
  try {
    const { data } = await fetchCreatePlatformPlugin(packageFile.value);
    if (data) {
      window.$message?.success($t('business.plugin.pluginInstalled'));
      showInstall.value = false;
      packageFile.value = null;
      packageFileList.value = [];
      await loadData();
    }
  } finally {
    submitting.value = false;
  }
}

async function openDetail(row: Api.Management.PlatformPlugin) {
  detail.value = row;
  versions.value = [];
  showDetail.value = true;
  await loadVersions(row.id);
}

function openUpgrade(row: Api.Management.PlatformPlugin) {
  detail.value = row;
  upgradeFile.value = null;
  upgradeFileList.value = [];
  showUpgrade.value = true;
}

function handleUpgradeFileChange(options: { fileList: UploadFileInfo[] }) {
  upgradeFileList.value = options.fileList.slice(-1);
  const file = upgradeFileList.value[0]?.file;
  if (!file) {
    upgradeFile.value = null;
    return;
  }
  if (!file.name.toLowerCase().endsWith('.ofp')) {
    upgradeFile.value = null;
    upgradeFileList.value = [];
    window.$message?.warning($t('business.plugin.ofpOnly'));
    return;
  }
  upgradeFile.value = file;
}

async function refreshPlugin(id: string) {
  await loadData();
  const next = list.value.find(item => item.id === id);
  if (next) {
    detail.value = next;
    await loadVersions(id);
  }
}

async function handleUpgrade() {
  if (!detail.value || !upgradeFile.value) {
    window.$message?.warning($t('business.plugin.packageRequired'));
    return;
  }
  const pluginId = detail.value.id;
  busyPluginId.value = pluginId;
  try {
    const { data } = await fetchUpgradePlatformPlugin(pluginId, upgradeFile.value);
    if (data) {
      window.$message?.success($t('business.plugin.pluginUpgraded'));
      showUpgrade.value = false;
      upgradeFile.value = null;
      upgradeFileList.value = [];
      await refreshPlugin(pluginId);
    }
  } finally {
    busyPluginId.value = '';
  }
}

function handleRollback(version: string) {
  if (!detail.value) return;
  const row = detail.value;
  window.$dialog?.warning({
    title: $t('business.plugin.rollback'),
    content: $t('business.plugin.rollbackConfirm', { version }),
    positiveText: $t('business.plugin.rollback'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      busyPluginId.value = row.id;
      try {
        const { data } = await fetchRollbackPlatformPlugin(row.id, version);
        if (data) {
          window.$message?.success($t('business.plugin.pluginRolledBack'));
          await refreshPlugin(row.id);
        }
      } finally {
        busyPluginId.value = '';
      }
    }
  });
}

function handleUninstall(row: Api.Management.PlatformPlugin) {
  window.$dialog?.warning({
    title: $t('business.plugin.uninstall'),
    content: $t('business.plugin.uninstallConfirm', { name: row.name }),
    positiveText: $t('business.plugin.uninstall'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      busyPluginId.value = row.id;
      try {
        const { data } = await fetchUninstallPlatformPlugin(row.id);
        if (data) {
          window.$message?.success($t('business.plugin.pluginUninstalled'));
          if (detail.value?.id === row.id) {
            showDetail.value = false;
            detail.value = null;
            versions.value = [];
          }
          await loadData();
        }
      } finally {
        busyPluginId.value = '';
      }
    }
  });
}

async function runPluginAction(row: Api.Management.PlatformPlugin, action: 'start' | 'stop' | 'health') {
  busyPluginId.value = row.id;
  try {
    if (action === 'health') {
      const { data } = await fetchPlatformPluginStatus(row.id);
      if (data) {
        healthPlugin.value = data.plugin;
        healthValue.value = data.health;
        showHealth.value = true;
        await loadData();
      }
      return;
    }
    const request = action === 'start' ? fetchStartPlatformPlugin : fetchStopPlatformPlugin;
    const { data } = await request(row.id);
    if (data) {
      window.$message?.success($t(action === 'start' ? 'business.plugin.pluginStarted' : 'business.plugin.pluginStopped'));
      await loadData();
    }
  } finally {
    busyPluginId.value = '';
  }
}

function handleStart(row: Api.Management.PlatformPlugin) {
  return runPluginAction(row, 'start');
}

function handleStop(row: Api.Management.PlatformPlugin) {
  return runPluginAction(row, 'stop');
}

function handleHealth(row: Api.Management.PlatformPlugin) {
  return runPluginAction(row, 'health');
}

function openInvoke(row: Api.Management.PlatformPlugin) {
  invokePlugin.value = row;
  invokeInput.value = '';
  invokeOutput.value = '';
  showInvoke.value = true;
}

async function handleInvoke() {
  if (!invokePlugin.value) return;
  let input: unknown;
  try {
    input = JSON.parse(invokeInput.value);
  } catch {
    window.$message?.warning($t('business.plugin.invokeInputInvalid'));
    return;
  }
  invokeSubmitting.value = true;
  try {
    const { data } = await fetchInvokePlatformPlugin(invokePlugin.value.id, { input });
    if (data) {
      invokeOutput.value = JSON.stringify(data.output ?? null, null, 2);
      window.$message?.success($t('business.plugin.invokeSucceeded'));
      await loadData();
    }
  } finally {
    invokeSubmitting.value = false;
  }
}

onMounted(loadData);
</script>

<template>
  <div class="flex flex-col gap-16px">
    <NCard :title="$t('business.plugin.management')" :bordered="false" class="card-wrapper">
      <template #header-extra>
        <NSpace>
          <NButton quaternary :loading="loading" @click="loadData">{{ $t('common.refresh') }}</NButton>
          <NButton type="primary" @click="openInstall">{{ $t('business.plugin.install') }}</NButton>
        </NSpace>
      </template>

      <NAlert type="info" :show-icon="true" class="mb-16px">{{ $t('business.plugin.description') }}</NAlert>

      <div class="mb-12px flex items-center justify-end">
        <NInput
          v-model:value="searchKeyword"
          clearable
          :placeholder="$t('business.plugin.searchPlaceholder')"
          class="w-260px"
        />
      </div>

      <NDataTable
        :columns="columns"
        :data="filteredList"
        :loading="loading"
        :row-key="(row: Api.Management.PlatformPlugin) => row.id"
        :scroll-x="1200"
      >
        <template #empty>
          <NEmpty :description="$t('business.plugin.empty')" />
        </template>
      </NDataTable>
    </NCard>

    <NModal
      v-model:show="showInstall"
      preset="card"
      :title="$t('business.plugin.install')"
      class="w-560px"
    >
      <NForm label-placement="top">
        <NFormItem :label="$t('business.plugin.packageFile')">
          <NUpload
            v-model:file-list="packageFileList"
            accept=".ofp"
            :max="1"
            :default-upload="false"
            @change="handlePackageFileChange"
          >
            <NButton>{{ $t('business.plugin.selectOfpFile') }}</NButton>
          </NUpload>
        </NFormItem>
        <NText depth="3" class="block text-12px">{{ $t('business.plugin.ofpHint') }}</NText>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showInstall = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="submitting" @click="handleInstall">
            {{ $t('business.plugin.install') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal
      v-model:show="showDetail"
      preset="card"
      :title="detail ? $t('business.plugin.detailTitle', { name: detail.name }) : ''"
      :style="{ width: 'min(960px, calc(100vw - 32px))' }"
      content-style="max-height: calc(88vh - 120px); overflow-y: auto;"
    >
      <template #header-extra>
        <NSpace v-if="detail">
          <NButton size="small" type="primary" @click="openUpgrade(detail)">
            {{ $t('business.plugin.upgrade') }}
          </NButton>
          <NButton size="small" type="error" :disabled="busyPluginId !== ''" @click="handleUninstall(detail)">
            {{ $t('business.plugin.uninstall') }}
          </NButton>
        </NSpace>
      </template>

      <NDescriptions v-if="detail" :column="2" label-placement="top" bordered size="small">
        <NDescriptionsItem :label="$t('business.plugin.version')">{{ detail.version }}</NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.runtimeType')">
          {{ runtimeTypeText(detail.runtime_type) }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.status')">
          {{ pluginStatusText(detail.status) }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.createdAt')">
          {{ formatTime(detail.created_at) }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.updatedAt')">
          {{ formatTime(detail.updated_at) }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.pluginId')">{{ detail.id }}</NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.packageName')">
          {{ detail.package_name }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.packageSize')">
          {{ formatPackageSize(detail.package_size) }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.packageSha256')" :span="2">
          <span class="break-all">{{ detail.package_sha256 }}</span>
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.entrypoint')">
          {{ detail.entrypoint }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.startTimeout')">
          {{ detail.manifest.runtime.start_timeout_seconds }}s
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.invokeTimeout')">
          {{ detail.manifest.runtime.invoke_timeout_seconds }}s
        </NDescriptionsItem>
      </NDescriptions>

      <div class="mt-16px">
        <div class="mb-8px text-14px font-medium">{{ $t('business.plugin.versionHistory') }}</div>
        <NDataTable
          :columns="versionColumns"
          :data="versions"
          :loading="versionsLoading"
          :row-key="(row: Api.Management.PlatformPluginVersion) => row.id"
          size="small"
        >
          <template #empty>
            <NEmpty :description="$t('business.plugin.versionEmpty')" />
          </template>
        </NDataTable>
      </div>

      <PluginUIExtensions
        v-if="detail?.manifest.ui_extensions?.length"
        :plugin-id="detail.id"
        :extensions="detail.manifest.ui_extensions"
      />
    </NModal>

    <NModal
      v-model:show="showUpgrade"
      preset="card"
      :title="detail ? $t('business.plugin.upgradeTitle', { name: detail.name }) : ''"
      class="w-560px"
    >
      <NForm label-placement="top">
        <NFormItem :label="$t('business.plugin.packageFile')">
          <NUpload
            v-model:file-list="upgradeFileList"
            accept=".ofp"
            :max="1"
            :default-upload="false"
            @change="handleUpgradeFileChange"
          >
            <NButton>{{ $t('business.plugin.selectOfpFile') }}</NButton>
          </NUpload>
        </NFormItem>
        <NText depth="3" class="block text-12px">{{ $t('business.plugin.upgradeHint') }}</NText>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showUpgrade = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :disabled="busyPluginId !== ''" :loading="busyPluginId !== ''" @click="handleUpgrade">
            {{ $t('business.plugin.upgrade') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>

    <NModal
      v-model:show="showHealth"
      preset="card"
      :title="healthPlugin ? $t('business.plugin.healthTitle', { name: healthPlugin.name }) : ''"
      class="w-520px"
    >
      <NDescriptions :column="1" label-placement="top" bordered size="small">
        <NDescriptionsItem :label="$t('business.plugin.pluginStatus')">
          {{ healthPlugin ? pluginStatusText(healthPlugin.status) : '-' }}
        </NDescriptionsItem>
        <NDescriptionsItem :label="$t('business.plugin.healthStatus')">
          <NTag size="small" round :type="healthTagType(healthValue)">{{ healthText(healthValue) }}</NTag>
        </NDescriptionsItem>
      </NDescriptions>
    </NModal>

    <NModal
      v-model:show="showInvoke"
      preset="card"
      :title="invokePlugin ? $t('business.plugin.invokeTitle', { name: invokePlugin.name }) : ''"
      :style="{ width: 'min(760px, calc(100vw - 32px))' }"
      content-style="max-height: calc(88vh - 120px); overflow-y: auto;"
    >
      <NForm label-placement="top">
        <NFormItem :label="$t('business.plugin.invokeInputLabel')">
          <NInput
            v-model:value="invokeInput"
            type="textarea"
            :autosize="{ minRows: 8, maxRows: 16 }"
            :placeholder="$t('business.plugin.invokeInputPlaceholder')"
          />
        </NFormItem>
      </NForm>
      <template v-if="invokeOutput">
        <NText depth="3" class="mb-8px block text-12px">{{ $t('business.plugin.invokeOutputLabel') }}</NText>
        <NInput :value="invokeOutput" type="textarea" readonly :autosize="{ minRows: 8, maxRows: 18 }" />
      </template>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showInvoke = false">{{ $t('common.close') }}</NButton>
          <NButton type="primary" :loading="invokeSubmitting" @click="handleInvoke">
            {{ $t('business.plugin.invoke') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>

<style scoped></style>
