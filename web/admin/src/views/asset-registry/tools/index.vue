<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { NAlert, NTabPane, NTabs } from 'naive-ui';
import { $t } from '@/locales';
import { usePermission } from '@/hooks/common/permission';
import ExtensionAssetPage from '../modules/extension-asset-page.vue';
import MCPServersPanel from '../modules/mcp-servers-panel.vue';

defineOptions({ name: 'AssetRegistryTools' });

type ToolsTabValue = 'mcp' | 'plugin';
type ToolsTabOption = { value: ToolsTabValue; label: string };

const route = useRoute();
const router = useRouter();
const { has } = usePermission();

const availableTabs = computed<ToolsTabOption[]>(() => {
  const tabs: ToolsTabOption[] = [];
  if (has('agent:read')) {
    tabs.push({ value: 'mcp', label: $t('business.mcpTools.pageTitle') });
  }
  if (has('plugin:read')) {
    tabs.push({ value: 'plugin', label: $t('business.assetExtension.pluginAsset') });
  }
  return tabs;
});
const requestedTab = typeof route.query.type === 'string' ? route.query.type : '';
const initialTab = availableTabs.value.find(tab => tab.value === requestedTab)?.value ?? availableTabs.value[0]?.value;
const activeTab = ref<ToolsTabValue>(initialTab ?? 'mcp');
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
  if (value !== 'mcp' && value !== 'plugin') return;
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
          <MCPServersPanel v-if="tab.value === 'mcp'" />
          <ExtensionAssetPage v-else asset-type="plugin" />
        </NTabPane>
      </NTabs>
      <template v-else>
        <MCPServersPanel v-if="activeTab === 'mcp'" />
        <ExtensionAssetPage v-else asset-type="plugin" />
      </template>
    </NCard>
  </div>
</template>
