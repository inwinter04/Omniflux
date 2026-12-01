package asset

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ConfigError 保留配置校验的字段和 kebab-case reason,由 HTTP 层统一映射成 ASSET_CONFIG_INVALID。
type ConfigError struct {
	Field  string
	Reason string
}

func (e *ConfigError) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("asset configuration is invalid: %s", e.Reason)
	}
	return fmt.Sprintf("asset configuration is invalid: %s (%s)", e.Field, e.Reason)
}

func configError(field, reason string) error {
	return &ConfigError{Field: field, Reason: reason}
}

func decodeStrictConfig(raw json.RawMessage, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return configError("", "asset-config-field-invalid")
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return configError("", "asset-config-field-invalid")
	}
	return nil
}

func requireEnum(field, value string, allowed ...string) error {
	for _, item := range allowed {
		if value == item {
			return nil
		}
	}
	if value == "" {
		return configError(field, "asset-config-type-required")
	}
	return configError(field, "asset-config-type-invalid")
}

func requireText(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return configError(field, "asset-config-type-required")
	}
	return nil
}

func requireDataURL(field, value string) error {
	if value == "" {
		return configError(field, "asset-config-type-required")
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return configError(field, "asset-config-url-invalid")
	}
	return nil
}

func requirePositive(field string, value int) error {
	if value <= 0 {
		return configError(field, "asset-config-field-invalid")
	}
	return nil
}

func requireNonNegative(field string, value int) error {
	if value < 0 {
		return configError(field, "asset-config-field-invalid")
	}
	return nil
}

func requireStringSlice(field string, values []string) error {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return configError(field, "asset-config-field-invalid")
		}
	}
	return nil
}

func validateGovernance(field string, governance GovernanceSpec) error {
	if err := requireText(field+".data_classification", governance.DataClassification); err != nil {
		return err
	}
	if err := requireText(field+".region", governance.Region); err != nil {
		return err
	}
	return requireNonNegative(field+".retention_days", governance.RetentionDays)
}

func validateCapability(value string) error {
	if strings.TrimSpace(value) == "" || strings.ContainsAny(value, " \t\r\n") {
		return configError("capabilities", "asset-config-field-invalid")
	}
	parts := strings.Split(value, ":")
	switch parts[0] {
	case "network":
		if len(parts) != 2 || parts[1] == "" {
			return configError("capabilities", "asset-config-field-invalid")
		}
	case "secret":
		if len(parts) != 3 || parts[1] == "" || (parts[2] != "read" && parts[2] != "write") {
			return configError("capabilities", "asset-config-field-invalid")
		}
	case "model":
		if len(parts) != 2 || parts[1] != "invoke" {
			return configError("capabilities", "asset-config-field-invalid")
		}
	case "database":
		if len(parts) != 3 || parts[1] == "" || parts[2] != "readonly" {
			return configError("capabilities", "asset-config-field-invalid")
		}
	default:
		return configError("capabilities", "asset-config-field-invalid")
	}
	return nil
}
