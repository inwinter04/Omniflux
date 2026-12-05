<script setup lang="ts">
import { computed, ref } from 'vue';
import {
  NButton,
  NCard,
  NDataTable,
  NEmpty,
  NForm,
  NFormItem,
  NInput,
  NMenu,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  NText
} from 'naive-ui';
import type { DataTableColumns, MenuOption } from 'naive-ui';
import { fetchInvokePlatformPlugin } from '@/service/api';
import { $t, getLocale } from '@/locales';

defineOptions({ name: 'PluginUIExtensions' });

const props = defineProps<{
  pluginId: string;
  extensions: Api.Management.PlatformPluginUIExtension[];
}>();

const sortedExtensions = computed(() =>
  [...props.extensions].sort((left, right) => left.order - right.order || left.slot.localeCompare(right.slot))
);

const formValues = ref<Record<string, Record<string, any>>>({});
const menuSelection = ref<Record<string, string>>({});
const actionBusy = ref<Record<string, boolean>>({});
const actionOutput = ref<Record<string, unknown>>({});

for (const extension of props.extensions) {
  if (extension.type !== 'form') continue;
  formValues.value[extension.slot] = {};
  const formProps = (extension.props ?? {}) as Record<string, unknown>;
  for (const field of propArray(formProps.fields)) {
    const key = String(field.key ?? '');
    if (key) formValues.value[extension.slot][key] = field.type === 'switch' ? false : '';
  }
}

function propObject(extension: Api.Management.PlatformPluginUIExtension) {
  return (extension.props ?? {}) as Record<string, unknown>;
}

function propArray(value: unknown) {
  return Array.isArray(value) ? value.filter(item => item !== null && typeof item === 'object') : [];
}

function isLocalizedText(value: unknown): value is Record<string, string> {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  return (
    typeof record.default === 'string' &&
    Object.keys(record).some(key => key !== 'default') &&
    Object.values(record).every(item => typeof item === 'string')
  );
}

function localizedText(value: unknown, fallback = '') {
  if (typeof value === 'string') return value;
  if (!isLocalizedText(value)) return fallback;

  const locale = getLocale().toLowerCase();
  for (const [key, text] of Object.entries(value)) {
    if (key !== 'default' && key.toLowerCase() === locale) return text;
  }
  return value.default;
}

function extensionTypeText(type: Api.Management.PlatformPluginUIExtension['type']) {
  switch (type) {
    case 'page':
      return $t('business.plugin.extensionTypePage');
    case 'panel':
      return $t('business.plugin.extensionTypePanel');
    case 'form':
      return $t('business.plugin.extensionTypeForm');
    case 'table':
      return $t('business.plugin.extensionTypeTable');
    case 'action':
      return $t('business.plugin.extensionTypeAction');
    case 'menu':
      return $t('business.plugin.extensionTypeMenu');
    default:
      return type;
  }
}

function extensionComponentText(component: string) {
  switch (component) {
    case 'builtin-page':
      return $t('business.plugin.extensionComponentPage');
    case 'builtin-panel':
      return $t('business.plugin.extensionComponentPanel');
    case 'builtin-form':
      return $t('business.plugin.extensionComponentForm');
    case 'builtin-table':
      return $t('business.plugin.extensionComponentTable');
    case 'builtin-action':
      return $t('business.plugin.extensionComponentAction');
    case 'builtin-menu':
      return $t('business.plugin.extensionComponentMenu');
    default:
      return component;
  }
}

function extensionSlotText(slot: string) {
  return slot === 'plugin.detail' ? $t('business.plugin.extensionSlotPluginDetail') : slot;
}

function formFields(extension: Api.Management.PlatformPluginUIExtension) {
  return propArray(propObject(extension).fields) as Array<Record<string, unknown>>;
}

function tableColumns(extension: Api.Management.PlatformPluginUIExtension): DataTableColumns<Record<string, unknown>> {
  const columns = propArray(propObject(extension).columns) as Array<Record<string, unknown>>;
  return columns.map(column => ({
    key: String(column.key ?? ''),
    title: localizedText(column.title, String(column.key ?? '')),
    minWidth: 120
  }));
}

function tableRows(extension: Api.Management.PlatformPluginUIExtension) {
  const rows = propArray(propObject(extension).rows) as Array<Record<string, unknown>>;
  return rows.map(row => {
    const localizedRow: Record<string, unknown> = {};
    for (const [key, value] of Object.entries(row)) {
      localizedRow[key] = isLocalizedText(value) ? localizedText(value) : value;
    }
    return localizedRow;
  });
}

