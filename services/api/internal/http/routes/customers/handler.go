package customers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/customers"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	customers *customers.Service
}

func NewHandler(svc *customers.Service) *Handler {
	return &Handler{customers: svc}
}

type listInput struct {
	Page    int    `query:"page" minimum:"1" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
	Q       string `query:"q" maxLength:"200" doc:"Name or email"`
}

type listOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[CustomerSummary]]
}

type idPath struct {
	ID string `path:"customer_id" minLength:"4" maxLength:"400" doc:"Customer id from the list"`
}

type customerOutput struct {
	Body platformhttp.Envelope[Customer]
}

type annotateInput struct {
	ID   string `path:"customer_id" minLength:"4" maxLength:"400"`
	Body struct {
		ExpectedVersion string   `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
		Note            string   `json:"note" maxLength:"5000"`
		Tags            []string `json:"tags" maxItems:"20"`
	}
}

func (h *Handler) Register(api huma.API) {
	h.registerWorkspace(api)
	tags := []string{"customers"}
	errs := []int{http.StatusNotFound, http.StatusServiceUnavailable, http.StatusGatewayTimeout}
	huma.Register(api, huma.Operation{
		OperationID: "listCustomers", Method: http.MethodGet, Path: "/api/v1/customers",
		Summary:     "List customers, most recent order first",
		Description: "Guests included: a customer is an email address, with its customer record when it has one and the orders placed under it.",
		Tags:        tags, Errors: errs,
	}, h.list)
	huma.Register(api, huma.Operation{
		OperationID: "getCustomer", Method: http.MethodGet, Path: "/api/v1/customers/{customer_id}",
		Summary: "Get a customer with addresses, recent orders, note and tags", Tags: tags, Errors: errs,
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "findReviewCustomer", Method: http.MethodGet, Path: "/api/v1/customers/by-review/{review_id}",
		Summary: "Find the customer who wrote a product review", Tags: tags, Errors: errs,
	}, h.byReview)
	huma.Register(api, huma.Operation{
		OperationID: "annotateCustomer", Method: http.MethodPut, Path: "/api/v1/customers/{customer_id}/annotations",
		Summary: "Conditionally replace the merchant's note and tags on a customer", Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.annotate)
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	rows, total, err := h.customers.List(ctx, storeID, in.Q, in.Page, in.PerPage)
	if err != nil {
		return nil, mapError(err)
	}
	pages := (total + in.PerPage - 1) / in.PerPage
	info := platformhttp.PageInfo{HasNextPage: in.Page < pages, HasPreviousPage: in.Page > 1, StartCursor: strconv.Itoa(in.Page), TotalCount: &total}
	if info.HasNextPage {
		info.EndCursor = strconv.Itoa(in.Page + 1)
	}
	dto := make([]CustomerSummary, len(rows))
	for i, r := range rows {
		dto[i] = CustomerSummary(r)
	}
	return &listOutput{Body: platformhttp.List(dto, info)}, nil
}

func (h *Handler) get(ctx context.Context, in *idPath) (*customerOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	email, ok := h.customers.Email(in.ID)
	if !ok {
		return nil, mapError(customers.ErrNotFound)
	}
	c, err := h.customers.Get(ctx, storeID, email)
	if err != nil {
		return nil, mapError(err)
	}
	return &customerOutput{Body: platformhttp.Data(Customer(c))}, nil
}

type reviewCustomerInput struct {
	ReviewID int64 `path:"review_id" minimum:"1"`
}

type reviewCustomerOutput struct {
	Body platformhttp.Envelope[ReviewCustomer]
}

// ReviewCustomer is the customer a review belongs to.
type ReviewCustomer struct {
	ID string `json:"id" doc:"Customer id, as in the list"`
}

func (h *Handler) byReview(ctx context.Context, in *reviewCustomerInput) (*reviewCustomerOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	id, err := h.customers.ReviewCustomer(ctx, storeID, in.ReviewID)
	if err != nil {
		return nil, mapError(err)
	}
	return &reviewCustomerOutput{Body: platformhttp.Data(ReviewCustomer{ID: id})}, nil
}

func (h *Handler) annotate(ctx context.Context, in *annotateInput) (*customerOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	email, ok := h.customers.Email(in.ID)
	if !ok {
		return nil, mapError(customers.ErrNotFound)
	}
	c, err := h.customers.Annotate(ctx, actor, email, in.Body.Note, in.Body.Tags, in.Body.ExpectedVersion)
	if err != nil {
		return nil, mapError(err)
	}
	return &customerOutput{Body: platformhttp.Data(Customer(c))}, nil
}

func mapError(err error) error {
	if errors.Is(err, customers.ErrTagTooLong) {
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "tag_too_long", err.Error(),
			platformhttp.ErrorDetail{Field: "body.tags", Message: err.Error()})
	}
	if errors.Is(err, customers.ErrNotFound) {
		return platformhttp.NewHumaError(http.StatusNotFound, "customer_not_found", err.Error())
	}
	if errors.Is(err, customers.ErrEmailTaken) {
		return platformhttp.NewHumaError(http.StatusConflict, "customer_email_taken", err.Error())
	}
	return wooerr.Map(err)
}
