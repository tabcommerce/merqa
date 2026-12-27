package publicapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	orderhttp "tabcommerce.io/api/internal/http/routes/orders"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

// WithOrders wires the store's orders service for the orders.read and shipments.write scopes.
func (h *Handler) WithOrders(o *orders.Service) *Handler {
	h.orders = o
	return h
}

func (h *Handler) registerOrders(api huma.API) {
	// Order history can contain internal designs. Existing read-only consumers
	// and installed apps must never gain access as a side effect of this route.
	files := orderhttp.AttachmentRoutes{
		Orders: h.orders,
		Operation: func(id, method, suffix, summary string) huma.Operation {
			op := h.operation("integration_"+id, method, "/orders/{order_id}/attachments"+suffix, "orders.write", summary)
			op.Description = "Requires an owner-issued integration key with orders.read and orders.write. App installations are excluded."
			return op
		},
		Authorize: func(ctx context.Context, _ string) (audit.Actor, error) {
			a := admission(ctx)
			if a.InstallationID != nil || a.ID == uuid.Nil || !slices.Contains(a.Scopes, "orders.read") || !slices.Contains(a.Scopes, "orders.write") {
				return audit.Actor{}, huma.Error403Forbidden("Owner key with order read and write access required.")
			}
			return actor(ctx), nil
		},
	}
	files.Register(api)
	huma.Register(api, h.operation("integrationListOrderRefunds", "GET", "/orders/{order_id}/refunds", "orders.read", "List posted order refunds and their allocations"), h.orderRefunds)
	huma.Register(api, h.operation("integrationListOrders", "GET", "/orders", "orders.read", "List store orders"), h.listOrders)
	huma.Register(api, h.operation("integrationGetOrder", "GET", "/orders/{order_id}", "orders.read", "Read a store order with shipping, line prices and weights, remaining quantities and shipments"), h.getOrder)
	op := h.operation("integrationCreateOrderShipment", "POST", "/orders/{order_id}/shipments", "shipments.write", "Ship order lines with tracking, once per idempotency key")
	op.DefaultStatus = 201
	op.Description = "Creates a shipment of the order. For an order with fulfillment_locations, items must be planned at location_id: 422 location_mismatch, or location_required when location_id is omitted and the items span locations. Quantities beyond what a line has pending are refused with 422 quantity_unavailable. An identical replay by the same writer answers the active shipment (200, created false). A changed request or a replay after reversal returns 409. notify_customer records that the customer should hear of the shipment."
	huma.Register(api, op, h.createShipment)
	op = h.operation("integrationDeleteOrderShipment", "DELETE", "/orders/{order_id}/shipments/{shipment_id}", "shipments.write", "Reverse a shipment this integration or app installation created")
	op.DefaultStatus = 204
	op.Description = "Quantities become pending again without sending email. A linked return or active label prevents reversal. The original key stays reserved."
	huma.Register(api, op, h.deleteShipment)
}

// PublicOrderSummary is the minimized list projection for orders.read callers.
type PublicOrderSummary struct {
	UpdatedAt     string `json:"updated_at,omitempty" doc:"Exact modification time in incremental results"`
	ID            int64  `json:"id"`
	Number        string `json:"number"`
	Status        string `json:"status"`
	Currency      string `json:"currency"`
	Total         string `json:"total"`
	CustomerName  string `json:"customer_name"`
	CustomerEmail string `json:"customer_email"`
	ItemsCount    int    `json:"items_count"`
	DateCreated   string `json:"date_created"`
	DateModified  string `json:"date_modified"`
}

// PublicOrderAddress holds postal fields needed for shipping quotes and labels.
type PublicOrderAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Phone     string `json:"phone"`
}

