<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import {
  NAlert,
  NButton,
  NCheckbox,
  NDivider,
  NForm,
  NFormItem,
  NFormItemGi,
  NGrid,
  NDrawer,
  NDrawerContent,
  NInput,
  NSpace,
  NSpin,
  NTag
} from 'naive-ui';
import {
  fetchAssetDetail,
  fetchCreateAsset,
  fetchTestAssetConnection,
  fetchUpdateAsset,
  fetchUpdateAssetSecrets
} from '@/service/api';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import { assetManagePermission } from './asset-permissions';
import {
  createExtensionSpec,
  extensionSecretFields,
  isDataSourceSpec,
  isKnowledgeBaseSpec,
  isPluginSpec,
  type ExtensionSpec
} from './extension-asset-types';
import DataSourceConfigForm from './datasource-config-form.vue';
import KnowledgeBaseConfigForm from './knowledge-base-config-form.vue';
import PluginConfigForm from './plugin-config-form.vue';

const props = defineProps<{
  show: boolean;
  assetId: string | null;
  assetType: Api.Management.AssetType;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  saved: [];
}>();

const { has } = usePermission();
const canManage = computed(() => has(assetManagePermission(props.assetType)));
const editing = computed(() => Boolean(props.assetId));
const loading = ref(false);
const saving = ref(false);
const testing = ref(false);
const testResult = ref<Api.Management.AssetConnectionTestResult | null>(null);
const detail = ref<Api.Management.AssetDetail<ExtensionSpec> | null>(null);
const readonly = computed(() => detail.value?.status === 'archived');
const secretFields = ref<string[]>([]);
const secretValues = ref<Record<string, string | null>>({});
const form = ref({
  name: '',
  description: '',
  spec: createExtensionSpec(props.assetType)
});

const datasourceSpec = computed({
  get: () => (isDataSourceSpec(form.value.spec) ? form.value.spec : (createExtensionSpec('datasource') as Api.Management.DataSourceSpec)),
  set: value => {
    if (props.assetType === 'datasource') form.value.spec = value;
  }
});
const knowledgeBaseSpec = computed({
  get: () =>
    isKnowledgeBaseSpec(form.value.spec)
      ? form.value.spec
      : (createExtensionSpec('knowledge_base') as Api.Management.KnowledgeBaseSpec),
  set: value => {
    if (props.assetType === 'knowledge_base') form.value.spec = value;
  }
});
const pluginSpec = computed({
  get: () => (isPluginSpec(form.value.spec) ? form.value.spec : (createExtensionSpec('plugin') as Api.Management.PluginSpec)),
  set: value => {
    if (props.assetType === 'plugin') form.value.spec = value;
  }
});

const secretItems = computed(() =>
  extensionSecretFields(props.assetType).map(field => ({
    field,
    label:
      field === 'password'
        ? $t('business.assetExtension.password')
        : field === 'api_key'
          ? $t('business.assetExtension.apiKey')
          : $t('business.assetExtension.token'),
    value: secretValues.value[field] ?? '',
    saved: secretFields.value.includes(field)
  }))
);

const drawerTitle = computed(() => {
  if (editing.value) return $t('business.assetExtension.editAsset');
  return props.assetType === 'datasource'
    ? $t('business.assetExtension.createDatasource')
    : props.assetType === 'knowledge_base'
      ? $t('business.assetExtension.createKnowledgeBase')
      : $t('business.assetExtension.createPlugin');
});

watch(
  () => props.show,
  visible => {
    if (visible) void initialize();
    else loading.value = false;
  }
);

async function initialize() {
  const assetId = props.assetId;
  const generation = assetId ?? 'new';
  loading.value = true;
  detail.value = null;
  testResult.value = null;
  secretFields.value = [];
  resetForm();
  if (!assetId) {
    loading.value = false;
    return;
  }
  try {
    const { data, error } = await fetchAssetDetail<ExtensionSpec>(assetId);
    if (error || !data || generation !== (props.assetId ?? 'new')) return;
    detail.value = data;
    secretFields.value = data.secret_fields ?? [];
    form.value = {
      name: data.name,
      description: data.description,
      spec: data.spec
    };
  } finally {
    if (generation === (props.assetId ?? 'new')) loading.value = false;
  }
}

function resetForm() {
  form.value = {
    name: '',
    description: '',
    spec: createExtensionSpec(props.assetType)
  };
  secretValues.value = Object.fromEntries(extensionSecretFields(props.assetType).map(field => [field, null]));
}

function updateSecret(field: string, value: string | null) {
  secretValues.value[field] = value;
}

function secretPayload(): Record<string, string> | null {
  const secrets: Record<string, string> = {};
  for (const field of extensionSecretFields(props.assetType)) {
    const value = secretValues.value[field];
    if (value !== null && value !== undefined) secrets[field] = value;
  }
  return Object.keys(secrets).length > 0 ? secrets : null;
}

