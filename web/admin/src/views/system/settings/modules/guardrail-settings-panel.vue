<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue';
import { NButton, NSelect, NSpace, NSwitch, NTag } from 'naive-ui';
import type { DataTableColumns } from 'naive-ui';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import { fetchGuardrailPolicy, fetchUpdateGuardrailPolicy } from '@/service/api';
import { formatTime } from '@/utils/admin-status';

defineOptions({ name: 'GuardrailSettingsPanel' });

type BuiltInCheckKey = 'pii_redaction' | 'secret_action' | 'prompt_injection_action';

interface BuiltInCheckRow {
  key: BuiltInCheckKey;
  nameKey: App.I18n.I18nKey;
  contentKey: App.I18n.I18nKey;
  scopeKey: App.I18n.I18nKey;
}

const { has } = usePermission();
const canManage = computed(() => has('org:manage'));
const loading = ref(false);
const saving = ref(false);
const loaded = ref(false);
const keywordDraft = ref('');
const policy = reactive<Api.Management.GuardrailPolicy>({
  input_enabled: false,
  output_enabled: false,
  pii_redaction: false,
  secret_action: 'off',
  prompt_injection_action: 'off',
  blocked_keywords: [],
  custom_rules: [],
  updated_by: null,
  updated_at: ''
});

const builtInChecks: BuiltInCheckRow[] = [
  {
    key: 'pii_redaction',
    nameKey: 'business.guardrail-pii-redaction',
    contentKey: 'business.guardrail-pii-content',
    scopeKey: 'business.guardrail-stage-input'
  },
  {
    key: 'secret_action',
    nameKey: 'business.guardrail-secret-action',
    contentKey: 'business.guardrail-secret-content',
    scopeKey: 'business.guardrail-secret-scope'
  },
  {
    key: 'prompt_injection_action',
    nameKey: 'business.guardrail-prompt-injection-action',
    contentKey: 'business.guardrail-prompt-injection-content',
    scopeKey: 'business.guardrail-prompt-injection-scope'
  }
];

const secretActionOptions = computed(() => [
  { label: $t('business.guardrail-action-off'), value: 'off' },
  { label: $t('business.guardrail-action-redact'), value: 'redact' },
  { label: $t('business.guardrail-action-block'), value: 'block' }
]);
const promptInjectionOptions = computed(() => [
  { label: $t('business.guardrail-injection-action-off'), value: 'off' },
  { label: $t('business.guardrail-injection-action-flag'), value: 'flag' },
  { label: $t('business.guardrail-injection-action-block'), value: 'block' }
]);
const ruleActionOptions = computed(() => [
  { label: $t('business.guardrail-action-tag-block'), value: 'block' },
  { label: $t('business.guardrail-action-tag-redact'), value: 'redact' }
]);

const builtInColumns = computed<DataTableColumns<BuiltInCheckRow>>(() => [
  {
    title: $t('business.guardrail-check-item'),
    key: 'name',
    width: 150,
    render: row => $t(row.nameKey)
  },
  {
    title: $t('business.guardrail-detection-content'),
    key: 'content',
    minWidth: 290,
    render: row => $t(row.contentKey)
  },
  {
    title: $t('business.guardrail-stage'),
    key: 'scope',
    minWidth: 170,
    render: row => $t(row.scopeKey)
  },
  {
    title: $t('business.guardrail-action'),
    key: 'control',
    width: 150,
    render: row => {
      if (row.key === 'pii_redaction') {
        return h(NSwitch, {
          value: policy.pii_redaction,
          disabled: !canManage.value,
          'onUpdate:value': (value: boolean) => {
            policy.pii_redaction = value;
          }
        });
      }
      if (row.key === 'secret_action') {
        return h(NSelect, {
          value: policy.secret_action,
          options: secretActionOptions.value,
          size: 'small',
          disabled: !canManage.value,
          class: 'w-150px',
          'onUpdate:value': (value: string) => {
            policy.secret_action = value as Api.Management.GuardrailPolicy['secret_action'];
          }
        });
      }
      return h(NSelect, {
        value: policy.prompt_injection_action,
        options: promptInjectionOptions.value,
        size: 'small',
        disabled: !canManage.value,
        class: 'w-150px',
        'onUpdate:value': (value: string) => {
          policy.prompt_injection_action = value as Api.Management.GuardrailPolicy['prompt_injection_action'];
        }
      });
    }
  }
]);

