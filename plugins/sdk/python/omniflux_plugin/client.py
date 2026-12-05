"""供宿主或其他调用方使用的 Python gRPC 客户端。"""

import grpc

from .plugin.v1 import plugin_pb2, plugin_pb2_grpc


class PluginClient:
    def __init__(self, target, timeout=5.0):
        self.channel = grpc.insecure_channel(target)
        self.stub = plugin_pb2_grpc.PluginServiceStub(self.channel)
        self.timeout = timeout

    def get_info(self):
        return self.stub.GetInfo(plugin_pb2.PluginInfoRequest(), timeout=self.timeout)

    def health(self):
        return self.stub.Health(plugin_pb2.HealthRequest(), timeout=self.timeout)

    def invoke(self, input_bytes):
        request = plugin_pb2.InvokeRequest(input=input_bytes)
        return self.stub.Invoke(request, timeout=self.timeout).output

    def shutdown(self):
        return self.stub.Shutdown(plugin_pb2.ShutdownRequest(), timeout=self.timeout)

    def close(self):
        self.channel.close()

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc_value, traceback):
        self.close()
