package asset

import (
	"encoding/json"
	"strings"
)

type PluginRuntime struct {
	Type           string `json:"type"`
	Endpoint       string `json:"endpoint"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type PluginPermissions struct {
	AllowProjects []string `json:"allow_projects"`
	DenyActions   []string `json:"deny_actions"`
}

type PluginSecurity struct {
	SignedBy     string `json:"signed_by"`
	ScanRequired bool   `json:"scan_required"`
	License      string `json:"license"`
}

type PluginMetering struct {
	Billable   bool   `json:"billable"`
	Metric     string `json:"metric"`
	CostCenter string `json:"cost_center"`
}

type PluginAudit struct {
	LogInvocations bool `json:"log_invocations"`
	LogParameters  bool `json:"log_parameters"`
	LogResults     bool `json:"log_results"`
}

type PluginSpec struct {
	Type         string            `json:"type"`
	Description  string            `json:"description,omitempty"`
	Runtime      PluginRuntime     `json:"runtime"`
	Capabilities []string          `json:"capabilities"`
	Permissions  PluginPermissions `json:"permissions"`
	Security     PluginSecurity    `json:"security"`
	Metering     PluginMetering    `json:"metering"`
	Audit        PluginAudit       `json:"audit"`
}

func ParsePluginSpec(raw json.RawMessage) (PluginSpec, error) {
	var spec PluginSpec
	if err := decodeStrictConfig(raw, &spec); err != nil {
		return PluginSpec{}, err
	}
	if spec.Capabilities == nil {
		spec.Capabilities = []string{}
	}
	if spec.Permissions.AllowProjects == nil {
		spec.Permissions.AllowProjects = []string{}
	}
	if spec.Permissions.DenyActions == nil {
		spec.Permissions.DenyActions = []string{}
	}
	if err := ValidatePluginSpec(spec); err != nil {
		return PluginSpec{}, err
	}
	return spec, nil
}

func ValidatePluginSpec(spec PluginSpec) error {
	if err := requireEnum("type", spec.Type, "tool", "model", "datasource", "knowledge", "guardrail", "route", "observability", "console_widget", "theme"); err != nil {
		return err
	}
	if err := requireEnum("runtime.type", spec.Runtime.Type, "external_http", "mcp_server"); err != nil {
		return err
	}
	if err := requireDataURL("runtime.endpoint", spec.Runtime.Endpoint); err != nil {
		return err
	}
	if spec.Runtime.TimeoutSeconds < 1 || spec.Runtime.TimeoutSeconds > 60 {
		return configError("runtime.timeout_seconds", "asset-config-runtime-invalid")
	}
	if err := requireStringSlice("capabilities", spec.Capabilities); err != nil {
		return err
	}
	for _, capability := range spec.Capabilities {
		if err := validateCapability(capability); err != nil {
			return err
		}
	}
	if err := requireStringSlice("permissions.allow_projects", spec.Permissions.AllowProjects); err != nil {
		return err
	}
	if err := requireStringSlice("permissions.deny_actions", spec.Permissions.DenyActions); err != nil {
		return err
	}
	if err := requireText("security.license", spec.Security.License); err != nil {
		return err
	}
	if spec.Metering.Billable {
		if strings.TrimSpace(spec.Metering.Metric) == "" {
			return configError("metering.metric", "asset-config-type-required")
		}
		if strings.TrimSpace(spec.Metering.CostCenter) == "" {
			return configError("metering.cost_center", "asset-config-type-required")
		}
	}
	return nil
}
