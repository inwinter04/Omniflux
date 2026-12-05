package plugin

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type Manager struct {
	mu      sync.Mutex
	clients map[string]*Client
}

func NewManager() *Manager {
	return &Manager{clients: make(map[string]*Client)}
}

func (m *Manager) Start(key string, manifest Manifest, packageName string, packageData []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.clients[key]; exists {
		return fmt.Errorf("plugin %q: already managed", manifest.Name)
	}
	client := NewClient(manifest, packageName, packageData)
	if err := client.Start(); err != nil {
		return err
	}
	m.clients[key] = client
	return nil
}

func (m *Manager) Invoke(ctx context.Context, key string, input []byte) (*InvokeResponse, error) {
	m.mu.Lock()
	client, exists := m.clients[key]
	if !exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("plugin %q: not managed", key)
	}
	timeout := client.manifest.Runtime.InvokeTimeoutSeconds
	m.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	return client.Invoke(callCtx, input)
}

func (m *Manager) Stop(key string) error {
	m.mu.Lock()
	client, exists := m.clients[key]
	if !exists {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q: not managed", key)
	}
	delete(m.clients, key)
	m.mu.Unlock()

	client.Close()
	return nil
}

func (m *Manager) IsManaged(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, exists := m.clients[key]
	return exists
}

func (m *Manager) Health(ctx context.Context, key string) (*HealthResponse, error) {
	m.mu.Lock()
	client, exists := m.clients[key]
	if !exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("plugin %q: not managed", key)
	}
	timeout := client.manifest.Runtime.InvokeTimeoutSeconds
	m.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	return client.Health(callCtx)
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	clients := make([]*Client, 0, len(m.clients))
	for key, client := range m.clients {
		clients = append(clients, client)
		delete(m.clients, key)
	}
	m.mu.Unlock()

	for _, client := range clients {
		client.Close()
	}
}