function menuOptions(extension: Api.Management.PlatformPluginUIExtension): MenuOption[] {
  return propArray(propObject(extension).items).map(item => ({
    key: String(item.key ?? ''),
    label: localizedText(item.label, String(item.key ?? '')),
    to: typeof item.to === 'string' ? item.to : undefined
  }));
}

function fieldPlaceholder(field: Record<string, unknown>) {
  return localizedText(field.placeholder, $t('business.plugin.extensionNoPlaceholder'));
}

function fieldOptions(field: Record<string, unknown>) {
  return propArray(field.options).map(option => ({
    label: localizedText(option.label, String(option.value ?? '')),
    value: option.value ?? ''
  }));
}

async function runAction(extension: Api.Management.PlatformPluginUIExtension) {
  actionBusy.value[extension.slot] = true;
  try {
    const input = propObject(extension).input ?? {};
    const { data } = await fetchInvokePlatformPlugin(props.pluginId, { input });
    actionOutput.value[extension.slot] = data?.output ?? null;
    window.$message?.success($t('business.plugin.extensionActionCompleted'));
  } finally {
    actionBusy.value[extension.slot] = false;
  }
}

function formatOutput(value: unknown) {
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}
</script>

<template>
  <div class="mt-16px">
    <NText depth="3" class="mb-8px block text-14px font-medium">{{ $t('business.plugin.extensionTitle') }}</NText>
      <NEmpty
        v-if="sortedExtensions.length === 0"
        :description="$t('business.plugin.extensionEmpty')"
      />
      <NSpace v-else vertical :size="12">
        <NCard
          v-for="extension in sortedExtensions"
          :key="`${extension.slot}-${extension.component}`"
          size="small"
          :title="localizedText(extension.title)"
          :bordered="true"
        >
          <template #header-extra>
            <NSpace :size="6">
              <NTag size="small" round type="info">{{ extensionTypeText(extension.type) }}</NTag>
              <NTag size="small" round>{{ extensionComponentText(extension.component) }}</NTag>
            </NSpace>
          </template>

          <NText v-if="localizedText(extension.description)" depth="3" class="mb-8px block text-12px">
            {{ localizedText(extension.description) }}
          </NText>
          <NText depth="3" class="mb-12px block text-12px">
            {{ $t('business.plugin.extensionSlot') }}: {{ extensionSlotText(extension.slot) }}
          </NText>

          <template v-if="extension.type === 'page' || extension.type === 'panel'">
            <NText>{{ localizedText(extension.props?.text, $t('business.plugin.extensionNoContent')) }}</NText>
          </template>

          <NForm v-else-if="extension.type === 'form'" label-placement="top">
            <NFormItem
              v-for="field in formFields(extension)"
              :key="String(field.key ?? '')"
              :label="localizedText(field.label, String(field.key ?? ''))"
            >
              <NSwitch
                v-if="field.type === 'switch'"
                v-model:value="formValues[extension.slot][String(field.key ?? '')]"
              />
              <NSelect
                v-else-if="field.type === 'select'"
                v-model:value="formValues[extension.slot][String(field.key ?? '')]"
                :options="fieldOptions(field)"
                :placeholder="fieldPlaceholder(field)"
              />
              <NInput
                v-else-if="field.type === 'textarea'"
                v-model:value="formValues[extension.slot][String(field.key ?? '')]"
                type="textarea"
                :placeholder="fieldPlaceholder(field)"
              />
              <NInput
                v-else
                v-model:value="formValues[extension.slot][String(field.key ?? '')]"
                :placeholder="fieldPlaceholder(field)"
              />
            </NFormItem>
          </NForm>

          <NDataTable
            v-else-if="extension.type === 'table'"
            size="small"
            :columns="tableColumns(extension)"
            :data="tableRows(extension)"
            :bordered="false"
          />

          <div v-else-if="extension.type === 'action'" class="flex flex-col gap-8px">
            <NButton
              type="primary"
              :loading="actionBusy[extension.slot] === true"
              @click="runAction(extension)"
            >
              {{ localizedText(extension.props?.button_text, localizedText(extension.title)) }}
            </NButton>
            <NInput
              v-if="actionOutput[extension.slot] !== undefined"
              :value="formatOutput(actionOutput[extension.slot])"
              type="textarea"
              readonly
              :autosize="{ minRows: 3, maxRows: 10 }"
            />
          </div>

          <NMenu
            v-else-if="extension.type === 'menu'"
            v-model:value="menuSelection[extension.slot]"
            mode="horizontal"
            :options="menuOptions(extension)"
          />
        </NCard>
      </NSpace>
  </div>

</template>

<style scoped></style>

