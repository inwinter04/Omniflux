import { $t } from '@/locales';

export type AssetRegistryType = Api.Management.AssetType;

export function assetManagePermission(assetType?: Api.Management.AssetType): string {
  switch (assetType) {
    case 'agent':
      return 'agent:manage';
    case 'datasource':
      return 'datasource:manage';
    case 'knowledge_base':
      return 'knowledge_base:manage';
    case 'plugin':
      return 'plugin:manage';
    default:
      return 'prompt:manage';
  }
}

export function assetTypeName(assetType?: Api.Management.AssetType): string {
  switch (assetType) {
    case 'agent':
      return $t('business.assetExtension.agentAsset');
    case 'datasource':
      return $t('business.assetExtension.datasourceAsset');
    case 'knowledge_base':
      return $t('business.assetExtension.knowledgeBaseAsset');
    case 'plugin':
      return $t('business.assetExtension.pluginAsset');
    default:
      return $t('business.template-imbi');
  }
}
