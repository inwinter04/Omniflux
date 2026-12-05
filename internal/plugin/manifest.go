package plugin

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest 是插件包内的声明文件，插件包可以是 zip/tar.gz，也可以是自带 plugin.json 的 jar。
type Manifest struct {
	Name            string           `json:"name" yaml:"name"`
	Version         string           `json:"version" yaml:"version"`
	Runtime         Runtime          `json:"runtime" yaml:"runtime"`
	Permissions     []Permission     `json:"permissions,omitempty" yaml:"permissions,omitempty"`
	ExtensionPoints []ExtensionPoint `json:"extension_points,omitempty" yaml:"extension_points,omitempty"`
	UIExtensions    []UIExtension    `json:"ui_extensions,omitempty" yaml:"ui_extensions,omitempty"`
}

// Runtime 描述平台如何启动包内入口。
type Runtime struct {
	Type                 string            `json:"type" yaml:"type"`
	Entrypoint           string            `json:"entrypoint" yaml:"entrypoint"`
	Args                 []string          `json:"args,omitempty" yaml:"args,omitempty"`
	Env                  map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	StartTimeoutSeconds  int               `json:"start_timeout_seconds" yaml:"start_timeout_seconds"`
	InvokeTimeoutSeconds int               `json:"invoke_timeout_seconds" yaml:"invoke_timeout_seconds"`
}

// Permission 是插件申请的宿主能力。
type Permission struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// ExtensionPoint 是插件希望接入的平台关键路径。
type ExtensionPoint string

const (
	ExtensionPreChat   ExtensionPoint = "pre_chat"
	ExtensionPostChat  ExtensionPoint = "post_chat"
	ExtensionGuardrail ExtensionPoint = "guardrail"
	ExtensionRoute     ExtensionPoint = "route"
	ExtensionAudit     ExtensionPoint = "audit"
)

var extensionPointPermissions = map[ExtensionPoint]string{
	ExtensionPreChat:   "chat.intercept",
	ExtensionPostChat:  "chat.intercept",
	ExtensionGuardrail: "guardrail.intercept",
	ExtensionRoute:     "route.influence",
	ExtensionAudit:     "audit.observe",
}

// LocalizedText 允许插件用字符串或 default + 语言标签对象声明用户可见文案。
type LocalizedText struct {
	Default string
	Values  map[string]string
}

func (text LocalizedText) MarshalJSON() ([]byte, error) {
	if len(text.Values) == 0 {
		return json.Marshal(text.Default)
	}

	values := make(map[string]string, len(text.Values)+1)
	for locale, value := range text.Values {
		values[locale] = value
	}
	values["default"] = text.Default
	return json.Marshal(values)
}

func (text *LocalizedText) UnmarshalJSON(data []byte) error {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	return text.decode(value)
}

func (text *LocalizedText) UnmarshalYAML(node *yaml.Node) error {
	var value any
	if err := node.Decode(&value); err != nil {
		return err
	}
	return text.decode(value)
}

func (text *LocalizedText) decode(value any) error {
	switch item := value.(type) {
	case string:
		text.Default = item
		text.Values = nil
		return nil
	case map[string]any:
		defaultValue, ok := item["default"].(string)
		if !ok {
			return fmt.Errorf("localized text object must contain string default")
		}
		values := make(map[string]string, len(item)-1)
		for locale, localized := range item {
			if locale == "default" {
				continue
			}
			value, ok := localized.(string)
			if !ok {
				return fmt.Errorf("localized text %q must be a string", locale)
			}
			values[locale] = value
		}
		text.Default = defaultValue
		text.Values = values
		return nil
	default:
		return fmt.Errorf("localized text must be a string or an object")
	}
}

// UIExtension 声明前端挂载点；前端只按内置模板渲染声明数据，不加载插件代码。
type UIExtension struct {
	Type        string         `json:"type" yaml:"type"`
	Slot        string         `json:"slot" yaml:"slot"`
	Title       LocalizedText  `json:"title" yaml:"title"`
	Description *LocalizedText `json:"description,omitempty" yaml:"description,omitempty"`
	Component   string         `json:"component" yaml:"component"`
	Props       map[string]any `json:"props,omitempty" yaml:"props,omitempty"`
	Order       int            `json:"order" yaml:"order"`
}

