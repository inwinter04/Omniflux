<template>
  <NCard :bordered="false" class="card-wrapper">
    <template #header>
      <div>
        <div class="text-16px font-semibold">{{ $t('business.samlScim.saml-settings-title') }}</div>
        <NText depth="3" class="mt-4px block text-12px">{{ $t('business.samlScim.saml-settings-description') }}</NText>
      </div>
    </template>
    <template #header-extra>
      <NButton type="primary" :disabled="!canManage" @click="resetForm">
        {{ $t('business.samlScim.saml-add-provider') }}
      </NButton>
    </template>
    <NDataTable :columns="columns" :data="providers" :loading="loading" :bordered="false" :scroll-x="1080" />
  </NCard>

  <NDrawer v-model:show="showEditor" :width="560" placement="right">
    <NDrawerContent
      :title="editingID ? $t('business.samlScim.saml-edit-provider') : $t('business.samlScim.saml-add-provider')"
      closable
    >
      <NForm ref="formRef" :model="form" :rules="rules" label-placement="top" class="mb-16px">
        <NFormItem :label="$t('business.samlScim.name')" path="name">
          <NInput v-model:value="form.name" />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.idp-entity-id')" path="idp_entity_id">
          <NInput v-model:value="form.idp_entity_id" placeholder="https://idp.example.com/saml/metadata" />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.idp-sso-url')" path="idp_sso_url">
          <NInput v-model:value="form.idp_sso_url" placeholder="https://idp.example.com/saml/sso" />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.idp-certificate')" path="idp_certificate">
          <NInput
            v-model:value="form.idp_certificate"
            type="textarea"
            :autosize="{ minRows: 4, maxRows: 8 }"
            :placeholder="$t('business.samlScim.idp-certificate-placeholder')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.idp-metadata')">
          <NInput
            v-model:value="idpMetadataText"
            type="textarea"
            :autosize="{ minRows: 4, maxRows: 8 }"
            :placeholder="$t('business.samlScim.idp-metadata-placeholder')"
          />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.default-role')" path="default_role">
          <NSelect v-model:value="form.default_role" :options="roleOptions" />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.role-attribute')" path="role_attribute">
          <NInput v-model:value="form.role_attribute" placeholder="roles" />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.role-mapping')" path="role_mapping">
          <NInput
            v-model:value="roleMappingText"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 5 }"
            placeholder="staff=developer&#10;admins=org_admin"
          />
        </NFormItem>
        <NFormItem :label="$t('business.samlScim.auto-provision')">
          <NSwitch v-model:value="form.auto_provision" />
        </NFormItem>
        <NFormItem :label="$t('business.ui.samlEnableLoginEntry')">
          <NSwitch v-model:value="form.enabled" :aria-label="$t('business.ui.samlEnableLoginEntry')" />
        </NFormItem>

        <template v-if="editingID">
          <NDivider class="my-12px" />
          <NFormItem :label="$t('business.samlScim.sp-entity-id')">
            <NInput :value="spEntityID" readonly />
          </NFormItem>
          <NFormItem :label="$t('business.samlScim.acs-url')">
            <NInput :value="acsURL" readonly />
          </NFormItem>
          <NFormItem :label="$t('business.samlScim.metadata-url')">
            <NInput :value="metadataURL" readonly>
              <template #suffix>
                <NButton size="tiny" quaternary type="primary" @click="copyText(metadataURL)">
                  {{ $t('business.samlScim.copy') }}
                </NButton>
              </template>
            </NInput>
          </NFormItem>
        </template>
      </NForm>
      <NAlert type="info" :bordered="false">
        {{ $t('business.samlScim.production-https-hint') }}
        <br />
        {{ $t('business.samlScim.role-safety-hint') }}
      </NAlert>
      <template #footer>
        <NSpace justify="end">
          <NButton @click="showEditor = false">{{ $t('common.cancel') }}</NButton>
          <NButton type="primary" :loading="saving" @click="save">
            {{ editingID ? $t('business.save') : $t('business.create') }}
          </NButton>
        </NSpace>
      </template>
    </NDrawerContent>
  </NDrawer>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import {
  NAlert,
  NButton,
  NCard,
  NDataTable,
  NDivider,
  NDrawer,
  NDrawerContent,
  NForm,
  NFormItem,
  NInput,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  NText
} from 'naive-ui';
import type { DataTableColumns, FormInst, FormRules } from 'naive-ui';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import {
  fetchCreateSAMLProvider,
  fetchDeleteSAMLProvider,
  fetchSAMLProviders,
  fetchUpdateSAMLProvider,
  fetchUpdateSAMLProviderMetadata
} from '@/service/api';

defineOptions({ name: 'SAMLSettingsPanel' });

const { has } = usePermission();
const canManage = computed(() => has('org:manage'));
const loading = ref(false);
const saving = ref(false);
const showEditor = ref(false);
const formRef = ref<FormInst | null>(null);
const providers = ref<Api.Management.SAMLProvider[]>([]);
const roleMappingText = ref('');
const idpMetadataText = ref('');
const form = reactive<Api.Management.SAMLProviderParams>({
  name: '',
  idp_entity_id: '',
  idp_sso_url: '',
  idp_certificate: '',
  enabled: false,
  auto_provision: true,
  default_role: 'viewer',
  role_attribute: 'roles',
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
  name: { required: true, message: $t('business.samlScim.name-required'), trigger: 'blur' },
  idp_sso_url: [
    {
      validator: (_rule: unknown, value: string) => !value || /^https?:\/\/[^\s]+$/i.test(value),
      message: $t('business.samlScim.idp-sso-url-invalid'),
      trigger: 'blur'
    }
  ]
}));
const spEntityID = computed(() =>
  editingID.value ? `${window.location.origin}/api/v1/auth/saml/${editingID.value}/metadata` : ''
);
const acsURL = computed(() =>
  editingID.value ? `${window.location.origin}/api/v1/auth/saml/${editingID.value}/callback` : ''
);
const metadataURL = computed(() =>
  editingID.value ? `${window.location.origin}/api/v1/auth/saml/${editingID.value}/metadata` : ''
);

