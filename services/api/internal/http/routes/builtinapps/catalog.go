// Package builtinapps exposes the store's approved providers to Admin and the editor.
package builtinapps

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/builtinapps"
	platformhttp "tabcommerce.io/platform/http"
)

type catalogOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[[]builtinapps.App]
}

func Register(api huma.API, providers ...builtinapps.Provider) {
	op := huma.Operation{
		OperationID: "listBuiltinApps", Method: "GET", Path: "/api/v1/builtin-apps",
		Tags: []string{"builtin-apps"}, Summary: "List built-in apps and their theme extensions",
	}
	huma.Register(api, op, func(ctx context.Context, _ *struct{}) (*catalogOutput, error) {
		if err := identity.Permit(ctx, "shop.read"); err != nil {
			return nil, err
		}
		catalog, err := builtinapps.Catalog(ctx, providers...)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("App catalog unavailable")
		}
		return &catalogOutput{CacheControl: "private, no-store", Body: platformhttp.Data(catalog)}, nil
	})
}