const (
	RuntimeBinary = "binary"
	RuntimeJar    = "jar"

	UIExtensionPage   = "page"
	UIExtensionPanel  = "panel"
	UIExtensionForm   = "form"
	UIExtensionTable  = "table"
	UIExtensionAction = "action"
	UIExtensionMenu   = "menu"
)

var validExtensionPoints = map[ExtensionPoint]bool{
	ExtensionPreChat:   true,
	ExtensionPostChat:  true,
	ExtensionGuardrail: true,
	ExtensionRoute:     true,
	ExtensionAudit:     true,
}

var validUIExtensionTypes = map[string]bool{
	UIExtensionPage:   true,
	UIExtensionPanel:  true,
	UIExtensionForm:   true,
	UIExtensionTable:  true,
	UIExtensionAction: true,
	UIExtensionMenu:   true,
}

var localeTagPattern = regexp.MustCompile(`^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]{2,8})*$`)

func validateLocalizedText(field string, text LocalizedText) error {
	if strings.TrimSpace(text.Default) == "" {
		return fmt.Errorf("%s default is required", field)
	}

	seen := map[string]bool{}
	for locale, value := range text.Values {
		if !localeTagPattern.MatchString(locale) {
			return fmt.Errorf("%s locale %q is invalid", field, locale)
		}
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s locale %q must not be empty", field, locale)
		}
		normalized := strings.ToLower(locale)
		if seen[normalized] {
			return fmt.Errorf("%s locale %q is duplicated case-insensitively", field, locale)
		}
		seen[normalized] = true
	}
	return nil
}

