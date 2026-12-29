package orders

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) registerManual(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "saveManualOrder", Method: http.MethodPost, Path: "/api/v1/orders/manual", Summary: "Create an unpaid order or save a manual draft", Tags: []string{"orders"}}, h.saveManual)
	huma.Register(api, huma.Operation{OperationID: "quoteManualOrderShipping", Method: http.MethodPost, Path: "/api/v1/orders/manual/shipping-tax", Summary: "Tax a shipping charge as saving the manual order would", Description: "The charge is entered before tax. It is taxed by the store's shipping tax rates for the address the store taxes the order by, in the class the store names for shipping or its items' class, as the checkout taxes shipping. Writes nothing.", Tags: []string{"orders"}}, h.quoteManualShipping)
	huma.Register(api, huma.Operation{OperationID: "getManualOrderDraft", Method: http.MethodGet, Path: "/api/v1/orders/{order_id}/draft", Summary: "Read an editable manual draft and its version", Tags: []string{"orders"}}, h.manualDraft)
}
func (h *Handler) saveManual(ctx context.Context, in *manualSaveInput) (*manualSaveOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	customerID, err := parseProfileID(in.Body.Order.CustomerID)
	if err != nil {
		return nil, err
	}
	if customerID != 0 {
		if err := identity.Permit(ctx, "customers.read"); err != nil {
			return nil, err
		}
	}
	order := in.Body.Order.ManualOrder
	order.CustomerID = customerID
	out, err := h.orders.SaveManual(ctx, actor, orders.ManualInput{ID: in.Body.ID, Key: in.Body.Key, ExpectedVersion: in.Body.ExpectedVersion, Order: order})
	if err != nil {
		return nil, mapError(err)
	}
	return &manualSaveOutput{Body: platformhttp.Data(ManualOrderOutcome(out))}, nil
}
func (h *Handler) manualDraft(ctx context.Context, in *idPath) (*manualDraftOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.ManualDraft(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	order := ManualOrder{ManualOrder: out.Order, CustomerID: strconv.FormatInt(out.Order.CustomerID, 10)}
	return &manualDraftOutput{Body: platformhttp.Data(ManualOrderDraft{ID: out.ID, Version: out.Version, Order: order})}, nil
}
func (h *Handler) quoteManualShipping(ctx context.Context, in *manualShippingQuoteInput) (*manualShippingQuoteOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.LocationID != "" || in.Body.CustomerID != "" {
		if err := identity.Permit(ctx, "customers.read"); err != nil {
			return nil, err
		}
	}
	out, err := h.orders.QuoteManualShipping(ctx, store, orders.ManualShippingQuote(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &manualShippingQuoteOutput{Body: platformhttp.Data(ManualShippingTax(out))}, nil
}
