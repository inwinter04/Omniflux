<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue';
import { NButton, NDataTable, NDropdown, NModal, NSpace, NTag } from 'naive-ui';
import type { DataTableColumns, DropdownOption } from 'naive-ui';
import { fetchAssets, fetchUpdateAssetStatus } from '@/service/api';
import { formatTime, statusTagType, statusText } from '@/utils/admin-status';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import { assetManagePermission } from './asset-permissions';
import TemplateGrantsModal from '../prompt-templates/modules/template-grants-modal.vue';
import TemplateVersionsModal from '../prompt-templates/modules/template-versions-modal.vue';
import ExtensionAssetEditor from './extension-asset-editor.vue';

const props = defineProps<{ assetType: Api.Management.AssetType }>();

const { has } = usePermission();
const canManage = computed(() => has(assetManagePermission(props.assetType)));

const loading = ref(true);
const list = ref<Api.Management.Asset[]>([]);
const formVisible = ref(false);
const versionsVisible = ref(false);
const grantsVisible = ref(false);
const editingID = ref<string | null>(null);
const activeAsset = ref<Api.Management.Asset | null>(null);
const archiveTarget = ref<Api.Management.Asset | null>(null);

const subtypeColumnTitle = computed(() =>
  props.assetType === 'datasource'
    ? $t('business.assetExtension.datasourceKind')
    : props.assetType === 'knowledge_base'
      ? $t('business.assetExtension.retrievalBackend')
      : $t('business.assetExtension.pluginKind')
);

const subtypeLabels: Record<string, App.I18n.I18nKey> = {
  postgresql: 'business.assetExtension.subtypePostgresql',
  mysql: 'business.assetExtension.subtypeMysql',
  http_api: 'business.assetExtension.subtypeHttpApi',
  object_storage: 'business.assetExtension.subtypeObjectStorage',
  rest_service: 'business.assetExtension.subtypeRestService',
  external: 'business.assetExtension.subtypeExternal',
  tool: 'business.assetExtension.subtypeTool',
  model: 'business.assetExtension.subtypeModel',
  datasource: 'business.assetExtension.subtypeDatasource',
  knowledge: 'business.assetExtension.subtypeKnowledge',
  guardrail: 'business.assetExtension.subtypeGuardrail',
  route: 'business.assetExtension.subtypeRoute',
  observability: 'business.assetExtension.subtypeObservability',
  console_widget: 'business.assetExtension.subtypeConsoleWidget',
  theme: 'business.assetExtension.subtypeTheme'
};


const columns = computed<DataTableColumns<Api.Management.Asset>>(() => [
  {
    title: $t('business.name'),
    key: 'name',
    minWidth: 180,
    ellipsis: { tooltip: true }
  },
  {
    title: subtypeColumnTitle.value,
    key: 'subtype',
    width: 150,
    render: row => {
      if (!row.subtype) return '-';
      const key = subtypeLabels[row.subtype];
      return key ? $t(key) : row.subtype;
    }
  },
  {
    title: $t('business.current-version'),
    key: 'current_version',
    width: 150,
    render: row =>
      h(
        NSpace,
        { size: 6 },
        {
          default: () => [
            h(
              'span',
              row.current_version
                ? $t('business.versionValue', { version: row.current_version })
                : $t('business.not-enabled')
            ),
            row.has_draft
              ? h(
                  NTag,
                  { size: 'small', type: 'info', bordered: false },
                  { default: () => $t('business.has-unsaved-changes') }
                )
              : null
          ]
        }
      )
  },
  {
    title: $t('business.status'),
    key: 'status',
    width: 100,
    render: row =>
      h(
        NTag,
        { type: statusTagType(row.status), size: 'small', round: true },
        { default: () => statusText(row.status) }
      )
  },
  {
    title: $t('business.updated-at'),
    key: 'updated_at',
    width: 180,
    render: row => formatTime(row.updated_at)
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 220,
    fixed: 'right',
    render: row => {
      if (!canManage.value) {
        return h(
          NSpace,
          { size: 4 },
          {
            default: () => [
              h(
                NButton,
                { size: 'small', quaternary: true, type: 'primary', onClick: () => openAction('versions', row) },
                { default: () => $t('business.version') }
              ),
              h(
                NButton,
                { size: 'small', quaternary: true, type: 'primary', onClick: () => openAction('grants', row) },
                { default: () => $t('business.grants') }
              )
            ]
          }
        );
      }
      return h(
        NSpace,
        { size: 4 },
        {
          default: () => [
            h(
              NButton,
              { size: 'small', quaternary: true, type: 'primary', onClick: () => openForm(row.id) },
              { default: () => $t('business.configuration') }
            ),
            h(
              NDropdown,
              {
                trigger: 'click',
                options: rowMoreOptions(row),
                onSelect: key => handleRowMoreAction(key, row)
              },
              {
                default: () =>
                  h(NButton, { size: 'small', quaternary: true }, { default: () => $t('business.more') })
              }
            )
          ]
        }
      );
    }
  }
]);

