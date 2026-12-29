package orders

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	orders *orders.Service
	// mail says whether the store can send and who the staff member is (notifications.Sender).
	mail *notifications.Service
	// customerID gives the customer routes' id for the linked profile email (customers.IDs).
	customerID func(email string) string
}

func NewHandler(svc *orders.Service) *Handler {
	return &Handler{orders: svc}
}

// WithMail lets Send invoice and Resend check the store's provider and the allowed Bcc.
func (h *Handler) WithMail(mail *notifications.Service) *Handler {
	h.mail = mail
	return h
}

// WithCustomerIDs links orders to their customer: the Admin cannot build the opaque id itself.
func (h *Handler) WithCustomerIDs(id func(email string) string) *Handler {
	h.customerID = id
	return h
}

func (h *Handler) Register(api huma.API) {
	h.registerWorkspace(api)
	h.registerDownloads(api)
	h.registerAttachments(api)
	h.registerWithdrawals(api)
	h.registerManual(api)
	h.registerEmails(api)
	h.registerOperations(api)
	h.registerLocations(api)
	huma.Register(api, huma.Operation{OperationID: "resolveOrderServiceRequest", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/service-requests/{request_id}", Summary: "Respond to a customer return or cancellation request", Description: "Records a decision on the order. Does not refund, cancel, or email. The store takes no customer requests yet, so there is never one to answer (404).", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, h.resolveServiceRequest)
	h.registerBatchShipments(api)
	tags := []string{"orders"}
	errs := []int{http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusServiceUnavailable, http.StatusGatewayTimeout}
	huma.Register(api, huma.Operation{
		OperationID: "listOrders", Method: http.MethodGet, Path: "/api/v1/orders",
		Summary: "List orders, newest first", Tags: tags, Errors: append(errs, http.StatusForbidden),
	}, h.list)
	huma.Register(api, huma.Operation{
		OperationID: "getOrder", Method: http.MethodGet, Path: "/api/v1/orders/{order_id}",
		Summary: "Get an order with its refunds, shipments and notes", Tags: tags, Errors: errs,
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "setOrderStatus", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/status",
		Summary: "Change an order's status", Tags: tags, Errors: errs,
	}, h.setStatus)
	huma.Register(api, huma.Operation{
		OperationID: "updateOrderContact", Method: http.MethodPatch, Path: "/api/v1/orders/{order_id}/contact", Summary: "Update customer and address snapshots for an order", Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.updateContact)
	huma.Register(api, huma.Operation{
		OperationID: "setOrderCustomerNote", Method: http.MethodPatch, Path: "/api/v1/orders/{order_id}/customer-note",
		Summary: "Update the order customer note", Description: "Writes the order's customer note. Empty text clears it. Does not send an email or append a timeline note.",
		Tags: tags, Errors: errs,
	}, h.setCustomerNote)
	huma.Register(api, huma.Operation{
		OperationID: "addOrderNote", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/notes",
		Summary: "Add a note", Description: "Private, or with customer_note shown to the customer on their order. A repeat of the same idempotency_key adds nothing.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.addNote)
	huma.Register(api, huma.Operation{
		OperationID: "refundOrder", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/refunds",
		Summary: "Refund an order",
		Description: "Runs once per idempotency_key: repeating the request returns the first result. " +
			"A payment the store took itself is refunded in one transaction; a payment a provider captured is handed to the payment ledger, " +
			"and 503 refund_unconfirmed means the ledger did not confirm it: repeat the same request.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.refund)
	shipments := "Shipments are the order's fulfilments. " +
		"Quantities beyond what is pending on a line are refused with 422 quantity_unavailable. notify_customer records that the customer should hear of it."
	huma.Register(api, huma.Operation{
		OperationID: "addOrderShipment", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/shipments",
		Summary: "Ship order lines with tracking", Description: shipments + " A repeat of the same idempotency_key answers the first shipment. mark_completed completes the order in the same transaction.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.addShipment)
	huma.Register(api, huma.Operation{
		OperationID: "updateOrderShipment", Method: http.MethodPut, Path: "/api/v1/orders/{order_id}/shipments/{shipment_id}",
		Summary: "Update tracking or correct a shipment", Description: shipments + " Empty tracking fields clear them. Changing lines, quantities or location reverses the original and creates a new shipment. Linked returns and active labels block reversal.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.updateShipment)
	huma.Register(api, huma.Operation{
		OperationID: "deleteOrderShipment", Method: http.MethodDelete, Path: "/api/v1/orders/{order_id}/shipments/{shipment_id}",
		Summary: "Reverse a shipment", Description: "The original facts are preserved. Quantities become pending again without sending email. Linked returns and active labels block reversal.",
		Tags: tags, Errors: append(errs, http.StatusConflict),
	}, h.deleteShipment)
}

func (f CompanyOrderFilters) authorize(ctx context.Context) error {
	if f.company == 0 && f.location == 0 {
		return nil
	}
	// Support grants allow order and customer reads but not the company directory.
	if _, ok := identity.Support(ctx); ok {
		return platformhttp.NewHumaError(403, "support_forbidden", "Support cannot filter orders by company.")
	}
	if err := identity.Permit(ctx, "orders.read"); err != nil {
		return err
	}
	return identity.Permit(ctx, "customers.read")
}

func (h *Handler) list(ctx context.Context, in *listInput) (*listOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if err := in.authorize(ctx); err != nil {
		return nil, err
	}
	rows, res, err := h.orders.List(ctx, storeID, orders.ListQuery{
		CompanyID: in.company, CompanyLocationID: in.location,
		Page: in.Page, PerPage: in.PerPage, Search: in.Q, Status: in.Status, CustomerID: in.CustomerID,
	})
	if err != nil {
		return nil, mapError(err)
	}
	dto := make([]OrderSummary, len(rows))
	for i, row := range rows {
		dto[i] = OrderSummary(row)
	}
	return &listOutput{Body: platformhttp.List(dto, pageInfo(in.Page, in.PerPage, res))}, nil
}

func (h *Handler) get(ctx context.Context, in *idPath) (*orderOutput, error) {
	storeID, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.Get(ctx, storeID, in.ID)
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) setStatus(ctx context.Context, in *statusInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.SetStatus(ctx, actor, in.ID, in.Body.Status)
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) addNote(ctx context.Context, in *noteInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if actor.SupportName != "" && in.Body.CustomerNote {
		return nil, platformhttp.NewHumaError(403, "support_forbidden", "Support can only add private notes")
	}
	o, err := h.orders.AddNote(ctx, actor, in.ID, in.Body.Text, in.Body.CustomerNote, in.Body.IdempotencyKey)
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) refund(ctx context.Context, in *refundInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.Refund(ctx, actor, in.ID, orders.RefundInput(in.Body))
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) addShipment(ctx context.Context, in *shipmentInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.CreateShipment(ctx, actor, in.ID, orders.ShipmentInput(in.Body))
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) updateShipment(ctx context.Context, in *updateShipmentInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.UpdateShipment(ctx, actor, in.ID, in.ShipmentID, orders.ShipmentInput(in.Body))
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) deleteShipment(ctx context.Context, in *shipmentPath) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.DeleteShipment(ctx, actor, in.ID, in.ShipmentID)
	return h.visibleOrder(ctx, o, err)
}

func mapError(err error) error {
	if errors.Is(err, orders.ErrOperationInvalid) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	if errors.Is(err, orders.ErrPaymentAttentionInvalid) {
		return platformhttp.NewHumaError(422, "payment_attention_invalid", err.Error())
	}
	if errors.Is(err, orders.ErrPaymentAttentionNotFound) {
		return platformhttp.NewHumaError(http.StatusNotFound, "payment_attention_not_found", err.Error())
	}
	if errors.Is(err, orders.ErrPaymentAttentionConflict) {
		return platformhttp.NewHumaError(http.StatusConflict, "payment_attention_conflict", err.Error())
	}
	if errors.Is(err, orders.ErrBulkAnnotationInvalid) || errors.Is(err, orders.ErrPackingSlipsInvalid) {
		return platformhttp.NewHumaError(422, "order_selection_invalid", err.Error())
	}
	if errors.Is(err, orders.ErrManualInvalid) || errors.Is(err, orders.ErrBatchShipmentInvalid) {
		return platformhttp.NewHumaError(422, "manual_order_invalid", err.Error())
	}
	var refusal *orders.Refusal
	if errors.As(err, &refusal) {
		return platformhttp.NewHumaError(refusal.Status, refusal.Code, refusal.Message)
	}
	switch {
	case errors.Is(err, orders.ErrCommittedOrderUnreadable):
		return platformhttp.NewHumaError(http.StatusConflict, "command_receipt_unavailable", err.Error())
	case errors.Is(err, notifications.ErrInvoiceTemplate):
		return platformhttp.NewHumaError(http.StatusConflict, "invoice_template_invalid", err.Error())
	case errors.Is(err, notifications.ErrNoProvider):
		return platformhttp.NewHumaError(http.StatusConflict, "email_provider_required", err.Error())
	case errors.Is(err, orders.ErrEmailNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "email_not_found", err.Error())
	case errors.Is(err, orders.ErrLocationChangeInvalid):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "location_invalid", err.Error())
	case errors.Is(err, orders.ErrNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "order_not_found", err.Error())
	case errors.Is(err, orders.ErrShipmentNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "shipment_not_found", err.Error())
	case errors.Is(err, orders.ErrNothingRefund), errors.Is(err, orders.ErrUnknownItem), errors.Is(err, orders.ErrTooManyRefunds), errors.Is(err, orders.ErrRefundTooMuch):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "refund_invalid", err.Error())
	}
	return err
}

// pageInfo describes page n of a list with its total.
func pageInfo(page, perPage int, res orders.Page) platformhttp.PageInfo {
	info := platformhttp.PageInfo{HasNextPage: page*perPage < res.Total, HasPreviousPage: page > 1, StartCursor: strconv.Itoa(page), TotalCount: &res.Total, TotalCountMore: res.More}
	if info.HasNextPage {
		info.EndCursor = strconv.Itoa(page + 1)
	}
	return info
}

func (h *Handler) setCustomerNote(ctx context.Context, in *orderNoteInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.SetCustomerNote(ctx, actor, in.ID, in.Body.Text)
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) resolveServiceRequest(ctx context.Context, in *serviceRequestInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.ResolveServiceRequest(ctx, actor, in.ID, in.RequestID, orders.ServiceRequestDecision(in.Body))
	return h.visibleOrder(ctx, o, err)
}

func (h *Handler) visibleOrder(ctx context.Context, o orders.Order, err error) (*orderOutput, error) {
	if _, support := identity.Support(ctx); support {
		for i := range o.PaymentAttention {
			o.PaymentAttention[i].PaymentURL = ""
			o.PaymentAttention[i].CanRetry = false
			o.PaymentAttention[i].CanDismiss = false
		}
	}
	if err != nil {
		return nil, mapError(err)
	}
	if h.customerID != nil && o.CustomerID > 0 && strings.Contains(o.ProfileEmail, "@") && identity.Permit(ctx, "customers.read") == nil {
		o.CustomerPageID = h.customerID(o.ProfileEmail)
	}
	return &orderOutput{Body: platformhttp.Data(Order{Order: o, CustomerID: strconv.FormatInt(o.CustomerID, 10)})}, nil
}

type ContactInput struct {
	orders.ContactInput
	CustomerID string `json:"customer_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type contactInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body ContactInput
}

func (h *Handler) updateContact(ctx context.Context, in *contactInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	contact := in.Body.ContactInput
	contact.CustomerID, err = parseProfileID(in.Body.CustomerID)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.UpdateContact(ctx, actor, in.ID, contact, identity.Permit(ctx, "customers.read") == nil)
	return h.visibleOrder(ctx, o, err)
}
