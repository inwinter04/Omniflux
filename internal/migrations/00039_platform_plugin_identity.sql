-- +goose Up
-- 兼容已经执行过旧 00038 的环境：把按版本拆开的逻辑插件合并为一条记录。
-- +goose StatementBegin
DO $$
DECLARE
    has_old_model boolean;
BEGIN
    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'platform_plugins'
          AND column_name = 'version'
    ) INTO has_old_model;

    IF has_old_model THEN
        CREATE TEMP TABLE plugin_versions_to_merge ON COMMIT DROP AS
        SELECT p.id AS old_plugin_id,
               p.organization_id,
               p.name,
               p.version,
               p.package_name,
               p.package_size,
               p.package_sha256,
               p.package_data,
               p.manifest,
               p.status,
               p.created_at
        FROM platform_plugins p;

        CREATE TEMP TABLE canonical_plugins ON COMMIT DROP AS
        SELECT DISTINCT ON (organization_id, name)
               id, organization_id, name, version, status, created_at, updated_at
        FROM platform_plugins
        ORDER BY organization_id, name, created_at DESC, updated_at DESC;

        DELETE FROM plugin_versions;
        DELETE FROM platform_plugins p
        WHERE NOT EXISTS (
            SELECT 1 FROM canonical_plugins c
            WHERE c.id = p.id
        );

        ALTER TABLE platform_plugins
            DROP COLUMN version,
            DROP COLUMN runtime_type,
            DROP COLUMN entrypoint,
            DROP COLUMN package_name,
            DROP COLUMN package_size,
            DROP COLUMN package_sha256,
            DROP COLUMN package_data,
            DROP COLUMN manifest;
        ALTER TABLE platform_plugins
            ADD COLUMN current_version text;
        ALTER TABLE platform_plugins
            DROP CONSTRAINT IF EXISTS platform_plugins_organization_id_name_version_key,
            ADD CONSTRAINT platform_plugins_organization_id_name_key UNIQUE (organization_id, name);

        UPDATE platform_plugins p
        SET current_version = c.version,
            status = CASE
                WHEN EXISTS (
                    SELECT 1 FROM plugin_versions_to_merge m
                    WHERE m.organization_id = c.organization_id
                      AND m.name = c.name
                      AND m.status = 'running'
                ) THEN 'running'
                ELSE c.status
            END,
            created_at = c.created_at,
            updated_at = c.updated_at
        FROM canonical_plugins c
        WHERE c.id = p.id;
        ALTER TABLE platform_plugins
            ALTER COLUMN current_version SET NOT NULL;

        INSERT INTO plugin_versions(
            plugin_id, version, package_name, package_size, package_sha256, package_data, manifest, created_at
        )
        SELECT p.id,
               m.version,
               m.package_name,
               m.package_size,
               m.package_sha256,
               m.package_data,
               m.manifest,
               m.created_at
        FROM plugin_versions_to_merge m
        JOIN platform_plugins p
          ON p.organization_id = m.organization_id
         AND p.name = m.name;

    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'public'
          AND table_name = 'platform_plugins'
          AND column_name = 'current_version'
    ) THEN
        RAISE EXCEPTION 'cannot downgrade platform plugin identity without rebuilding versioned plugin rows';
    END IF;
END $$;
-- +goose StatementEnd