const customRuleColumns = computed<DataTableColumns<Api.Management.GuardrailCustomRule>>(() => [
  {
    title: $t('business.guardrail-rule-name'),
    key: 'name',
    minWidth: 140,
    ellipsis: { tooltip: true }
  },
  {
    title: $t('business.guardrail-rule-pattern'),
    key: 'pattern',
    minWidth: 260,
    ellipsis: { tooltip: true },
    render: row => h('div', { class: 'font-mono break-all' }, row.pattern)
  },
  {
    title: $t('business.guardrail-rule-action'),
    key: 'action',
    width: 100,
    render: row =>
      h(NTag, { size: 'small', bordered: false, type: row.action === 'block' ? 'error' : 'warning' }, {
        default: () => $t(row.action === 'block' ? 'business.guardrail-action-tag-block' : 'business.guardrail-action-tag-redact')
      })
  },
  {
    title: $t('business.actions'),
    key: 'actions',
    width: 130,
    render: row =>
      h(NSpace, { size: 4 }, {
        default: () => [
          h(NButton, { size: 'small', quaternary: true, type: 'primary', disabled: !canManage.value, onClick: () => openEditRule(row) }, { default: () => $t('business.edit') }),
          h(NButton, { size: 'small', quaternary: true, type: 'error', disabled: !canManage.value, onClick: () => removeRule(row) }, { default: () => $t('business.delete') })
        ]
      })
  }
]);

const ruleEditorVisible = ref(false);
const editingRuleIndex = ref<number | null>(null);
const ruleForm = reactive<Api.Management.GuardrailCustomRule>({
  name: '',
  pattern: '',
  action: 'block'
});
const ruleSubmitting = ref(false);
const ruleError = ref('');

const updatedAtText = computed(() =>
  !policy.updated_at || policy.updated_at.startsWith('0001-01-01') ? '-' : formatTime(policy.updated_at)
);

function addKeywordFromDraft() {
  const keyword = keywordDraft.value.trim();
  if (keyword && !policy.blocked_keywords.includes(keyword)) {
    policy.blocked_keywords = [...policy.blocked_keywords, keyword];
  }
  keywordDraft.value = '';
}

// 输入法用回车确认候选词时还处于组字状态，这时不新增，避免把一个词拆成两半。
function handleKeywordEnter(event: KeyboardEvent) {
  if (event.isComposing) return;
  event.preventDefault();
  addKeywordFromDraft();
}

function removeKeyword(keyword: string) {
  policy.blocked_keywords = policy.blocked_keywords.filter(item => item !== keyword);
}

function handleKeywordsPaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text') ?? '';
  if (!/[\n,，;；]/.test(text)) return;
  event.preventDefault();
  const keywords = [...policy.blocked_keywords];
  for (const item of text.split(/[\n,，;；]/)) {
    const keyword = item.trim();
    if (keyword && !keywords.includes(keyword)) keywords.push(keyword);
  }
  policy.blocked_keywords = keywords;
}

async function load() {
  loading.value = true;
  try {
    const { data, error } = await fetchGuardrailPolicy();
    if (!error && data) {
      Object.assign(policy, data);
      loaded.value = true;
    }
  } finally {
    loading.value = false;
  }
}

function openCreateRule() {
  editingRuleIndex.value = null;
  ruleError.value = '';
  Object.assign(ruleForm, { name: '', pattern: '', action: 'block' });
  ruleEditorVisible.value = true;
}

