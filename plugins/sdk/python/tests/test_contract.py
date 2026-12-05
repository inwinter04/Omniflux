import unittest

from omniflux_plugin import Manifest, PluginClient, PluginServer, Runtime, UIExtension
from omniflux_plugin.plugin.v1 import plugin_pb2, plugin_pb2_grpc


class EchoPlugin(plugin_pb2_grpc.PluginServiceServicer):
    def GetInfo(self, request, context):
        return plugin_pb2.PluginInfoResponse(name="python-echo", version="1.0.0", runtime="python")

    def Health(self, request, context):
        return plugin_pb2.HealthResponse(status="ok")

    def Invoke(self, request, context):
        return plugin_pb2.InvokeResponse(output=request.input)

    def Shutdown(self, request, context):
        return plugin_pb2.ShutdownResponse(accepted=True)


class ManifestTest(unittest.TestCase):
    def test_validate_accepts_extension_and_ui_declarations(self):
        manifest = Manifest(
            name="python-echo",
            version="1.0.0",
            runtime=Runtime("binary", "python-echo", 10, 5),
            extension_points=["guardrail", "audit"],
            ui_extensions=[UIExtension("action", "plugin.detail", "Run echo", "builtin-action", order=10)],
        )
        manifest.validate()
        self.assertEqual(["guardrail", "audit"], manifest.extension_points)

    def test_validate_accepts_localized_ui_text(self):
        manifest = Manifest(
            name="python-echo",
            version="1.0.0",
            runtime=Runtime("binary", "python-echo", 10, 5),
            ui_extensions=[UIExtension(
                "table", "plugin.detail",
                {"default": "Extension points", "zh-CN": "扩展点"},
                "builtin-table", order=10,
            )],
        )
        manifest.validate()


class ContractTest(unittest.TestCase):
    def test_invoke_returns_input(self):
        server = PluginServer(EchoPlugin(), port=0)
        port = server.start()
        self.addCleanup(server.stop)
        try:
            with PluginClient(f"127.0.0.1:{port}") as client:
                output = client.invoke(b"hello omniflux")
                self.assertEqual(b"hello omniflux", output)
        finally:
            server.stop()


if __name__ == "__main__":
    unittest.main()
