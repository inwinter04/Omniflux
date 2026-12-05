# Omniflux 插件包

Omniflux 平台插件统一使用 `.ofp` 后缀，不绑定实现语言。

## 包格式

`.ofp` 是 zip 归档，根目录必须包含：

```text
plugin.json
```

或：

```text
plugin.yaml
```

示例：

```json
{
  "name": "go-echo",
  "version": "1.0.0",
  "runtime": {
    "type": "binary",
    "entrypoint": "go-echo.exe",
    "start_timeout_seconds": 10,
    "invoke_timeout_seconds": 5
  },
  "permissions": [
    {"name": "chat.intercept", "description": "Observe chat extension payloads."}
  ],
  "extension_points": ["pre_chat", "post_chat", "audit"],
  "ui_extensions": [
    {
      "type": "panel",
      "slot": "plugin.detail",
      "title": {
        "default": "Echo 摘要",
        "zh-CN": "Echo 摘要",
        "en-US": "Echo summary"
      },
      "description": {
        "default": "展示插件包内的声明式面板。",
        "zh-CN": "展示插件包内的声明式面板。",
        "en-US": "Shows a declarative panel."
      },
      "component": "builtin-panel",
      "props": {
        "text": {
          "default": "来自插件声明的面板内容。",
          "zh-CN": "来自插件声明的面板内容。",
          "en-US": "Hello from plugin declaration."
        }
      },
      "order": 10
    }
  ]
}
```

`extension_points` 只接受 `pre_chat`、`post_chat`、`guardrail`、`route`、`audit`。每个扩展点要求对应权限：`pre_chat` / `post_chat` 需要 `chat.intercept`，`guardrail` 需要 `guardrail.intercept`，`route` 需要 `route.influence`，`audit` 需要 `audit.observe`。

## 标识与版本

开发者只在 manifest 中声明 `name` 和 `version`：`name` 是组织内的逻辑插件标识，`version` 是发布版本。平台生成的 UUID 是内部主键，不是插件身份；manifest 不接受 `id` 字段。同名插件安装新版本必须通过平台的升级接口完成。

平台调用扩展点时发送 JSON：

```json
{"extension_point":"pre_chat","payload":{"messages":[]}}
```

插件返回 JSON `{"action":"continue"}` 或 `{"action":"block","reason":"stable-reason"}`。缺少 JSON 或 action 时按 `continue` 处理。

`ui_extensions.type` 只接受 `page`、`panel`、`form`、`table`、`action`、`menu`。管理台只使用内置模板渲染 `props`，不会加载 `component` 指向的前端代码。

## 多语言 UI 文案

插件 UI 中用户可见的文案可以写成字符串，也可以写成 `default` 加语言标签的对象。管理台按当前语言匹配语言标签；没有匹配时使用 `default`。语言标签按大小写不敏感匹配，例如 `zh-CN` 和 `zh-cn` 等价。

```json
{
  "title": {
    "default": "Extension points",
    "zh-CN": "扩展点",
    "en-US": "Extension points"
  }
}
```

支持多语言对象的字段包括：

- `ui_extensions[].title` 和 `description`
- `page` / `panel` 的 `props.text`
- `action` 的 `props.button_text`
- `form` 的 `fields[].label`、`fields[].placeholder`、`fields[].options[].label`
- `table` 的 `columns[].title`，以及行数据中需要展示的 localized text 对象
- `menu` 的 `items[].label`

`props.input`、字段 key、路由地址、扩展点名称等运行时数据和稳定标识不会被平台自动翻译。

`runtime.type` 支持：

- `binary`：包内可执行文件
- `jar`：包内 JAR 文件，平台使用 `java -jar` 启动

平台启动插件时会分配随机端口，并通过环境变量传给插件：

```text
OMNIFLUX_PLUGIN_PORT=51234
```

插件进程必须在该端口上提供 `omniflux.plugin.v1.PluginService` gRPC 服务。




