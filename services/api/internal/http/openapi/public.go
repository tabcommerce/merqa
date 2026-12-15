package openapi

import (
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"log/slog"
	"tabcommerce.io/api/internal/http/routes/publicapi"
)

func NewPublicAPI(router chi.Router, environment string, logger *slog.Logger) huma.API {
	config := NewConfig(environment, logger)
	config.Info.Title = "Merqa Integration API"
	config.Info.Version = "1.0.0"
	config.Info.Description = "Authorized server-to-server commerce operations. Use a store-scoped API token; cookies and theme CLI credentials are not accepted. See public-admin-api.md for scopes, limits and write reconciliation."
	config.Tags = []*huma.Tag{{Name: "integrations", Description: "Explicitly opened business operations"}}
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{"integrationToken": {Type: "http", Scheme: "bearer", Description: "Store API credential created by the owner; prefix mq_api_"}}
	config.OpenAPIPath = "/api/public/openapi"
	config.DocsPath = "/api/public/docs"
	config.SchemasPath = "/api/public/schemas"
	return humachi.New(router, config)
}
func GeneratePublicYAML() ([]byte, error) {
	api := NewPublicAPI(chi.NewRouter(), "development", slog.Default())
	h := publicapi.NewHandler(nil, nil, nil, nil, nil)
	h.Register(api)
	h.RegisterForms(api, nil)
	return api.OpenAPI().YAML()
}
