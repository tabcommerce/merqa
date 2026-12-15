package publicapi

import (
	"context"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/modules/customers"
	platformhttp "tabcommerce.io/platform/http"
)

// WithCustomers wires the customers.read scope: one customer's summary and tags, keyed by the
// Admin's customer ID (what the customer page's app entries hand an app in action.context).
func (h *Handler) WithCustomers(s *customers.Service) *Handler {
	h.customers = s
	return h
}

func (h *Handler) registerCustomers(api huma.API) {
	huma.Register(api, h.operation("integrationListCustomers", "GET", "/customers", "customers.read", "List saved customer profiles in ID order"), h.listCustomers)
	huma.Register(api, h.operation("integrationUpdateCustomerTags", "PATCH", "/customers/{customer_id}/tags", "customers.write", "Add and remove tags at the expected customer version"), h.updateCustomerTags)
	huma.Register(api, h.operation("integrationGetCustomer", "GET", "/customers/{customer_id}", "customers.read", "Read a customer's summary: name, email, orders, total spent and tags"), h.getCustomer)
}

type customerPath struct {
	ID string `path:"customer_id" minLength:"4" maxLength:"400" pattern:"^[A-Za-z0-9_-]+$" doc:"The Admin's customer ID"`
}

// PublicCustomer is what an app holding customers.read reads about one customer.
type PublicCustomer struct {
	Addresses   []customers.SavedAddress `json:"addresses" doc:"Saved postal addresses only"`
	Version     string                   `json:"version"`
	ID          string                   `json:"id"`
	Email       string                   `json:"email"`
	Name        string                   `json:"name"`
	OrdersCount int                      `json:"orders_count"`
	TotalSpent  string                   `json:"total_spent" doc:"Paid orders net of refunds, decimal in the shop currency"`
	LastOrderAt string                   `json:"last_order_at,omitempty"`
	Registered  bool                     `json:"registered" doc:"Has signed in to a customer account; false for guests"`
	// Tags are the customer master's own: what the Admin writes is what this reads.
	Tags []string `json:"tags" doc:"The merchant's tags on the customer, as stored: lower-case keys, at most 50 of at most 40 characters"`
}

type customerOutput struct {
	Body platformhttp.Envelope[PublicCustomer]
}

func (h *Handler) getCustomer(ctx context.Context, in *customerPath) (*customerOutput, error) {
	if h.customers == nil {
		return nil, platformhttp.NewHumaError(503, "customers_unavailable", "customers are not available on this platform")
	}
	email, ok := h.customers.Email(in.ID)
	if !ok {
		return nil, platformhttp.NewHumaError(404, "customer_not_found", "the customer does not exist")
	}
	c, addresses, err := h.customers.PublicProfile(ctx, admission(ctx).StoreID, email)
	if errors.Is(err, customers.ErrNotFound) {
		return nil, platformhttp.NewHumaError(404, "customer_not_found", "the customer does not exist")
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &customerOutput{Body: platformhttp.Data(PublicCustomer{Addresses: addresses, Version: c.Version, ID: c.ID, Email: c.Email, Name: c.Name, OrdersCount: c.OrdersCount, TotalSpent: c.TotalSpent, LastOrderAt: c.LastOrderAt, Registered: c.Registered, Tags: c.Tags})}, nil
}

type updateCustomerTagsInput struct {
	ID   string `path:"customer_id" minLength:"4" maxLength:"400" pattern:"^[A-Za-z0-9_-]+$"`
	Body struct {
		ExpectedVersion string   `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
		Add             []string `json:"add" maxItems:"20"`
		Remove          []string `json:"remove" maxItems:"20"`
	}
}

func (h *Handler) updateCustomerTags(ctx context.Context, in *updateCustomerTagsInput) (*struct{}, error) {
	if h.customers == nil {
		return nil, platformhttp.NewHumaError(503, "customers_unavailable", "customers are unavailable")
	}
	result, err := h.customers.BulkTags(ctx, actor(ctx), customers.BulkTagsInput{
		Add: in.Body.Add, Remove: in.Body.Remove,
		Customers: []customers.CustomerSelection{{ID: in.ID, ExpectedVersion: in.Body.ExpectedVersion}},
	})
	switch {
	case errors.Is(err, customers.ErrNotFound):
		return nil, platformhttp.NewHumaError(404, "customer_not_found", "the customer does not exist")
	case errors.Is(err, customers.ErrTagTooLong), errors.Is(err, customers.ErrTooManyTags):
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", err.Error())
	case errors.Is(err, customers.ErrEmailTaken):
		return nil, platformhttp.NewHumaError(409, "customer_email_taken", err.Error())
	case err != nil:
		return nil, mapError(err)
	}
	switch result.Items[0].Status {
	case "applied":
		return nil, nil
	case "conflict":
		return nil, platformhttp.NewHumaError(409, "edit_conflict", "the customer changed")
	case "not_found":
		return nil, platformhttp.NewHumaError(404, "customer_not_found", "the customer does not exist")
	default:
		return nil, platformhttp.NewHumaError(422, "unprocessable_entity", "too many tags on the customer")
	}
}

type listCustomersInput struct {
	PerPage int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Cursor  string `query:"cursor" maxLength:"512"`
}
type listCustomersOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[customers.SavedProfile]]
}

func (h *Handler) listCustomers(ctx context.Context, in *listCustomersInput) (*listCustomersOutput, error) {
	if h.customers == nil {
		return nil, platformhttp.NewHumaError(503, "customers_unavailable", "customers are unavailable")
	}
	query := "customers/" + strconv.Itoa(in.PerPage)
	p, err := h.decodePosition(ctx, query, in.Cursor)
	if err != nil {
		return nil, err
	}
	rows, next, err := h.customers.SavedProfiles(ctx, p.ID, in.PerPage)
	if err != nil {
		return nil, mapError(err)
	}
	info := platformhttp.PageInfo{HasPreviousPage: p.ID != 0, HasNextPage: next != 0}
	if next != 0 {
		info.EndCursor = h.encodePosition(ctx, query, position{ID: next})
	}
	return &listCustomersOutput{Body: platformhttp.List(rows, info)}, nil
}