func validateLocalizedProps(field string, value any) error {
	switch item := value.(type) {
	case map[string]any:
		looksLocalized := false
		if _, ok := item["default"].(string); ok {
			for key := range item {
				if key != "default" && localeTagPattern.MatchString(key) {
					looksLocalized = true
					break
				}
			}
		}
		if looksLocalized {
			defaultValue, ok := item["default"].(string)
			if !ok || strings.TrimSpace(defaultValue) == "" {
				return fmt.Errorf("%s default must be a non-empty string", field)
			}
			for key, localized := range item {
				if key == "default" {
					continue
				}
				if !localeTagPattern.MatchString(key) {
					return fmt.Errorf("%s locale %q is invalid", field, key)
				}
				value, ok := localized.(string)
				if !ok || strings.TrimSpace(value) == "" {
					return fmt.Errorf("%s locale %q must be a non-empty string", field, key)
				}
			}
			return nil
		}
		for key, child := range item {
			if err := validateLocalizedProps(fmt.Sprintf("%s.%s", field, key), child); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range item {
			if err := validateLocalizedProps(fmt.Sprintf("%s[%d]", field, i), child); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasPermission(manifest Manifest, permission string) bool {
	for _, item := range manifest.Permissions {
		if item.Name == permission {
			return true
		}
	}
	return false
}

// ValidateManifest 校验插件包声明和声明所需权限。
func ValidateManifest(manifest Manifest) error {
	if strings.TrimSpace(manifest.Name) == "" {
		return fmt.Errorf("plugin manifest: name is required")
	}
	if strings.TrimSpace(manifest.Version) == "" {
		return fmt.Errorf("plugin manifest %q: version is required", manifest.Name)
	}
	if manifest.Runtime.Type != RuntimeBinary && manifest.Runtime.Type != RuntimeJar {
		return fmt.Errorf("plugin manifest %q: runtime.type must be binary or jar", manifest.Name)
	}
	if manifest.Runtime.Type == RuntimeBinary && strings.TrimSpace(manifest.Runtime.Entrypoint) == "" {
		return fmt.Errorf("plugin manifest %q: runtime.entrypoint is required", manifest.Name)
	}
	if path.IsAbs(manifest.Runtime.Entrypoint) || strings.HasPrefix(manifest.Runtime.Entrypoint, "..") {
		return fmt.Errorf("plugin manifest %q: runtime.entrypoint must be a package-relative path", manifest.Name)
	}
	if manifest.Runtime.StartTimeoutSeconds <= 0 {
		return fmt.Errorf("plugin manifest %q: runtime.start_timeout_seconds must be positive", manifest.Name)
	}
	if manifest.Runtime.InvokeTimeoutSeconds <= 0 {
		return fmt.Errorf("plugin manifest %q: runtime.invoke_timeout_seconds must be positive", manifest.Name)
	}
	for i, permission := range manifest.Permissions {
		if strings.TrimSpace(permission.Name) == "" {
			return fmt.Errorf("plugin manifest %q: permissions[%d].name is required", manifest.Name, i)
		}
	}
	for i, point := range manifest.ExtensionPoints {
		if !validExtensionPoints[point] {
			return fmt.Errorf("plugin manifest %q: extension_points[%d] must be pre_chat, post_chat, guardrail, route or audit",
				manifest.Name, i)
		}
		required := extensionPointPermissions[point]
		if !hasPermission(manifest, required) {
			return fmt.Errorf("plugin manifest %q: extension point %q requires permission %q", manifest.Name, point, required)
		}
	}
	for i, extension := range manifest.UIExtensions {
		if !validUIExtensionTypes[extension.Type] {
			return fmt.Errorf("plugin manifest %q: ui_extensions[%d].type must be page, panel, form, table, action or menu",
				manifest.Name, i)
		}
		if strings.TrimSpace(extension.Slot) == "" {
			return fmt.Errorf("plugin manifest %q: ui_extensions[%d].slot is required", manifest.Name, i)
		}
		if err := validateLocalizedText(
			fmt.Sprintf("plugin manifest %q: ui_extensions[%d].title", manifest.Name, i),
			extension.Title,
		); err != nil {
			return err
		}
		if extension.Description != nil {
			if err := validateLocalizedText(
				fmt.Sprintf("plugin manifest %q: ui_extensions[%d].description", manifest.Name, i),
				*extension.Description,
			); err != nil {
				return err
			}
		}
		if strings.TrimSpace(extension.Component) == "" {
			return fmt.Errorf("plugin manifest %q: ui_extensions[%d].component is required", manifest.Name, i)
		}
		if extension.Order < 0 {
			return fmt.Errorf("plugin manifest %q: ui_extensions[%d].order must not be negative", manifest.Name, i)
		}
		if err := validateLocalizedProps(
			fmt.Sprintf("plugin manifest %q: ui_extensions[%d].props", manifest.Name, i),
			extension.Props,
		); err != nil {
			return err
		}
	}
	return nil
}

// ParseManifest 解析 JSON 或 YAML 插件声明。
func ParseManifest(data []byte) (Manifest, error) {
	// id 由平台生成；插件身份由开发者声明的 name 与 version 组成。
	var declared map[string]any
	if err := yaml.Unmarshal(data, &declared); err != nil {
		return Manifest{}, fmt.Errorf("decode plugin manifest: %w", err)
	}
	if _, exists := declared["id"]; exists {
		return Manifest{}, fmt.Errorf("plugin manifest: id must not be declared; the platform generates the plugin UUID")
	}

	var manifest Manifest
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("decode plugin manifest: %w", err)
	}
	if err := ValidateManifest(manifest); err != nil {
		return Manifest{}, err
	}
	if manifest.Runtime.Args == nil {
		manifest.Runtime.Args = []string{}
	}
	if manifest.Permissions == nil {
		manifest.Permissions = []Permission{}
	}
	if manifest.ExtensionPoints == nil {
		manifest.ExtensionPoints = []ExtensionPoint{}
	}
	if manifest.UIExtensions == nil {
		manifest.UIExtensions = []UIExtension{}
	}
	for i := range manifest.UIExtensions {
		if manifest.UIExtensions[i].Props == nil {
			manifest.UIExtensions[i].Props = map[string]any{}
		}
	}
	return manifest, nil
}
