package catalog

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/catalog"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

type DiscoveryEvent storeapi.DiscoveryEvent
type discoveryInput struct {
	Market    string `query:"market" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Locale    string `query:"locale" pattern:"^[A-Za-z_]{2,20}$"`
	Origin    string `header:"Origin"`
	FetchSite string `header:"Sec-Fetch-Site"`
	GPC       string `header:"Sec-GPC"`
	Cookie    string `header:"Cookie"`
	Body      DiscoveryEvent
	RawBody   []byte
}
type discoveryOutput struct {
	Body platformhttp.Envelope[storeapi.DiscoveryResult]
}

func registerDiscovery(api huma.API, svc *catalog.Service, secure bool) {
	scheme := "http"
	if secure {
		scheme = "https"
	}
	huma.Register(api, huma.Operation{OperationID: "storefrontDiscoveryEvent", Method: "POST", Path: "/api/storefront/v1/discovery/events", MaxBodyBytes: 2048}, func(ctx context.Context, in *discoveryInput) (*discoveryOutput, error) {
		host := ctx.Value(hostKey{}).(string)
		if in.Origin != scheme+"://"+host || in.FetchSite == "cross-site" {
			return nil, huma.Error403Forbidden("Same-origin request required")
		}
		if err := rejectNullQueryFields(in.RawBody); err != nil {
			return nil, err
		}
		if in.Body.Kind == "search" {
			if strings.TrimSpace(in.Body.Query) == "" || in.Body.SourceID != 0 || in.Body.TargetID != 0 || in.Body.Group != "" {
				return nil, huma.Error422UnprocessableEntity("Invalid search event")
			}
		} else if in.Body.Query != "" || in.Body.SourceID < 1 || in.Body.TargetID < 1 || in.Body.Group == "" {
			return nil, huma.Error422UnprocessableEntity("Invalid recommendation event")
		}
		req := &http.Request{Header: http.Header{"Cookie": []string{in.Cookie}}}
		req.Header.Set("Sec-GPC", in.GPC)
		out, err := svc.Observe(ctx, host, in.Market, in.Locale, req, secure, storeapi.DiscoveryEvent(in.Body))
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return nil, huma.Error404NotFound("Published store not found")
		}
		if errors.Is(err, catalog.ErrUnknownMarket) {
			return nil, huma.Error400BadRequest("Unknown market or language")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("Observation unavailable")
		}
		return &discoveryOutput{Body: platformhttp.Data(out)}, nil
	})
}
