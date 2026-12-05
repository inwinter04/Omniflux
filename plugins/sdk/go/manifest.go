package plugin

import (
	"encoding/json"

	pluginv1 "github.com/inwinter04/omniflux/internal/plugin"
)

// Manifest mirrors the platform plugin declaration for plugin authors.
type Manifest struct {
	Name            string           `json:"name"`
	Version         string           `json:"version"`
	Runtime         Runtime          `json:"runtime"`
	Permissions     []Permission     `json:"permissions,omitempty"`
	ExtensionPoints []ExtensionPoint `json:"extension_points,omitempty"`
	UIExtensions    []UIExtension    `json:"ui_extensions,omitempty"`
}

type Runtime struct {
	Type                 string            `json:"type"`
	Entrypoint           string            `json:"entrypoint"`
	Args                 []string          `json:"args,omitempty"`
	Env                  map[string]string `json:"env,omitempty"`
	StartTimeoutSeconds  int               `json:"start_timeout_seconds"`
	InvokeTimeoutSeconds int               `json:"invoke_timeout_seconds"`
}

type Permission struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type ExtensionPoint string

const (
	ExtensionPreChat   ExtensionPoint = "pre_chat"
	ExtensionPostChat  ExtensionPoint = "post_chat"
	ExtensionGuardrail ExtensionPoint = "guardrail"
	ExtensionRoute     ExtensionPoint = "route"
	ExtensionAudit     ExtensionPoint = "audit"
)

const (
	UIExtensionPage   = "page"
	UIExtensionPanel  = "panel"
	UIExtensionForm   = "form"
	UIExtensionTable  = "table"
	UIExtensionAction = "action"
	UIExtensionMenu   = "menu"
)

type UIExtension struct {
	Type        string                  `json:"type"`
	Slot        string                  `json:"slot"`
	Title       pluginv1.LocalizedText  `json:"title"`
	Description *pluginv1.LocalizedText `json:"description,omitempty"`
	Component   string                  `json:"component"`
	Props       map[string]any          `json:"props,omitempty"`
	Order       int                     `json:"order"`
}

// ParseManifest reads the JSON declaration embedded in an .ofp package.
func ParseManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}
