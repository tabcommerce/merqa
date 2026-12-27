package orders

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Active returns take priority over the latest completed or cancelled one.
func (o *record) returnState() string {
	state := "none"
	for _, r := range o.returns {
		switch r.Status {
		case "authorized", "partial":
			return "approved"
		case "received", "closed":
			state = "completed"
		case "cancelled":
			state = "declined"
		}
	}
	return state
}

// Only lines in the original shipment can lose coverage. An inconsistent
// return on another parcel must not prevent correcting this one.
func (o *record) checkReturnCoverage(except uuid.UUID, replacement []byte) error {
	shipped := o.shipped(except)
	affected := map[int64]bool{}
	for _, f := range o.fulfillments {
		if f.ID == except {
			for _, item := range shippedItems(f.Items) {
				affected[item.LineID] = true
			}
			break
		}
	}
	replaced := map[int64]int{}
	for _, item := range shippedItems(replacement) {
		shipped[item.LineID] += item.Quantity
		replaced[item.LineID] += item.Quantity
	}
	for _, r := range o.returns {
		if !affected[r.LineID] {
			continue
		}
		n := r.ReceivedQty
		if r.Status == "authorized" || r.Status == "partial" {
			n = r.AuthorizedQty
		}
		shipped[r.LineID] -= int(n)
		if r.FulfillmentID.Valid && r.FulfillmentID.Bytes == except {
			replaced[r.LineID] -= int(n)
			if replaced[r.LineID] < 0 || replacement == nil {
				return refuse(409, "return_unavailable", "This shipment is linked to a return.")
			}
		}
		if shipped[r.LineID] < 0 {
			return refuse(409, "return_unavailable", "This shipment contains items included in a return.")
		}
	}
	for _, l := range o.lines {
		if affected[l.ID] && l.ShippedRefundQty > 0 && shipped[l.ID] < int(l.ShippedRefundQty) {
			return refuse(409, "shipment_linked", "This shipment covers already refunded units.")
		}
	}
	return nil
}

// Both new returns and itemized refunds must respect unreceived reservations.
func (o *record) reservedReturns() map[int64]int {
	reserved := map[int64]int{}
	for _, r := range o.returns {
		if r.Status == "authorized" || r.Status == "partial" {
			reserved[r.LineID] += int(r.AuthorizedQty - r.ReceivedQty)
		}
	}
	return reserved
}

// Only the shipped portion of posted and in-flight refunds consumes
// capacity here. Matched refunds are already counted by receipts.
func (o *record) receivable(f facts) map[int64]int {
	shipped := o.shipped(uuid.Nil)
	available := map[int64]int{}
	for _, l := range o.lines {
		if !l.Virtual {
			available[l.ID] = max(0, shipped[l.ID]-f.returned[l.ID]-int(l.ShippedRefundQty)-int(l.PendingRefundQty))
		}
	}
	return available
}

func (o *record) returnable(f facts) map[int64]int {
	if o.OrderState != "processing" && o.OrderState != "completed" || o.FundsState == "refunded" {
		return map[int64]int{}
	}
	available := o.receivable(f)
	for id, qty := range o.reservedReturns() {
		available[id] = max(0, available[id]-qty)
	}
	return available
}

// A return cannot silently pick a warehouse when the order line was split.
// The order lock serializes authorization, receipts and shipment corrections.
func (o *record) returnSource(line OperationLine, plan []sqlc.AdminOrderPlanRow) uuid.UUID {
	// A direct stock credit after shipment consumes that warehouse's
	// shipped units. Reserve them in shipment order after existing returns.
	credited := map[int64]int{}
	for _, p := range plan {
		if p.LineID == line.ID {
			credited[p.LocationID] += int(p.RefundShipped)
		}
	}
	var source uuid.UUID
	for _, f := range o.fulfillments {
		for _, item := range shippedItems(f.Items) {
			if item.LineID != line.ID {
				continue
			}
			left := item.Quantity
			for _, r := range o.returns {
				if r.LineID != line.ID || !r.FulfillmentID.Valid || r.FulfillmentID.Bytes != f.ID {
					continue
				}
				if r.Status == "authorized" || r.Status == "partial" {
					left -= int(r.AuthorizedQty)
				} else {
					left -= int(r.ReceivedQty)
				}
			}
			here := f.LocationID.Int64
			used := min(max(0, left), credited[here])
			credited[here] -= used
			left -= used
			if line.ShipmentID != 0 && shipmentID(f.ID) != line.ShipmentID {
				continue
			}
			if left < line.Quantity {
				continue
			}
			if source != uuid.Nil {
				return uuid.Nil
			}
			source = f.ID
		}
	}
	return source
}

