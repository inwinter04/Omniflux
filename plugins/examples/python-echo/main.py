"""回声插件：普通输入原样返回，平台扩展输入返回 continue 决策。"""

import json
import os

from omniflux_plugin import PluginServer
from omniflux_plugin.plugin.v1 import plugin_pb2, plugin_pb2_grpc


class EchoPlugin(plugin_pb2_grpc.PluginServiceServicer):
    def GetInfo(self, request, context):
        return plugin_pb2.PluginInfoResponse(
            name="python-echo", version="1.1.0", runtime="python"
        )

    def Health(self, request, context):
        return plugin_pb2.HealthResponse(status="ok")

    def Invoke(self, request, context):
        try:
            envelope = json.loads(request.input)
        except (TypeError, ValueError):
            envelope = {}
        if envelope.get("extension_point"):
            return plugin_pb2.InvokeResponse(output=json.dumps({
                "action": "continue",
                "extension_point": envelope["extension_point"],
                "payload": envelope.get("payload"),
            }))
        return plugin_pb2.InvokeResponse(output=request.input)

    def Shutdown(self, request, context):
        return plugin_pb2.ShutdownResponse(accepted=True)


if __name__ == "__main__":
    PluginServer(EchoPlugin(), port=int(os.environ.get("OMNIFLUX_PLUGIN_PORT", "50052"))).serve()

