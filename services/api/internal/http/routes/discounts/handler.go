package discounts

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/discounts"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	discounts *discounts.Service
}

func NewHandler(svc *discounts.Service) *Handler {
	return &Handler{discounts: svc}
}

func (h *Handler) Register(api huma.API) {
	tags := []string{"discounts"}
	RegisterNativeRules(api, h.discounts, func(id, method, path, scope, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1" + path, Summary: summary, Tags: tags, Errors: []int{403, 404, 409, 422}}
	})
	errs := []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusServiceUnavailable, http.StatusGatewayTimeout}
	huma.Register(api, huma.Operation{
		OperationID: "listDiscounts", Method: http.MethodGet, Path: "/api/v1/discounts",
		Summary: "List code and automatic discounts, newest first", Tags: tags, Errors: errs,
	}, h.list)
	huma.Register(api, huma.Operation{
		OperationID: "createDiscount", Method: http.MethodPost, Path: "/api/v1/discounts",
		Summary: "Create a discount", Tags: tags, DefaultStatus: http.StatusCreated, Errors: append(errs, http.StatusConflict),
	}, h.create)
	huma.Register(api, huma.Operation{
		OperationID: "getDiscount", Method: http.MethodGet, Path: "/api/v1/discounts/{discount_id}",
		Summary: "Get a discount", Tags: tags, Errors: errs,
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "updateDiscount", Method: http.MethodPatch, Path: "/api/v1/discounts/{discount_id}",
		Summary: "Update a discount", Description: "Only the fields given change; the later write wins.",
		Tags: tags, Errors: errs,
	}, h.update)
	huma.Register(api, huma.Operation{
		OperationID: "previewDiscountPriorPriceImpact", Method: http.MethodPost, Path: "/api/v1/discounts/prior-price-impact",
		Summary:     "Count what a discount draft would pause on struck prices and sale badges, without saving",
		Description: "The store builds the draft from the same fields a save sends (over the saved discount when discount_id is given) and counts it as a saved discount is counted. Nothing is written.",
		Tags:        tags, Errors: errs,
	}, h.impact)
	huma.Register(api, huma.Operation{
		OperationID: "deleteDiscount", Method: http.MethodDelete, Path: "/api/v1/discounts/{discount_id}",
		Summary: "Delete a discount", Tags: tags, DefaultStatus: http.StatusNoContent, Errors: errs,
	}, h.delete)
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, res, err := h.discounts.List(ctx, storeID, discounts.ListQuery{Search: in.Q, State: in.State, Page: in.Page, PerPage: in.PerPage})
	if err != nil {
		return nil, mapError(err)
	}
	return &listOutput{Body: platformhttp.List(rows, wooerr.PageInfo(in.Page, res))}, nil
}

func (h *Handler) create(ctx context.Context, in *createInput) (*createdOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	automatic := in.Body.Method != nil && *in.Body.Method == "automatic"
	if (discounts.RequiresAmount(in.Body.DiscountInput) && in.Body.Amount == nil) || (!automatic && in.Body.Code == nil) || (automatic && (in.Body.Title == nil || in.Body.Code != nil)) {
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "unprocessable_entity", "validation failed",
			platformhttp.ErrorDetail{Field: "body.code", Message: "Enter an amount, and either a code or an automatic activity name (without a code)"})
	}
	c, err := h.discounts.CreateFromAdmin(ctx, actor, in.Body.IdempotencyKey, in.Body.DiscountInput)
	if err != nil {
		return nil, mapWriteError(err, "body.")
	}
	return &createdOutput{Status: http.StatusCreated, Body: platformhttp.Data(c)}, nil
}

func (h *Handler) get(ctx context.Context, in *idPath) (*couponOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.discounts.Get(ctx, storeID, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &couponOutput{Body: platformhttp.Data(c)}, nil
}

func (h *Handler) update(ctx context.Context, in *updateInput) (*couponOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	c, err := h.discounts.Update(ctx, actor, in.ID, in.Body.Discount)
	if err != nil {
		return nil, mapWriteError(err, "body.discount.")
	}
	return &couponOutput{Body: platformhttp.Data(c)}, nil
}

func (h *Handler) impact(ctx context.Context, in *impactInput) (*impactOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	impact, err := h.discounts.PriorPriceImpactPreview(ctx, storeID, in.Body.DiscountID, in.Body.Discount)
	if err != nil {
		return nil, mapWriteError(err, "body.discount.")
	}
	return &impactOutput{Body: platformhttp.Data(impact)}, nil
}

func (h *Handler) delete(ctx context.Context, in *deleteInput) (*struct{}, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return nil, mapError(h.discounts.Delete(ctx, actor, in.ID))
}

// mapWriteError points a refused schedule at its input field below body.
func mapWriteError(err error, body string) error {
	var problem *discounts.ScheduleError
	if errors.As(err, &problem) {
		return platformhttp.NewHumaError(422, "woo_rejected", problem.Message,
			platformhttp.ErrorDetail{Field: body + problem.Field, Message: problem.Message})
	}
	return mapError(err)
}

func mapError(err error) error {
	switch {
	case errors.Is(err, discounts.ErrWritesUnavailable):
		return platformhttp.NewHumaError(503, "discount_writes_unavailable", discounts.ErrWritesUnavailable.Error())
	case errors.Is(err, discounts.ErrMarketDiscounts):
		return platformhttp.NewHumaError(http.StatusForbidden, "market_discounts_unavailable", err.Error())
	case errors.Is(err, discounts.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "discount_not_found", err.Error())
	case errors.Is(err, discounts.ErrCategoryRule):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "category_rule_refused", err.Error())
	case errors.Is(err, discounts.ErrCodeTaken):
		return platformhttp.NewHumaError(http.StatusConflict, "code_taken", err.Error(),
			platformhttp.ErrorDetail{Field: "body.code", Message: err.Error()})
	}
	return wooerr.Map(err)
}
