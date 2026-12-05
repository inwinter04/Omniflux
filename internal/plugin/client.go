package plugin

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Client 管理一个插件包的解包、进程和 gRPC 连接。
type Client struct {
	manifest    Manifest
	packageName string
	packageData []byte

	process    *exec.Cmd
	connection *grpc.ClientConn
	service    PluginServiceClient
	workDir    string
	port       int
}

func NewClient(manifest Manifest, packageName string, packageData []byte) *Client {
	return &Client{
		manifest:    manifest,
		packageName: packageName,
		packageData: packageData,
	}
}

func (c *Client) Start() error {
	if c.service != nil {
		return fmt.Errorf("plugin %q: already started", c.manifest.Name)
	}

	workDir, err := os.MkdirTemp("", "omniflux-plugin-*")
	if err != nil {
		return fmt.Errorf("create plugin workspace: %w", err)
	}
	c.workDir = workDir

	packagePath, err := ExtractPackage(c.packageData, workDir)
	if err != nil {
		c.cleanup()
		return fmt.Errorf("extract plugin %q: %w", c.manifest.Name, err)
	}
	if packagePath == "" {
		packagePath = filepath.Join(workDir, filepath.FromSlash(c.manifest.Runtime.Entrypoint))
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		c.cleanup()
		return fmt.Errorf("allocate plugin port: %w", err)
	}
	c.port = listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	command, args, err := c.command(packagePath)
	if err != nil {
		c.cleanup()
		return err
	}
	process := exec.Command(command, args...)
	process.Env = append(os.Environ(), "OMNIFLUX_PLUGIN_PORT="+strconv.Itoa(c.port))
	for key, value := range c.manifest.Runtime.Env {
		process.Env = append(process.Env, key+"="+value)
	}
	process.Stdout = os.Stdout
	process.Stderr = os.Stderr
	if err := process.Start(); err != nil {
		c.cleanup()
		return fmt.Errorf("start plugin %q: %w", c.manifest.Name, err)
	}
	c.process = process

	connection, err := grpc.NewClient(
		fmt.Sprintf("127.0.0.1:%d", c.port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		c.cleanup()
		return fmt.Errorf("connect plugin %q: %w", c.manifest.Name, err)
	}
	service := NewPluginServiceClient(connection)
	startCtx, cancel := context.WithTimeout(context.Background(), time.Duration(c.manifest.Runtime.StartTimeoutSeconds)*time.Second)
	_, err = service.Health(startCtx, &HealthRequest{}, grpc.WaitForReady(true))
	cancel()
	if err != nil {
		c.cleanup()
		return fmt.Errorf("start plugin %q: %w", c.manifest.Name, err)
	}

	c.connection = connection
	c.service = service
	return nil
}

func (c *Client) command(packagePath string) (string, []string, error) {
	switch c.manifest.Runtime.Type {
	case RuntimeBinary:
		return packagePath, c.manifest.Runtime.Args, nil
	case RuntimeJar:
		return "java", append([]string{"-jar", packagePath}, c.manifest.Runtime.Args...), nil
	default:
		return "", nil, fmt.Errorf("plugin %q: unsupported runtime type %q", c.manifest.Name, c.manifest.Runtime.Type)
	}
}

func (c *Client) GetInfo(ctx context.Context) (*PluginInfoResponse, error) {
	service, err := c.currentService()
	if err != nil {
		return nil, err
	}
	return service.GetInfo(ctx, &PluginInfoRequest{})
}

func (c *Client) Health(ctx context.Context) (*HealthResponse, error) {
	service, err := c.currentService()
	if err != nil {
		return nil, err
	}
	return service.Health(ctx, &HealthRequest{})
}

func (c *Client) Invoke(ctx context.Context, input []byte) (*InvokeResponse, error) {
	service, err := c.currentService()
	if err != nil {
		return nil, err
	}
	return service.Invoke(ctx, &InvokeRequest{Input: input})
}

func (c *Client) Shutdown(ctx context.Context) (*ShutdownResponse, error) {
	service, err := c.currentService()
	if err != nil {
		return nil, err
	}
	response, err := service.Shutdown(ctx, &ShutdownRequest{})
	c.Close()
	return response, err
}

func (c *Client) Close() {
	c.cleanup()
}

func (c *Client) currentService() (PluginServiceClient, error) {
	if c.service == nil {
		return nil, fmt.Errorf("plugin %q: not started", c.manifest.Name)
	}
	return c.service, nil
}

func (c *Client) cleanup() {
	if c.process != nil && c.process.Process != nil {
		_ = c.process.Process.Kill()
		_, _ = c.process.Process.Wait()
		c.process = nil
	}
	if c.connection != nil {
		_ = c.connection.Close()
		c.connection = nil
	}
	c.service = nil
	if c.workDir != "" {
		_ = os.RemoveAll(c.workDir)
		c.workDir = ""
	}
}

var _ = bytes.MinRead
