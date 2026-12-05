package plugin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	store   *Store
	manager *Manager
}

type PluginStatus struct {
	Plugin Plugin  `json:"plugin"`
	Health *string `json:"health"`
}

var ErrPluginDisabled = fmt.Errorf("plugin disabled")

func NewService(pool *pgxpool.Pool, manager *Manager) *Service {
	return &Service{store: NewStore(pool), manager: manager}
}

func (s *Service) InstallPackage(ctx context.Context, organizationID, actorUserID uuid.UUID, filename string, data []byte) (Plugin, error) {
	manifest, err := ParsePackage(data, filename)
	if err != nil {
		return Plugin{}, err
	}
	item := Plugin{
		OrganizationID: organizationID,
		Name:           manifest.Name,
		Version:        manifest.Version,
		RuntimeType:    manifest.Runtime.Type,
		Entrypoint:     manifest.Runtime.Entrypoint,
		PackageName:    filename,
		PackageSize:    int64(len(data)),
		PackageSha256:  PackageHash(data),
		PackageData:    data,
		Manifest:       manifest,
	}
	created, err := s.store.Create(ctx, organizationID, item)
	if err != nil {
		return Plugin{}, err
	}
	if err := writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.installed", Plugin{}, created); err != nil {
		return created, err
	}
	return created, nil
}

func (s *Service) UpgradePackage(ctx context.Context, organizationID, actorUserID, id uuid.UUID, filename string, data []byte) (Plugin, error) {
	current, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	manifest, err := ParsePackage(data, filename)
	if err != nil {
		return Plugin{}, err
	}
	if manifest.Name != current.Name {
		return Plugin{}, fmt.Errorf("plugin package name %q does not match installed plugin %q", manifest.Name, current.Name)
	}
	if manifest.Version == current.Version {
		return Plugin{}, ErrPluginAlreadyExists
	}

	before := current
	wasRunning := current.Status == PluginStatusRunning && s.manager.IsManaged(current.ID.String())
	if wasRunning {
		if err := s.manager.Stop(current.ID.String()); err != nil {
			return current, err
		}
	}
	next := current
	next.Version = manifest.Version
	next.RuntimeType = manifest.Runtime.Type
	next.Entrypoint = manifest.Runtime.Entrypoint
	next.PackageName = filename
	next.PackageSize = int64(len(data))
	next.PackageSha256 = PackageHash(data)
	next.PackageData = data
	next.Manifest = manifest
	item, err := s.store.UpdatePackage(ctx, organizationID, id, next)
	if err != nil {
		return Plugin{}, err
	}
	if wasRunning {
		item, err = s.Start(ctx, organizationID, id)
		if err != nil {
			return item, err
		}
	}
	if err := writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.upgraded", before, item); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) Rollback(ctx context.Context, organizationID, actorUserID, id uuid.UUID, version string) (Plugin, error) {
	current, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	target, err := s.store.GetVersion(ctx, organizationID, id, version)
	if err != nil {
		return Plugin{}, err
	}
	if target.Version == current.Version {
		return current, nil
	}

	before := current
	wasRunning := current.Status == PluginStatusRunning && s.manager.IsManaged(current.ID.String())
	if wasRunning {
		if err := s.manager.Stop(current.ID.String()); err != nil {
			return current, err
		}
	}
	next := current
	next.Version = target.Version
	next.RuntimeType = target.Manifest.Runtime.Type
	next.Entrypoint = target.Manifest.Runtime.Entrypoint
	next.PackageName = target.PackageName
	next.PackageSize = target.PackageSize
	next.PackageSha256 = target.PackageSha256
	next.PackageData = target.PackageData
	next.Manifest = target.Manifest
	item, err := s.store.SetCurrentVersion(ctx, organizationID, id, target.Version)
	if err != nil {
		return Plugin{}, err
	}
	if wasRunning {
		item, err = s.Start(ctx, organizationID, id)
		if err != nil {
			return item, err
		}
	}
	if err := writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.rolled_back", before, item); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) Versions(ctx context.Context, organizationID, id uuid.UUID) ([]PluginVersion, error) {
	if _, err := s.store.Get(ctx, organizationID, id); err != nil {
		return nil, err
	}
	return s.store.ListVersions(ctx, organizationID, id)
}

func (s *Service) Enable(ctx context.Context, organizationID, actorUserID, id uuid.UUID) (Plugin, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	if item.Status != PluginStatusDisabled {
		return item, nil
	}
	item, err = s.store.SetStatus(ctx, organizationID, id, PluginStatusStopped)
	if err != nil {
		return Plugin{}, err
	}
	if err := writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.enabled", Plugin{}, item); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) Disable(ctx context.Context, organizationID, actorUserID, id uuid.UUID) (Plugin, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	if item.Status == PluginStatusDisabled {
		return item, nil
	}
	before := item
	key := item.ID.String()
	if s.manager.IsManaged(key) {
		if err := s.manager.Stop(key); err != nil {
			return item, err
		}
	}
	item, err = s.store.SetStatus(ctx, organizationID, id, PluginStatusDisabled)
	if err != nil {
		return Plugin{}, err
	}
	if err := writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.disabled", before, item); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) Uninstall(ctx context.Context, organizationID, actorUserID, id uuid.UUID) error {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return err
	}
	key := item.ID.String()
	if s.manager.IsManaged(key) {
		if err := s.manager.Stop(key); err != nil {
			return err
		}
	}
	if err := s.store.Delete(ctx, organizationID, id); err != nil {
		return err
	}
	return writeLifecycleAudit(ctx, s.store.pool, organizationID, actorUserID,
		"platform_plugin.uninstalled", item, Plugin{})
}

