# Omniflux Go 插件 SDK

Go 插件实现 `PluginServiceServer`，并通过本 SDK 启动 gRPC 服务。

平台启动插件时会传入：

```text
OMNIFLUX_PLUGIN_PORT
```

SDK 会自动读取该变量并监听对应端口。

## 示例

```go
package main

import (
    "context"

    pluginv1 "github.com/inwinter04/omniflux/internal/plugin"
    sdk "github.com/inwinter04/omniflux/plugins/sdk/go"
)

type echoPlugin struct {
    pluginv1.UnimplementedPluginServiceServer
}

func (echoPlugin) Invoke(_ context.Context, req *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
    return &pluginv1.InvokeResponse{Output: req.GetInput()}, nil
}

func main() {
    if err := sdk.NewServer(echoPlugin{}).Serve(); err != nil {
        panic(err)
    }
}
```

打包为 `.ofp`：

```text
go-echo.ofp
├── plugin.json
└── go-echo.exe
```

## 标识与版本

manifest 只包含开发者声明的 `name` 和 `version`。`name` 是逻辑插件标识，`version` 是发布版本；插件 UUID 由平台生成并作为内部主键，SDK manifest 不声明 `id`。

## 扩展点声明

```go
manifest := sdk.Manifest{
    Name: "go-echo",
    Version: "1.0.0",
    ExtensionPoints: []sdk.ExtensionPoint{sdk.ExtensionPreChat, sdk.ExtensionAudit},
    UIExtensions: []sdk.UIExtension{{
        Type: sdk.UIExtensionPanel,
        Slot: "plugin.detail",
        Title: pluginv1.LocalizedText{
            Default: "Echo 摘要",
            Values: map[string]string{"zh-CN": "Echo 摘要", "en-US": "Echo summary"},
        },
        Component: "builtin-panel",
        Props: map[string]any{
            "text": map[string]any{
                "default": "来自插件声明的面板内容。",
                "zh-CN":   "来自插件声明的面板内容。",
                "en-US":   "Hello from plugin declaration.",
            },
        },
        Order: 10,
    }},
}
```

插件在 `Invoke` 中解析 `extension_point` 信封，并返回 `{"action":"continue"}` 或 `{"action":"block","reason":"..."}`。





