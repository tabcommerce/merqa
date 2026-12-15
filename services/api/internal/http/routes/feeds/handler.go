package feeds

import (
	"context"
	"reflect"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/feeds"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ Service *feeds.Service }
type listOut struct {
	Cache string `header:"Cache-Control"`
	Body  platformhttp.Envelope[feeds.FeedStatus]
}
type idIn struct{ Body feeds.IDChoice }
type idOut struct {
	Cache string `header:"Cache-Control"`
	Body  platformhttp.Envelope[feeds.IDStatus]
}
type writeIn struct{ Body feeds.FeedChoice }
type writeOut struct {
	Status int
	Cache  string `header:"Cache-Control"`
	Body   platformhttp.Envelope[feeds.FeedRow]
}
type deleteIn struct {
	Destination string `query:"destination" required:"true"`
	Market      string `query:"market_id" required:"true"`
	Language    string `query:"language" required:"true"`
}
type deleted struct {
	Cache string `header:"Cache-Control"`
}

const cache = "private, no-store"

func (h Handler) Register(api huma.API) {
	op := func(id, method, path, summary string, status int) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/feeds" + path, Tags: []string{"feeds"}, Summary: summary, DefaultStatus: status, Errors: []int{401, 403, 404, 409, 422, 503}}
	}
	huma.Register(api, op("listProductFeeds", "GET", "", "List product feed links", 200), func(ctx context.Context, _ *struct{}) (*listOut, error) {
		if err := identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		status, err := h.Service.List(ctx, store)
		if err != nil {
			return nil, err
		}
		return &listOut{cache, platformhttp.Data(status)}, nil
	})
	huma.Register(api, op("saveProductFeedIDs", "PUT", "/ids", "Choose product IDs for a destination", 200), func(ctx context.Context, in *idIn) (*idOut, error) {
		if err := identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		status, err := h.Service.SaveIDs(ctx, actor, in.Body)
		if err != nil {
			return nil, err
		}
		return &idOut{cache, platformhttp.Data(status)}, nil
	})
	save := func(reset bool) func(context.Context, *writeIn) (*writeOut, error) {
		return func(ctx context.Context, in *writeIn) (*writeOut, error) {
			store, err := identity.Store(ctx)
			if err != nil {
				return nil, err
			}
			row, created, err := h.Service.Save(ctx, store, in.Body, reset)
			if err != nil {
				return nil, err
			}
			status := 200
			if created {
				status = 201
			}
			return &writeOut{status, cache, platformhttp.Data(row)}, nil
		}
	}
	create := op("createProductFeed", "POST", "", "Create or retrieve a product feed link", 201)
	create.Responses = map[string]*huma.Response{"200": {Description: "Existing link", Content: map[string]*huma.MediaType{"application/json": {Schema: huma.SchemaFromType(api.OpenAPI().Components.Schemas, reflect.TypeOf(platformhttp.Envelope[feeds.FeedRow]{}))}}}}
	huma.Register(api, create, save(false))
	huma.Register(api, op("resetProductFeed", "POST", "/reset", "Reset a product feed link", 200), save(true))
	huma.Register(api, op("deleteProductFeed", "DELETE", "", "Delete a product feed link", 204), func(ctx context.Context, in *deleteIn) (*deleted, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		if err = h.Service.Delete(ctx, store, feeds.FeedChoice{Destination: in.Destination, MarketID: in.Market, Language: in.Language}); err != nil {
			return nil, err
		}
		return &deleted{cache}, nil
	})
}