// PublicOrderLine exposes item identity, price, weight and remaining fulfillable quantity.
type PublicOrderLine struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	ProductID        int64  `json:"product_id"`
	VariationID      int64  `json:"variation_id"`
	SKU              string `json:"sku"`
	Quantity         int    `json:"quantity"`
	RefundedQuantity int    `json:"refunded_quantity"`
	PendingQuantity  int    `json:"pending_quantity"`
	Subtotal         string `json:"subtotal" doc:"Before discounts, excluding tax"`
	UnitPrice        string `json:"unit_price" doc:"One unit after discounts, excluding tax: total ÷ quantity, at most four decimals"`
	Total            string `json:"total" doc:"The line after discounts, excluding tax"`
	TotalTax         string `json:"total_tax"`
	Weight           string `json:"weight" doc:"One unit's weight in the shop's weight_unit, from the variation or else its product; empty when none is set or it could not be read"`
	ImageURL         string `json:"image_url,omitempty"`
}

// PublicShipment is one shipment of the order.
type PublicShipment struct {
	ID             int64                 `json:"id"`
	Status         string                `json:"status" doc:"fulfilled"`
	Items          []orders.ShipmentItem `json:"items"`
	Carrier        string                `json:"carrier"`
	TrackingNumber string                `json:"tracking_number"`
	TrackingURL    string                `json:"tracking_url"`
	ShippedAt      string                `json:"shipped_at" doc:"GMT; empty for a draft"`
	LocationID     *int64                `json:"location_id,omitempty" doc:"Location it ships from (0 = Unassigned); absent when none is recorded"`
}

func publicShipment(s orders.Shipment) PublicShipment {
	items := s.Items
	if items == nil {
		items = []orders.ShipmentItem{}
	}
	return PublicShipment{ID: s.ID, Status: s.Status, Items: items, Carrier: s.Carrier, TrackingNumber: s.TrackingNumber, TrackingURL: s.TrackingURL, ShippedAt: s.ShippedAt, LocationID: s.LocationID}
}

// PublicFulfillmentLocation is where part of the order ships from: the location's name and
// address for labels, and each line's planned and still unfulfilled quantity there.
type PublicFulfillmentLocation struct {
	LocationID  int64                           `json:"location_id" doc:"0 = Unassigned: no location chosen yet"`
	Name        string                          `json:"name"`
	CountryCode string                          `json:"country_code" doc:"ISO 3166-1 alpha-2; empty when not set"`
	State       string                          `json:"state"`
	City        string                          `json:"city"`
	Postcode    string                          `json:"postcode"`
	Address     string                          `json:"address"`
	Phone       string                          `json:"phone"`
	Lines       []PublicFulfillmentLocationLine `json:"lines"`
}

// PublicFulfillmentLocationLine is one order line's quantity at a location.
type PublicFulfillmentLocationLine struct {
	ItemID      int64 `json:"item_id" doc:"Order line item id (line_items[].id)"`
	Quantity    int   `json:"quantity" doc:"Planned at this location"`
	Unfulfilled int   `json:"unfulfilled" doc:"Planned here and not yet shipped from here"`
	Backorder   bool  `json:"backorder" doc:"Waiting for stock"`
}

// PublicPickupPoint is an order's pickup point (pickup-points.md "Public order read and the label"). Address a
// label to recipient (the person collecting), its email the order's billing_email.
type PublicPickupPoint struct {
	Provider    string                `json:"provider"`
	ID          string                `json:"id" doc:"The provider's point ID"`
	Carrier     string                `json:"carrier"`
	CarrierName string                `json:"carrier_name"`
	Name        string                `json:"name"`
	Type        string                `json:"type" enum:"locker,shop,post_office,depot"`
	Street      string                `json:"street"`
	HouseNumber string                `json:"house_number"`
	Postcode    string                `json:"postcode"`
	City        string                `json:"city"`
	Country     string                `json:"country"`
	PostNumber  string                `json:"post_number" doc:"The shopper's customer number at the carrier (DHL Postnummer); empty when not given"`
	Recipient   PublicPickupRecipient `json:"recipient"`
	// PendingAddress: pickup-points.md "When the order is paid" (a form opened before payment).
	PendingAddress *PublicPendingAddress `json:"pending_address" doc:"An address saved after payment from a page opened before it, which was not applied; the merchant chooses where the label goes. Null without one"`
}

// PublicPendingAddress is a shipping address a save sent after payment that was not applied (a page opened before payment).
type PublicPendingAddress PublicPickupRecipient

