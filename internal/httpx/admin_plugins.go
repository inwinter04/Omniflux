package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/plugin"
)

const maxPluginPackageBytes = 64 << 20

type pluginInvokeRequest struct {
	Input json.RawMessage `json:"input"`
}
type pluginRollbackRequest struct {
	Version string `json:"version"`
}

func (d ServerDeps) ListPlugins(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermPluginRead) != nil {
		return
	}
	items, err := d.Plugins.List(r.Context(), principal.OrganizationID)
	if err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, items)
}

func (d ServerDeps) CreatePlugin(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermPluginManage) != nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPluginPackageBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		adminError(w, http.StatusBadRequest, "PLUGIN_PACKAGE_INVALID", "plugin-package-invalid", nil)
		return
	}
	file, header, err := r.FormFile("package")
	if err != nil {
		adminError(w, http.StatusBadRequest, "PLUGIN_PACKAGE_REQUIRED", "plugin-package-required", nil)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		adminError(w, http.StatusBadRequest, "PLUGIN_PACKAGE_INVALID", "plugin-package-invalid", nil)
		return
	}
	item, err := d.Plugins.InstallPackage(r.Context(), principal.OrganizationID, principal.UserID, header.Filename, data)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginAlreadyExists) {
			adminError(w, http.StatusConflict, "PLUGIN_ALREADY_EXISTS", "plugin-already-exists", nil)
			return
		}
		writePluginPackageError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) GetPlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, false)
	if !ok {
		return
	}
	item, err := d.Plugins.Get(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) StartPlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	item, err := d.Plugins.Start(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writePluginRuntimeError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) StopPlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	item, err := d.Plugins.Stop(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writePluginRuntimeError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) InvokePlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	var body pluginInvokeRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	output, err := d.Plugins.Invoke(r.Context(), principal.OrganizationID, id, principal.UserID, body.Input)
	if err != nil {
		writePluginRuntimeError(w, err)
		return
	}
	adminOK(w, map[string]any{"output": output})
}

func (d ServerDeps) UpgradePlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPluginPackageBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writePluginPackageError(w, err)
		return
	}
	file, header, err := r.FormFile("package")
	if err != nil {
		writePluginPackageError(w, err)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		writePluginPackageError(w, err)
		return
	}
	item, err := d.Plugins.UpgradePackage(r.Context(), principal.OrganizationID, principal.UserID, id, header.Filename, data)
	if err != nil {
		writePluginPackageError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) EnablePlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	item, err := d.Plugins.Enable(r.Context(), principal.OrganizationID, principal.UserID, id)
	if err != nil {
		writePluginRuntimeError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) DisablePlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	item, err := d.Plugins.Disable(r.Context(), principal.OrganizationID, principal.UserID, id)
	if err != nil {
		writePluginRuntimeError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) RollbackPlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	var body pluginRollbackRequest
	if !d.decodeJSON(w, r, &body) {
		return
	}
	item, err := d.Plugins.Rollback(r.Context(), principal.OrganizationID, principal.UserID, id, body.Version)
	if err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, item)
}

func (d ServerDeps) ListPluginVersions(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, false)
	if !ok {
		return
	}
	items, err := d.Plugins.Versions(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, items)
}

func (d ServerDeps) UninstallPlugin(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, true)
	if !ok {
		return
	}
	if err := d.Plugins.Uninstall(r.Context(), principal.OrganizationID, principal.UserID, id); err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, map[string]string{"status": "uninstalled"})
}

func (d ServerDeps) GetPluginStatus(w http.ResponseWriter, r *http.Request) {
	principal, id, ok := d.pluginContext(w, r, false)
	if !ok {
		return
	}
	status, err := d.Plugins.Status(r.Context(), principal.OrganizationID, id)
	if err != nil {
		writePluginReadError(w, err)
		return
	}
	adminOK(w, status)
}

func (d ServerDeps) pluginContext(w http.ResponseWriter, r *http.Request, write bool) (auth.Principal, uuid.UUID, bool) {
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return auth.Principal{}, uuid.Nil, false
	}
	permission := auth.PermPluginRead
	if write {
		permission = auth.PermPluginManage
	}
	if d.requirePermission(w, principal, permission) != nil {
		return auth.Principal{}, uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "PLUGIN_ID_INVALID", "invalid-plugin-id", nil)
		return auth.Principal{}, uuid.Nil, false
	}
	return principal, id, true
}

func writePluginRuntimeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugin.ErrPluginDisabled):
		adminError(w, http.StatusConflict, "PLUGIN_DISABLED", "plugin-disabled", nil)
	case errors.Is(err, plugin.ErrPluginNotRunning):
		adminError(w, http.StatusConflict, "PLUGIN_NOT_RUNNING", "plugin-not-running", nil)
	default:
		adminError(w, http.StatusInternalServerError, "PLUGIN_RUNTIME_FAILED", "plugin-runtime-failed", nil, err.Error())
	}
}

func writePluginPackageError(w http.ResponseWriter, err error) {
	adminError(w, http.StatusBadRequest, "PLUGIN_PACKAGE_INVALID", "plugin-package-invalid", nil, err.Error())
}

func writePluginReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, plugin.ErrPluginNotFound):
		adminError(w, http.StatusNotFound, "PLUGIN_NOT_FOUND", "plugin-does-not-exist", nil)
	case errors.Is(err, plugin.ErrPluginAlreadyExists):
		adminError(w, http.StatusConflict, "PLUGIN_ALREADY_EXISTS", "plugin-already-exists", nil)
	default:
		adminError(w, http.StatusInternalServerError, "PLUGIN_SERVICE_FAILED", "plugin-service-failed", nil, err.Error())
	}
}
