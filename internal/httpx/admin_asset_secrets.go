package httpx

import (
	"context"
	"errors"
	"net/http"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/vault"
)

type replaceAssetSecretsRequest struct {
	Secrets map[string]string `json:"secrets"`
}

// assetSecretFields 只暴露字段名,密文和明文永远不会进入资产读取响应。
func assetSecretFields(ctx context.Context, q rowQuerier, assetID uuid.UUID) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT field_name FROM asset_secrets WHERE asset_id = $1 ORDER BY field_name
	`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fields := []string{}
	for rows.Next() {
		var field string
		if err := rows.Scan(&field); err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return fields, nil
}

func allowedAssetSecretFields(assetType string) map[string]bool {
	switch assetType {
	case "datasource":
		return map[string]bool{"password": true, "token": true}
	case "knowledge_base", "plugin":
		return map[string]bool{"api_key": true, "token": true}
	default:
		return map[string]bool{}
	}
}

// loadAssetSecrets 供连通性测试读取当前值;返回值仅在请求生命周期内使用,不写日志。
func loadAssetSecrets(ctx context.Context, q rowQuerier, masterKey []byte, assetID uuid.UUID) (map[string]string, error) {
	rows, err := q.Query(ctx, `
		SELECT field_name, key_id, ciphertext FROM asset_secrets WHERE asset_id = $1 ORDER BY field_name
	`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	secrets := map[string]string{}
	for rows.Next() {
		var field, keyID string
		var ciphertext []byte
		if err := rows.Scan(&field, &keyID, &ciphertext); err != nil {
			return nil, err
		}
		if keyID != vault.KeyID {
			continue
		}
		plaintext, err := vault.Decrypt(masterKey, ciphertext)
		if err != nil {
			return nil, err
		}
		secrets[field] = string(plaintext)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return secrets, nil
}

func (d ServerDeps) ReplaceAssetSecrets(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "ASSET_UPDATE_FAILED", "update-asset-failed")
		return
	}
	if !d.requireAssetAccess(w, r, principal, assetID, true) {
		return
	}
	var body replaceAssetSecretsRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	fieldNames := make([]string, 0, len(body.Secrets))
	for field := range body.Secrets {
		fieldNames = append(fieldNames, field)
	}
	sort.Strings(fieldNames)

	err = pgx.BeginFunc(r.Context(), d.Pool, func(tx pgx.Tx) error {
		var assetType string
		err := tx.QueryRow(r.Context(), `
			SELECT asset_type FROM assets WHERE id = $1 AND organization_id = $2 FOR UPDATE
		`, assetID, principal.OrganizationID).Scan(&assetType)
		if errors.Is(err, pgx.ErrNoRows) {
			return assetError(http.StatusNotFound, "ASSET_NOT_FOUND", "asset-does-not-exist-or-does")
		}
		if err != nil {
			return err
		}
		allowed := allowedAssetSecretFields(assetType)
		for _, field := range fieldNames {
			if !allowed[field] {
				return assetError(http.StatusBadRequest, "ASSET_SECRET_FIELD_INVALID", "asset-config-field-invalid", map[string]any{"field": field})
			}
		}
		beforeFields, err := assetSecretFields(r.Context(), tx, assetID)
		if err != nil {
			return err
		}
		for _, field := range fieldNames {
			if body.Secrets[field] == "" {
				if _, err := tx.Exec(r.Context(), `
					DELETE FROM asset_secrets WHERE asset_id = $1 AND field_name = $2
				`, assetID, field); err != nil {
					return err
				}
				continue
			}
			ciphertext, err := vault.Encrypt(d.MasterKey, []byte(body.Secrets[field]))
			if err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `
				INSERT INTO asset_secrets(asset_id, field_name, key_id, ciphertext)
				VALUES ($1,$2,$3,$4)
				ON CONFLICT (asset_id, field_name)
				DO UPDATE SET key_id = EXCLUDED.key_id, ciphertext = EXCLUDED.ciphertext, updated_at = now()
			`, assetID, field, vault.KeyID, ciphertext); err != nil {
				return err
			}
		}
		afterFields, err := assetSecretFields(r.Context(), tx, assetID)
		if err != nil {
			return err
		}
		return writeAuditEvent(r.Context(), tx, principal.OrganizationID, principal.UserID,
			"asset.secrets_updated", "asset", assetID.String(),
			map[string]any{"asset_type": assetType, "secret_fields": beforeFields},
			map[string]any{"asset_type": assetType, "secret_fields": afterFields},
		)
	})
	if err != nil {
		writeAssetError(w, err, "ASSET_UPDATE_FAILED", "update-asset-failed")
		return
	}
	fields, err := assetSecretFields(r.Context(), d.Pool, assetID)
	if err != nil {
		writeAssetError(w, err, "ASSET_UPDATE_FAILED", "update-asset-failed")
		return
	}
	adminOK(w, map[string]any{"secret_fields": fields})
}