const columns = computed<DataTableColumns<Api.Management.SAMLProvider>>(() => [
  { title: $t('business.samlScim.name'), key: 'name', minWidth: 140, ellipsis: { tooltip: true } },
  { title: $t('business.samlScim.idp-entity-id'), key: 'idp_entity_id', minWidth: 220, ellipsis: { tooltip: true } },
  { title: $t('business.samlScim.idp-sso-url'), key: 'idp_sso_url', minWidth: 180, ellipsis: { tooltip: true } },
  {
    title: $t('business.samlScim.default-role'),
    key: 'default_role',
    width: 130,
    render: row => $t(`business.oidc-role-${row.default_role}`)
  },
  {
    title: $t('business.samlScim.idp-certificate'),
    key: 'idp_certificate',
    width: 110,
    render: row =>
      h(NTag, { size: 'small', bordered: false, type: row.idp_certificate ? 'success' : 'warning' }, {
        default: () => $t(row.idp_certificate ? 'business.samlScim.configured' : 'business.samlScim.not-configured')
      })
  },
  {
    title: $t('business.samlScim.enable'),
    key: 'enabled',
    width: 110,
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
    const { data, error } = await fetchSAMLProviders();
    if (!error && data) providers.value = data;
  } finally {
    loading.value = false;
  }
}

function resetForm() {
  editingID.value = null;
  Object.assign(form, {
    name: '',
    idp_entity_id: '',
    idp_sso_url: '',
    idp_certificate: '',
    enabled: false,
    auto_provision: true,
    default_role: 'viewer',
    role_attribute: 'roles',
    role_mapping: {}
  });
  roleMappingText.value = '';
  idpMetadataText.value = '';
  showEditor.value = true;
}

function openEdit(row: Api.Management.SAMLProvider) {
  editingID.value = row.id;
  Object.assign(form, {
    name: row.name,
    idp_entity_id: row.idp_entity_id,
    idp_sso_url: row.idp_sso_url,
    idp_certificate: row.idp_certificate,
    enabled: row.enabled,
    auto_provision: row.auto_provision,
    default_role: row.default_role,
    role_attribute: row.role_attribute,
    role_mapping: { ...row.role_mapping }
  });
  roleMappingText.value = Object.entries(row.role_mapping).map(([source, target]) => `${source}=${target}`).join('\n');
  idpMetadataText.value = '';
  showEditor.value = true;
}

function parseRoleMapping() {
  const result: Record<string, Api.Management.SAMLRole> = {};
  const valid = new Set(['pending', 'viewer', 'developer', 'project_admin', 'org_admin']);
  for (const line of roleMappingText.value.split(/[\n,]/).map(item => item.trim()).filter(Boolean)) {
    const [source, target, ...extra] = line.split('=').map(item => item.trim());
    if (!source || !target || extra.length || !valid.has(target)) throw new Error('invalid');
    result[source] = target as Api.Management.SAMLRole;
  }
  return result;
}

async function save() {
  await formRef.value?.validate();
  try {
    form.role_mapping = parseRoleMapping();
  } catch {
    window.$message?.error($t('business.samlScim.role-mapping-invalid'));
    return;
  }

  const metadataXML = idpMetadataText.value.trim();
  const directConfig =
    form.idp_entity_id?.trim() && form.idp_sso_url?.trim() && form.idp_certificate?.trim();
  if (!metadataXML && !directConfig) {
    window.$message?.error($t('business.samlScim.idp-source-required'));
    return;
  }

  saving.value = true;
  try {
    if (editingID.value) {
      const { error } = await fetchUpdateSAMLProvider(editingID.value, {
        ...form,
        idp_entity_id: form.idp_entity_id?.trim(),
        idp_sso_url: form.idp_sso_url?.trim(),
        idp_certificate: form.idp_certificate?.trim()
      });
      if (error) return;
      if (metadataXML) {
        const { error: metadataError } = await fetchUpdateSAMLProviderMetadata(editingID.value, {
          idp_metadata_xml: metadataXML
        });
        if (metadataError) return;
      }
    } else {
      const { error } = await fetchCreateSAMLProvider({
        ...form,
        idp_entity_id: form.idp_entity_id?.trim(),
        idp_sso_url: form.idp_sso_url?.trim(),
        idp_certificate: form.idp_certificate?.trim(),
        idp_metadata_xml: metadataXML || undefined
      });
      if (error) return;
    }
    window.$message?.success($t('business.samlScim.saml-saved'));
    showEditor.value = false;
    await load();
  } finally {
    saving.value = false;
  }
}

function remove(row: Api.Management.SAMLProvider) {
  window.$dialog?.warning({
    title: $t('business.delete'),
    content: $t('business.samlScim.saml-delete-confirm', { name: row.name }),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      const { error } = await fetchDeleteSAMLProvider(row.id);
      if (!error) await load();
    }
  });
}

async function copyText(text: string) {
  await navigator.clipboard.writeText(text);
  window.$message?.success($t('business.copied-to-clipboard'));
}

onMounted(load);
</script>