// TransformSchema documents the pending address as nullable.
func (PublicPendingAddress) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Nullable = true
	return s
}

// PublicPickupRecipient is the delivery contact and address the shopper typed.
type PublicPickupRecipient struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Phone     string `json:"phone"`
}

// TransformSchema documents the point as nullable: an order without one answers null.
func (PublicPickupPoint) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Nullable = true
	return s
}

func publicPickupPoint(p *orders.PickupPoint) *PublicPickupPoint {
	if p == nil {
		return nil
	}
	out := &PublicPickupPoint{Provider: p.Provider, ID: p.ID, Carrier: p.Carrier, CarrierName: p.CarrierName, Name: p.Name, Type: p.Type, Street: p.Street,
		HouseNumber: p.HouseNumber, Postcode: p.Postcode, City: p.City, Country: p.Country, PostNumber: p.PostNumber, Recipient: PublicPickupRecipient(p.Recipient)}
	if p.PendingAddress != nil {
		pending := PublicPendingAddress(*p.PendingAddress)
		out.PendingAddress = &pending
	}
	return out
}

// publicFulfillmentLocations copies only the contract's fields.
func publicFulfillmentLocations(in []orders.FulfillmentLocation) []PublicFulfillmentLocation {
	out := make([]PublicFulfillmentLocation, 0, len(in))
	for _, l := range in {
		lines := make([]PublicFulfillmentLocationLine, 0, len(l.Lines))
		for _, line := range l.Lines {
			lines = append(lines, PublicFulfillmentLocationLine{ItemID: line.ItemID, Quantity: line.Quantity, Unfulfilled: line.Unfulfilled, Backorder: line.Backorder})
		}
		out = append(out, PublicFulfillmentLocation{LocationID: l.LocationID, Name: l.Name, CountryCode: l.CountryCode, State: l.State, City: l.City,
			Postcode: l.Postcode, Address: l.Address, Phone: l.Phone, Lines: lines})
	}
	return out
}

// PublicOrder is the minimized order detail projection for fulfillment and marketing apps (no internal
// notes, payment details or metadata). Dates are UTC, YYYY-MM-DDTHH:MM:SS.
type PublicOrder struct {
	TaxLines             []orders.PostedTax          `json:"tax_lines"`
	PricesIncludeTax     bool                        `json:"prices_include_tax"`
	ID                   int64                       `json:"id"`
	Number               string                      `json:"number"`
	Status               string                      `json:"status"`
	Currency             string                      `json:"currency"`
	Total                string                      `json:"total"`
	Subtotal             string                      `json:"subtotal"`
	DiscountTotal        string                      `json:"discount_total"`
	ShippingTotal        string                      `json:"shipping_total"`
	TotalTax             string                      `json:"total_tax"`
	TotalRefunded        string                      `json:"total_refunded"`
	CouponCodes          []string                    `json:"coupon_codes"`
	BillingEmail         string                      `json:"billing_email"`
	BillingPhone         string                      `json:"billing_phone"`
	Billing              PublicOrderAddress          `json:"billing"`
	Shipping             PublicOrderAddress          `json:"shipping"`
	LineItems            []PublicOrderLine           `json:"line_items"`
	Shipments            []PublicShipment            `json:"shipments"`
	ShipmentsAvailable   bool                        `json:"shipments_available" doc:"Whether the store records shipments; always true"`
	FulfillmentLocations []PublicFulfillmentLocation `json:"fulfillment_locations" doc:"Where the order ships from, in plan order; empty for an order without a plan. Ship each location's unfulfilled lines as their own shipment with its location_id"`
	PickupPoint          *PublicPickupPoint          `json:"pickup_point" doc:"The carrier pickup point the order ships to (its shipping address is that point) and the delivery contact the shopper typed; null without one"`
	DateCreated          string                      `json:"date_created"`
	DatePaid             string                      `json:"date_paid,omitempty"`
	DateCompleted        string                      `json:"date_completed,omitempty"`
	DateModified         string                      `json:"date_modified"`
}