func (s *Service) List(ctx context.Context, organizationID uuid.UUID) ([]Plugin, error) {
	return s.store.List(ctx, organizationID)
}

func (s *Service) Get(ctx context.Context, organizationID, id uuid.UUID) (Plugin, error) {
	return s.store.Get(ctx, organizationID, id)
}

func (s *Service) Start(ctx context.Context, organizationID, id uuid.UUID) (Plugin, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	if item.Status == PluginStatusDisabled {
		return item, ErrPluginDisabled
	}
	key := item.ID.String()
	if item.Status == PluginStatusRunning && s.manager.IsManaged(key) {
		return item, nil
	}
	if err := s.manager.Start(key, item.Manifest, item.PackageName, item.PackageData); err != nil {
		failed, markErr := s.store.SetStatus(ctx, organizationID, id, PluginStatusFailed)
		if markErr != nil {
			return failed, markErr
		}
		return failed, err
	}
	return s.store.SetStatus(ctx, organizationID, id, PluginStatusRunning)
}

func (s *Service) Stop(ctx context.Context, organizationID, id uuid.UUID) (Plugin, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return Plugin{}, err
	}
	if item.Status == PluginStatusDisabled {
		return item, ErrPluginDisabled
	}
	key := item.ID.String()
	if s.manager.IsManaged(key) {
		if err := s.manager.Stop(key); err != nil {
			return item, err
		}
	} else if item.Status != PluginStatusRunning {
		return item, ErrPluginNotRunning
	}
	return s.store.SetStatus(ctx, organizationID, id, PluginStatusStopped)
}

func (s *Service) Invoke(ctx context.Context, organizationID, id, actorUserID uuid.UUID, input []byte) ([]byte, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return nil, err
	}
	if item.Status != PluginStatusRunning {
		return nil, ErrPluginNotRunning
	}
	response, err := s.manager.Invoke(ctx, item.ID.String(), input)
	if err != nil {
		return nil, err
	}
	if err := writeInvocationAudit(ctx, s.store.pool, organizationID, actorUserID, item); err != nil {
		return nil, err
	}
	actor := actorUserID
	if _, err := s.InvokeExtensionPoint(ctx, organizationID, string(ExtensionAudit), &actor, "user", map[string]any{
		"event":       "plugin.invoked",
		"plugin_id":   item.ID.String(),
		"plugin_name": item.Name,
		"version":     item.Version,
		"actor":       "user",
	}); err != nil {
		return nil, err
	}
	return response.GetOutput(), nil
}

func (s *Service) Status(ctx context.Context, organizationID, id uuid.UUID) (PluginStatus, error) {
	item, err := s.store.Get(ctx, organizationID, id)
	if err != nil {
		return PluginStatus{}, err
	}
	health := "unknown"
	if item.Status == PluginStatusRunning {
		key := item.ID.String()
		if !s.manager.IsManaged(key) {
			// 后端重启后内存连接会丢失；数据库仍标记 running 时自动重连插件包。
			if err := s.manager.Start(key, item.Manifest, item.PackageName, item.PackageData); err != nil {
				health = "unreachable"
				failed, markErr := s.store.SetStatus(ctx, organizationID, id, PluginStatusFailed)
				if markErr != nil {
					return PluginStatus{}, markErr
				}
				return PluginStatus{Plugin: failed, Health: &health}, nil
			}
			item, err = s.store.SetStatus(ctx, organizationID, id, PluginStatusRunning)
			if err != nil {
				return PluginStatus{}, err
			}
		}
		response, err := s.manager.Health(ctx, key)
		if err != nil {
			failed, markErr := s.store.SetStatus(ctx, organizationID, id, PluginStatusFailed)
			if markErr != nil {
				return PluginStatus{}, markErr
			}
			return PluginStatus{Plugin: failed, Health: &health}, nil
		}
		health = response.GetStatus()
	}
	return PluginStatus{Plugin: item, Health: &health}, nil
}

func (s *Service) Close() {
	s.manager.StopAll()
}

func writeInvocationAudit(ctx context.Context, pool *pgxpool.Pool, organizationID, actorUserID uuid.UUID, item Plugin) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO audit_events(
			organization_id, actor_user_id, actor_type, action, resource_type, resource_id,
			before_state, after_state
		)
		VALUES ($1,$2,'user','platform_plugin.invoked','platform_plugin',$3,'{}'::jsonb,$4::jsonb)
	`, organizationID, actorUserID, item.ID.String(), stateJSON(map[string]any{
		"name":           item.Name,
		"version":        item.Version,
		"package_sha256": item.PackageSha256,
	}))
	return err
}

func writeLifecycleAudit(ctx context.Context, pool *pgxpool.Pool, organizationID, actorUserID uuid.UUID,
	action string, before, after Plugin) error {
	beforeState := map[string]any{}
	if before.ID != uuid.Nil {
		beforeState = pluginAuditState(before)
	}
	afterState := map[string]any{}
	if after.ID != uuid.Nil {
		afterState = pluginAuditState(after)
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO audit_events(
			organization_id, actor_user_id, actor_type, action, resource_type, resource_id,
			before_state, after_state
		)
		VALUES ($1,$2,'user',$3,'platform_plugin',$4,$5::jsonb,$6::jsonb)
	`, organizationID, actorUserID, action, after.ID.String(), stateJSON(beforeState), stateJSON(afterState))
	return err
}

func pluginAuditState(item Plugin) map[string]any {
	return map[string]any{
		"name":           item.Name,
		"version":        item.Version,
		"status":         item.Status,
		"package_name":   item.PackageName,
		"package_size":   item.PackageSize,
		"package_sha256": item.PackageSha256,
	}
}

func stateJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(data)
}
