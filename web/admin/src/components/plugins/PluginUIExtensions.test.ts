import { flushPromises, mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import PluginUIExtensions from './PluginUIExtensions.vue';

const invokeMock = vi.fn();

const translations: Record<string, string> = {
  'business.plugin.extensionComponentTable': '内置表格',
  'business.plugin.extensionSlotPluginDetail': '插件详情',
  'business.plugin.extensionTypeTable': '表格'
};

vi.mock('@/locales', () => ({
  $t: (key: string) => translations[key] ?? key,
  getLocale: () => 'zh-CN'
}));

vi.mock('@/service/api', () => ({
  fetchInvokePlatformPlugin: (...args: unknown[]) => invokeMock(...args)
}));

function extension(type: Api.Management.PlatformPluginUIExtension['type'], order: number): Api.Management.PlatformPluginUIExtension {
  return {
    type,
    slot: `slot-${type}`,
    title: `${type}-${order}`,
    description: 'Declared extension',
    component: `builtin-${type}`,
    props: {
      text: 'Declared text',
      fields: [{ key: 'name', label: 'Name', type: 'input', placeholder: 'Name' }],
      columns: [{ key: 'name', title: 'Name' }],
      rows: [{ name: 'plugin' }],
      button_text: 'Run',
      input: { hello: 'plugin' },
      items: [{ key: 'item', label: 'Item', to: '/system/plugins' }]
    },
    order
  };
}

describe('PluginUIExtensions', () => {
  beforeEach(() => {
    invokeMock.mockReset();
    invokeMock.mockResolvedValue({ data: { output: 'ok' } });
  });

  it('renders localized plugin text in the current locale', () => {
    const wrapper = mount(PluginUIExtensions, {
      props: {
        pluginId: 'plugin-1',
        extensions: [
          {
            type: 'table',
            slot: 'plugin.detail',
            title: { default: 'Extension points', 'zh-CN': '扩展点' },
            description: { default: 'Declared extension points', 'zh-CN': '已声明的扩展点' },
            component: 'builtin-table',
            props: {
              columns: [
                  { key: 'point', title: { default: 'Point', 'zh-CN': '扩展点' } },
                  { key: 'purpose', title: { default: 'Purpose', 'zh-CN': '用途' } }
                ],
              rows: [{ point: 'pre_chat', purpose: { default: 'Observe input', 'zh-CN': '观察输入' } }]
            },
            order: 1
          }
        ]
      }
    });

    expect(wrapper.text()).toContain('扩展点');
    expect(wrapper.text()).toContain('已声明的扩展点');
    expect(wrapper.text()).toContain('观察输入');
    expect(wrapper.text()).toContain('表格');
    expect(wrapper.text()).toContain('内置表格');
    expect(wrapper.text()).toContain('插件详情');
  });

  it('renders every declared UI extension type without loading plugin code', async () => {
    const extensions = ['menu', 'action', 'table', 'form', 'panel', 'page'].map((type, index) =>
      extension(type as Api.Management.PlatformPluginUIExtension['type'], index)
    );
    const wrapper = mount(PluginUIExtensions, {
      props: { pluginId: 'plugin-1', extensions },
      global: {
        stubs: {
          teleport: true,
          transition: true
        }
      }
    });

    expect(wrapper.text()).toContain('business.plugin.extensionTitle');
    expect(wrapper.text()).toContain('page-5');
    expect(wrapper.text()).toContain('Declared text');
    expect(wrapper.text()).toContain('Name');

    await wrapper.find('input').setValue('omniflux');
    await wrapper.find('button').trigger('click');
    await flushPromises();

    expect(invokeMock).toHaveBeenCalledWith('plugin-1', { input: { hello: 'plugin' } });
    expect(wrapper.text()).toContain('ok');
  });
});


