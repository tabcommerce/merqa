package themecatalog

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	themeroutes "tabcommerce.io/api/internal/http/routes/themes"
	catalog "tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/modules/themes"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ Service *themes.Service }

type response[T any] struct{ Body platformhttp.Envelope[T] }
type itemPath struct {
	ID uuid.UUID `path:"id"`
}

func (h *Handler) Register(api huma.API) {
	const root = "/api/v1/theme-catalog"
	op := func(id, method, subpath string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: root + subpath, Tags: []string{"themes"}, Errors: []int{401, 403, 404, 409, 422, 503}}
	}
	huma.Register(api, op("listThemeCatalog", http.MethodGet, ""), func(ctx context.Context, _ *struct{}) (*response[[]catalog.ThemeCatalogListing], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		items, err := h.Service.CatalogListings(ctx, store, uuid.Nil, identity.AdminLocale(ctx))
		if err != nil {
			return nil, themeroutes.MapError(err)
		}
		return &response[[]catalog.ThemeCatalogListing]{Body: platformhttp.Data(items)}, nil
	})
	huma.Register(api, op("getThemeCatalogEntry", http.MethodGet, "/{id}"), func(ctx context.Context, in *itemPath) (*response[catalog.ThemeCatalogListing], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		if in.ID == uuid.Nil {
			return nil, themeroutes.MapError(themes.ErrNotFound)
		}
		items, err := h.Service.CatalogListings(ctx, store, in.ID, identity.AdminLocale(ctx))
		if err != nil {
			return nil, themeroutes.MapError(err)
		}
		return &response[catalog.ThemeCatalogListing]{Body: platformhttp.Data(items[0])}, nil
	})
	cover := op("getThemeCatalogCover", http.MethodGet, "/{id}/cover/{sha256}")
	cover.Summary = "Read a verified directory theme cover"
	cover.Errors = []int{401, 403, 404, 422, 503}
	image := &huma.MediaType{Schema: &huma.Schema{Type: "string", Format: "binary"}}
	cover.Responses = map[string]*huma.Response{
		"200": {Description: "Private theme cover", Content: map[string]*huma.MediaType{
			"image/jpeg": image, "image/png": image, "image/webp": image,
		}},
	}
	huma.Register(api, cover, func(ctx context.Context, in *struct {
		ID     uuid.UUID `path:"id"`
		SHA256 string    `path:"sha256"`
	}) (*huma.StreamResponse, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		body, mediaType, err := h.Service.CatalogCover(ctx, store, in.ID, in.SHA256)
		if err != nil {
			return nil, themeroutes.MapError(err)
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			hc.SetHeader("Cache-Control", "private, max-age=31536000, immutable")
			hc.SetHeader("X-Content-Type-Options", "nosniff")
			hc.SetHeader("ETag", `"`+in.SHA256+`"`)
			hc.SetHeader("Content-Type", mediaType)
			hc.SetStatus(http.StatusOK)
			_, _ = hc.BodyWriter().Write(body)
		}}, nil
	})
	install := op("installThemeCatalogRelease", http.MethodPost, "/{id}/install")
	install.DefaultStatus = http.StatusCreated
	install.MaxBodyBytes = 4096
	huma.Register(api, install, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body themes.CatalogInstall
	}) (*response[themeroutes.CreatedThemeRevision], error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		result, err := h.Service.InstallOfficial(themes.WithActor(ctx, actor.UserID), actor.StoreID, in.ID, in.Body)
		if err != nil {
			return nil, themeroutes.MapError(err)
		}
		return &response[themeroutes.CreatedThemeRevision]{Body: platformhttp.Data(themeroutes.CreatedThemeRevision{Theme: themeroutes.ToTheme(result.Theme), RevisionID: result.RevisionID})}, nil
	})
}
