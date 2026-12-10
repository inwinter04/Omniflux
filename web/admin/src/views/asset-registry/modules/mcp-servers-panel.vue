<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue';
import {
  NAlert,
  NButton,
  NDataTable,
  NEmpty,
  NModal,
  NPopconfirm,
  NSpace,
  NTag,
  NText,
  NTooltip
} from 'naive-ui';
import type { DataTableColumns } from 'naive-ui';
import { formatTime } from '@/utils/admin-status';
import {
  fetchCheckMCPServer,
  fetchDeleteMCPServer,
  fetchMCPServers,
  fetchUpdateMCPServerStatus
} from '@/service/api';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import ServerFormDrawer from './server-form-drawer.vue';

const { has } = usePermission();
const canManage = computed(() => has('agent:manage'));

const loading = ref(true);
const checkingID = ref<string | null>(null);
const list = ref<Api.Management.MCPServer[]>([]);
const formVisible = ref(false);
const editingServer = ref<Api.Management.MCPServer | null>(null);
const checkResult = ref<Api.Management.CheckMCPServerResult | null>(null);
const checkError = ref('');

const checkToolColumns = computed<DataTableColumns<Api.Management.MCPServerTool>>(() => [
  { title: $t('business.mcpTools.toolName'), key: 'name', width: 220, ellipsis: { tooltip: true } },
  { title: $t('business.description'), key: 'description', minWidth: 240, ellipsis: { tooltip: true } },
  {
    title: $t('business.mcpTools.inputSchema'),
    key: 'input_schema',
    minWidth: 220,
    ellipsis: { tooltip: true },
    render: row => schemaText(row.input_schema)
  }
]);

const columns = computed<DataTableColumns<Api.Management.MCPServer>>(() => [
  { title: $t('business.name'), key: 'name', minWidth: 140, ellipsis: { tooltip: true } },
  {
    title: $t('business.mcpTools.transport'),
    key: 'transport',
    width: 130,
    render: row =>
      h(NTag, { size: 'small', bordered: false, type: 'info' }, { default: () => transportText(row.transport) })
  },
  { title: $t('business.mcpTools.url'), key: 'url', width: 200, ellipsis: { tooltip: true } },
  {
    title: $t('business.mcpTools.authType'),
    key: 'auth_type',
    width: 160,
    render: row =>
      h(NSpace, { size: 4, vertical: true }, {
        default: () => [
          h(NText, { depth: 2 }, { default: () => authText(row.auth_type) }),
          h(
            NText,
            { depth: 3, class: 'text-12px' },
            {
              default: () =>
                row.has_credentials
                  ? $t('business.mcpTools.credentialNames', { names: row.credential_names.join(', ') })
                  : $t('business.not-configured')
            }
          )
        ]
      })
  },
  {
    title: $t('business.mcpTools.tools'),
    key: 'tools',
    width: 150,
    render: row =>
      $t('business.mcpTools.toolsSummary', {
        allowed: row.allowed_tools.length,
        blocked: row.blocked_tools.length
      })
  },
  {
    title: $t('business.status'),
    key: 'enabled',
    width: 100,
    render: row =>
      h(
        NTag,
        { size: 'small', round: true, type: row.enabled ? 'success' : 'default' },
        { default: () => $t(row.enabled ? 'business.enabled' : 'business.disabled') }
      )
  },
  {
    title: $t('business.mcpTools.lastCheck'),
    key: 'last_check_status',
    width: 170,
    render: row =>
      h(NSpace, { size: 4, vertical: true }, {
        default: () => [
          row.last_check_status
            ? h(
                NTag,
                {
                  size: 'small',
                  bordered: false,
                  type: row.last_check_status === 'success' ? 'success' : 'error'
                },
                { default: () => checkStatusText(row.last_check_status) }
              )
            : h(NText, { depth: 3 }, { default: () => $t('business.mcpTools.notChecked') }),
          h(NText, { depth: 3, class: 'text-12px' }, { default: () => formatTime(row.last_check_at) })
        ]
      })
  },
  {
    title: $t('business.updated-at'),
    key: 'updated_at',
    width: 150,
    render: row => formatTime(row.updated_at)
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 240,
    fixed: 'right',
    render: row =>
      h(NSpace, { size: 4, wrap: false }, {
        default: () => [
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'primary',
              loading: checkingID.value === row.id,
              disabled: !canManage.value,
              onClick: () => checkServer(row)
            },
            { default: () => $t('business.mcpTools.check') }
          ),
          h(
            NButton,
            {
              size: 'small',
              quaternary: true,
              type: 'primary',
              disabled: !canManage.value,
              onClick: () => openForm(row)
            },
            { default: () => $t('business.edit') }
          ),
          h(
            NTooltip,
            null,
            {
              trigger: () =>
                h(
                  NButton,
                  {
                    size: 'small',
                    quaternary: true,
                    type: row.enabled ? 'warning' : 'primary',
                    disabled: !canManage.value,
                    'aria-label': $t(row.enabled ? 'business.ui.disableThisMcpServer' : 'business.ui.enableThisMcpServer'),
                    onClick: () => toggleEnabled(row)
                  },
                  { default: () => $t(row.enabled ? 'business.disabled' : 'business.enable') }
                ),
              default: () =>
                $t(row.enabled ? 'business.ui.disableThisMcpServer' : 'business.ui.enableThisMcpServer')
            }
          ),
          h(
            NPopconfirm,
            { onPositiveClick: () => removeServer(row) },
            {
              trigger: () =>
                h(
                  NButton,
                  { size: 'small', quaternary: true, type: 'error', disabled: !canManage.value },
                  { default: () => $t('business.delete') }
                ),
              default: () => $t('business.mcpTools.deleteConfirm', { name: row.name })
            }
          )
        ]
      })
  }
]);