func publicAddress(a orders.OrderAddress) PublicOrderAddress {
	return PublicOrderAddress{FirstName: a.FirstName, LastName: a.LastName, Company: a.Company, Address1: a.Address1, Address2: a.Address2,
		City: a.City, State: a.State, Postcode: a.Postcode, Country: a.Country, Phone: a.Phone}
}

type listOrdersInput struct {
	UpdatedAfter string `query:"updated_after" maxLength:"32" doc:"Exclusive RFC3339 checkpoint for incremental sync"`
	Cursor       string `query:"cursor" maxLength:"512" doc:"Continue the same incremental window"`
	Page         int    `query:"page" default:"1" minimum:"1" maximum:"1000"`
	PerPage      int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Q            string `query:"q" maxLength:"200"`
	Status       string `query:"status" enum:"pending,processing,on-hold,completed,cancelled,refunded,failed"`
}
type listOrdersOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[PublicOrderSummary]]
}
type orderPath struct {
	ID int64 `path:"order_id" minimum:"1"`
}
type orderOutput struct {
	Body platformhttp.Envelope[PublicOrder]
}

func (h *Handler) listOrders(ctx context.Context, in *listOrdersInput) (*listOrdersOutput, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are not available on this platform")
	}
	if in.UpdatedAfter != "" || in.Cursor != "" {
		return h.changedOrders(ctx, in)
	}
	rows, res, err := h.orders.List(ctx, admission(ctx).StoreID, orders.ListQuery{
		Page:    in.Page,
		PerPage: in.PerPage,
		Search:  in.Q,
		Status:  in.Status,
	})
	if err != nil {
		return nil, orderError(err)
	}
	out := make([]PublicOrderSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, publicSummary(r))
	}
	return &listOrdersOutput{Body: platformhttp.List(out, orderPageInfo(in.Page, in.PerPage, res))}, nil
}

func (h *Handler) getOrder(ctx context.Context, in *orderPath) (*orderOutput, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are not available on this platform")
	}
	o, taxes, err := h.orders.PostedOrder(ctx, admission(ctx).StoreID, in.ID)
	if err != nil {
		return nil, orderError(err)
	}
	// Weights are advisory: a store whose products cannot be read still answers the order.
	weights, _ := h.orders.LineWeights(ctx, admission(ctx).StoreID, o.LineItems)
	lines := make([]PublicOrderLine, 0, len(o.LineItems))
	for _, l := range o.LineItems {
		lines = append(lines, PublicOrderLine{
			ID:               l.ID,
			Name:             l.Name,
			ProductID:        l.ProductID,
			VariationID:      l.VariationID,
			SKU:              l.SKU,
			Quantity:         l.Quantity,
			RefundedQuantity: l.RefundedQuantity,
			PendingQuantity:  l.PendingQuantity,
			Subtotal:         l.Subtotal,
			UnitPrice:        orders.UnitPrice(l),
			Total:            l.Total,
			TotalTax:         l.TotalTax,
			Weight:           weights[l.ID],
			ImageURL:         l.ImageURL,
		})
	}
	shipments := make([]PublicShipment, 0, len(o.Shipments))
	for _, sh := range o.Shipments {
		shipments = append(shipments, publicShipment(sh))
	}
	coupons := make([]string, 0, len(o.CouponLines))
	for _, c := range o.CouponLines {
		coupons = append(coupons, c.Code)
	}
	return &orderOutput{Body: platformhttp.Data(PublicOrder{
		ID:            o.ID,
		Number:        o.Number,
		Status:        o.Status,
		Currency:      o.Currency,
		Total:         o.Total,
		Subtotal:      o.Subtotal,
		DiscountTotal: o.DiscountTotal,
		ShippingTotal: o.ShippingTotal,
		TotalTax:      o.TotalTax,
		TaxLines:      taxes, PricesIncludeTax: o.PricesIncludeTax,
		TotalRefunded:        o.TotalRefunded,
		CouponCodes:          coupons,
		BillingEmail:         o.Billing.Email,
		BillingPhone:         o.Billing.Phone,
		Billing:              publicAddress(o.Billing),
		Shipping:             publicAddress(o.Shipping),
		LineItems:            lines,
		Shipments:            shipments,
		ShipmentsAvailable:   o.ShipmentsAvailable,
		FulfillmentLocations: publicFulfillmentLocations(o.FulfillmentLocations),
		PickupPoint:          publicPickupPoint(o.PickupPoint),
		DateCreated:          o.DateCreated,
		DatePaid:             o.DatePaid,
		DateCompleted:        o.DateCompleted,
		DateModified:         o.DateModified,
	})}, nil
}

type createShipmentInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		IdempotencyKey string                `json:"idempotency_key" minLength:"16" maxLength:"100" pattern:"^[A-Za-z0-9_-]+$" doc:"Repeating the same request answers its active shipment"`
		Items          []orders.ShipmentItem `json:"items" minItems:"1" maxItems:"100"`
		Carrier        string                `json:"carrier,omitempty" maxLength:"100"`
		TrackingNumber string                `json:"tracking_number,omitempty" maxLength:"100"`
		TrackingURL    string                `json:"tracking_url,omitempty" maxLength:"500" pattern:"^(https?://.*)?$"`
		NotifyCustomer bool                  `json:"notify_customer,omitempty" doc:"Record that the customer should hear of this shipment"`
		LocationID     *int64                `json:"location_id,omitempty" minimum:"0" doc:"Where the items ship from (fulfillment_locations[].location_id). Omitted, the store implies it when every unfulfilled item sits at one location"`
	}
}

// ShipmentResult is the shipment and whether this request created it.
type ShipmentResult struct {
	Shipment PublicShipment `json:"shipment"`
	Created  bool           `json:"created" doc:"false when an earlier request with the same idempotency key made it"`
}
type shipmentOutput struct {
	Status int
	Body   platformhttp.Envelope[ShipmentResult]
}
type deleteShipmentInput struct {
	ID         int64 `path:"order_id" minimum:"1"`
	ShipmentID int64 `path:"shipment_id" minimum:"1"`
}

// orderPageInfo describes page n of the order list with its total.
func orderPageInfo(page, perPage int, res orders.Page) platformhttp.PageInfo {
	info := platformhttp.PageInfo{HasNextPage: page*perPage < res.Total, HasPreviousPage: page > 1, StartCursor: strconv.Itoa(page), TotalCount: &res.Total, TotalCountMore: res.More}
	if info.HasNextPage {
		info.EndCursor = strconv.Itoa(page + 1)
	}
	return info
}

// orderError maps the orders module's refusals, then everything else as mapError does.
func orderError(e error) error {
	var refusal *orders.Refusal
	if errors.As(e, &refusal) {
		return platformhttp.NewHumaError(refusal.Status, refusal.Code, refusal.Message)
	}
	switch {
	case errors.Is(e, orders.ErrNotFound):
		return platformhttp.NewHumaError(404, "order_not_found", e.Error())
	case errors.Is(e, orders.ErrShipmentNotFound):
		return platformhttp.NewHumaError(404, "shipment_not_found", e.Error())
	case errors.Is(e, orders.ErrShipmentsUnavailable):
		return platformhttp.NewHumaError(409, "shipments_unavailable", e.Error())
	}
	return mapError(e)
}

// shipmentWriter is who a shipment belongs to: the integration whose key wrote it, or the app
// installation whose token did. Only its writer may delete it.
func shipmentWriter(ctx context.Context) uuid.UUID {
	a := admission(ctx)
	return a.ID
}

func (h *Handler) createShipment(ctx context.Context, in *createShipmentInput) (*shipmentOutput, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are not available on this platform")
	}
	made, created, err := h.orders.CreateAppShipment(ctx, actor(ctx), shipmentWriter(ctx), in.ID, orders.AppShipmentInput{
		IdempotencyKey: in.Body.IdempotencyKey, Items: in.Body.Items, Carrier: in.Body.Carrier,
		TrackingNumber: in.Body.TrackingNumber, TrackingURL: in.Body.TrackingURL, NotifyCustomer: in.Body.NotifyCustomer,
		LocationID: in.Body.LocationID,
	})
	if err != nil {
		return nil, orderError(err)
	}
	status := 200
	if created {
		status = 201
	}
	return &shipmentOutput{Status: status, Body: platformhttp.Data(ShipmentResult{Shipment: publicShipment(made), Created: created})}, nil
}