onMounted(async () => {
  await loadData();
});

async function loadData() {
  loading.value = true;
  try {
    const { data, error } = await fetchAssets(props.assetType);
    if (!error && data) list.value = data;
  } finally {
    loading.value = false;
  }
}

function openForm(id: string | null) {
  editingID.value = id;
  formVisible.value = true;
}

function openAction(action: 'versions' | 'grants', asset: Api.Management.Asset) {
  activeAsset.value = asset;
  if (action === 'versions') versionsVisible.value = true;
  if (action === 'grants') grantsVisible.value = true;
}

function lifecycleOptions(asset: Api.Management.Asset): DropdownOption[] {
  const options: DropdownOption[] = [];
  if (asset.status === 'published') options.push({ label: $t('business.pause'), key: 'disabled' });
  if (asset.status === 'disabled') options.push({ label: $t('business.resume'), key: 'published' });
  if (asset.status !== 'archived') {
    options.push({
      label: $t('business.assetExtension.archiveAsset'),
      key: 'archived',
      props: { style: { color: '#d03050' } }
    });
  }
  return options;
}

function rowMoreOptions(asset: Api.Management.Asset): DropdownOption[] {
  const options: DropdownOption[] = [
    { label: $t('business.version'), key: 'versions' },
    { label: $t('business.grants'), key: 'grants' }
  ];
  const lifecycle = lifecycleOptions(asset);
  if (lifecycle.length > 0) {
    options.push({ type: 'divider', key: 'divider-lifecycle' }, ...lifecycle);
  }
  return options;
}

function handleRowMoreAction(key: string | number, asset: Api.Management.Asset) {
  if (key === 'versions' || key === 'grants') {
    openAction(key, asset);
    return;
  }
  void handleLifecycle(String(key), asset);
}

async function handleLifecycle(key: string, asset: Api.Management.Asset) {
  if (key === 'archived') {
    archiveTarget.value = asset;
    return;
  }
  const { error } = await fetchUpdateAssetStatus(asset.id, key as Api.Management.AssetStatus);
  if (!error) {
    window.$message?.success(
      key === 'disabled' ? $t('business.assetExtension.assetPaused') : $t('business.assetExtension.assetResumed')
    );
    await loadData();
  }
}

async function archiveAsset() {
  if (!archiveTarget.value) return;
  const { error } = await fetchUpdateAssetStatus(archiveTarget.value.id, 'archived');
  if (!error) {
    archiveTarget.value = null;
    window.$message?.success($t('business.assetExtension.assetArchived'));
    await loadData();
  }
}
</script>

<template>
  <NSpace justify="end" class="mb-12px">
    <NButton quaternary type="primary" :loading="loading" @click="loadData">
      {{ $t('business.refresh') }}
    </NButton>
    <NButton v-if="canManage" type="primary" @click="openForm(null)">
      {{ $t('business.assetExtension.createAsset') }}
    </NButton>
  </NSpace>
  <NDataTable
    :columns="columns"
    :data="list"
    :loading="loading"
    :bordered="false"
    :scroll-x="1120"
    :pagination="{ pageSize: 15 }"
  />

  <ExtensionAssetEditor v-model:show="formVisible" :asset-id="editingID" :asset-type="props.assetType" @saved="loadData" />
  <TemplateVersionsModal v-model:show="versionsVisible" :asset="activeAsset" @saved="loadData" />
  <TemplateGrantsModal v-model:show="grantsVisible" :asset="activeAsset" @saved="loadData" />
  <NModal
    :show="Boolean(archiveTarget)"
    preset="dialog"
    type="info"
    :title="$t('business.assetExtension.archiveThisAsset')"
    :positive-text="$t('business.assetExtension.confirmArchive')"
    :negative-text="$t('business.cancel')"
    @positive-click="archiveAsset"
    @update:show="
      value => {
        if (!value) archiveTarget = null;
      }
    "
  >
    {{ $t('business.assetExtension.archiveNotice') }}
  </NModal>
</template>
