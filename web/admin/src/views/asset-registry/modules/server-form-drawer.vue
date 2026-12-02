<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue';
import {
  NAlert,
  NButton,
  NDrawer,
  NDrawerContent,
  NDynamicInput,
  NForm,
  NFormItem,
  NInput,
  NInputNumber,
  NSelect,
  NSwitch,
  NText
} from 'naive-ui';
import type { FormInst, FormRules } from 'naive-ui';
import { fetchCreateMCPServer, fetchUpdateMCPServer } from '@/service/api';
import { $t } from '@/locales';

const props = defineProps<{
  show: boolean;
  server: Api.Management.MCPServer | null;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  saved: [];
}>();

type CredentialHeader = { key: string; value: string };

const saving = ref(false);
const formRef = ref<FormInst | null>(null);
const credentialHeaders = ref<CredentialHeader[]>([]);
const clearCredentials = ref(false);
const form = reactive<Api.Management.CreateMCPServerParams>({
  name: '',
  description: '',
  transport: 'streamable_http',
  url: '',
  auth: { type: 'none' },
  allowed_tools: [],
  blocked_tools: [],
  timeout_seconds: 30,
  enabled: true
});

const transportOptions = computed(() => [
  { label: $t('business.mcpTools.transportStreamableHttp'), value: 'streamable_http' },
  { label: $t('business.mcpTools.transportSse'), value: 'sse' }
]);
const authOptions = computed(() => [
  { label: $t('business.mcpTools.authNone'), value: 'none' },
  { label: $t('business.mcpTools.authBearer'), value: 'bearer' },
  { label: $t('business.mcpTools.authHeaders'), value: 'headers' }
]);
const toolOptions = computed(() => {
  const names = Array.from(new Set([...form.allowed_tools, ...form.blocked_tools]));
  return names.map(item => ({ label: item, value: item }));
});
const showClearCredentials = computed(
  () =>
    Boolean(props.server?.has_credentials) &&
    props.server?.auth_type !== 'none' &&
    form.auth.type === props.server?.auth_type
);
const needsNewCredentials = computed(() => {
  if (!props.server) return form.auth.type !== 'none';
  if (form.auth.type === 'none' || clearCredentials.value) return false;
  return props.server.auth_type !== form.auth.type;
});

const rules = computed<FormRules>(() => ({
  name: { required: true, message: $t('business.mcpTools.nameRequired'), trigger: 'blur' },
  url: [
    { required: true, message: $t('business.mcpTools.urlRequired'), trigger: 'blur' },
    { pattern: /^https?:\/\/\S+$/i, message: $t('business.mcpTools.urlInvalid'), trigger: 'blur' }
  ],
  token: {
    validator: () => {
      if (form.auth.type === 'bearer' && needsNewCredentials.value && !form.auth.token?.trim()) {
        return new Error($t('business.mcpTools.bearerRequired'));
      }
      return true;
    },
    trigger: ['blur', 'input']
  },
  headers: {
    validator: () => {
      if (form.auth.type !== 'headers' || !needsNewCredentials.value) return true;
      if (!credentialHeaders.value.some(item => item.key.trim() && item.value.trim())) {
        return new Error($t('business.mcpTools.headersRequired'));
      }
      return true;
    },
    trigger: ['blur', 'change']
  }
}));

watch(
  () => props.show,
  visible => {
    if (!visible) return;
    clearCredentials.value = false;
    const server = props.server;
    if (!server) {
      Object.assign(form, {
        name: '',
        description: '',
        transport: 'streamable_http',
        url: '',
        auth: { type: 'none' },
        allowed_tools: [],
        blocked_tools: [],
        timeout_seconds: 30,
        enabled: true
      });
      credentialHeaders.value = [];
      return;
    }
    Object.assign(form, {
      name: server.name,
      description: server.description,
      transport: server.transport,
      url: server.url,
      auth: { type: server.auth_type },
      allowed_tools: [...server.allowed_tools],
      blocked_tools: [...server.blocked_tools],
      timeout_seconds: server.timeout_seconds,
      enabled: server.enabled
    });
    credentialHeaders.value = server.auth_type === 'headers' ? [{ key: '', value: '' }] : [];
  }
);

function handleAuthTypeChanged(value: Api.Management.MCPAuthType) {
  form.auth = { type: value };
  clearCredentials.value = false;
  if (value === 'bearer') form.auth.token = '';
  if (value === 'headers') credentialHeaders.value = [{ key: '', value: '' }];
  if (value === 'none') credentialHeaders.value = [];
}

function validHeaderPairs() {
  return credentialHeaders.value.filter(item => item.key.trim() || item.value.trim());
}

function buildAuthPayload(): { value?: Api.Management.MCPServerAuthParams; error?: string } {
  const type = form.auth.type;
  if (type === 'none') return { value: { type: 'none' } };
  if (clearCredentials.value) {
    return type === 'bearer' ? { value: { type, token: '' } } : { value: { type, headers: {} } };
  }
  if (type === 'bearer') {
    const token = form.auth.token?.trim() ?? '';
    if (!token && needsNewCredentials.value) return { error: $t('business.mcpTools.bearerRequired') };
    if (!token) return {};
    return { value: { type, token } };
  }
  const pairs = validHeaderPairs();
  if (pairs.some(item => !item.key.trim() || !item.value.trim())) {
    return { error: $t('business.mcpTools.headerPairInvalid') };
  }
  if (!pairs.length) {
    if (needsNewCredentials.value) return { error: $t('business.mcpTools.headersRequired') };
    return {};
  }
  return {
    value: {
      type,
      headers: Object.fromEntries(pairs.map(item => [item.key.trim(), item.value]))
    }
  };
}

