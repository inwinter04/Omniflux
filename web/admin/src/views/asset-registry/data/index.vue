<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { NAlert, NTabPane, NTabs } from 'naive-ui';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import ExtensionAssetPage from '../modules/extension-asset-page.vue';

defineOptions({ name: 'AssetRegistryData' });

type DataTabValue = 'datasource' | 'knowledge_base';
type DataTabOption = { value: DataTabValue; label: string };

const route = useRoute();
const router = useRouter();
const { has } = usePermission();

const availableTabs = computed<DataTabOption[]>(() => {
  const tabs: DataTabOption[] = [];
  if (has('datasource:read')) {
    tabs.push({ value: 'datasource', label: $t('business.assetExtension.datasourceAsset') });
  }
  if (has('knowledge_base:read')) {
    tabs.push({ value: 'knowledge_base', label: $t('business.assetExtension.knowledgeBaseAsset') });
  }
  return tabs;
});
const requestedTab = typeof route.query.type === 'string' ? route.query.type : '';
const initialTab = availableTabs.value.find(tab => tab.value === requestedTab)?.value ?? availableTabs.value[0]?.value;
const activeTab = ref<DataTabValue>(initialTab ?? 'datasource');
const showTabs = computed(() => availableTabs.value.length > 1);
const activeTabTitle = computed(() => availableTabs.value.find(tab => tab.value === activeTab.value)?.label);

onMounted(() => {
  const queryTab = typeof route.query.type === 'string' ? route.query.type : '';
  if (availableTabs.value.some(tab => tab.value === queryTab)) return;

  const selectedTab = availableTabs.value[0]?.value;
  if (!selectedTab) return;

  activeTab.value = selectedTab;
  void router.replace({ query: { ...route.query, type: selectedTab } });
});

function handleTabChange(value: string | number) {
  if (value !== 'datasource' && value !== 'knowledge_base') return;
  void router.replace({ query: { ...route.query, type: value } });
}
</script>

<template>
  <div class="min-h-full bg-#f6f7f9 p-4px dark:bg-#101014">
    <NCard :title="showTabs ? undefined : activeTabTitle" :bordered="false" class="card-wrapper">
      <NAlert type="info" :bordered="false" class="mb-12px">
        {{ $t('business.ui.assetRegistryGovernanceNotice') }}
      </NAlert>
      <NTabs v-if="showTabs" v-model:value="activeTab" type="line" animated @update:value="handleTabChange">
        <NTabPane v-for="tab in availableTabs" :key="tab.value" :name="tab.value" :tab="tab.label">
          <ExtensionAssetPage :key="tab.value" :asset-type="tab.value" />
        </NTabPane>
      </NTabs>
      <ExtensionAssetPage v-else :asset-type="activeTab" />
    </NCard>
  </div>
</template>
