<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { NButton, NDivider, NFormItemGi, NGrid, NInput, NInputNumber, NSelect } from 'naive-ui';
import { fetchModelServices } from '@/service/api';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import AssetGovernanceFields from './asset-governance-fields.vue';

const props = withDefaults(
  defineProps<{
    spec: Api.Management.KnowledgeBaseSpec;
    disabled?: boolean;
  }>(),
  { disabled: false }
);

const emit = defineEmits<{
  'update:spec': [value: Api.Management.KnowledgeBaseSpec];
}>();

const { has } = usePermission();
const models = ref<Api.Management.ModelService[]>([]);
const modelOptions = computed(() =>
  models.value
    .filter(item => item.status === 'active')
    .map(item => ({ label: item.name, value: item.id }))
);
const backendOptions = [{ label: 'external', value: 'external' as const }];

onMounted(async () => {
  if (!has('model_service:read')) return;
  const { data, error } = await fetchModelServices();
  if (!error && data) models.value = data;
});

function updateSpec(value: Partial<Api.Management.KnowledgeBaseSpec>) {
  emit('update:spec', { ...props.spec, ...value });
}

function updateChunking(field: keyof Api.Management.KnowledgeBaseSpec['chunking'], value: string | number | null) {
  const chunking: Api.Management.KnowledgeBaseSpec['chunking'] = { ...props.spec.chunking };
  if (field === 'strategy') chunking.strategy = value === '' || value === null ? '' : String(value);
  if (field === 'max_tokens') chunking.max_tokens = Number(value ?? 512);
  if (field === 'overlap_tokens') chunking.overlap_tokens = Number(value ?? 64);
  updateSpec({ chunking });
}

function updateVectorStore(field: keyof Api.Management.KnowledgeBaseSpec['vector_store'], value: string | null) {
  const vector_store: Api.Management.KnowledgeBaseSpec['vector_store'] = { ...props.spec.vector_store };
  vector_store[field] = value ?? '';
  updateSpec({ vector_store });
}

function addSource() {
  updateSpec({ sources: [...props.spec.sources, { type: '', ref: '' }] });
}

function updateSource(index: number, field: 'type' | 'ref', value: string) {
  const sources = props.spec.sources.map((item, itemIndex) =>
    itemIndex === index ? { ...item, [field]: value } : item
  );
  updateSpec({ sources });
}

function removeSource(index: number) {
  updateSpec({ sources: props.spec.sources.filter((_, itemIndex) => itemIndex !== index) });
}
</script>

<template>
  <NGrid cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.retrievalBackend')" required>
      <NSelect :value="spec.backend" :options="backendOptions" :disabled="disabled" @update:value="value => updateSpec({ backend: value })" />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.retrievalUrl')">
      <NInput
        :value="spec.retrieval_url ?? ''"
        placeholder="https://"
        :disabled="disabled"
        @update:value="value => updateSpec({ retrieval_url: value || undefined })"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.embeddingModelService')">
      <NSelect
        :value="spec.embedding_model_service_id ?? null"
        :options="modelOptions"
        clearable
        filterable
        :disabled="disabled"
        @update:value="value => updateSpec({ embedding_model_service_id: value || undefined })"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.rerankModelService')">
      <NSelect
        :value="spec.rerank_model_service_id ?? null"
        :options="modelOptions"
        clearable
        filterable
        :disabled="disabled"
        @update:value="value => updateSpec({ rerank_model_service_id: value || undefined })"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.chunking') }}</NDivider>
  <NGrid cols="1 640:3" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.chunkStrategy')" required>
      <NInput
        :value="spec.chunking.strategy"
        :disabled="disabled"
        @update:value="value => updateChunking('strategy', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.chunkMaxTokens')" required>
      <NInputNumber
        :value="spec.chunking.max_tokens"
        :min="1"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateChunking('max_tokens', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.chunkOverlapTokens')" required>
      <NInputNumber
        :value="spec.chunking.overlap_tokens"
        :min="0"
        class="w-full"
        :disabled="disabled"
        @update:value="value => updateChunking('overlap_tokens', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.vectorStore') }}</NDivider>
  <NGrid cols="1 640:2" :x-gap="16">
    <NFormItemGi :label="$t('business.assetExtension.vectorStoreType')" required>
      <NInput
        :value="spec.vector_store.type"
        :disabled="disabled"
        @update:value="value => updateVectorStore('type', value)"
      />
    </NFormItemGi>
    <NFormItemGi :label="$t('business.assetExtension.collection')" required>
      <NInput
        :value="spec.vector_store.collection"
        :disabled="disabled"
        @update:value="value => updateVectorStore('collection', value)"
      />
    </NFormItemGi>
  </NGrid>

  <NDivider title-placement="left">{{ $t('business.assetExtension.sources') }}</NDivider>
  <div class="flex flex-col gap-8px">
    <NGrid v-for="(_, index) in spec.sources" :key="index" cols="1 640:3" :x-gap="8">
      <NFormItemGi :label="$t('business.assetExtension.sourceType')" required>
        <NInput
          :value="spec.sources[index]?.type ?? ''"
          :disabled="disabled"
          @update:value="value => updateSource(index, 'type', value)"
        />
      </NFormItemGi>
      <NFormItemGi :label="$t('business.assetExtension.sourceRef')" required>
        <NInput
          :value="spec.sources[index]?.ref ?? ''"
          :disabled="disabled"
          @update:value="value => updateSource(index, 'ref', value)"
        />
      </NFormItemGi>
      <NFormItemGi :label="$t('business.actions')">
        <NButton quaternary type="error" :disabled="disabled" @click="removeSource(index)">
          {{ $t('business.remove') }}
        </NButton>
      </NFormItemGi>
    </NGrid>
    <NButton type="primary" secondary :disabled="disabled" @click="addSource">
      {{ $t('business.assetExtension.addSource') }}
    </NButton>
  </div>

  <NDivider title-placement="left">{{ $t('business.assetExtension.governance') }}</NDivider>
  <AssetGovernanceFields :governance="spec.governance" :disabled="disabled" @update="value => updateSpec({ governance: value })" />
</template>
