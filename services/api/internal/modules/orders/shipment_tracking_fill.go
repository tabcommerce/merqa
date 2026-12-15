package orders

import (
	"context"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// FillShipmentTracking attaches tracking to a single existing shipment under the order lock.
// The predicate preserves a number another writer supplied before this command acquired the lock.
func (s *Service) FillShipmentTracking(ctx context.Context, a audit.Actor, order, id int64, carrier, number, link string) (Shipment, error) {
	var out Shipment
	err := s.lockedTx(ctx, a.StoreID, order, func(_ pgx.Tx, q *sqlc.Queries, o *record) error {
		f := o.fulfillment(id)
		if f == nil {
			return ErrShipmentNotFound
		}
		if len(o.fulfillments) != 1 || f.TrackingNumber != "" || (carrier != "" && f.TrackingCompany != "" && f.TrackingCompany != carrier) || (link != "" && f.TrackingUrl != "" && f.TrackingUrl != link) {
			return refuse(409, "tracking_conflict", "Shipment tracking changed.")
		}
		now := stamp(s.now())
		n, err := q.ERPFillTracking(ctx, sqlc.ERPFillTrackingParams{OrderID: order, ID: f.ID, Number: number, Carrier: carrier, Link: link, At: now})
		if err != nil {
			return err
		}
		if n != 1 {
			return refuse(409, "tracking_conflict", "Shipment tracking changed.")
		}
		if _, err = q.AdminTouchOrder(ctx, sqlc.AdminTouchOrderParams{ID: order, At: now}); err != nil {
			return err
		}
		out = shipment(*f)
		out.TrackingNumber = number
		if out.Carrier == "" {
			out.Carrier = carrier
		}
		if out.TrackingURL == "" {
			out.TrackingURL = link
		}
		return nil
	})
	s.audit(ctx, a, audit.Write{Action: "order.update_shipment", ResourceType: "order", ResourceID: ref(order), After: map[string]any{"shipment_id": id}}, err)
	return out, err
}
