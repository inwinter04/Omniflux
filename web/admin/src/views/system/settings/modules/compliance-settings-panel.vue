<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import { fetchCompliancePolicy, fetchUpdateCompliancePolicy } from '@/service/api';

defineOptions({ name: 'ComplianceSettingsPanel' });

const { has } = usePermission();
const canManage = computed(() => has('org:manage'));
const loading = ref(false);
const saving = ref(false);
const loaded = ref(false);
const policy = reactive<Api.Management.UpdateCompliancePolicyParams>({
  payload_capture_enabled: false,
  pii_redaction_enabled: true,
  max_payload_bytes: 16384,
  retention_days: 30
});

async function load() {
  loading.value = true;
  try {
    const { data, error } = await fetchCompliancePolicy();
    if (!error && data) {
      Object.assign(policy, data);
      loaded.value = true;
    }
  } finally {
    loading.value = false;
  }
}

async function save() {
  saving.value = true;
  try {
    // 只提交可编辑的四个字段：接口返回的 updated_by / updated_at 不属于更新参数，后端会拒绝未知字段。
    const { data, error } = await fetchUpdateCompliancePolicy({
      payload_capture_enabled: policy.payload_capture_enabled,
      pii_redaction_enabled: policy.pii_redaction_enabled,
      max_payload_bytes: policy.max_payload_bytes,
      retention_days: policy.retention_days
    });
    if (!error && data) {
      Object.assign(policy, data);
      window.$message?.success($t('business.compliance-saved'));
    }
  } finally {
    saving.value = false;
  }
}

onMounted(load);
</script>

<template>
  <NCard :bordered="false" class="card-wrapper">
    <template #header>
      <div>
        <div class="text-16px font-semibold">{{ $t('business.compliance-settings-title') }}</div>
        <NText depth="3" class="mt-4px block text-12px">{{ $t('business.compliance-settings-description') }}</NText>
      </div>
    </template>
    <NSpin :show="loading">
      <NAlert type="info" :bordered="false" class="mb-18px">{{ $t('business.compliance-privacy-notice') }}</NAlert>
      <NGrid cols="1 s:2" responsive="screen" :x-gap="16" :y-gap="16">
        <NGi>
          <div class="policy-card">
            <div>
              <div class="font-medium">{{ $t('business.compliance-capture-enabled') }}</div>
              <NText depth="3" class="mt-6px block text-12px">{{ $t('business.compliance-capture-hint') }}</NText>
            </div>
            <NSwitch v-model:value="policy.payload_capture_enabled" :disabled="!canManage" />
          </div>
        </NGi>
        <NGi>
          <div class="policy-card">
            <div>
              <div class="font-medium">{{ $t('business.compliance-redaction-enabled') }}</div>
              <NText depth="3" class="mt-6px block text-12px">{{ $t('business.compliance-redaction-hint') }}</NText>
            </div>
            <NSwitch v-model:value="policy.pii_redaction_enabled" :disabled="!canManage" />
          </div>
        </NGi>
        <NGi>
          <NFormItem :label="$t('business.compliance-max-payload-bytes')">
            <NInputNumber v-model:value="policy.max_payload_bytes" :min="512" :max="1048576" :step="512" :disabled="!canManage" class="w-full">
              <template #suffix>Bytes</template>
            </NInputNumber>
          </NFormItem>
        </NGi>
        <NGi>
          <NFormItem :label="$t('business.compliance-retention-days')">
            <NInputNumber v-model:value="policy.retention_days" :min="1" :max="3650" :disabled="!canManage" class="w-full">
              <template #suffix>{{ $t('business.days-unit') }}</template>
            </NInputNumber>
          </NFormItem>
        </NGi>
      </NGrid>
      <div class="mt-18px flex justify-end">
        <NButton type="primary" :loading="saving" :disabled="!loaded || !canManage" @click="save">{{ $t('common.update') }}</NButton>
      </div>
    </NSpin>
  </NCard>
</template>

<style scoped>
.policy-card {
  display: flex;
  min-height: 88px;
  align-items: center;
  justify-content: space-between;
  gap: 20px;
  padding: 16px 18px;
  border: 1px solid rgb(148 163 184 / 18%);
  border-radius: 10px;
  background: rgb(148 163 184 / 5%);
}
</style>