async function save() {
  if (!canManage.value || readonly.value) return;
  if (!form.value.name.trim()) {
    window.$message?.warning($t('business.enter-an-asset-name'));
    return;
  }
  if (!form.value.spec.description.trim()) {
    window.$message?.warning($t('business.assetExtension.configDescriptionRequired'));
    return;
  }
  const generation = props.assetId ?? 'new';
  saving.value = true;
  try {
    const params: Api.Management.CreateAssetParams<ExtensionSpec> = {
      asset_type: props.assetType,
      name: form.value.name.trim(),
      description: form.value.description.trim(),
      spec: form.value.spec
    };
    let savedAssetId: string;
    if (props.assetId) {
      const response = await fetchUpdateAsset(props.assetId, { ...params, expected_version: detail.value?.latest_version ?? 0 });
      if (response.error || !response.data || generation !== props.assetId) return;
      savedAssetId = props.assetId;
    } else {
      const response = await fetchCreateAsset(params);
      if (response.error || !response.data || generation !== 'new') return;
      savedAssetId = response.data.id;
    }
    const secrets = secretPayload();
    let secretError = false;
    if (secrets) {
      const secretResponse = await fetchUpdateAssetSecrets(savedAssetId, { secrets });
      secretError = Boolean(secretResponse.error);
      if (!secretError && secretResponse.data) secretFields.value = secretResponse.data.secret_fields;
    }

    if (secretError) {
      window.$message?.warning($t('business.assetExtension.savedButSecretsFailed'));
    } else {
      window.$message?.success(
        editing.value ? $t('business.assetExtension.assetDraftSaved') : $t('business.assetExtension.assetCreated')
      );
    }
    emit('saved');
    emit('update:show', false);
  } finally {
    saving.value = false;
  }
}

async function testConnection() {
  if (!props.assetId || testing.value) return;
  testing.value = true;
  testResult.value = null;
  try {
    const { data } = await fetchTestAssetConnection(props.assetId);
    testResult.value = data ?? null;
  } finally {
    testing.value = false;
  }
}
</script>

<template>
  <NDrawer
    :show="props.show"
    width="720"
    :auto-focus="false"
    :close-on-esc="!readonly"
    :mask-closable="false"
    @update:show="value => emit('update:show', value)"
  >
    <NDrawerContent :title="drawerTitle" closable>
      <NSpin :show="loading">
        <NAlert v-if="readonly" type="info" ::bordered="false" class="mb-16px">
          {{ $t('business.assetExtension.archivedNotice') }}
        </NAlert>
        <NForm label-placement="top" :disabled="readonly || !canManage">
          <NGrid cols="1 640:2" :x-gap="16">
            <NFormItemGi :label="$t('business.name')" required>
              <NInput v-model:value="form.name" maxlength="120" />
            </NFormItemGi>
            <NFormItemGi :label="$t('business.usage-description')">
              <NInput v-model:value="form.description" maxlength="2000" />
            </NFormItemGi>
          </NGrid>

          <NDivider title-placement="left">{{ $t('business.assetExtension.configSection') }}</NDivider>
          <NFormItem :label="$t('business.assetExtension.configDescription')" required>
            <NInput
              :value="form.spec.description"
              maxlength="2000"
              @update:value="value => (form.spec.description = value)"
            />
          </NFormItem>

          <DataSourceConfigForm v-if="props.assetType === 'datasource'" v-model:spec="datasourceSpec" />
          <KnowledgeBaseConfigForm
            v-else-if="props.assetType === 'knowledge_base'"
            v-model:spec="knowledgeBaseSpec"
            :disabled="readonly || !canManage"
          />
          <PluginConfigForm v-else v-model:spec="pluginSpec" :disabled="readonly || !canManage" />

          <NDivider title-placement="left">{{ $t('business.assetExtension.secretSection') }}</NDivider>
          <NSpace v-if="secretFields.length > 0" class="mb-12px">
            <NTag v-for="field in secretFields" :key="field" size="small" :bordered="false">{{ field }}</NTag>
          </NSpace>
          <NAlert type="info" ::bordered="false" class="mb-12px">
            {{ $t('business.assetExtension.secretNotice') }}
          </NAlert>
          <NGrid cols="1 640:2" :x-gap="16">
            <NFormItemGi
              v-for="item in secretItems"
              :key="item.field"
              :label="item.label"
            >
              <NSpace vertical class="w-full" :size="4">
                <NInput
                  type="password"
                  show-password-on="click"
                  :value="item.value"
                  clearable
                  :placeholder="$t('business.assetExtension.secretPreserve')"
                  :disabled="readonly || !canManage"
                  @update:value="(value: string) => updateSecret(item.field, value)"
                />
                <NCheckbox
                  v-if="item.saved"
                  :checked="secretValues[item.field] === ''"
                  :disabled="readonly || !canManage"
                  @update:checked="checked => updateSecret(item.field, checked ? '' : null)"
                >
                  {{ $t('business.assetExtension.clearSecret') }}
                </NCheckbox>
              </NSpace>
            </NFormItemGi>
          </NGrid>
        </NForm>

        <template v-if="props.assetType === 'datasource' && props.assetId">
          <NDivider title-placement="left">{{ $t('business.assetExtension.connectionTest') }}</NDivider>
          <NSpace align="center">
            <NButton
              type="primary"
              secondary
              :loading="testing"
              :disabled="readonly || !canManage"
              @click="testConnection"
            >
              {{ $t('business.assetExtension.testConnection') }}
            </NButton>
            <NTag
              v-if="testResult && !testResult.supported"
              size="small"
              type="warning"
              :bordered="false"
            >
              {{ $t('business.assetExtension.testUnsupported') }}
            </NTag>
            <NTag
              v-else-if="testResult?.reachable"
              size="small"
              type="success"
              :bordered="false"
            >
              {{ $t('business.assetExtension.testReachable', { status: testResult.status_code ?? '' }) }}
            </NTag>
            <NTag v-else-if="testResult" size="small" type="error" :bordered="false">
              {{ testResult.detail || $t('business.assetExtension.testUnreachable') }}
            </NTag>
          </NSpace>
        </template>
      </NSpin>

      <template #footer>
        <NSpace justify="end">
          <NButton @click="emit('update:show', false)">{{ $t('business.cancel') }}</NButton>
          <NButton
            type="primary"
            :loading="saving"
            :disabled="loading || readonly || !canManage"
            @click="save"
          >
            {{ editing ? $t('business.assetExtension.saveDraft') : $t('business.assetExtension.createAsset') }}
          </NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>
</template>
