package bootstrap

import (
	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
)

// composition collects what each capability's file in this package registers at init: module options,
// Admin API routes, handlers mounted beside the Admin API, and the public API's readers. Every
// capability is part of the one build; an instance runs a single store, created by the owner who
// signed up with ADMIN_SETUP_TOKEN.
var composition = struct {
	Configure []func(*svc.ServiceContext, *modules.Options)
	Routes    []func(*svc.ServiceContext, *modules.Services) routes.Extension
	// Mounts add handlers outside the Admin API (the app platform's token and deployment endpoints).
	Mounts []func(*svc.ServiceContext, *modules.Services, chi.Router)
	// PublicMarkets reads a store's markets for the public API's restricted GET /markets.
	PublicMarkets func(*svc.ServiceContext, *modules.Services) publicapi.MarketsReader
}{}

// publicMarkets is the markets reader, or nil.
func publicMarkets(sc *svc.ServiceContext, m *modules.Services) publicapi.MarketsReader {
	if composition.PublicMarkets == nil {
		return nil
	}
	return composition.PublicMarkets(sc, m)
}

func extensions(sc *svc.ServiceContext, m *modules.Services) []routes.Extension {
	result := make([]routes.Extension, 0, len(composition.Routes))
	for _, build := range composition.Routes {
		result = append(result, build(sc, m))
	}
	return result
}
func NewRegistry(sc *svc.ServiceContext, m *modules.Services) *routes.Registry {
	return routes.NewRegistry(sc, m, extensions(sc, m)...)
}
func DocumentationRegistry() *routes.Registry {
	return routes.NewDocumentationRegistry(extensions(nil, nil)...)
}
func GenerateOpenAPI() ([]byte, error) { return openapi.GenerateYAML(extensions(nil, nil)...) }

func NewModules(sc *svc.ServiceContext) *modules.Services {
	options := modules.Options{}
	for _, configure := range composition.Configure {
		configure(sc, &options)
	}
	services := modules.New(sc, options)
	if sc.DB != nil && sc.Config.ReviewObjects.Bucket != "" {
		services.Reviews.SetImportMedia(reviewMediaIssuer(sc, sc.Config.ReviewObjects))
	}
	return services
}

func GenerateOpenAPIJSON() ([]byte, error) { return openapi.GenerateJSON(extensions(nil, nil)...) }
