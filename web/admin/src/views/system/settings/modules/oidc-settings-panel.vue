<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { NButton, NSpace, NTag } from 'naive-ui';
import type { DataTableColumns, FormInst, FormRules } from 'naive-ui';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import {
  fetchCreateOIDCProvider,
  fetchDeleteOIDCProvider,
  fetchOIDCProviders,
  fetchUpdateOIDCProvider
} from '@/service/api';

defineOptions({ name: 'OidcSettingsPanel' });

const { has } = usePermission();
const canManage = computed(() => has('org:manage'));
const loading = ref(false);
const saving = ref(false);
const showEditor = ref(false);
const formRef = ref<FormInst | null>(null);
const providers = ref<Api.Management.OIDCProvider[]>([]);
const roleMappingText = ref('');
const form = reactive<Api.Management.OIDCProviderParams>({
  name: '',
  issuer_url: '',
  client_id: '',
  client_secret: '',
  scopes: 'openid email profile',
  enabled: false,
  auto_provision: true,
  default_role: 'viewer',
  role_claim: 'roles',
  role_mapping: {}
});
const editingID = ref<string | null>(null);

const roleOptions = computed(() =>
  (['pending', 'viewer', 'developer', 'project_admin', 'org_admin'] as const).map(value => ({
    label: $t(`business.oidc-role-${value}`),
    value
  }))
);
const rules = computed<FormRules>(() => ({
  name: { required: true, message: $t('business.oidc-name-required'), trigger: 'blur' },
  issuer_url: [
    { required: true, message: $t('business.oidc-issuer-required'), trigger: 'blur' },
    { pattern: /^https?:\/\/[^\s]+$/i, message: $t('business.oidc-issuer-invalid'), trigger: 'blur' }
  ],
  client_id: { required: true, message: $t('business.oidc-client-id-required'), trigger: 'blur' },
  client_secret: {
    required: !editingID.value,
    message: $t('business.oidc-client-secret-required'),
    trigger: 'blur'
  }
}));
const callbackURL = computed(() =>
  editingID.value ? `${window.location.origin}/api/v1/auth/oidc/${editingID.value}/callback` : $t('business.oidc-callback-after-create')
);

const columns = computed<DataTableColumns<Api.Management.OIDCProvider>>(() => [
  { title: $t('business.name'), key: 'name', minWidth: 140, ellipsis: { tooltip: true } },
  { title: 'Issuer', key: 'issuer_url', minWidth: 240, ellipsis: { tooltip: true } },
  {
    title: $t('business.default-role'),
    key: 'default_role',
    width: 130,
    render: row => $t(`business.oidc-role-${row.default_role}`)
  },
  {
    title: $t('business.oidc-auto-provision'),
    key: 'auto_provision',
    width: 110,
    render: row => (row.auto_provision ? $t('common.yesOrNo.yes') : $t('common.yesOrNo.no'))
  },
  {
    title: $t('business.oidc-secret-status'),
    key: 'has_client_secret',
    width: 110,
    render: row =>
      h(NTag, { size: 'small', bordered: false, type: row.has_client_secret ? 'success' : 'warning' }, {
        default: () => $t(row.has_client_secret ? 'business.oidc-secret-configured' : 'business.oidc-secret-missing')
      })
  },
  {
    title: $t('business.status'),
    key: 'enabled',
    width: 100,
    render: row =>
      h(NTag, { size: 'small', round: true, type: row.enabled ? 'success' : 'default' }, {
        default: () => $t(row.enabled ? 'business.enabled' : 'business.disabled')
      })
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 130,
    fixed: 'right',
    render: row =>
      h(NSpace, { size: 4 }, {
        default: () => [
          h(NButton, { size: 'small', quaternary: true, type: 'primary', disabled: !canManage.value, onClick: () => openEdit(row) }, { default: () => $t('business.edit') }),
          h(NButton, { size: 'small', quaternary: true, type: 'error', disabled: !canManage.value, onClick: () => remove(row) }, { default: () => $t('business.delete') })
        ]
      })
  }
]);

async function load() {
  loading.value = true;
  try {
    const { data, error } = await fetchOIDCProviders();
    if (!error && data) providers.value = data;
  } finally {
    loading.value = false;
  }
}

function resetForm() {
  editingID.value = null;
  Object.assign(form, {
    name: '', issuer_url: '', client_id: '', client_secret: '', scopes: 'openid email profile', enabled: false,
    auto_provision: true, default_role: 'viewer', role_claim: 'roles', role_mapping: {}
  });
  roleMappingText.value = '';
  showEditor.value = true;
}

