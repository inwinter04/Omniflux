package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/asset"
	"github.com/inwinter04/omniflux/internal/auth"
)

type assetConnectionResult struct {
	Supported  bool `json:"supported"`
	Reachable  bool `json:"reachable"`
	StatusCode *int `json:"status_code,omitempty"`
}

func (d ServerDeps) TestAssetConnection(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return
	}
	assetID, err := parseAssetID(r)
	if err != nil {
		writeAssetError(w, err, "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	if !d.requireAssetAccess(w, r, principal, assetID, true) {
		return
	}
	var assetType string
	var rawSpec json.RawMessage
	err = d.Pool.QueryRow(r.Context(), `
		SELECT a.asset_type, v.spec
		FROM assets a
		JOIN asset_versions v ON v.asset_id = a.id AND v.version = a.latest_version
		WHERE a.id = $1 AND a.organization_id = $2
	`, assetID, principal.OrganizationID).Scan(&assetType, &rawSpec)
	if errors.Is(err, pgx.ErrNoRows) {
		writeAssetError(w, assetError(http.StatusNotFound, "ASSET_NOT_FOUND", "asset-does-not-exist-or-does"), "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	if err != nil {
		writeAssetError(w, err, "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	if assetType != "datasource" {
		writeAssetError(w, assetConfigError("asset_type", "asset-config-type-invalid"), "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	spec, err := asset.ParseDataSourceSpec(rawSpec)
	if err != nil {
		writeAssetError(w, assetConfigWriteError(err), "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	secrets, err := loadAssetSecrets(r.Context(), d.Pool, d.MasterKey, assetID)
	if err != nil {
		writeAssetError(w, err, "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	timeout := time.Duration(spec.QueryPolicy.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	result := testDataSourceConnection(ctx, spec, secrets)
	if err := writeAuditEvent(r.Context(), d.Pool, principal.OrganizationID, principal.UserID,
		"asset.connection_tested", "asset", assetID.String(),
		nil,
		map[string]any{"asset_type": assetType, "supported": result.Supported, "reachable": result.Reachable},
	); err != nil {
		writeAssetError(w, err, "ASSET_CONNECTION_TEST_FAILED", "test-asset-connection-failed")
		return
	}
	adminOK(w, result)
}

func testDataSourceConnection(ctx context.Context, spec asset.DataSourceSpec, secrets map[string]string) assetConnectionResult {
	if spec.Type == "mysql" {
		return assetConnectionResult{Supported: false}
	}
	if spec.Type == "postgresql" {
		return testPostgreSQLConnection(ctx, spec, secrets["password"])
	}
	return testHTTPConnection(ctx, spec.Connection.BaseURL, secrets["token"])
}

func testPostgreSQLConnection(ctx context.Context, spec asset.DataSourceSpec, password string) assetConnectionResult {
	config, err := pgx.ParseConfig("")
	if err != nil {
		return assetConnectionResult{Supported: true}
	}
	config.Host = spec.Connection.Host
	config.Port = uint16(spec.Connection.Port)
	config.Database = spec.Connection.Database
	config.User = spec.Connection.Username
	config.Password = password
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return assetConnectionResult{Supported: true}
	}
	defer conn.Close(context.Background())
	var one int
	if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		return assetConnectionResult{Supported: true}
	}
	return assetConnectionResult{Supported: true, Reachable: true}
}

func testHTTPConnection(ctx context.Context, baseURL, token string) assetConnectionResult {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return assetConnectionResult{Supported: true}
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return assetConnectionResult{Supported: true}
	}
	defer response.Body.Close()
	status := response.StatusCode
	return assetConnectionResult{Supported: true, Reachable: status < 500, StatusCode: &status}
}
