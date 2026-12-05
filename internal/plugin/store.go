package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	PluginStatusStopped  = "stopped"
	PluginStatusRunning  = "running"
	PluginStatusFailed   = "failed"
	PluginStatusDisabled = "disabled"
)

var (
	ErrPluginNotFound        = errors.New("plugin not found")
	ErrPluginAlreadyExists   = errors.New("plugin already exists")
	ErrPluginNotRunning      = errors.New("plugin not running")
	ErrPluginVersionNotFound = errors.New("plugin version not found")
)

// Plugin 是逻辑插件。运行时和包信息来自 current_version 指向的版本记录。
type Plugin struct {
	ID             uuid.UUID `json:"id"`
	OrganizationID uuid.UUID `json:"organization_id"`
	Name           string    `json:"name"`
	Version        string    `json:"version"`
	RuntimeType    string    `json:"runtime_type"`
	Entrypoint     string    `json:"entrypoint"`
	PackageName    string    `json:"package_name"`
	PackageSize    int64     `json:"package_size"`
	PackageSha256  string    `json:"package_sha256"`
	PackageData    []byte    `json:"-"`
	Manifest       Manifest  `json:"manifest"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type PluginVersion struct {
	ID            uuid.UUID `json:"id"`
	PluginID      uuid.UUID `json:"plugin_id"`
	Version       string    `json:"version"`
	PackageName   string    `json:"package_name"`
	PackageSize   int64     `json:"package_size"`
	PackageSha256 string    `json:"package_sha256"`
	PackageData   []byte    `json:"-"`
	Manifest      Manifest  `json:"manifest"`
	CreatedAt     time.Time `json:"created_at"`
}

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

const pluginColumns = `p.id, p.organization_id, p.name, p.current_version,
v.manifest->'runtime'->>'type' AS runtime_type, v.manifest->'runtime'->>'entrypoint' AS entrypoint, v.package_name, v.package_size, v.package_sha256,
v.package_data, v.manifest, p.status, p.created_at, p.updated_at`

const pluginColumnsNoData = `p.id, p.organization_id, p.name, p.current_version,
v.manifest->'runtime'->>'type' AS runtime_type, v.manifest->'runtime'->>'entrypoint' AS entrypoint, v.package_name, v.package_size, v.package_sha256,
NULL::bytea, v.manifest, p.status, p.created_at, p.updated_at`

const pluginFrom = `FROM platform_plugins p
JOIN plugin_versions v ON v.plugin_id = p.id AND v.version = p.current_version`

func pluginFromRow(scan func(dest ...any) error) (Plugin, error) {
	item := Plugin{}
	var manifestData []byte
	if err := scan(&item.ID, &item.OrganizationID, &item.Name, &item.Version,
		&item.RuntimeType, &item.Entrypoint, &item.PackageName, &item.PackageSize,
		&item.PackageSha256, &item.PackageData, &manifestData, &item.Status,
		&item.CreatedAt, &item.UpdatedAt); err != nil {
		return Plugin{}, err
	}
	if err := json.Unmarshal(manifestData, &item.Manifest); err != nil {
		return Plugin{}, fmt.Errorf("decode stored plugin manifest: %w", err)
	}
	return item, nil
}

func (s *Store) List(ctx context.Context, organizationID uuid.UUID) ([]Plugin, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+pluginColumnsNoData+` `+pluginFrom+` WHERE p.organization_id=$1 ORDER BY p.updated_at DESC`,
		organizationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []Plugin{}
	for rows.Next() {
		item, err := pluginFromRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) Get(ctx context.Context, organizationID, id uuid.UUID) (Plugin, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+pluginColumns+` `+pluginFrom+` WHERE p.organization_id=$1 AND p.id=$2`,
		organizationID, id)
	item, err := pluginFromRow(row.Scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, ErrPluginNotFound
	}
	return item, err
}

func (s *Store) Create(ctx context.Context, organizationID uuid.UUID, item Plugin) (Plugin, error) {
	manifestData, err := json.Marshal(item.Manifest)
	if err != nil {
		return Plugin{}, fmt.Errorf("encode plugin manifest: %w", err)
	}
	id := uuid.New()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Plugin{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existingID uuid.UUID
	err = tx.QueryRow(ctx,
		`SELECT id FROM platform_plugins WHERE organization_id=$1 AND name=$2 FOR UPDATE`,
		organizationID, item.Name).Scan(&existingID)
	if err == nil {
		return Plugin{}, ErrPluginAlreadyExists
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO platform_plugins(id, organization_id, name, current_version, status)
		VALUES ($1,$2,$3,$4,$5)
	`, id, organizationID, item.Name, item.Version, PluginStatusStopped)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "platform_plugins_organization_id_name_key" {
			return Plugin{}, ErrPluginAlreadyExists
		}
		return Plugin{}, err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO plugin_versions(
			plugin_id, version, package_name, package_size, package_sha256, package_data, manifest
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb)
	`, id, item.Version, item.PackageName, item.PackageSize, item.PackageSha256,
		item.PackageData, manifestData)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "plugin_versions_plugin_id_version_key" {
			return Plugin{}, ErrPluginAlreadyExists
		}
		return Plugin{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Plugin{}, err
	}
	return s.Get(ctx, organizationID, id)
}

func (s *Store) SetStatus(ctx context.Context, organizationID, id uuid.UUID, status string) (Plugin, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE platform_plugins SET status=$3, updated_at=now()
		WHERE organization_id=$1 AND id=$2
	`, organizationID, id, status)
	if err != nil {
		return Plugin{}, err
	}
	if tag.RowsAffected() == 0 {
		return Plugin{}, ErrPluginNotFound
	}
	return s.Get(ctx, organizationID, id)
}

