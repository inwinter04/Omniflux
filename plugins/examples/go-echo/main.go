package main

import (
	"context"
	"encoding/json"

	pluginv1 "github.com/inwinter04/omniflux/internal/plugin"
	pluginsdk "github.com/inwinter04/omniflux/plugins/sdk/go"
)

type echoPlugin struct {
	pluginv1.UnimplementedPluginServiceServer
}

func (echoPlugin) GetInfo(context.Context, *pluginv1.PluginInfoRequest) (*pluginv1.PluginInfoResponse, error) {
	return &pluginv1.PluginInfoResponse{Name: "go-echo", Version: "1.3.0", Runtime: "go"}, nil
}

func (echoPlugin) Health(context.Context, *pluginv1.HealthRequest) (*pluginv1.HealthResponse, error) {
	return &pluginv1.HealthResponse{Status: "ok"}, nil
}

func (echoPlugin) Invoke(_ context.Context, request *pluginv1.InvokeRequest) (*pluginv1.InvokeResponse, error) {
	var envelope struct {
		ExtensionPoint string          `json:"extension_point"`
		Payload        json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(request.GetInput(), &envelope) == nil && envelope.ExtensionPoint != "" {
		output, _ := json.Marshal(map[string]any{
			"action":          "continue",
			"extension_point": envelope.ExtensionPoint,
			"payload":         envelope.Payload,
		})
		return &pluginv1.InvokeResponse{Output: output}, nil
	}
	return &pluginv1.InvokeResponse{Output: request.GetInput()}, nil
}

func (echoPlugin) Shutdown(context.Context, *pluginv1.ShutdownRequest) (*pluginv1.ShutdownResponse, error) {
	return &pluginv1.ShutdownResponse{Accepted: true}, nil
}

func main() {
	if err := pluginsdk.NewServer(echoPlugin{}).Serve(); err != nil {
		panic(err)
	}
}