func (s *Service) changeReturn(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, action, rid string, in OperationInput, out *OperationOutcome, batch *ReturnReceipt) error {
	invalid := refuse(409, "return_unavailable", "Check the return status and the quantities available for this order.")
	target, _ := uuid.Parse(rid)
	lines := map[int64]sqlc.AdminOrderReturnLinesRow{}
	state := ""
	left, received := 0, 0
	var replacement int64
	for _, r := range o.returns {
		if r.ID != target {
			continue
		}
		lines[r.LineID] = r
		state, replacement = r.Status, r.ReplacementOrderID
		left += int(r.AuthorizedQty - r.ReceivedQty)
		received += int(r.ReceivedQty)
	}
	if action != "return-authorize" && state == "" {
		return invalid
	}
	if action != "return-close" && (len(in.Lines) == 0 || len(in.Lines) > 100) {
		return invalid
	}
	seen := map[int64]bool{}
	for _, l := range in.Lines {
		if l.Quantity <= 0 || l.Quantity > 10000 || action != "return-exchange" && seen[l.ID] {
			return invalid
		}
		seen[l.ID] = true
	}
	active := state == "authorized" || state == "partial"
	switch action {
	case "return-authorize":
		if strings.TrimSpace(in.Reason) == "" {
			return invalid
		}
		available := o.returnable(o.facts())
		type authorization struct {
			ID       int64     `json:"id"`
			Quantity int       `json:"quantity"`
			Shipment uuid.UUID `json:"fulfillment_id"`
		}
		plan, err := q.AdminOrderPlan(ctx, o.ID)
		if err != nil {
			return err
		}
		var authorizations []authorization
		for _, l := range in.Lines {
			source := o.returnSource(l, plan)
			if source == uuid.Nil || l.Quantity > available[l.ID] {
				return invalid
			}
			authorizations = append(authorizations, authorization{l.ID, l.Quantity, source})
		}
		target = uuid.New()
		if err := q.AdminStartReturn(ctx, sqlc.AdminStartReturnParams{ID: target, OrderID: o.ID, Reason: strings.TrimSpace(in.Reason)}); err != nil {
			return err
		}
		raw, err := json.Marshal(authorizations)
		if err != nil {
			return err
		}
		if err = q.AdminAddReturnLines(ctx, sqlc.AdminAddReturnLinesParams{ReturnID: target, Lines: raw}); err != nil {
			return err
		}
		state = "authorized"
	case "return-receive":
		if o.RestockPending != "" {
			return restockPending()
		}
		if !active {
			return invalid
		}
		type disposition struct {
			ID        int64 `json:"id"`
			Quantity  int   `json:"quantity"`
			Restocked int   `json:"restocked"`
			Damaged   int   `json:"damaged"`
		}
		var updates []disposition
		var damaged []shippedItem
		restock := map[int64]int{}
		sources := map[int64]int64{}
		available := o.receivable(o.facts())
		for _, l := range in.Lines {
			r := lines[l.ID]
			item := o.line(l.ID)
			if item == nil || l.Restock == nil || l.Quantity > int(r.AuthorizedQty-r.ReceivedQty) || l.Quantity > available[l.ID] {
				return invalid
			}
			n := min(l.Quantity, int(item.DeductedQty))
			damagedUnits := 0
			if *l.Restock && n > 0 {
				if !r.FulfillmentID.Valid {
					return invalid
				}
				for _, f := range o.fulfillments {
					if f.ID == r.FulfillmentID.Bytes && f.LocationID.Valid {
						sources[l.ID] = f.LocationID.Int64
					}
				}
				if sources[l.ID] <= 0 {
					return invalid
				}
				restock[l.ID] = n
			} else if n > 0 {
				damagedUnits = n
				damaged = append(damaged, shippedItem{LineID: l.ID, Quantity: n})
			}
			result := ReturnDisposition{ID: l.ID, Received: l.Quantity, Restocked: restock[l.ID], Damaged: damagedUnits,
				Other: l.Quantity - restock[l.ID] - damagedUnits, LocationID: sources[l.ID]}
			if r.FulfillmentID.Valid {
				result.ShipmentID = shipmentID(r.FulfillmentID.Bytes)
			}
			batch.Dispositions = append(batch.Dispositions, result)
			updates = append(updates, disposition{l.ID, l.Quantity, restock[l.ID], damagedUnits})
			left -= l.Quantity
		}
		// A damaged unit also consumes a deduction, even without a balance credit.
		if len(restock) > 0 || len(damaged) > 0 {
			if err := lockInventoryForWrite(ctx, q); err != nil {
				return err
			}
		}
		if len(restock) > 0 {
			if err := s.restockAt(ctx, tx, q, o, restock, "return", sources); err != nil {
				return err
			}
		}
		if len(damaged) > 0 {
			raw, err := json.Marshal(damaged)
			if err != nil {
				return err
			}
			if err = q.AdminReleaseDeducted(ctx, sqlc.AdminReleaseDeductedParams{OrderID: o.ID, Lines: raw}); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(updates)
		if err != nil {
			return err
		}
		if err = q.AdminReceiveReturn(ctx, sqlc.AdminReceiveReturnParams{ReturnID: target, Lines: raw}); err != nil {
			return err
		}
		state = "partial"
		if left == 0 {
			state = "received"
		}
	case "return-close":
		if !active || in.State != "closed" && (in.State != "cancelled" || received > 0) {
			return invalid
		}
		state = in.State
	case "return-exchange":
		if state != "received" || replacement != 0 {
			return invalid
		}
		order := ManualOrder{Status: "pending", CustomerID: o.CustomerID, Billing: address(o.BillingAddress), Shipping: address(o.ShippingAddress)}
		for _, l := range in.Lines {
			order.LineItems = append(order.LineItems, ManualLine{ProductID: l.ProductID, VariationID: l.VariationID, Quantity: l.Quantity})
		}
		request := ManualInput{Key: commandKey("return-exchange", o.ID, target.String()).String(), Order: order}
		if !validManual(request) {
			return invalid
		}
		id, err := s.saveManual(ctx, tx, o.store, request)
		var rejected failure
		if errors.As(err, &rejected) {
			return refuse(422, "replacement_invalid", rejected.Error())
		}
		if err != nil {
			return err
		}
		placed, err := load(ctx, q, o.store, id)
		if err != nil {
			return err
		}
		if placed.Currency != o.Currency {
			return refuse(409, "currency_mismatch", "Review the replacement in the store currency.")
		}
		if err = q.AdminLinkReplacement(ctx, sqlc.AdminLinkReplacementParams{ReturnID: target, Replacement: id}); err != nil {
			return err
		}
		out.ReplacementID = id
	default:
		return invalid
	}
	if action == "return-receive" || action == "return-close" {
		if err := q.AdminSetReturnState(ctx, sqlc.AdminSetReturnStateParams{ID: target, Status: state}); err != nil {
			return err
		}
	}
	out.ReturnID = target.String()
	if _, err := q.AdminTouchOrder(ctx, sqlc.AdminTouchOrderParams{ID: o.ID, At: stamp(s.now())}); err != nil {
		return err
	}
	body := "Return " + state + "."
	if out.ReplacementID > 0 {
		body = "Replacement order #" + ref(out.ReplacementID) + " created."
	}
	_, err := note(ctx, q, o.store, o.ID, "system", "", false, body, "return:"+in.Key)
	return err
}
