# Omniflux Python 插件 SDK

Python 插件实现 `omniflux.plugin.v1.PluginService`，并通过本 SDK 启动 gRPC 服务。

平台启动插件时会传入：

```text
OMNIFLUX_PLUGIN_PORT
```

SDK 会自动读取该变量并监听对应端口。

## 示例

```python
from omniflux_plugin import PluginServer
from omniflux_plugin.plugin.v1 import plugin_pb2, plugin_pb2_grpc


class EchoPlugin(plugin_pb2_grpc.PluginServiceServicer):
    def Invoke(self, request, context):
        return plugin_pb2.InvokeResponse(output=request.input)


if __name__ == "__main__":
    PluginServer(EchoPlugin()).serve()
```

打包为 `.ofp`：

```text
python-echo.ofp
├── plugin.json
└── main.py
```

## 扩展点声明

```python
from omniflux_plugin import Manifest, Runtime, UIExtension

manifest = Manifest(
    name="python-echo",
    version="1.0.0",
    runtime=Runtime("binary", "python-echo", 10, 5),
    extension_points=["guardrail", "audit"],
    ui_extensions=[UIExtension(
        "action",
        "plugin.detail",
        {"default": "运行 Echo", "zh-CN": "运行 Echo", "en-US": "Run echo"},
        "builtin-action",
        props={"input": {}, "button_text": {"default": "运行 Echo", "zh-CN": "运行 Echo", "en-US": "Run echo"}},
        order=10,
    )],
)
manifest.validate()
```

`Invoke` 收到 `{"extension_point":"...","payload":...}` 时，返回 `{"action":"continue"}` 或 `{"action":"block","reason":"..."}`。
