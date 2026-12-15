package woocompat

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"strings"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
)

func projectOrder(o orders.Order) Object {
	lines := make([]Object, 0, len(o.LineItems))
	for _, l := range o.LineItems {
		lines = append(lines, Object{"id": l.ID, "product_id": l.ProductID, "variation_id": l.VariationID, "name": l.Name, "sku": l.SKU, "quantity": l.Quantity, "subtotal": l.Subtotal, "total": l.Total, "total_tax": l.TotalTax})
	}
	return Object{"id": o.ID, "number": o.Number, "currency": o.Currency, "status": o.Status, "customer_id": o.CustomerID, "customer_note": o.CustomerNote, "total": o.Total, "total_tax": o.TotalTax, "discount_total": o.DiscountTotal, "shipping_total": o.ShippingTotal, "payment_method": o.PaymentMethod, "payment_method_title": o.PaymentMethodTitle, "billing": o.Billing, "shipping": o.Shipping, "line_items": lines, "date_created": o.DateCreated, "date_created_gmt": o.DateCreated, "date_modified": o.DateModified, "date_modified_gmt": o.DateModified}
}
func (s *Service) Order(ctx context.Context, store uuid.UUID, id int64) (Object, error) {
	o, err := s.Orders.Get(ctx, store, id)
	return projectOrder(o), err
}
func (s *Service) OrderList(ctx context.Context, in orders.ERPQuery) ([]Object, int, orders.ERPPosition, error) {
	page, err := s.Orders.ERPOrders(ctx, in)
	out := make([]Object, 0, len(page.Orders))
	for _, o := range page.Orders {
		out = append(out, projectOrder(o))
	}
	return out, page.Total, page.Next, err
}
func pending(o orders.Order) []orders.ShipmentItem {
	items := []orders.ShipmentItem{}
	for _, l := range o.LineItems {
		if l.PendingQuantity > 0 {
			items = append(items, orders.ShipmentItem{LineItemID: l.ID, Quantity: l.PendingQuantity})
		}
	}
	return items
}
func (s *Service) Status(ctx context.Context, a audit.Actor, id int64, status string) (Object, error) {
	if status == "completed" {
		o, err := s.Orders.Get(ctx, a.StoreID, id)
		if err != nil {
			return nil, err
		}
		items := pending(o)
		if len(items) > 0 {
			o, err = s.Orders.CreateShipment(ctx, a, id, orders.ShipmentInput{Items: items, MarkCompleted: true, IdempotencyKey: fmt.Sprintf("woo_complete_%d_%s", id, a.IntegrationID)})
			return projectOrder(o), err
		}
	}
	o, err := s.Orders.SetStatus(ctx, a, id, status)
	return projectOrder(o), err
}
func (s *Service) Note(ctx context.Context, a audit.Actor, id int64, body string, visible bool, key string) (Object, error) {
	o, err := s.Orders.AddNote(ctx, a, id, body, visible, key)
	if err != nil {
		return nil, err
	}
	for _, n := range o.Notes {
		if n.Text == body && n.CustomerNote == visible {
			return Object{"id": n.ID, "note": n.Text, "author": n.Author, "date_created": n.DateCreated, "date_created_gmt": n.DateCreated, "customer_note": n.CustomerNote}, nil
		}
	}
	return nil, fmt.Errorf("order note unavailable after write")
}

type Tracking struct {
	Carrier string `json:"tracking_provider"`
	Number  string `json:"tracking_number"`
	URL     string `json:"tracking_link"`
}

func tracking(f orders.Shipment) Object {
	return Object{"tracking_id": fmt.Sprint(f.ID), "tracking_provider": f.Carrier, "tracking_number": f.TrackingNumber, "tracking_link": f.TrackingURL, "date_shipped": strings.SplitN(f.ShippedAt, "T", 2)[0]}
}
func (s *Service) Trackings(ctx context.Context, store uuid.UUID, id int64) ([]Object, error) {
	o, err := s.Orders.Get(ctx, store, id)
	out := []Object{}
	for _, f := range o.Shipments {
		if f.TrackingNumber != "" {
			out = append(out, tracking(f))
		}
	}
	return out, err
}
func (s *Service) Track(ctx context.Context, a audit.Actor, id int64, t Tracking, mayEdit bool) (Object, error) {
	o, err := s.Orders.Get(ctx, a.StoreID, id)
	if err != nil {
		return nil, err
	}
	for _, f := range o.Shipments {
		if f.TrackingNumber == t.Number && f.Carrier == t.Carrier && f.TrackingURL == t.URL {
			return tracking(f), nil
		}
	}
	in := orders.ShipmentInput{Items: pending(o), Carrier: t.Carrier, TrackingNumber: t.Number, TrackingURL: t.URL}
	if len(in.Items) > 0 {
		f, _, err := s.Orders.CreateAppShipment(ctx, a, a.IntegrationID, id, orders.AppShipmentInput{IdempotencyKey: t.Carrier + "/" + t.Number, Items: in.Items, Carrier: t.Carrier, TrackingNumber: t.Number, TrackingURL: t.URL})
		return tracking(f), err
	}
	if !mayEdit || len(o.Shipments) != 1 || o.Shipments[0].TrackingNumber != "" {
		return nil, &adminerr.Error{Status: 409, Code: "tracking_conflict", Message: "No unambiguous shipment is available."}
	}
	f := o.Shipments[0]
	updated, err := s.Orders.FillShipmentTracking(ctx, a, id, f.ID, t.Carrier, t.Number, t.URL)
	return tracking(updated), err
}
