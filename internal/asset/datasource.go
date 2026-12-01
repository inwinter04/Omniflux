package asset

import (
	"encoding/json"
)

const (
	DefaultDataSourceMaxRows        = 100
	DefaultDataSourceTimeoutSeconds = 5
)

type DataSourceConnection struct {
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	Username string `json:"username,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
}

type DataSourceQueryPolicy struct {
	AllowSelectOnly *bool `json:"allow_select_only"`
	MaxRows         int   `json:"max_rows"`
	TimeoutSeconds  int   `json:"timeout_seconds"`
}

type GovernanceSpec struct {
	DataClassification string `json:"data_classification"`
	Region             string `json:"region"`
	RetentionDays      int    `json:"retention_days"`
}

type DataSourceSpec struct {
	Type          string                `json:"type"`
	Description   string                `json:"description,omitempty"`
	Mode          string                `json:"mode"`
	Connection    DataSourceConnection  `json:"connection"`
	ExposedTables []string              `json:"exposed_tables"`
	QueryPolicy   DataSourceQueryPolicy `json:"query_policy"`
	Governance    GovernanceSpec        `json:"governance"`
}

func ParseDataSourceSpec(raw json.RawMessage) (DataSourceSpec, error) {
	var spec DataSourceSpec
	if err := decodeStrictConfig(raw, &spec); err != nil {
		return DataSourceSpec{}, err
	}
	spec.Mode = defaultString(spec.Mode, "readonly")
	if spec.QueryPolicy.AllowSelectOnly == nil {
		value := true
		spec.QueryPolicy.AllowSelectOnly = &value
	}
	if spec.Connection.Port == 0 && spec.Type == "postgresql" {
		spec.Connection.Port = 5432
	}
	if spec.Connection.Port == 0 && spec.Type == "mysql" {
		spec.Connection.Port = 3306
	}
	if spec.QueryPolicy.MaxRows == 0 {
		spec.QueryPolicy.MaxRows = DefaultDataSourceMaxRows
	}
	if spec.QueryPolicy.TimeoutSeconds == 0 {
		spec.QueryPolicy.TimeoutSeconds = DefaultDataSourceTimeoutSeconds
	}
	if spec.ExposedTables == nil {
		spec.ExposedTables = []string{}
	}
	if err := ValidateDataSourceSpec(spec); err != nil {
		return DataSourceSpec{}, err
	}
	return spec, nil
}

func ValidateDataSourceSpec(spec DataSourceSpec) error {
	if err := requireEnum("type", spec.Type, "postgresql", "mysql", "http_api", "object_storage", "rest_service"); err != nil {
		return err
	}
	if err := requireEnum("mode", spec.Mode, "readonly", "readwrite"); err != nil {
		return err
	}
	switch spec.Type {
	case "postgresql", "mysql":
		if err := requireText("connection.host", spec.Connection.Host); err != nil {
			return err
		}
		if spec.Connection.Port == 0 {
			if spec.Type == "postgresql" {
				spec.Connection.Port = 5432
			} else {
				spec.Connection.Port = 3306
			}
		}
		if err := requirePositive("connection.port", spec.Connection.Port); err != nil {
			return err
		}
		if err := requireText("connection.database", spec.Connection.Database); err != nil {
			return err
		}
		if err := requireText("connection.username", spec.Connection.Username); err != nil {
			return err
		}
	case "http_api", "rest_service", "object_storage":
		if err := requireDataURL("connection.base_url", spec.Connection.BaseURL); err != nil {
			return err
		}
		if spec.Type == "object_storage" {
			if err := requireText("connection.bucket", spec.Connection.Bucket); err != nil {
				return err
			}
		}
	}
	if spec.Connection.Port < 0 || spec.Connection.Port > 65535 {
		return configError("connection.port", "asset-config-field-invalid")
	}
	if err := requireStringSlice("exposed_tables", spec.ExposedTables); err != nil {
		return err
	}
	if spec.QueryPolicy.AllowSelectOnly == nil {
		return configError("query_policy.allow_select_only", "asset-config-type-required")
	}
	if spec.QueryPolicy.MaxRows < 1 || spec.QueryPolicy.MaxRows > 10000 {
		return configError("query_policy.max_rows", "asset-config-query-policy-invalid")
	}
	if spec.QueryPolicy.TimeoutSeconds < 1 || spec.QueryPolicy.TimeoutSeconds > 60 {
		return configError("query_policy.timeout_seconds", "asset-config-query-policy-invalid")
	}
	return validateGovernance("governance", spec.Governance)
}
