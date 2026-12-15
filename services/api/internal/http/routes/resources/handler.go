package resources

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/upload"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/resources"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	resources       *resources.Service
	developer       *developer.Service
	developerRoutes bool
}

func NewHandler(svc *resources.Service) *Handler {
	return &Handler{resources: svc}
}

type searchInput struct {
	Kind  string `query:"kind" enum:"product,collection,page,menu,image,article,blog" required:"true" doc:"article only feeds the editor page picker; it cannot be a saved ref"`
	Query string `query:"q" maxLength:"200"`
	Page  int    `query:"page" minimum:"1" default:"1"`
}

type searchOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[resources.Summary]]
}

type Ref struct {
	Kind string `json:"kind" enum:"product,collection,page,menu,image,blog"`
	ID   string `json:"id" pattern:"^[0-9]{1,20}$"`
}

type lookupInput struct {
	Body struct {
		Refs []Ref `json:"refs" maxItems:"100"`
	}
}

type lookupOutput struct {
	Body platformhttp.Envelope[[]resources.Summary]
}

type uploadForm struct {
	File huma.FormFile `form:"file" contentType:"image/png,image/jpeg,image/webp,image/gif" required:"true"`
}

type uploadInput struct {
	RawBody huma.MultipartFormFiles[uploadForm]
}

type uploadOutput struct {
	Status int
	Body   platformhttp.Envelope[resources.Summary]
}

func (h *Handler) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "searchResources", Method: http.MethodGet, Path: "/api/v1/resources",
		Summary: "Search the store's Woo resources for a picker", Tags: []string{"resources"},
		Errors: []int{http.StatusServiceUnavailable, http.StatusBadGateway},
	}, h.search)
	huma.Register(api, huma.Operation{
		OperationID: "lookupResources", Method: http.MethodPost, Path: "/api/v1/resources/lookup",
		Summary: "Describe saved resource references; deleted ones are left out", Tags: []string{"resources"},
		Errors: []int{http.StatusServiceUnavailable, http.StatusBadGateway},
	}, h.lookup)
	huma.Register(api, huma.Operation{
		OperationID: "uploadMedia", Middlewares: huma.Middlewares{upload.Receive}, Method: http.MethodPost, Path: "/api/v1/media",
		Summary:     "Upload an image to the store's WordPress media library",
		Description: "Forwarded to WordPress through Bridge; the platform keeps no copy (architecture §2.1). PNG, JPEG, WebP or GIF up to 20 MB.",
		Tags:        []string{"resources"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: resources.MaxUploadBytes + 1<<20,
		Errors: []int{http.StatusServiceUnavailable, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusBadGateway},
	}, h.upload)
	if h.developerRoutes {
		h.registerDeveloper(api)
	}
}

func (h *Handler) search(ctx context.Context, in *searchInput) (*searchOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	items, more, err := h.resources.Search(ctx, store, in.Kind, in.Query, in.Page)
	if err != nil {
		return nil, mapError(err)
	}
	info := platformhttp.PageInfo{HasNextPage: more, HasPreviousPage: in.Page > 1, StartCursor: strconv.Itoa(in.Page)}
	if more {
		info.EndCursor = strconv.Itoa(in.Page + 1)
	}
	return &searchOutput{Body: platformhttp.List(items, info)}, nil
}

func (h *Handler) lookup(ctx context.Context, in *lookupInput) (*lookupOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]resources.Ref, 0, len(in.Body.Refs))
	for _, r := range in.Body.Refs {
		refs = append(refs, resources.Ref{Kind: r.Kind, ID: r.ID})
	}
	items, err := h.resources.Lookup(ctx, store, refs)
	if err != nil {
		return nil, mapError(err)
	}
	return &lookupOutput{Body: platformhttp.Data(items)}, nil
}

func (h *Handler) upload(ctx context.Context, in *uploadInput) (*uploadOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	return h.uploadTo(ctx, store, in.RawBody.Data().File)
}

func (h *Handler) uploadTo(ctx context.Context, store uuid.UUID, file huma.FormFile) (*uploadOutput, error) {
	defer file.Close()
	if file.Size > resources.MaxUploadBytes {
		return nil, platformhttp.NewHumaError(http.StatusRequestEntityTooLarge, "upload_too_large", "images are limited to 20 MB")
	}
	item, err := h.resources.Upload(ctx, store, file.Filename, file.ContentType, file, file.Size)
	if errors.Is(err, resources.ErrUnsupported) {
		return nil, mapError(err)
	}
	if err != nil {
		return nil, upload.Map(err)
	}
	return &uploadOutput{Status: http.StatusCreated, Body: platformhttp.Data(item)}, nil
}

func mapError(err error) error {
	if errors.Is(err, resources.ErrUnsupported) {
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "unsupported_image", err.Error())
	}
	return wooerr.Map(err)
}
