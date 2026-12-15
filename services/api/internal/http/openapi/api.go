package openapi

import (
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"tabcommerce.io/api/internal/http/routes"
	platformhttp "tabcommerce.io/platform/http"
)

// Configure Huma's process globals before the storefront starts serving.
// Deferred registration must never rewrite them while requests are in flight.
var configure sync.Once

func Configure(logger *slog.Logger) {
	configure.Do(func() {
		platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
		huma.DefaultArrayNullable = false
	})
}

func NewConfig(environment string, logger *slog.Logger) huma.Config {
	Configure(logger)
	config := huma.DefaultConfig("Project W Admin API", "0.1.0")
	config.Info.Description = "Merchant admin and editor backend."
	// The default create hook adds `$schema` to every body; responses stay
	// exactly `{data}` / `{error}`.
	config.CreateHooks = nil
	config.OpenAPIPath = "/api/openapi"
	config.DocsPath = "/api/docs"
	config.SchemasPath = "/api/schemas"
	config.DocsRenderer = huma.DocsRendererScalar
	config.Tags = []*huma.Tag{
		{Name: "system", Description: "Operational endpoints for runtime probes."},
		{Name: "account", Description: "Sign-up, sign-in and the signed-in user. The session is an HttpOnly cookie."},
		{Name: "stores", Description: "Settings for this store."},
		{Name: "products", Description: "The store's Woo catalog through Bridge: products, variations, categories, tags. Writes carry only changed fields and the later write wins; stock moves only through the inventory route, a compare-and-set that fails with 409 inventory_changed."},
		{Name: "orders", Description: "The store's Woo orders through Bridge: status, notes, refunds (idempotent), shipments with tracking."},
		{Name: "customers", Description: "Customers aggregated from Woo orders by Bridge, guests included; the merchant's notes and tags."},
		{Name: "discounts", Description: "Discount codes (Woo coupons)."},
		{Name: "apps", Description: "Installing, authorizing and uninstalling apps (packages/contracts/apps.md). Owner only."},
		{Name: "activity", Description: "The audit log of writes made through the Admin (PRD FR-10)."},
		{Name: "themes", Description: "Theme library: install, copy, rename, delete, publish, save files."},
		{Name: "editor", Description: "Theme editor context and preview sessions."},
		{Name: "resources", Description: "Resource pickers and media uploads, served from the store's Woo through Bridge."},
	}
	// The contract and docs are served only in development.
	if environment != "development" {
		config.OpenAPIPath = ""
		config.DocsPath = ""
		config.SchemasPath = ""
	}
	return config
}

func NewAPI(router chi.Router, environment string, logger *slog.Logger) huma.API {
	return humachi.New(router, NewConfig(environment, logger))
}

// GenerateYAML builds the contract from route registration alone; handlers
// are never invoked, so zero-value dependencies are fine.
func GenerateYAML(extensions ...routes.Extension) ([]byte, error) {
	api := NewAPI(chi.NewRouter(), "development", slog.Default())
	routes.NewDocumentationRegistry(extensions...).Register(api)
	return api.OpenAPI().YAML()
}

// GenerateJSON exposes the same route contract for edition subset comparison.
func GenerateJSON(extensions ...routes.Extension) ([]byte, error) {
	api := NewAPI(chi.NewRouter(), "development", slog.Default())
	routes.NewDocumentationRegistry(extensions...).Register(api)
	return json.Marshal(api.OpenAPI())
}