function openEditRule(rule: Api.Management.GuardrailCustomRule) {
  const index = policy.custom_rules.indexOf(rule);
  if (index === -1) return;
  editingRuleIndex.value = index;
  ruleError.value = '';
  Object.assign(ruleForm, { ...rule });
  ruleEditorVisible.value = true;
}

// 正则内容一变就清掉上一次的校验错误；用显式处理函数，避免与 v-model 共用同一个事件时不生效。
function handlePatternInput(value: string) {
  ruleForm.pattern = value;
  ruleError.value = '';
}

async function confirmRule() {
  ruleSubmitting.value = true;
  ruleError.value = '';
  try {
    const rule = { ...ruleForm };
    const next =
      editingRuleIndex.value === null
        ? [...policy.custom_rules, rule]
        : policy.custom_rules.map((item, index) => (index === editingRuleIndex.value ? rule : item));
    const { data, error } = await fetchUpdateGuardrailPolicy({ custom_rules: next });
    if (!error && data) {
      policy.custom_rules = data.custom_rules;
      policy.updated_at = data.updated_at;
      policy.updated_by = data.updated_by;
      ruleEditorVisible.value = false;
      window.$message?.success($t('business.guardrail-rule-saved'));
      return;
    }

    const axiosError = error as { response?: { data?: App.Service.Response } } | null;
    const payload = axiosError?.response?.data;
    if (
      payload?.reason === 'custom-rules-must-have-valid-name-pattern-and-action' &&
      payload.detail?.startsWith('error parsing regexp')
    ) {
      ruleError.value = payload.detail;
    }
  } finally {
    ruleSubmitting.value = false;
  }
}

function removeRule(rule: Api.Management.GuardrailCustomRule) {
  const index = policy.custom_rules.indexOf(rule);
  if (index === -1) return;
  window.$dialog?.warning({
    title: $t('business.delete'),
    content: $t('business.guardrail-rule-delete-confirm', { name: rule.name }),
    positiveText: $t('common.confirm'),
    negativeText: $t('common.cancel'),
    onPositiveClick: async () => {
      const next = policy.custom_rules.filter((_, itemIndex) => itemIndex !== index);
      const { data, error } = await fetchUpdateGuardrailPolicy({ custom_rules: next });
      if (!error && data) {
        policy.custom_rules = data.custom_rules;
        policy.updated_at = data.updated_at;
        policy.updated_by = data.updated_by;
        window.$message?.success($t('business.guardrail-rule-deleted'));
      }
    }
  });
}

async function save() {
  saving.value = true;
  try {
    const { data, error } = await fetchUpdateGuardrailPolicy({
      input_enabled: policy.input_enabled,
      output_enabled: policy.output_enabled,
      pii_redaction: policy.pii_redaction,
      secret_action: policy.secret_action,
      prompt_injection_action: policy.prompt_injection_action,
      blocked_keywords: policy.blocked_keywords,
      custom_rules: policy.custom_rules
    });
    if (!error && data) {
      Object.assign(policy, data);
      window.$message?.success($t('business.guardrail-saved'));
    }
  } finally {
    saving.value = false;
  }
}

onMounted(load);
</script>

