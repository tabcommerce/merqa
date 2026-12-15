package resources

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/upload"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/resources"
	platformhttp "tabcommerce.io/platform/http"
)

// The local theme editor (`merqa theme dev`, theme-development.md "Local
// editor") picks resources like the Admin editor: the same search and lookup
// for a developer device grant with theme.read on its store, and image
// uploads into the store's media library for a grant with theme.write (the
// grant that can push the theme).

type developerSearchInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
	Kind          string `query:"kind" enum:"product,collection,page,menu,image,article,blog" required:"true"`
	Query         string `query:"q" maxLength:"200"`
	Page          int    `query:"page" minimum:"1" default:"1"`
}

type developerLookupInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
	Body          struct {
		Refs []Ref `json:"refs" maxItems:"100"`
	}
}

// WithDeveloper also serves the read-only developer resource operations.
func (h *Handler) WithDeveloper(auth *developer.Service) *Handler {
	h.developer = auth
	h.developerRoutes = true
	return h
}

func (h *Handler) registerDeveloper(api huma.API) {
	headers := huma.Middlewares{func(c huma.Context, next func(huma.Context)) {
		c.SetHeader("Cache-Control", "private, no-store")
		c.SetHeader("Referrer-Policy", "no-referrer")
		next(c)
	}}
	errs := []int{http.StatusUnauthorized, http.StatusServiceUnavailable, http.StatusBadGateway}
	huma.Register(api, huma.Operation{
		OperationID: "searchDeveloperResources", Method: http.MethodGet, Path: "/api/v1/developer/resources",
		Summary: "Search the store's resources for the local theme editor's pickers", Tags: []string{"developer"},
		Errors: errs, Middlewares: headers,
	}, h.developerSearch)
	huma.Register(api, huma.Operation{
		OperationID: "lookupDeveloperResources", Method: http.MethodPost, Path: "/api/v1/developer/resources/lookup",
		Summary: "Describe saved resource references for the local theme editor; deleted ones are left out", Tags: []string{"developer"},
		Errors: errs, Middlewares: headers, MaxBodyBytes: 8192,
	}, h.developerLookup)
	huma.Register(api, huma.Operation{
		OperationID: "uploadDeveloperMedia", Method: http.MethodPost, Path: "/api/v1/developer/media",
		Summary:     "Upload an image to the store's media library from the local theme editor",
		Description: "theme.write grants only. Forwarded to WordPress through Bridge; the platform keeps no copy. PNG, JPEG, WebP or GIF up to 20 MB.",
		Tags:        []string{"developer"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: resources.MaxUploadBytes + 1<<20, Middlewares: append(headers, func(c huma.Context, next func(huma.Context)) {
			id, err := h.developerGrant(c.Context(), c.Header("Authorization"), "theme.write")
			if err != nil {
				platformhttp.WriteEnvelope(c, err)
				return
			}
			upload.Receive(huma.WithValue(c, developerUploadKey{}, id), next)
		}),
		Errors: []int{http.StatusUnauthorized, http.StatusServiceUnavailable, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, h.developerUpload)
}

type developerUploadKey struct{}

type developerUploadInput struct {
	Authorization string `header:"Authorization" maxLength:"128"`
	RawBody       huma.MultipartFormFiles[uploadForm]
}

func (h *Handler) developerUpload(ctx context.Context, in *developerUploadInput) (*uploadOutput, error) {
	id := ctx.Value(developerUploadKey{}).(developer.Identity)
	return h.uploadTo(ctx, id.StoreID, in.RawBody.Data().File)
}

func (h *Handler) developerStore(ctx context.Context, header string) (developer.Identity, error) {
	return h.developerGrant(ctx, header, "theme.read")
}

func (h *Handler) developerGrant(ctx context.Context, header, scope string) (developer.Identity, error) {
	parts := strings.Fields(header)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return developer.Identity{}, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization required")
	}
	id, err := h.developer.Authorize(ctx, parts[1], scope)
	if err != nil {
		return developer.Identity{}, platformhttp.NewHumaError(http.StatusUnauthorized, "device_unauthorized", "Developer authorization ended")
	}
	return id, nil
}

func (h *Handler) developerSearch(ctx context.Context, in *developerSearchInput) (*searchOutput, error) {
	id, err := h.developerStore(ctx, in.Authorization)
	if err != nil {
		return nil, err
	}
	items, more, err := h.resources.Search(ctx, id.StoreID, in.Kind, in.Query, in.Page)
	if err != nil {
		return nil, mapError(err)
	}
	info := platformhttp.PageInfo{HasNextPage: more, HasPreviousPage: in.Page > 1, StartCursor: strconv.Itoa(in.Page)}
	if more {
		info.EndCursor = strconv.Itoa(in.Page + 1)
	}
	return &searchOutput{Body: platformhttp.List(items, info)}, nil
}

func (h *Handler) developerLookup(ctx context.Context, in *developerLookupInput) (*lookupOutput, error) {
	id, err := h.developerStore(ctx, in.Authorization)
	if err != nil {
		return nil, err
	}
	refs := make([]resources.Ref, 0, len(in.Body.Refs))
	for _, r := range in.Body.Refs {
		refs = append(refs, resources.Ref{Kind: r.Kind, ID: r.ID})
	}
	items, err := h.resources.Lookup(ctx, id.StoreID, refs)
	if err != nil {
		return nil, mapError(err)
	}
	return &lookupOutput{Body: platformhttp.Data(items)}, nil
}