func (s *Store) ListByExtensionPoint(ctx context.Context, organizationID uuid.UUID, point string) ([]Plugin, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+pluginColumns+` `+pluginFrom+` WHERE p.organization_id=$1 AND p.status=$2 AND v.manifest->'extension_points' ? $3::text
		 ORDER BY p.updated_at DESC`,
		organizationID, PluginStatusRunning, point)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []Plugin{}
	for rows.Next() {
		item, err := pluginFromRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ListVersions(ctx context.Context, organizationID, pluginID uuid.UUID) ([]PluginVersion, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT v.id, v.plugin_id, v.version, v.package_name, v.package_size, v.package_sha256,
		       NULL::bytea, v.manifest, v.created_at
		FROM plugin_versions v
		JOIN platform_plugins p ON p.id=v.plugin_id
		WHERE p.organization_id=$1 AND v.plugin_id=$2
		ORDER BY v.created_at DESC, v.version DESC`, organizationID, pluginID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []PluginVersion{}
	for rows.Next() {
		var item PluginVersion
		var manifestData []byte
		if err := rows.Scan(&item.ID, &item.PluginID, &item.Version, &item.PackageName,
			&item.PackageSize, &item.PackageSha256, &item.PackageData, &manifestData,
			&item.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(manifestData, &item.Manifest); err != nil {
			return nil, fmt.Errorf("decode stored plugin version manifest: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetVersion(ctx context.Context, organizationID, pluginID uuid.UUID, version string) (PluginVersion, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT v.id, v.plugin_id, v.version, v.package_name, v.package_size, v.package_sha256,
		       v.package_data, v.manifest, v.created_at
		FROM plugin_versions v
		JOIN platform_plugins p ON p.id=v.plugin_id
		WHERE p.organization_id=$1 AND v.plugin_id=$2 AND v.version=$3`,
		organizationID, pluginID, version)
	var item PluginVersion
	var manifestData []byte
	err := row.Scan(&item.ID, &item.PluginID, &item.Version, &item.PackageName,
		&item.PackageSize, &item.PackageSha256, &item.PackageData, &manifestData,
		&item.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginVersion{}, ErrPluginVersionNotFound
	}
	if err != nil {
		return PluginVersion{}, err
	}
	if err := json.Unmarshal(manifestData, &item.Manifest); err != nil {
		return PluginVersion{}, fmt.Errorf("decode stored plugin version manifest: %w", err)
	}
	return item, nil
}

func (s *Store) UpdatePackage(ctx context.Context, organizationID, pluginID uuid.UUID, next Plugin) (Plugin, error) {
	manifestData, err := json.Marshal(next.Manifest)
	if err != nil {
		return Plugin{}, fmt.Errorf("encode plugin manifest: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Plugin{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id FROM platform_plugins
		WHERE organization_id=$1 AND id=$2 FOR UPDATE
	`, organizationID, pluginID).Scan(&currentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, ErrPluginNotFound
	}
	if err != nil {
		return Plugin{}, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO plugin_versions(
			plugin_id, version, package_name, package_size, package_sha256, package_data, manifest
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb)
	`, pluginID, next.Version, next.PackageName, next.PackageSize,
		next.PackageSha256, next.PackageData, manifestData)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "plugin_versions_plugin_id_version_key" {
			return Plugin{}, ErrPluginAlreadyExists
		}
		return Plugin{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE platform_plugins SET current_version=$3, updated_at=now()
		WHERE organization_id=$1 AND id=$2
	`, organizationID, pluginID, next.Version)
	if err != nil {
		return Plugin{}, err
	}
	if tag.RowsAffected() == 0 {
		return Plugin{}, ErrPluginNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return Plugin{}, err
	}
	return s.Get(ctx, organizationID, pluginID)
}

func (s *Store) SetCurrentVersion(ctx context.Context, organizationID, pluginID uuid.UUID, version string) (Plugin, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Plugin{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id FROM platform_plugins
		WHERE organization_id=$1 AND id=$2 FOR UPDATE
	`, organizationID, pluginID).Scan(&currentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, ErrPluginNotFound
	}
	if err != nil {
		return Plugin{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE platform_plugins SET current_version=$3, updated_at=now()
		WHERE organization_id=$1 AND id=$2
	`, organizationID, pluginID, version)
	if err != nil {
		return Plugin{}, err
	}
	if tag.RowsAffected() == 0 {
		return Plugin{}, ErrPluginNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return Plugin{}, err
	}
	return s.Get(ctx, organizationID, pluginID)
}

func (s *Store) Delete(ctx context.Context, organizationID, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM platform_plugins WHERE organization_id=$1 AND id=$2`, organizationID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrPluginNotFound
	}
	return nil
}
