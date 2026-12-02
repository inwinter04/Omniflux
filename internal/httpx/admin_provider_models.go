package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/inwinter04/omniflux/internal/auth"
	"github.com/inwinter04/omniflux/internal/bifrostx"
	"github.com/inwinter04/omniflux/internal/governance"
)

type providerModelResponse struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	InputCostPerMillion  *float64 `json:"input_cost_per_million"`
	OutputCostPerMillion *float64 `json:"output_cost_per_million"`
}

func writeVertexExpressModels(w http.ResponseWriter, ctx context.Context) {
	ids := []string{
		"gemini-3-flash-preview",
		"gemini-2.5-flash",
		"gemini-2.5-flash-lite",
		"gemini-2.5-pro",
		"gemini-2.0-flash",
	}
	// Vertex Express does not expose a model listing endpoint; Vertex Gemini prices match the public Gemini catalog.
	prices := bifrostx.LookupModelPrices(ctx, "gemini", ids)
	models := make([]providerModelResponse, 0, len(ids))
	for _, id := range ids {
		item := providerModelResponse{ID: id, Name: id}
		if price := prices[id]; price.Found {
			item.InputCostPerMillion = new(price.Input)
			item.OutputCostPerMillion = new(price.Output)
		}
		models = append(models, item)
	}
	adminOK(w, map[string]any{
		"models":          models,
		"pricing_source":  "models.dev",
		"pricing_kind":    "payg",
		"plan_kind":       "",
		"quota_kind":      "none",
		"quota_support":   "unsupported",
		"credential_kind": "inference_api_key",
		"quota_docs_url":  "",
	})
}

func (d ServerDeps) ProviderModels(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.FromContext(r.Context())
	if !ok || d.requirePermission(w, principal, auth.PermProviderManage) != nil {
		return
	}
	accountID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		adminError(w, http.StatusBadRequest, "PROVIDER_ID_INVALID", "invalid-account-id", nil)
		return
	}
	access, err := d.loadProviderAccess(r.Context(), principal.OrganizationID, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		adminError(w, http.StatusNotFound, "PROVIDER_NOT_FOUND", "account-does-not-exist-is-inaccessible", nil)
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, "PROVIDER_MODELS_FAILED", "failed-to-read-credentials", nil)
		return
	}
	client, err := providerHTTPClientFor(access.ProxyType, access.ProxyURL)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "PROVIDER_MODELS_FAILED", "failed-to-build-provider-proxy", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if governance.IsVertexExpressAccount(access.Provider, access.APIProtocol, access.BaseURL) {
		writeVertexExpressModels(w, ctx)
		return
	}
	probe, err := governance.ProviderProbeHTTPRequestForProtocol(access.Provider, access.APIProtocol, access.BaseURL, access.APIKey)
	if err != nil {
		adminError(w, http.StatusBadRequest, "PROVIDER_MODELS_UNSUPPORTED", "models-cannot-be-fetched-automatically-for", nil)
		return
	}
	var body io.Reader
	if probe.Body != "" {
		body = strings.NewReader(probe.Body)
	}
	req, err := http.NewRequestWithContext(ctx, probe.Method, probe.URL, body)
	if err != nil {
		adminError(w, http.StatusInternalServerError, "PROVIDER_MODELS_FAILED", "failed-to-create-the-model-query", nil)
		return
	}
	for key, value := range probe.Headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		adminError(w, http.StatusBadGateway, "PROVIDER_MODELS_UNREACHABLE", "unable-to-connect-to-the-upstream", nil)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		adminError(w, http.StatusBadGateway, "PROVIDER_MODELS_REJECTED", "provider-models-rejected", map[string]any{"status_code": resp.StatusCode})
		return
	}
	var payload struct {
		Data []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
		Models []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8*1024*1024)).Decode(&payload); err != nil {
		adminError(w, http.StatusBadGateway, "PROVIDER_MODELS_INVALID", "model-list-format-is-unrecognized-enter", nil)
		return
	}
	byID := make(map[string]string, len(payload.Data)+len(payload.Models))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = id
		}
		byID[id] = name
	}
	for _, item := range payload.Models {
		id := strings.TrimPrefix(strings.TrimSpace(item.Name), "models/")
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = id
		}
		byID[id] = name
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	pricingSource := "models.dev"
	if bifrostx.IsPlanPriceProvider(access.Provider) {
		pricingSource = "plan"
	}
	metadata, hasVendor := bifrostx.VendorCatalogEntryByID(access.Provider)
	if !hasVendor {
		metadata = bifrostx.VendorCatalogEntry{
			PricingKind:  "unknown",
			QuotaKind:    "none",
			QuotaSupport: "unsupported",
		}
	}
	prices := bifrostx.LookupModelPrices(ctx, access.Provider, ids)
	models := make([]providerModelResponse, 0, len(ids))
	for _, id := range ids {
		item := providerModelResponse{ID: id, Name: byID[id]}
		if price := prices[id]; price.Found {
			item.InputCostPerMillion = new(price.Input)
			item.OutputCostPerMillion = new(price.Output)
		}
		models = append(models, item)
	}
	adminOK(w, map[string]any{
		"models":          models,
		"pricing_source":  pricingSource,
		"pricing_kind":    metadata.PricingKind,
		"plan_kind":       metadata.PlanKind,
		"quota_kind":      metadata.QuotaKind,
		"quota_support":   metadata.QuotaSupport,
		"credential_kind": metadata.CredentialKind,
		"quota_docs_url":  metadata.QuotaDocsURL,
	})
}