function openEdit(row: Api.Management.OIDCProvider) {
  editingID.value = row.id;
  Object.assign(form, {
    name: row.name, issuer_url: row.issuer_url, client_id: row.client_id, client_secret: '', scopes: row.scopes,
    enabled: row.enabled, auto_provision: row.auto_provision, default_role: row.default_role, role_claim: row.role_claim,
    role_mapping: { ...row.role_mapping }
  });
  roleMappingText.value = Object.entries(row.role_mapping).map(([source, target]) => `${source}=${target}`).join('\n');
  showEditor.value = true;
}

function parseRoleMapping() {
  const result: Record<string, Api.Management.OIDCRole> = {};
  const valid = new Set(['pending', 'viewer', 'developer', 'project_admin', 'org_admin']);
  for (const line of roleMappingText.value.split(/[\n,]/).map(item => item.trim()).filter(Boolean)) {
    const [source, target, ...extra] = line.split('=').map(item => item.trim());
    if (!source || !target || extra.length || !valid.has(target)) throw new Error('invalid');
    result[source] = target as Api.Management.OIDCRole;
  }
  return result;
}

async function save() {
  await formRef.value?.validate();
  try {
    form.role_mapping = parseRoleMapping();
  } catch {
    window.$message?.error($t('business.oidc-role-mapping-invalid'));
    return;
  }
  saving.value = true;
  try {
    const payload = { ...form, client_secret: form.client_secret || undefined };
    const result = editingID.value
      ? await fetchUpdateOIDCProvider(editingID.value, payload)
      : await fetchCreateOIDCProvider(payload);
    if (!result.error) {
      window.$message?.success($t('business.oidc-saved'));
      showEditor.value = false;
      await load();
    }
  } finally {
    saving.value = false;
  }
}

function remove(row: Api.Management.OIDCProvider) {
  window.$dialog?.warning({
    title: $t('business.delete'),
    content: $t('business.oidc-delete-confirm', { name: row.name }),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      const { error } = await fetchDeleteOIDCProvider(row.id);
      if (!error) await load();
    }
  });
}

onMounted(load);
</script>

<template>
  <NCard :bordered="false" class="card-wrapper">
    <template #header>
      <div>
        <div class="text-16px font-semibold">{{ $t('business.oidc-settings-title') }}</div>
        <NText depth="3" class="mt-4px block text-12px">{{ $t('business.oidc-settings-description') }}</NText>
      </div>
    </template>
    <template #header-extra>
      <NButton type="primary" :disabled="!canManage" @click="resetForm">{{ $t('business.oidc-add-provider') }}</NButton>
    </template>
    <NDataTable :columns="columns" :data="providers" :loading="loading" :bordered="false" :scroll-x="1080" />
  </NCard>

  <NDrawer v-model:show="showEditor" :width="520" placement="right">
    <NDrawerContent :title="editingID ? $t('business.oidc-edit-provider') : $t('business.oidc-add-provider')" closable>
      <NForm ref="formRef" :model="form" :rules="rules" label-placement="top" class="mb-16px">
        <NFormItem :label="$t('business.name')" path="name"><NInput v-model:value="form.name" /></NFormItem>
        <NFormItem label="Issuer URL" path="issuer_url"><NInput v-model:value="form.issuer_url" placeholder="https://id.example.com" /></NFormItem>
        <NFormItem label="Client ID" path="client_id"><NInput v-model:value="form.client_id" /></NFormItem>
        <NFormItem label="Client Secret" path="client_secret">
          <NInput v-model:value="form.client_secret" type="password" show-password-on="click" :placeholder="editingID ? $t('business.oidc-secret-keep') : ''" />
        </NFormItem>
        <NFormItem label="Scopes" path="scopes"><NInput v-model:value="form.scopes" /></NFormItem>
        <NFormItem :label="$t('business.default-role')" path="default_role"><NSelect v-model:value="form.default_role" :options="roleOptions" /></NFormItem>
        <NFormItem :label="$t('business.oidc-role-claim')" path="role_claim"><NInput v-model:value="form.role_claim" /></NFormItem>
        <NFormItem :label="$t('business.oidc-role-mapping')" path="role_mapping">
          <NInput v-model:value="roleMappingText" type="textarea" :autosize="{ minRows: 2, maxRows: 5 }" placeholder="staff=developer&#10;admins=org_admin" />
        </NFormItem>
        <NFormItem :label="$t('business.oidc-auto-provision')"><NSwitch v-model:value="form.auto_provision" /></NFormItem>
        <NFormItem :label="$t('business.ui.oidcEnableLoginEntry')">
          <NSwitch v-model:value="form.enabled" :aria-label="$t('business.ui.oidcEnableLoginEntry')" />
        </NFormItem>
        <NFormItem :label="$t('business.oidc-callback-url')"><NInput :value="callbackURL" readonly /></NFormItem>
      </NForm>
      <NAlert type="info" :bordered="false">{{ $t('business.oidc-role-safety-hint') }}</NAlert>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showEditor = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="saving" @click="save">{{ editingID ? $t('business.save') : $t('business.create') }}</NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>
</template>
