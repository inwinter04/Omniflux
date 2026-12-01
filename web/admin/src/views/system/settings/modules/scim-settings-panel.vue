<template>
  <NCard :bordered="false" class="card-wrapper">
    <template #header>
      <div>
        <div class="text-16px font-semibold">{{ $t('business.samlScim.scim-settings-title') }}</div>
        <NText depth="3" class="mt-4px block text-12px">{{ $t('business.samlScim.scim-settings-description') }}</NText>
      </div>
    </template>
    <template #header-extra>
      <NSpace>
        <NButton type="primary" :loading="generating" :disabled="!canManageTokens" @click="generateToken">
          {{ $t('business.samlScim.scim-generate-token') }}
        </NButton>
        <NButton
          type="error"
          :loading="revoking"
          :disabled="!canManageTokens || !tokenConfigured"
          @click="revokeToken"
        >
          {{ $t('business.samlScim.scim-revoke-token') }}
        </NButton>
      </NSpace>
    </template>

    <NDescriptions :column="1" bordered size="small" label-placement="left">
      <NDescriptionsItem :label="$t('business.samlScim.scim-base-url')">
        <NInput :value="scimBaseURL" readonly>
          <template #suffix>
            <NButton size="tiny" quaternary type="primary" @click="copyText(scimBaseURL)">
              {{ $t('business.samlScim.copy') }}
            </NButton>
          </template>
        </NInput>
      </NDescriptionsItem>
      <NDescriptionsItem :label="$t('business.samlScim.scim-token-status')">
        <NTag size="small" round :type="tokenConfigured ? 'success' : 'default'">
          {{ $t(tokenConfigured ? 'business.samlScim.configured' : 'business.samlScim.not-configured') }}
        </NTag>
      </NDescriptionsItem>
    </NDescriptions>

    <NAlert type="warning" :bordered="false" class="mt-16px">
      {{ $t('business.samlScim.scim-token-once-hint') }}
      <br />
      {{ $t('business.samlScim.scim-body-limit-hint') }}
    </NAlert>
  </NCard>

  <NModal v-model:show="showToken" preset="card" :title="$t('business.samlScim.scim-token-title')" class="max-w-560px" @after-leave="clearGeneratedToken">
    <NAlert type="warning" :bordered="false" class="mb-16px">
      {{ $t('business.samlScim.scim-token-once-hint') }}
    </NAlert>
    <NInput :value="generatedToken" type="password" show-password-on="click" readonly>
      <template #suffix>
        <NButton size="tiny" quaternary type="primary" @click="copyText(generatedToken)">
          {{ $t('business.samlScim.copy') }}
        </NButton>
      </template>
    </NInput>
    <div class="mt-8px text-12px text-#64748b dark:text-#94a3b8">
      {{ formatTokenTime(tokenCreatedAt) }}
    </div>
  </NModal>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import {
  NAlert,
  NButton,
  NCard,
  NDescriptions,
  NDescriptionsItem,
  NInput,
  NModal,
  NSpace,
  NTag,
  NText
} from 'naive-ui';
import { formatTime } from '@/utils/admin-status';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import { fetchGenerateSCIMToken, fetchRevokeSCIMToken, fetchSystemSettings } from '@/service/api';

defineOptions({ name: 'SCIMSettingsPanel' });

const { has } = usePermission();
const canManageTokens = computed(() => has('user:manage'));
const generating = ref(false);
const revoking = ref(false);
const showToken = ref(false);
const tokenConfigured = ref(false);
const scimBaseURL = ref('');
const generatedToken = ref('');
const tokenCreatedAt = ref('');

function formatTokenTime(value: string) {
  return value ? `${$t('business.created-at')}: ${formatTime(value)}` : '';
}

async function load() {
  const { data, error } = await fetchSystemSettings();
  if (!error && data) {
    scimBaseURL.value = data.scim_base_url;
    tokenConfigured.value = data.scim_token_configured;
  }
}

function generateToken() {
  window.$dialog?.warning({
    title: $t('business.samlScim.scim-generate-token'),
    content: $t('business.samlScim.scim-generate-confirm'),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      generating.value = true;
      try {
        const { data, error } = await fetchGenerateSCIMToken();
        if (!error && data) {
          generatedToken.value = data.token;
          tokenCreatedAt.value = data.created_at;
          tokenConfigured.value = true;
          showToken.value = true;
        }
      } finally {
        generating.value = false;
      }
    }
  });
}

function revokeToken() {
  window.$dialog?.warning({
    title: $t('business.samlScim.scim-revoke-token'),
    content: $t('business.samlScim.scim-revoke-confirm'),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      revoking.value = true;
      try {
        const { error } = await fetchRevokeSCIMToken();
        if (!error) {
          tokenConfigured.value = false;
          window.$message?.success($t('business.samlScim.scim-token-revoked'));
        }
      } finally {
        revoking.value = false;
      }
    }
  });
}

function clearGeneratedToken() {
  generatedToken.value = '';
  tokenCreatedAt.value = '';
}

async function copyText(text: string) {
  await navigator.clipboard.writeText(text);
  window.$message?.success($t('business.copied-to-clipboard'));
}

onMounted(load);
</script>