async function save() {
  await formRef.value?.validate();
  const auth = buildAuthPayload();
  if (auth.error) {
    window.$message?.error(auth.error);
    return;
  }
  saving.value = true;
  try {
    const params: Api.Management.UpdateMCPServerParams = {
      name: form.name.trim(),
      description: form.description.trim(),
      transport: form.transport,
      url: form.url.trim(),
      allowed_tools: [...form.allowed_tools],
      blocked_tools: [...form.blocked_tools],
      timeout_seconds: form.timeout_seconds,
      enabled: form.enabled
    };
    if (auth.value) params.auth = auth.value;
    const { error } = props.server
      ? await fetchUpdateMCPServer(props.server.id, params)
      : await fetchCreateMCPServer({
          ...params,
          auth: auth.value ?? { type: 'none' },
          timeout_seconds: form.timeout_seconds,
          enabled: form.enabled
        } as Api.Management.CreateMCPServerParams);
    if (!error) {
      window.$message?.success($t('business.mcpTools.serverSaved'));
      emit('update:show', false);
      emit('saved');
    }
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <NDrawer :show="props.show" :width="560" placement="right" @update:show="value => emit('update:show', value)">
    <NDrawerContent :title="props.server ? $t('business.mcpTools.editServer') : $t('business.mcpTools.createServer')" closable>
      <NForm ref="formRef" :model="form" :rules="rules" label-placement="top">
        <NFormItem :label="$t('business.name')" path="name">
          <NInput v-model:value="form.name" :placeholder="$t('business.mcpTools.namePlaceholder')" />
        </NFormItem>
        <NFormItem :label="$t('business.usage-description')">
          <NInput v-model:value="form.description" type="textarea" :autosize="{ minRows: 2, maxRows: 4 }" />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.transport')" path="transport">
          <NSelect v-model:value="form.transport" :options="transportOptions" />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.url')" path="url">
          <NInput v-model:value="form.url" placeholder="https://mcp.example.com/mcp" />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.authType')">
          <NSelect :value="form.auth.type" :options="authOptions" @update:value="handleAuthTypeChanged" />
        </NFormItem>
        <NFormItem
          v-if="form.auth.type === 'bearer'"
          :label="$t('business.mcpTools.bearerToken')"
          path="token"
        >
          <NInput
            :value="form.auth.token ?? ''"
            type="password"
            show-password-on="click"
            :placeholder="props.server?.auth_type === 'bearer' ? $t('business.mcpTools.keepCredentials') : ''"
            @update:value="value => { form.auth.token = value; }"
          />
        </NFormItem>
        <template v-if="form.auth.type === 'headers'">
          <NFormItem :label="$t('business.mcpTools.headerCredentials')" path="headers">
            <div class="w-full">
              <NDynamicInput v-model:value="credentialHeaders" :min="0">
                <template #default="{ value }">
                  <div class="flex w-full gap-8px">
                    <NInput
                      v-model:value="value.key"
                      :placeholder="$t('business.mcpTools.headerName')"
                      class="flex-1"
                    />
                    <NInput
                      v-model:value="value.value"
                      type="password"
                      show-password-on="click"
                      :placeholder="$t('business.mcpTools.headerValue')"
                      class="flex-1"
                    />
                  </div>
                </template>
              </NDynamicInput>
              <NText depth="3" class="mt-4px block text-12px">{{ $t('business.mcpTools.keepCredentialsHint') }}</NText>
            </div>
          </NFormItem>
        </template>
        <NFormItem v-if="showClearCredentials" :label="$t('business.mcpTools.clearCredentials')">
          <NSwitch
            v-model:value="clearCredentials"
            :aria-label="$t('business.ui.mcpClearCredentialsAria')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.allowedTools')">
          <NSelect
            v-model:value="form.allowed_tools"
            multiple
            filterable
            tag
            clearable
            :options="toolOptions"
            :placeholder="$t('business.mcpTools.allowedToolsPlaceholder')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.blockedTools')">
          <NSelect
            v-model:value="form.blocked_tools"
            multiple
            filterable
            tag
            clearable
            :options="toolOptions"
            :placeholder="$t('business.mcpTools.blockedToolsPlaceholder')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.mcpTools.timeout')">
          <NInputNumber v-model:value="form.timeout_seconds" :min="1" :max="120" class="w-full" />
        </NFormItem>
        <NFormItem :label="$t('business.ui.enableThisMcpServer')">
          <NSwitch
            v-model:value="form.enabled"
            :aria-label="$t('business.ui.mcpEnabledAria')"
          />
        </NFormItem>
        <NAlert type="info" :bordered="false">{{ $t('business.mcpTools.toolsHint') }}</NAlert>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton :disabled="saving" @click="emit('update:show', false)">{{ $t('business.cancel') }}</NButton>
          <NButton type="primary" :loading="saving" @click="save">
            {{ props.server ? $t('business.save') : $t('business.create') }}
          </NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>
</template>
