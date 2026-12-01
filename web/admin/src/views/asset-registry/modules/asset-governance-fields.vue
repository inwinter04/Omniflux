<script setup lang="ts">
import { NFormItemGi, NGrid, NInput, NInputNumber } from 'naive-ui';
import { $t } from '@/locales';

const props = defineProps<{
  governance: Api.Management.AssetGovernance;
  disabled?: boolean;
}>();

const emit = defineEmits<{
  update: [value: Api.Management.AssetGovernance];
}>();

function update(field: keyof Api.Management.AssetGovernance, value: string | number | null) {
  const governance: Api.Management.AssetGovernance = { ...props.governance };
  if (value === null || value === '') {
    delete governance[field];
    emit('update', governance);
    return;
  }
  if (field === 'data_classification') governance.data_classification = String(value);
  if (field === 'region') governance.region = String(value);
  if (field === 'retention_days') governance.retention_days = Number(value);
  emit('update', governance);
}
</script>

<template>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.dataClassification')" required>
      <NInput
        :value="props.governance?.data_classification ?? ''"
        maxlength="100"
        :disabled="disabled"
        @update:value="value => update('data_classification', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.region')" required>
      <NInput
        :value="props.governance?.region ?? ''"
        maxlength="100"
        :disabled="disabled"
        @update:value="value => update('region', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.retentionDays')" required>
      <NInputNumber
        :value="props.governance?.retention_days ?? null"
        :min="0"
        class="w-full"
        :disabled="disabled"
        @update:value="value => update('retention_days', value)"
      />
    </NFormItemGi>
  </NGrid>
</template>