func (h *Handler) deleteShipment(ctx context.Context, in *deleteShipmentInput) (*struct{}, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are not available on this platform")
	}
	return nil, orderError(h.orders.DeleteAppShipment(ctx, actor(ctx), shipmentWriter(ctx), in.ID, in.ShipmentID))
}

func publicSummary(r orders.OrderSummary) PublicOrderSummary {
	return PublicOrderSummary{
		ID:            r.ID,
		Number:        r.Number,
		Status:        r.Status,
		Currency:      r.Currency,
		Total:         r.Total,
		CustomerName:  r.CustomerName,
		CustomerEmail: r.CustomerEmail,
		ItemsCount:    r.ItemsCount,
		DateCreated:   r.DateCreated,
		DateModified:  r.DateModified,
	}
}

func (h *Handler) changedOrders(ctx context.Context, in *listOrdersInput) (*listOrdersOutput, error) {
	after, err := time.Parse(time.RFC3339Nano, in.UpdatedAfter)
	if err != nil || after.IsZero() || after.Nanosecond()%1000 != 0 || in.Page != 1 || in.Q != "" {
		return nil, platformhttp.NewHumaError(422, "invalid_request", "Use a microsecond RFC3339 checkpoint without page offsets or search.")
	}
	query := fmt.Sprintf("orders/%s/%s/%d", in.UpdatedAfter, in.Status, in.PerPage)
	p, err := h.decodePosition(ctx, query, in.Cursor)
	if err != nil {
		return nil, err
	}
	page, err := h.orders.Changes(ctx, orders.ChangeWindow{After: after, Through: p.Through, Last: orders.ERPPosition{ID: p.ID, Updated: p.Updated}, Status: in.Status, Size: in.PerPage})
	if err != nil {
		return nil, orderError(err)
	}
	info := platformhttp.PageInfo{HasPreviousPage: in.Cursor != "", HasNextPage: !page.Next.Updated.IsZero(), EndCursor: page.Through.UTC().Format(time.RFC3339Nano)}
	if info.HasNextPage {
		info.EndCursor = h.encodePosition(ctx, query, position{ID: page.Next.ID, Updated: page.Next.Updated, Through: page.Through})
	}
	out := make([]PublicOrderSummary, 0, len(page.Items))
	for _, r := range page.Items {
		item := publicSummary(r.OrderSummary)
		item.UpdatedAt = r.Updated.UTC().Format(time.RFC3339Nano)
		out = append(out, item)
	}
	return &listOrdersOutput{Body: platformhttp.List(out, info)}, nil
}

type orderRefundInput struct {
	ID      int64  `path:"order_id" minimum:"1"`
	PerPage int    `query:"per_page" default:"25" minimum:"1" maximum:"100"`
	Cursor  string `query:"cursor" maxLength:"512"`
}
type orderRefundOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[orders.PostedRefund]]
}

func (h *Handler) orderRefunds(ctx context.Context, in *orderRefundInput) (*orderRefundOutput, error) {
	if h.orders == nil {
		return nil, platformhttp.NewHumaError(503, "orders_unavailable", "orders are unavailable")
	}
	query := fmt.Sprintf("refunds/%d/%d", in.ID, in.PerPage)
	p, err := h.decodePosition(ctx, query, in.Cursor)
	if err != nil {
		return nil, err
	}
	rows, err := h.orders.PostedRefunds(ctx, in.ID, p.ID, in.PerPage+1)
	if err != nil {
		return nil, orderError(err)
	}
	info := platformhttp.PageInfo{HasPreviousPage: p.ID != 0, HasNextPage: len(rows) > in.PerPage}
	if info.HasNextPage {
		rows = rows[:in.PerPage]
		info.EndCursor = h.encodePosition(ctx, query, position{ID: rows[len(rows)-1].ID})
	}
	return &orderRefundOutput{Body: platformhttp.List(rows, info)}, nil
}
