<script setup lang="ts">
import { NDivider, NDynamicTags, NFormItemGi, NGrid, NInput, NInputNumber, NSelect, NSwitch } from 'naive-ui';
import { $t } from '@/locales';

const props = withDefaults(
  defineProps<{
    spec: Api.Management.PluginSpec;
    disabled?: boolean;
  }>(),
  { disabled: false }
);

const emit = defineEmits<{
  'update:spec': [value: Api.Management.PluginSpec];
}>();

const typeOptions = [
  { label: 'tool', value: 'tool' as const },
  { label: 'model', value: 'model' as const },
  { label: 'datasource', value: 'datasource' as const },
  { label: 'knowledge', value: 'knowledge' as const },
  { label: 'guardrail', value: 'guardrail' as const },
  { label: 'route', value: 'route' as const },
  { label: 'observability', value: 'observability' as const },
  { label: 'console_widget', value: 'console_widget' as const },
  { label: 'theme', value: 'theme' as const }
];
const runtimeOptions = [
  { label: 'external_http', value: 'external_http' as const },
  { label: 'mcp_server', value: 'mcp_server' as const }
];

function updateSpec(value: Partial<Api.Management.PluginSpec>) {
  emit('update:spec', { ...props.spec, ...value });
}

function updateRuntime(field: keyof Api.Management.PluginSpec['runtime'], value: string | number | null) {
  const runtime: Api.Management.PluginSpec['runtime'] = { ...props.spec.runtime };
  if (field === 'type') runtime.type = value === 'mcp_server' ? 'mcp_server' : 'external_http';
  if (field === 'endpoint') runtime.endpoint = value === null ? '' : String(value);
  if (field === 'timeout_seconds') runtime.timeout_seconds = Number(value ?? 5);
  updateSpec({ runtime });
}

function updateSecurity<K extends keyof Api.Management.PluginSpec['security']>(field: K, value: Api.Management.PluginSpec['security'][K]) {
  updateSpec({ security: { ...props.spec.security, [field]: value } });
}

function updateMetering<K extends keyof Api.Management.PluginSpec['metering']>(field: K, value: Api.Management.PluginSpec['metering'][K]) {
  updateSpec({ metering: { ...props.spec.metering, [field]: value } });
}

function updateAudit<K extends keyof Api.Management.PluginSpec['audit']>(field: K, value: boolean) {
  updateSpec({ audit: { ...props.spec.audit, [field]: value } });
}

function updateOptionalText(
  section: 'security' | 'metering',
  field: 'signed_by' | 'license' | 'metric' | 'cost_center',
  value: string
) {
  if (section === 'security') updateSecurity(field as 'signed_by' | 'license', value || undefined);
  else updateMetering(field as 'metric' | 'cost_center', value || undefined);
}
</script>

<template>
  <NGrid cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.pluginKind')" required>
      <NSelect :value="spec.type" :options="typeOptions" :disabled="disabled" @update:value="value => updateSpec({ type: value })" />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.runtimeKind')" required>
      <NSelect
        :value="spec.runtime.type"
        :options="runtimeOptions"
        :disabled="disabled"
        @update:value="value => updateRuntime('type', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.endpoint')" required>
      <NInput
        :value="spec.runtime.endpoint"
        placeholder="https://"
        :disabled="disabled"
        @update:value="value => updateRuntime('endpoint', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.timeoutSeconds')" required>
      <NInputNumber
        :value="spec.runtime.timeout_seconds"
        :min="1"
        :max="60"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateRuntime('timeout_seconds', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NFormItem :label="$t('business.assetExtension.capabilities')">
    <NDynamicTags :value="spec.capabilities" :disabled="disabled" @update:value="(value: string[]) => updateSpec({ capabilities: value })" />
  </NFormItem>

  <NDivider title-placement="left">{{ $t('business.assetExtension.pluginPermissions') }}</NDivider>
  <NFormItem :label="$t('business.assetExtension.allowProjects')">
    <NDynamicTags :value="spec.permissions.allow_projects" :disabled="disabled" @update:value="(value: string[]) => updateSpec({ permissions: { ...spec.permissions, allow_projects: value } })" />
  </NFormItem>
  <NFormItem :label="$t('business.assetExtension.denyActions')">
    <NDynamicTags :value="spec.permissions.deny_actions" :disabled="disabled" @update:value="(value: string[]) => updateSpec({ permissions: { ...spec.permissions, deny_actions: value } })" />
  </NFormItem>

  <NDivider title-placement="left">{{ $t('business.assetExtension.security') }}</NDivider>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.signedBy')">
      <NInput
        :value="spec.security.signed_by ?? ''"
        :disabled="disabled"
        @update:value="value => updateOptionalText('security', 'signed_by', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.scanRequired')">
      <NSwitch
        :value="spec.security.scan_required"
        :disabled="disabled"
        :aria-label="$t('business.ui.pluginScanRequiredAria')"
        @update:value="value => updateSecurity('scan_required', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.license')" required>
      <NInput
        :value="spec.security.license ?? ''"
        :disabled="disabled"
        @update:value="value => updateOptionalText('security', 'license', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.metering') }}</NDivider>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.billable')">
      <NSwitch
        :value="spec.metering.billable"
        :disabled="disabled"
        :aria-label="$t('business.ui.pluginBillableAria')"
        @update:value="value => updateMetering('billable', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.metric')">
      <NInput
        :value="spec.metering.metric ?? ''"
        :disabled="disabled"
        @update:value="value => updateOptionalText('metering', 'metric', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.costCenter')">
      <NInput
        :value="spec.metering.cost_center ?? ''"
        :disabled="disabled"
        @update:value="value => updateOptionalText('metering', 'cost_center', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.audit') }}</NDivider>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.logInvocations')">
      <NSwitch :value="spec.audit.log_invocations" :disabled="disabled" @update:value="value => updateAudit('log_invocations', value)" />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.logParameters')">
      <NSwitch :value="spec.audit.log_parameters" :disabled="disabled" @update:value="value => updateAudit('log_parameters', value)" />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.logResults')">
      <NSwitch :value="spec.audit.log_results" :disabled="disabled" @update:value="value => updateAudit('log_results', value)" />
    </NFormItemGi>
  </NGrid>
</template>
