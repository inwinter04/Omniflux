-- +goose Up
-- +goose StatementBegin
ALTER TABLE assets DROP CONSTRAINT assets_asset_type_check;
ALTER TABLE assets ADD CONSTRAINT assets_asset_type_check CHECK (
    asset_type IN ('prompt_template', 'agent', 'datasource', 'knowledge_base', 'plugin')
);

CREATE TABLE asset_secrets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id uuid NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    field_name text NOT NULL CHECK (length(field_name) > 0),
    key_id text NOT NULL,
    ciphertext bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (asset_id, field_name)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM asset_secrets WHERE asset_id IN (
    SELECT id FROM assets WHERE asset_type IN ('datasource', 'knowledge_base', 'plugin')
);
DROP TRIGGER IF EXISTS asset_versions_protect_update ON asset_versions;
DROP TRIGGER IF EXISTS asset_versions_protect_delete ON asset_versions;
UPDATE assets SET current_version_id = NULL
WHERE asset_type IN ('datasource', 'knowledge_base', 'plugin');
DELETE FROM asset_versions
WHERE asset_id IN (SELECT id FROM assets WHERE asset_type IN ('datasource', 'knowledge_base', 'plugin'));
DELETE FROM assets WHERE asset_type IN ('datasource', 'knowledge_base', 'plugin');
CREATE TRIGGER asset_versions_protect_update BEFORE UPDATE ON asset_versions
FOR EACH ROW EXECUTE FUNCTION protect_asset_version();
CREATE TRIGGER asset_versions_protect_delete BEFORE DELETE ON asset_versions
FOR EACH ROW EXECUTE FUNCTION protect_asset_version();
ALTER TABLE assets DROP CONSTRAINT assets_asset_type_check;
ALTER TABLE assets ADD CONSTRAINT assets_asset_type_check CHECK (asset_type IN ('prompt_template', 'agent'));
-- +goose StatementEnd
