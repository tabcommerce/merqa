package content

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/content"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *content.Service }

func NewHandler(s *content.Service) *Handler { return &Handler{service: s} }

type listInput struct {
	BlogID  int64  `query:"blog_id" minimum:"0"`
	Kind    string `path:"kind" enum:"articles,pages,brands,blogs,tags,collections"`
	Q       string `query:"q" maxLength:"200"`
	Status  string `query:"status" enum:"publish,draft,pending,private,future"`
	Page    int    `query:"page" minimum:"1" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type IDInput struct {
	Kind string `path:"kind" enum:"articles,pages,brands,blogs,tags,collections"`
	ID   int64  `path:"content_id" minimum:"1"`
}
type WriteInput struct {
	Entry content.ContentInput `json:"entry"`
}
type createInput struct {
	Kind string `path:"kind" enum:"articles,pages,brands,blogs,tags,collections"`
	Body struct {
		WriteInput
		IdempotencyKey string `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	}
}
type updateInput struct {
	IDInput
	Body struct {
		WriteInput
		ExpectedVersion string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type deleteInput struct {
	IDInput
	ExpectedVersion string `query:"expected_version" required:"true" minLength:"1" maxLength:"64"`
}
type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[content.ContentEntry]]
}
type entryOutput struct {
	Body platformhttp.Envelope[content.ContentEntry]
}
type blogOutput struct {
	Body platformhttp.Envelope[content.BlogSettings]
}
type blogInput struct{ Body content.BlogInput }

func (h *Handler) Register(api huma.API) {
	h.registerMenus(api)
	h.registerFiles(api)
	h.registerMedia(api)
	tags := []string{"content"}
	errs := []int{400, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "listContent", Method: "GET", Path: "/api/v1/content/{kind}", Summary: "List WordPress content or Woo brands/tags", Tags: tags, Errors: errs}, h.list)
	huma.Register(api, huma.Operation{OperationID: "getContent", Method: "GET", Path: "/api/v1/content/{kind}/{content_id}", Summary: "Read editable content", Tags: tags, Errors: errs}, h.get)
	huma.Register(api, huma.Operation{OperationID: "createContent", Method: "POST", Path: "/api/v1/content/{kind}", Summary: "Create content in WordPress", Tags: tags, DefaultStatus: 201, Errors: errs}, h.create)
	huma.Register(api, huma.Operation{OperationID: "updateContent", Method: "PATCH", Path: "/api/v1/content/{kind}/{content_id}", Summary: "Save content with version protection", Tags: tags, Errors: errs}, h.update)
	huma.Register(api, huma.Operation{OperationID: "deleteContent", Method: "DELETE", Path: "/api/v1/content/{kind}/{content_id}", Summary: "Trash a post/page or delete a brand/tag", Tags: tags, DefaultStatus: 204, Errors: errs}, h.delete)
	huma.Register(api, huma.Operation{OperationID: "getBlogSettings", Method: "GET", Path: "/api/v1/blog", Summary: "WordPress blog and homepage configuration", Tags: tags, Errors: errs}, h.blog)
	huma.Register(api, huma.Operation{OperationID: "saveBlogSettings", Method: "PATCH", Path: "/api/v1/blog", Summary: "Configure published blog and WordPress homepage", Tags: tags, Errors: errs}, h.saveBlog)
}
func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.List(ctx, store, in.Kind, in.Q, in.Status, in.Page, in.PerPage, in.BlogID)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &listOutput{Body: platformhttp.List(out.Items, wooerr.PageInfo(in.Page, adminerr.Result{Total: out.Total, TotalPages: out.Pages}))}, nil
}
func (h *Handler) get(ctx context.Context, in *IDInput) (*entryOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Get(ctx, store, in.Kind, in.ID)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &entryOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) create(ctx context.Context, in *createInput) (*entryOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Save(ctx, actor, in.Kind, 0, "", in.Body.IdempotencyKey, in.Body.Entry)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &entryOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) update(ctx context.Context, in *updateInput) (*entryOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Save(ctx, actor, in.Kind, in.ID, in.Body.ExpectedVersion, "", in.Body.Entry)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &entryOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) delete(ctx context.Context, in *deleteInput) (*struct{}, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return nil, wooerr.Map(h.service.Delete(ctx, actor, in.Kind, in.ID, in.ExpectedVersion))
}
func (h *Handler) blog(ctx context.Context, _ *struct{}) (*blogOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Blog(ctx, store)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &blogOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) saveBlog(ctx context.Context, in *blogInput) (*blogOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveBlog(ctx, actor, in.Body)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &blogOutput{Body: platformhttp.Data(out)}, nil
}
