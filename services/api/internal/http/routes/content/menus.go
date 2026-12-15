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

type menuListInput struct {
	Q       string `query:"q" maxLength:"200"`
	Page    int    `query:"page" minimum:"1" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type MenuIDInput struct {
	ID int64 `path:"menu_id" minimum:"1"`
}
type menuCreateInput struct {
	Body struct {
		Entry          content.MenuInput `json:"entry"`
		IdempotencyKey string            `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$"`
	}
}
type menuUpdateInput struct {
	MenuIDInput
	Body struct {
		Entry           content.MenuInput `json:"entry"`
		ExpectedVersion string            `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}
type menuDeleteInput struct {
	MenuIDInput
	ExpectedVersion string `query:"expected_version" required:"true" minLength:"1" maxLength:"64"`
}
type menuOutput struct {
	Body platformhttp.Envelope[content.MenuEntry]
}
type menuListOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[content.MenuEntry]]
}

func (h *Handler) registerMenus(api huma.API) {
	tags := []string{"content"}
	errs := []int{400, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "listMenus", Method: "GET", Path: "/api/v1/menus", Tags: tags, Errors: errs, Summary: "List native WordPress menus"}, h.listMenus)
	huma.Register(api, huma.Operation{OperationID: "getMenu", Method: "GET", Path: "/api/v1/menus/{menu_id}", Tags: tags, Errors: errs, Summary: "Read menu and nested links"}, h.getMenu)
	huma.Register(api, huma.Operation{OperationID: "createMenu", Method: "POST", Path: "/api/v1/menus", Tags: tags, Errors: errs, DefaultStatus: 201, Summary: "Create a native menu"}, h.createMenu)
	huma.Register(api, huma.Operation{OperationID: "updateMenu", Method: "PATCH", Path: "/api/v1/menus/{menu_id}", Tags: tags, Errors: errs, Summary: "Save menu with version protection"}, h.updateMenu)
	huma.Register(api, huma.Operation{OperationID: "deleteMenu", Method: "DELETE", Path: "/api/v1/menus/{menu_id}", Tags: tags, Errors: errs, DefaultStatus: 204, Summary: "Delete menu without deleting linked resources"}, h.deleteMenu)
}
func (h *Handler) listMenus(ctx context.Context, in *menuListInput) (*menuListOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.ListMenus(ctx, store, in.Q, in.Page, in.PerPage)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &menuListOutput{Body: platformhttp.List(out.Items, wooerr.PageInfo(in.Page, adminerr.Result{Total: out.Total, TotalPages: out.Pages}))}, nil
}
func (h *Handler) getMenu(ctx context.Context, in *MenuIDInput) (*menuOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.GetMenu(ctx, store, in.ID)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &menuOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) createMenu(ctx context.Context, in *menuCreateInput) (*menuOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveMenu(ctx, a, 0, "", in.Body.IdempotencyKey, in.Body.Entry)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &menuOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) updateMenu(ctx context.Context, in *menuUpdateInput) (*menuOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SaveMenu(ctx, a, in.ID, in.Body.ExpectedVersion, "", in.Body.Entry)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &menuOutput{Body: platformhttp.Data(out)}, nil
}
func (h *Handler) deleteMenu(ctx context.Context, in *menuDeleteInput) (*struct{}, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return nil, wooerr.Map(h.service.DeleteMenu(ctx, a, in.ID, in.ExpectedVersion))
}