<template>
  <div>
    <NSpin :show="loading">
      <div class="mb-16px flex items-center justify-between">
        <div>
          <div class="text-15px font-semibold">{{ $t('business.guardrail-input-checks') }}</div>
          <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.guardrail-input-description') }}</div>
        </div>
        <NSwitch v-model:value="policy.input_enabled" :disabled="!canManage" />
      </div>
      <div class="mb-16px flex items-center justify-between">
        <div>
          <div class="text-15px font-semibold">{{ $t('business.guardrail-output-checks') }}</div>
          <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.guardrail-output-description') }}</div>
        </div>
        <NSwitch v-model:value="policy.output_enabled" :disabled="!canManage" />
      </div>

      <NDivider />
      <div class="mb-12px">
        <div class="text-15px font-semibold">{{ $t('business.guardrail-built-in-checks') }}</div>
        <div class="mt-4px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.guardrail-built-in-description') }}</div>
      </div>
      <NDataTable :columns="builtInColumns" :data="builtInChecks" size="small" :bordered="false" />

      <NDivider />
      <div class="mb-4px flex items-center gap-8px">
        <span class="text-15px font-semibold">{{ $t('business.guardrail-blocked-keywords') }}</span>
        <NTag size="small" round :bordered="false">{{ policy.blocked_keywords.length }}</NTag>
      </div>
      <div class="mb-12px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.guardrail-keywords-description') }}</div>
      <div
        class="flex min-h-34px flex-wrap items-center gap-6px rounded-8px border border-#e5e7eb bg-#fafbfc px-10px py-6px dark:border-#2d2d35 dark:bg-#18181c"
        @paste.capture="handleKeywordsPaste"
      >
        <NTag
          v-for="keyword in policy.blocked_keywords"
          :key="keyword"
          size="small"
          :bordered="false"
          closable
          :disabled="!canManage"
          @close="removeKeyword(keyword)"
        >
          {{ keyword }}
        </NTag>
        <NInput
          v-model:value="keywordDraft"
          size="small"
          :bordered="false"
          :placeholder="$t('business.guardrail-keywords-placeholder')"
          :disabled="!canManage"
          class="min-w-220px flex-1"
          @keydown.enter="handleKeywordEnter"
        />
      </div>

      <NDivider />
      <div class="mb-12px flex flex-wrap items-center justify-between gap-12px">
        <div class="flex items-center gap-8px">
          <span class="text-15px font-semibold">{{ $t('business.guardrail-custom-rules') }}</span>
          <NTag size="small" round :bordered="false">{{ policy.custom_rules.length }}</NTag>
        </div>
        <NButton v-if="canManage" size="small" type="primary" @click="openCreateRule">
          {{ $t('business.guardrail-create-rule') }}
        </NButton>
      </div>
      <div class="mb-12px text-12px text-#64748b dark:text-#94a3b8">{{ $t('business.guardrail-rules-description') }}</div>
      <NDataTable :columns="customRuleColumns" :data="policy.custom_rules" size="small" :bordered="false" :scroll-x="660" />

      <div class="mt-20px flex flex-wrap items-center justify-end gap-8px rounded-8px border border-#e5e7eb bg-#f8fafc px-12px py-10px dark:border-#2d2d35 dark:bg-#18181c">
        <NText depth="3" class="text-12px">{{ $t('business.updated-at') }}: {{ updatedAtText }}</NText>
        <NButton type="primary" :loading="saving" :disabled="!loaded || !canManage" @click="save">
          {{ $t('business.save') }}
        </NButton>
      </div>
    </NSpin>

    <NModal v-model:show="ruleEditorVisible" preset="card" :title="editingRuleIndex === null ? $t('business.guardrail-create-rule') : $t('business.guardrail-edit-rule')" class="w-560px">
      <NForm label-placement="top">
        <NFormItem :label="$t('business.guardrail-rule-name')">
          <NInput v-model:value="ruleForm.name" />
        </NFormItem>
        <NFormItem
          :label="$t('business.guardrail-rule-pattern')"
          :validation-status="ruleError ? 'error' : undefined"
          :feedback="ruleError"
        >
          <NInput :value="ruleForm.pattern" @update:value="handlePatternInput" />
        </NFormItem>
        <NFormItem :label="$t('business.guardrail-rule-action')">
          <NSelect v-model:value="ruleForm.action" :options="ruleActionOptions" :disabled="!canManage" />
        </NFormItem>
      </NForm>
      <template #footer>
        <NSpace justify="end">
          <NButton :disabled="!canManage" @click="ruleEditorVisible = false">{{ $t('common.cancel') }}</NButton>
          <NButton
            type="primary"
            :loading="ruleSubmitting"
            :disabled="!canManage || !ruleForm.name || !ruleForm.pattern"
            @click="confirmRule"
          >
            {{ $t('common.confirm') }}
          </NButton>
        </NSpace>
      </template>
    </NModal>
  </div>
</template>