onMounted(loadData);

function schemaText(value?: Record<string, unknown>) {
  if (!value || Object.keys(value).length === 0) return $t('business.mcpTools.schemaNotProvided');
  return JSON.stringify(value);
}

async function loadData() {
  loading.value = true;
  try {
    const { data, error } = await fetchMCPServers();
    if (!error && data) list.value = data;
  } finally {
    loading.value = false;
  }
}

function openForm(server: Api.Management.MCPServer | null) {
  editingServer.value = server;
  formVisible.value = true;
}

function transportText(value: Api.Management.MCPTransport) {
  return value === 'streamable_http'
    ? $t('business.mcpTools.transportStreamableHttp')
    : $t('business.mcpTools.transportSse');
}

function authText(value: Api.Management.MCPAuthType) {
  const labels: Record<Api.Management.MCPAuthType, string> = {
    none: $t('business.mcpTools.authNone'),
    bearer: $t('business.mcpTools.authBearer'),
    headers: $t('business.mcpTools.authHeaders')
  };
  return labels[value];
}

function checkStatusText(value: Api.Management.MCPServer['last_check_status']) {
  return value === 'success' ? $t('business.success') : $t('business.failed');
}

async function checkServer(server: Api.Management.MCPServer) {
  checkingID.value = server.id;
  checkError.value = '';
  checkResult.value = null;
  try {
    const { data, error } = await fetchCheckMCPServer(server.id);
    if (error) {
      checkError.value = $t('business.mcpTools.checkFailed');
      await loadData();
      return;
    }
    if (data) {
      checkResult.value = data;
      list.value = list.value.map(item => (item.id === data.server.id ? data.server : item));
    }
  } finally {
    checkingID.value = null;
  }
}

async function toggleEnabled(server: Api.Management.MCPServer) {
  const { error } = await fetchUpdateMCPServerStatus(server.id, !server.enabled);
  if (!error) {
    window.$message?.success(
      $t(server.enabled ? 'business.mcpTools.serverDisabled' : 'business.mcpTools.serverEnabled')
    );
    await loadData();
  }
}

function removeServer(server: Api.Management.MCPServer) {
  void (async () => {
    const { error } = await fetchDeleteMCPServer(server.id);
    if (!error) {
      window.$message?.success($t('business.mcpTools.serverDeleted'));
      await loadData();
    }
  })();
}
</script>

<template>
  <NSpace justify="end" class="mb-12px">
    <NButton quaternary type="primary" :loading="loading" @click="loadData">
      {{ $t('business.refresh') }}
    </NButton>
    <NButton v-if="canManage" type="primary" @click="openForm(null)">
      {{ $t('business.mcpTools.createServer') }}
    </NButton>
  </NSpace>
  <NAlert v-if="checkError" type="error" :bordered="false" class="mb-12px" closable @close="checkError = ''">
    {{ checkError }}
  </NAlert>
  <NDataTable
    class="tools-table"
    :columns="columns"
    :data="list"
    :loading="loading"
    :bordered="false"
    :scroll-x="1320"
    :pagination="{ pageSize: 15 }"
  />

  <ServerFormDrawer v-model:show="formVisible" :server="editingServer" @saved="loadData" />

  <NModal
    :show="Boolean(checkResult)"
    preset="card"
    class="w-720px"
    :title="$t('business.mcpTools.checkResultTitle', { name: checkResult?.server.name ?? '' })"
    @update:show="value => { if (!value) checkResult = null; }"
  >
    <NSpace vertical :size="12">
      <NSpace align="center">
        <NTag size="small" type="success" :bordered="false">{{ $t('business.success') }}</NTag>
        <NText depth="2">{{ $t('business.mcpTools.checkSuccess') }}</NText>
      </NSpace>
      <NDataTable
        :columns="checkToolColumns"
        :data="checkResult?.tools ?? []"
        size="small"
        :bordered="false"
        :row-key="(row: Api.Management.MCPServerTool) => row.name"
      />
      <NEmpty
        v-if="!checkResult?.tools.length"
        :description="$t('business.mcpTools.noAvailableTools')"
        size="small"
      />
    </NSpace>
  </NModal>
</template>

<style scoped>
/* 窄视口加宽 URL 和操作列后横向滚动；宽视口保持原有列宽和自动布局。 */
@media (max-width: 1023px) {
  .tools-table :deep(.n-data-table-table) {
    table-layout: fixed !important;
  }

  .tools-table :deep(.n-data-table-table col:nth-child(3)) {
    width: 360px !important;
    min-width: 360px !important;
  }

  .tools-table :deep(.n-data-table-table col:nth-child(9)) {
    width: 280px !important;
    min-width: 280px !important;
  }
}
</style>
