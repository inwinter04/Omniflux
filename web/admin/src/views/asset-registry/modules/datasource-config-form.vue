<script setup lang="ts">
import { computed } from 'vue';
import { NDivider, NDynamicTags, NFormItemGi, NGrid, NInput, NInputNumber, NSelect, NSwitch } from 'naive-ui';
import { $t } from '@/locales';
import AssetGovernanceFields from './asset-governance-fields.vue';

const props = withDefaults(
  defineProps<{
    spec: Api.Management.DataSourceSpec;
    disabled?: boolean;
  }>(),
  { disabled: false }
);

const emit = defineEmits<{
  'update:spec': [value: Api.Management.DataSourceSpec];
}>();

const typeOptions = computed(() => [
  { label: 'PostgreSQL', value: 'postgresql' },
  { label: 'MySQL', value: 'mysql' },
  { label: $t('business.assetExtension.httpApi'), value: 'http_api' },
  { label: $t('business.assetExtension.objectStorage'), value: 'object_storage' },
  { label: $t('business.assetExtension.restService'), value: 'rest_service' }
]);
const modeOptions = computed(() => [
  { label: $t('business.assetExtension.readonly'), value: 'readonly' },
  { label: $t('business.assetExtension.readwrite'), value: 'readwrite' }
]);
const usesDatabase = computed(() => props.spec.type === 'postgresql' || props.spec.type === 'mysql');

function updateSpec(value: Partial<Api.Management.DataSourceSpec>) {
  emit('update:spec', { ...props.spec, ...value });
}

function updateConnection(field: keyof Api.Management.DataSourceSpec['connection'], value: string | number | null) {
  const connection: Api.Management.DataSourceSpec['connection'] = { ...props.spec.connection };
  if (value === null || value === '') {
    const remainingConnection = Object.fromEntries(
      Object.entries(connection).filter(([key]) => key !== field)
    ) as Api.Management.DataSourceSpec['connection'];
    updateSpec({ connection: remainingConnection });
    return;
  }
  if (field === 'port') connection.port = Number(value);
  if (field === 'host') connection.host = String(value);
  if (field === 'database') connection.database = String(value);
  if (field === 'username') connection.username = String(value);
  if (field === 'base_url') connection.base_url = String(value);
  if (field === 'bucket') connection.bucket = String(value);
  updateSpec({ connection });
}

function changeType(value: Api.Management.DataSourceSpec['type']) {
  updateSpec({ type: value, connection: {} });
}
</script>

<template>
  <NGrid cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.datasourceKind')" required>
      <NSelect :value="spec.type" :options="typeOptions" :disabled="disabled" @update:value="changeType" />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.accessMode')" required>
      <NSelect
        :value="spec.mode"
        :options="modeOptions"
        :disabled="disabled"
        @update:value="value => updateSpec({ mode: value })"
      />
    </NFormItemGi>
  </NGrid>

  <NGrid v-if="usesDatabase" cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.host')" required>
      <NInput
        :value="spec.connection.host ?? ''"
        :disabled="disabled"
        @update:value="value => updateConnection('host', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.port')" required>
      <NInputNumber
        :value="spec.connection.port ?? null"
        :min="1"
        :max="65535"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateConnection('port', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.database')" required>
      <NInput
        :value="spec.connection.database ?? ''"
        :disabled="disabled"
        @update:value="value => updateConnection('database', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.username')">
      <NInput
        :value="spec.connection.username ?? ''"
        :disabled="disabled"
        @update:value="value => updateConnection('username', value)"
      />
    </NFormItemGi>
  </NGrid>
  <NGrid v-else cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.baseUrl')" required>
      <NInput
        :value="spec.connection.base_url ?? ''"
        placeholder="https://"
        :disabled="disabled"
        @update:value="(value: string) => updateConnection('base_url', value)"
      />
    </NFormItemGi>
    <NFormItemGi v-if="spec.type === 'object_storage'" :label="$t('business.assetExtension.bucket')">
      <NInput
        :value="spec.connection.bucket ?? ''"
        :disabled="disabled"
        @update:value="(value: string) => updateConnection('bucket', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NFormItem :label="$t('business.assetExtension.exposedTables')">
    <NDynamicTags
      :value="spec.exposed_tables ?? []"
      :disabled="disabled"
      @update:value="(value: string[]) => updateSpec({ exposed_tables: value })"
    />
  </NFormItem>

  <NDivider title-placement="left">{{ $t('business.assetExtension.queryPolicy') }}</NDivider>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.allowSelectOnly')">
      <NSwitch
        :value="spec.query_policy.allow_select_only"
        :disabled="disabled"
        :aria-label="$t('business.ui.datasourceAllowSelectOnlyAria')"
        @update:value="value => updateSpec({ query_policy: { ...spec.query_policy, allow_select_only: value } })"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.maxRows')">
      <NInputNumber
        :value="spec.query_policy.max_rows"
        :min="1"
        :max="10000"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateSpec({ query_policy: { ...spec.query_policy, max_rows: value ?? 100 } })"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.timeoutSeconds')">
      <NInputNumber
        :value="spec.query_policy.timeout_seconds"
        :min="1"
        :max="60"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateSpec({ query_policy: { ...spec.query_policy, timeout_seconds: value ?? 5 } })"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.governance') }}</NDivider>
  <AssetGovernanceFields :governance="spec.governance" :disabled="disabled" @update="value => updateSpec({ governance: value })" />
</template>
