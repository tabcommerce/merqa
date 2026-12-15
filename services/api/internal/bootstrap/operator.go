package bootstrap

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/openapi"
	operatorroutes "tabcommerce.io/api/internal/http/routes/operator"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/domain/customdata"
	domainfonts "tabcommerce.io/domain/fonts"
)

func init() {
	composition.Configure = append(composition.Configure, func(sc *svc.ServiceContext, opts *modules.Options) {
		if sc == nil || sc.DB == nil {
			return
		}
		opts.CustomDataUsage = customdata.ApplyUsage
	})
	composition.Mounts = append(composition.Mounts, func(sc *svc.ServiceContext, m *modules.Services, router chi.Router) {
		operatorAPI := &operatorroutes.Handler{Fonts: m.Fonts,
			FontSource: domainfonts.Fontsource{HTTP: &http.Client{Timeout: 60 * time.Second}}, DB: sc.DB, Token: sc.Config.OperatorToken}
		router.Handle("/api/ops/*", lazyHandler(sc.Logger, func() http.Handler { return operatorAPI.Router(operatorConfig(sc.Config.Environment, sc.Logger)) }))
	})
}

// operatorConfig is the operator API's Huma configuration: its own document, apart from the Admin API's.
func operatorConfig(environment string, logger *slog.Logger) huma.Config {
	config := openapi.NewConfig(environment, logger)
	config.Info.Title = "Merqa instance operator API"
	config.Info.Description = "Font catalog management for the holder of OPERATOR_TOKEN."
	config.Tags = nil
	if config.OpenAPIPath != "" {
		config.OpenAPIPath = "/api/ops/openapi"
		config.DocsPath = "/api/ops/docs"
		config.SchemasPath = "/api/ops/schemas"
	}
	return config
}
