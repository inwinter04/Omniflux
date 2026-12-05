"""供 Python 插件进程使用的 gRPC 服务端。"""

from concurrent import futures

import grpc
import os

from .plugin.v1 import plugin_pb2_grpc


class PluginServer:
    def __init__(self, service, host="127.0.0.1", port=None):
        self.service = service
        self.host = host
        self.requested_port = port if port is not None else int(os.environ.get("OMNIFLUX_PLUGIN_PORT", "50051"))
        self.port = port
        self._server = None

    def start(self):
        """绑定端口并启动服务；返回实际监听端口。"""
        if self._server is not None:
            raise RuntimeError("plugin server is already started")

        server = grpc.server(futures.ThreadPoolExecutor())
        plugin_pb2_grpc.add_PluginServiceServicer_to_server(self.service, server)
        target = f"{self.host}:{self.requested_port}"
        self.port = server.add_insecure_port(target)
        if self.port == 0:
            raise RuntimeError(f"failed to bind plugin server to {target}")
        server.start()
        self._server = server
        return self.port

    def serve(self):
        """启动后阻塞等待进程终止。"""
        self.start()
        self._server.wait_for_termination()

    def stop(self, grace=None):
        if self._server is None:
            return
        self._server.stop(grace)
        self._server = None
