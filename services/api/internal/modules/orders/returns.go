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

// Shipment corrections must leave enough shipped units for all active and received returns.
func (o *record) checkReturnCoverage(except uuid.UUID, replacement []byte) error {
	shipped := o.shipped(except)
	for _, item := range shippedItems(replacement) {
		shipped[item.LineID] += item.Quantity
	}
	for _, r := range o.returns {
		n := r.ReceivedQty
		if r.Status == "authorized" || r.Status == "partial" {
			n = r.AuthorizedQty
		}
		shipped[r.LineID] -= int(n)
		if shipped[r.LineID] < 0 {
			return refuse(409, "return_unavailable", "This shipment contains items included in a return.")
		}
	}
	return nil
}

// A refund first settles received units. Outstanding authorizations reserve
// the rest until they are received or explicitly waived.
func (o *record) returnable(f facts) map[int64]int {
	available := map[int64]int{}
	if o.OrderState != "processing" && o.OrderState != "completed" || o.FundsState == "refunded" {
		return available
	}
	shipped := o.shipped(uuid.Nil)
	reserved := map[int64]int{}
	for _, r := range o.returns {
		if r.Status == "authorized" || r.Status == "partial" {
			reserved[r.LineID] += int(r.AuthorizedQty - r.ReceivedQty)
		}
	}
	for _, l := range o.lines {
		if !l.Virtual {
			available[l.ID] = max(0, min(shipped[l.ID], int(l.Quantity))-max(f.refunded[l.ID], f.returned[l.ID])-reserved[l.ID])
		}
	}
	return available
}

func (s *Service) changeReturn(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, o *record, action, rid string, in OperationInput, out *OperationOutcome) error {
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
		for _, l := range in.Lines {
			if l.Quantity > available[l.ID] {
				return invalid
			}
		}
		target = uuid.New()
		if err := q.AdminStartReturn(ctx, sqlc.AdminStartReturnParams{ID: target, OrderID: o.ID, Reason: strings.TrimSpace(in.Reason)}); err != nil {
			return err
		}
		raw, err := json.Marshal(in.Lines)
		if err != nil {
			return err
		}
		if err = q.AdminAddReturnLines(ctx, sqlc.AdminAddReturnLinesParams{ReturnID: target, Lines: raw}); err != nil {
			return err
		}
		state = "authorized"
	case "return-receive":
		if !active {
			return invalid
		}
		type disposition struct {
			ID        int64 `json:"id"`
			Quantity  int   `json:"quantity"`
			Restocked int   `json:"restocked"`
		}
		var updates []disposition
		var damaged []shippedItem
		restock := map[int64]int{}
		for _, l := range in.Lines {
			r := lines[l.ID]
			item := o.line(l.ID)
			if item == nil || l.Restock == nil || l.Quantity > int(r.AuthorizedQty-r.ReceivedQty) {
				return invalid
			}
			n := min(l.Quantity, int(item.DeductedQty))
			if *l.Restock {
				restock[l.ID] = n
			} else if n > 0 {
				damaged = append(damaged, shippedItem{LineID: l.ID, Quantity: n})
			}
			updates = append(updates, disposition{l.ID, l.Quantity, restock[l.ID]})
			left -= l.Quantity
		}
		if len(restock) > 0 {
			if err := s.restock(ctx, tx, q, o, restock, "return"); err != nil {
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
