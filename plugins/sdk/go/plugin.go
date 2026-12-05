package plugin

import (
	"fmt"
	"net"
	"os"
	"strconv"

	"google.golang.org/grpc"

	pluginv1 "github.com/inwinter04/omniflux/internal/plugin"
)

type Server struct {
	service pluginv1.PluginServiceServer
	port    int
}

func NewServer(service pluginv1.PluginServiceServer) *Server {
	return &Server{service: service}
}

func (s *Server) Serve() error {
	port := s.port
	if port == 0 {
		port = pluginPortFromEnv()
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	server := grpc.NewServer()
	pluginv1.RegisterPluginServiceServer(server, s.service)
	return server.Serve(listener)
}

func pluginPortFromEnv() int {
	value := os.Getenv("OMNIFLUX_PLUGIN_PORT")
	if value == "" {
		return 50051
	}
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 {
		return 50051
	}
	return port
}
