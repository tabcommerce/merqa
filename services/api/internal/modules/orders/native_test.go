package orders

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
)

func TestOrderLifecycleOnNativeTables(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	var auditErrors bytes.Buffer
	s.exec(`INSERT INTO users(id,email,name,password_hash) VALUES ($1,'staff@example.test','Staff','fixture')`, s.actor.UserID)
	s.svc.deps.Audit = audit.New(audit.Deps{DB: s.db, Logger: slog.New(slog.NewTextHandler(&auditErrors, nil))})
	t.Cleanup(func() {
		if auditErrors.Len() != 0 {
			t.Errorf("audit write failed: %s", &auditErrors)
		}
	})
	s.exec(`UPDATE commerce.stock_locations SET name='Berlin' WHERE location_id=12`)
	a := s.place(ManualLine{ProductID: s.shirt, Quantity: 2}, ManualLine{ProductID: s.ebook, Quantity: 1})
	b := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	c := s.place(ManualLine{ProductID: s.ebook, Quantity: 1})

	if s.count(`SELECT count(*) FROM commerce.orders WHERE number=id::text`) != 3 {
		t.Fatal("manual orders must persist their public numbers")
	}
	// List: newest first, paged, filtered by status and searched by number and by the buyer.
	rows, page, err := s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 1, PerPage: 2})
	if err != nil || page.Total != 3 || len(rows) != 2 || rows[0].ID != c || rows[1].ID != b {
		t.Fatalf("first page: %+v %+v %v", rows, page, err)
	}
	if rows[1].Total != "23.80" || rows[1].ItemsCount != 1 || rows[1].CustomerName != "Ada Lovelace" || rows[1].CustomerEmail != "ada@example.test" || rows[1].Currency != "EUR" {
		t.Fatalf("summary: %+v", rows[1])
	}
	rows, page, err = s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 2, PerPage: 2})
	if err != nil || page.Total != 3 || len(rows) != 1 || rows[0].ID != a {
		t.Fatalf("second page: %+v %+v %v", rows, page, err)
	}
	for _, tc := range []struct {
		q    ListQuery
		want int
	}{
		{ListQuery{Status: "pending"}, 3}, {ListQuery{Status: "completed"}, 0}, {ListQuery{Search: ref(b)}, 1}, {ListQuery{Search: "#" + ref(b)}, 1},
		{ListQuery{Search: "lovelace"}, 3}, {ListQuery{Search: "nobody%"}, 0}, {ListQuery{CustomerID: 99}, 0},
	} {
		tc.q.Page, tc.q.PerPage = 1, 25
		if got, page, err := s.svc.List(ctx, s.actor.StoreID, tc.q); err != nil || len(got) != tc.want || page.Total != tc.want {
			t.Fatalf("list %+v: %d rows, total %d, %v", tc.q, len(got), page.Total, err)
		}
	}
	// Another store's orders are never listed or read.
	other := newShop(t)
	if rows, _, err := other.svc.List(ctx, other.actor.StoreID, ListQuery{Page: 1, PerPage: 25}); err != nil || len(rows) != 0 {
		t.Fatalf("another store lists %d orders: %v", len(rows), err)
	}
	if _, err := other.svc.Get(ctx, other.actor.StoreID, a); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another store reads the order: %v", err)
	}

	// Detail.
	o := s.order(a)
	if o.Status != "pending" || o.Number != ref(a) || o.Subtotal != "45.00" || o.TotalTax != "8.55" || o.Total != "53.55" || o.TotalRefunded != "0.00" ||
		o.CreatedVia != "admin" || o.Billing.Email != "ada@example.test" || o.Shipping.City != "Berlin" || o.FulfillmentStatus != "no_fulfillments" || !o.ShipmentsAvailable {
		t.Fatalf("detail: %+v", o)
	}
	if len(o.LineItems) != 2 || o.LineItems[0].Name != "Shirt" || o.LineItems[0].Quantity != 2 || o.LineItems[0].Total != "40.00" || o.LineItems[0].TotalTax != "7.60" ||
		o.LineItems[0].PendingQuantity != 2 || o.LineItems[1].PendingQuantity != 0 {
		t.Fatalf("lines: %+v", o.LineItems)
	}
	if len(o.FulfillmentLocations) != 1 || o.FulfillmentLocations[0].LocationID != 12 || o.FulfillmentLocations[0].Name != "Berlin" || o.FulfillmentLocations[0].CountryCode != "DE" ||
		o.FulfillmentLocations[0].Lines[0].Unfulfilled != 2 {
		t.Fatalf("locations: %+v", o.FulfillmentLocations)
	}
	if len(o.Notes) != 1 || o.Notes[0].Text != "Order created by the merchant." || o.Notes[0].CustomerNote {
		t.Fatalf("notes: %+v", o.Notes)
	}
	shirtLine := o.LineItems[0].ID

	// The state machine.
	if o, err = s.svc.SetStatus(ctx, s.actor, a, "processing"); err != nil || o.Status != "processing" {
		t.Fatalf("processing: %v", err)
	}
	if len(o.Notes) == 0 || o.Notes[0].Kind != "status_changed" || o.Notes[0].Params["to"] != "processing" {
		t.Fatal(o.Notes)
	}
	_, err = s.svc.SetStatus(ctx, s.actor, a, "pending")
	refused(t, err, 409, "status_transition_refused")
	_, err = s.svc.SetStatus(ctx, s.actor, a, "refunded")
	refused(t, err, 409, "status_transition_refused")
	if o, err = s.svc.SetStatus(ctx, s.actor, a, "completed"); err != nil || o.Status != "completed" || o.DateCompleted == "" {
		t.Fatalf("completed: %+v %v", o, err)
	}
	if o, err = s.svc.SetStatus(ctx, s.actor, a, "processing"); err != nil || o.Status != "processing" {
		t.Fatalf("reopen: %v", err)
	}
	if _, err = s.svc.SetStatus(ctx, s.actor, a+1000, "processing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing order: %v", err)
	}
	// Cancelling an unpaid order gives its stock back, once, and is final.
	if got := s.balance(s.shirt, 12); got != 5 {
		t.Fatalf("stock before cancel: %d", got)
	}
	if o, err = s.svc.SetStatus(ctx, s.actor, b, "cancelled"); err != nil || o.Status != "cancelled" {
		t.Fatalf("cancel: %v", err)
	}
	if got := s.balance(s.shirt, 12); got != 6 {
		t.Fatalf("stock after cancel: %d", got)
	}
	_, err = s.svc.SetStatus(ctx, s.actor, b, "pending")
	refused(t, err, 409, "status_transition_refused")
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND stock_state='released' AND cancelled_at IS NOT NULL`, b); n != 1 {
		t.Fatal("the cancelled order did not release its stock")
	}
	// A paid order is not closed by a status change.
	s.paid(c)
	_, err = s.svc.SetStatus(ctx, s.actor, c, "cancelled")
	refused(t, err, 409, "order_paid")

	// Notes: private, shown to the customer, and the checkout note.
	if o, err = s.svc.AddNote(ctx, s.actor, a, "Called the customer", false, ""); err != nil || o.Notes[0].Text != "Called the customer" || o.Notes[0].CustomerNote || o.Notes[0].Author != "Staff" {
		t.Fatalf("private note: %+v %v", o.Notes, err)
	}
	if o, err = s.svc.AddNote(ctx, s.actor, a, "Your order ships Monday", true, ""); err != nil || !o.Notes[0].CustomerNote {
		t.Fatalf("customer note: %+v %v", o.Notes, err)
	}
	if o, err = s.svc.SetCustomerNote(ctx, s.actor, a, "Leave at the door"); err != nil || o.CustomerNote != "Leave at the door" {
		t.Fatalf("checkout note: %v", err)
	}

	// Fulfilment: never more than a line has pending.
	ship := func(qty int, complete bool) (Order, error) {
		return s.svc.CreateShipment(ctx, s.actor, a, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirtLine, Quantity: qty}}, Carrier: "DHL", TrackingNumber: "JD01",
			TrackingURL: "https://dhl.example/JD01", MarkCompleted: complete})
	}
	if o, err = ship(1, false); err != nil || len(o.Shipments) != 1 || o.FulfillmentStatus != "partially_fulfilled" || o.LineItems[0].PendingQuantity != 1 ||
		o.Shipments[0].Carrier != "DHL" || o.Shipments[0].TrackingNumber != "JD01" || o.Shipments[0].LocationID == nil || *o.Shipments[0].LocationID != 12 ||
		o.FulfillmentLocations[0].Lines[0].Unfulfilled != 1 {
		t.Fatalf("first shipment: %+v %v", o, err)
	}
	if n := s.count(`SELECT count(*) FROM watermill_platform_events WHERE payload::jsonb->>'type'='shipment.created'`); n != 0 {
		t.Fatal("mail requested for unchecked shipment")
	}
	first := o.Shipments[0].ID
	_, err = ship(2, false)
	refused(t, err, 422, "quantity_unavailable")
	_, err = s.svc.CreateShipment(ctx, s.actor, a, ShipmentInput{Items: []ShipmentItem{{LineItemID: o.LineItems[1].ID, Quantity: 1}}})
	refused(t, err, 422, "quantity_unavailable") // a virtual line has nothing to ship
	_, err = s.svc.CreateShipment(ctx, s.actor, a, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirtLine + 999, Quantity: 1}}})
	refused(t, err, 422, "unknown_line")
	elsewhere := int64(77)
	_, err = s.svc.CreateShipment(ctx, s.actor, a, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirtLine, Quantity: 1}}, LocationID: &elsewhere})
	refused(t, err, 422, "location_mismatch")
	if o, err = s.svc.UpdateShipment(ctx, s.actor, a, first, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirtLine, Quantity: 2}}, Carrier: "UPS"}); err != nil ||
		o.FulfillmentStatus != "fulfilled" || o.Shipments[0].Carrier != "UPS" || o.Shipments[0].TrackingNumber != "" || o.Shipments[0].ID == first {
		t.Fatalf("replace shipment: %+v %v", o.Shipments, err)
	}
	if _, err = s.svc.UpdateShipment(ctx, s.actor, a, first+2, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirtLine, Quantity: 1}}}); !errors.Is(err, ErrShipmentNotFound) {
		t.Fatalf("missing shipment: %v", err)
	}
	if s.count(`SELECT count(*) FROM commerce.order_fulfillments f JOIN commerce.order_fulfillment_lines l ON f.id=l.fulfillment_id
 WHERE f.order_id=$1 AND f.status='reversed' AND f.tracking_number='JD01' AND l.quantity=1`, a) != 1 {
		t.Fatal("correction overwrote original shipment")
	}
	if o, err = s.svc.DeleteShipment(ctx, s.actor, a, o.Shipments[0].ID); err != nil || len(o.Shipments) != 0 || o.LineItems[0].PendingQuantity != 2 {
		t.Fatalf("delete shipment: %v", err)
	}
	if o, err = ship(2, true); err != nil || o.Status != "completed" || o.FulfillmentStatus != "fulfilled" {
		t.Fatalf("ship and complete: %+v %v", o.Status, err)
	}
	// A cancelled order does not ship.
	_, err = s.svc.CreateShipment(ctx, s.actor, b, ShipmentInput{Items: []ShipmentItem{{LineItemID: 1, Quantity: 1}}})
	refused(t, err, 409, "order_closed")

	// The workspace names each order's payment and fulfilment and filters by them.
	for _, tc := range []struct {
		q    WorkspaceQuery
		want []int64
	}{
		{WorkspaceQuery{}, []int64{c, b, a}}, {WorkspaceQuery{Fulfillment: "fulfilled"}, []int64{a}}, {WorkspaceQuery{Fulfillment: "not_required"}, []int64{c}},
		{WorkspaceQuery{Payment: "paid"}, []int64{c}}, {WorkspaceQuery{Payment: "unpaid"}, []int64{b, a}}, {WorkspaceQuery{Tag: "vip"}, nil},
		{WorkspaceQuery{After: "2999-01-01"}, nil}, {WorkspaceQuery{Before: "2999-01-01"}, []int64{c, b, a}}, {WorkspaceQuery{Attention: "payment"}, nil},
	} {
		tc.q.Page, tc.q.PerPage = 1, 25
		res, err := s.svc.Workspace(ctx, s.actor.StoreID, tc.q)
		var got []int64
		for _, item := range res.Items {
			got = append(got, item.ID)
		}
		if err != nil || !slices.Equal(got, tc.want) || res.Total != len(tc.want) {
			t.Fatalf("workspace %+v: %v total %d %v", tc.q, got, res.Total, err)
		}
	}
	res, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 25, IncludePaymentAttention: true, IncludeUnmatchedWithdrawals: true})
	if err != nil || res.Items[1].Lifecycle != "cancelled" || res.Items[2].Fulfillment != "fulfilled" || len(res.Items[2].Version) != 64 || res.PaymentAttention == nil ||
		res.PaymentAttention.Count != 0 || res.UnmatchedWithdrawals == nil {
		t.Fatalf("workspace rows: %+v %v", res, err)
	}
	s.exec(`UPDATE commerce.orders SET pickup_point='{"id":"123","name":"Packstation 123","street":"Markt","post_number":"001234"}' WHERE id=$1`, a)
	slips, err := s.svc.PackingSlips(ctx, s.actor.StoreID, []int64{a, a + 1000})
	if err != nil || len(slips.Slips) != 1 || len(slips.Slips[0].Items) != 2 || slips.Slips[0].Items[0].Quantity != 2 || !slices.Equal(slips.Missing, []int64{a + 1000}) ||
		slips.Store.City != "Berlin" || slips.Store.Country != "DE" {
		t.Fatalf("packing slips: %+v %v", slips, err)
	}
	if p := slips.Slips[0].PickupPoint; p == nil || p.Name != "Packstation 123" || p.Street != "Markt" || p.PostNumber != "001234" {
		t.Fatal(p)
	}
	weights, err := s.svc.LineWeights(ctx, s.actor.StoreID, o.LineItems)
	if err != nil || weights[shirtLine] != "0.25" {
		t.Fatalf("weights: %v %v", weights, err)
	}

	// Every write was audited under its own action.
	for _, want := range []string{"order.manual_save", "order.set_status", "order.add_note", "order.update_customer_note", "order.create_shipment", "order.update_shipment", "order.delete_shipment", "order.mark_paid"} {
		if s.count(`SELECT count(*) FROM audit_events WHERE action=$1`, want) == 0 {
			t.Errorf("no audit record of %s", want)
		}
	}
}

func TestRepeatedOrderOperationAppliesOnce(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	key := uuid.NewString()
	in := ManualInput{Key: key, Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 2}}}}
	first, err := s.svc.SaveManual(ctx, s.actor, in)
	if err != nil || first.Status != "saved" {
		t.Fatalf("%+v %v", first, err)
	}
	// The same manual order again is the first order: one order, its stock taken once.
	again, err := s.svc.SaveManual(ctx, s.actor, in)
	if err != nil || again != first || s.balance(s.shirt, 12) != 6 || s.count(`SELECT count(*) FROM commerce.orders WHERE true`) != 1 {
		t.Fatalf("repeat manual order: %+v %v, stock %d", again, err, s.balance(s.shirt, 12))
	}
	changed := in
	changed.Order.LineItems = []ManualLine{{ProductID: s.shirt, Quantity: 1}}
	if out, err := s.svc.SaveManual(ctx, s.actor, changed); err != nil || out.Status != "failed" || s.balance(s.shirt, 12) != 6 {
		t.Fatalf("a key reused for another order: %+v %v", out, err)
	}
	id := first.ID
	line := s.order(id).LineItems[0].ID

	// Recording the payment twice under one key pays once.
	paid := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)}
	for range 2 {
		if out, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", paid); err != nil || out.Status != "saved" || out.Key != paid.Key || out.ID != id {
			t.Fatalf("mark paid: %+v %v", out, err)
		}
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND body='Payment recorded by the merchant.'`, id); n != 1 {
		t.Fatalf("payment noted %d times", n)
	}
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND funds_state='paid' AND order_state='processing' AND version=2`, id); n != 1 {
		t.Fatal("the payment was not recorded exactly once")
	}
	// The key belongs to that operation: another operation under it is refused.
	_, err = s.svc.Operate(ctx, s.actor, id, "cancel", "", OperationInput{Key: paid.Key, ExpectedVersion: s.version(id), Cancel: &CancelOptions{}})
	refused(t, err, 409, "idempotency_conflict")
	// A recheck answers what the key did; a key that did nothing was not applied.
	if out, err := s.svc.Operate(ctx, s.actor, id, "recheck", "", OperationInput{Key: paid.Key}); err != nil || out.Status != "saved" {
		t.Fatalf("recheck: %+v %v", out, err)
	}
	if out, err := s.svc.Operate(ctx, s.actor, id, "recheck", "", OperationInput{Key: uuid.NewString()}); err != nil || out.Status != "failed" {
		t.Fatalf("recheck of nothing: %+v %v", out, err)
	}

	// One shipment per key.
	shipment := ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}, NotifyCustomer: true, IdempotencyKey: "shipment-key-00000001"}
	for range 2 {
		if o, err := s.svc.CreateShipment(ctx, s.actor, id, shipment); err != nil || len(o.Shipments) != 1 || o.LineItems[0].PendingQuantity != 1 {
			t.Fatalf("keyed shipment: %v", err)
		}
	}
	if n := s.count(`SELECT count(*) FROM watermill_platform_events WHERE payload::jsonb->>'type'='shipment.created' AND payload::jsonb#>>'{resource,id}'=$1`, ref(id)); n != 1 {
		t.Fatalf("opted-in shipment published %d requests", n)
	}
	shipment.Items[0].Quantity = 2
	_, err = s.svc.CreateShipment(ctx, s.actor, id, shipment)
	refused(t, err, 409, "idempotency_conflict")

	// One note per key.
	for range 2 {
		if _, err := s.svc.AddNote(ctx, s.actor, id, "On its way", true, "note-key-0000000001"); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND body='On its way'`, id); n != 1 {
		t.Fatalf("keyed note written %d times", n)
	}

	// One refund per key.
	refund := RefundInput{Amount: "10.00", IdempotencyKey: "refund-key-000000001"}
	for range 2 {
		if o, err := s.svc.Refund(ctx, s.actor, id, refund); err != nil || o.TotalRefunded != "10.00" || len(o.Refunds) != 1 {
			t.Fatalf("keyed refund: %+v %v", o.Refunds, err)
		}
	}
	refund.Amount = "11.00"
	_, err = s.svc.Refund(ctx, s.actor, id, refund)
	refused(t, err, 409, "idempotency_conflict")

	// A batch repeated under its key answers each order's first shipment.
	other := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	otherLine := s.order(other).LineItems[0].ID
	batch := BatchShipmentInput{Key: uuid.NewString(), Items: []BatchShipmentItem{{ID: other, ExpectedVersion: s.version(other), Shipment: ShipmentInput{Items: []ShipmentItem{{LineItemID: otherLine, Quantity: 1}}}}}}
	one, err := s.svc.BatchShipments(ctx, s.actor, batch)
	if err != nil || one.Rows[0].Status != "saved" || one.Rows[0].ShipmentID < 1 {
		t.Fatalf("batch: %+v %v", one, err)
	}
	two, err := s.svc.BatchShipments(ctx, s.actor, batch)
	if err != nil || two.Rows[0] != one.Rows[0] || len(s.order(other).Shipments) != 1 {
		t.Fatalf("repeated batch: %+v %v", two, err)
	}
}

func TestStaleOrderWriteIsRefused(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	seen := s.version(id)
	if _, err := s.svc.SetStatus(ctx, s.actor, id, "on-hold"); err != nil {
		t.Fatal(err)
	}
	if now := s.version(id); now == seen || len(now) != 64 {
		t.Fatal("a status change did not move the order's version")
	}

	// An operation decided on the order as it was is refused and changes nothing.
	_, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: seen})
	refused(t, err, 409, "edit_conflict")
	_, err = s.svc.Operate(ctx, s.actor, id, "cancel", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: seen, Cancel: &CancelOptions{Restock: true}})
	refused(t, err, 409, "edit_conflict")
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND funds_state='unpaid' AND order_state='on-hold'`, id); n != 1 || s.balance(s.shirt, 12) != 7 {
		t.Fatal("a refused operation changed the order")
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_operation_receipts WHERE order_id=$1 AND action='order.operation'`, id); n != 0 {
		t.Fatal("a refused operation left a receipt")
	}

	// A batch row reviewed at an older version fails alone.
	line := s.order(id).LineItems[0].ID
	batch, err := s.svc.BatchShipments(ctx, s.actor, BatchShipmentInput{Key: uuid.NewString(), Items: []BatchShipmentItem{{ID: id, ExpectedVersion: seen,
		Shipment: ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}}}})
	if err != nil || batch.Rows[0].Status != "failed" || len(s.order(id).Shipments) != 0 {
		t.Fatalf("stale batch row: %+v %v", batch, err)
	}

	// A draft rewritten from an older copy is refused: the newer draft stands.
	draft, err := s.svc.SaveManual(ctx, s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", Billing: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}})
	if err != nil || draft.Status != "saved" {
		t.Fatalf("%+v %v", draft, err)
	}
	old, err := s.svc.ManualDraft(ctx, s.actor.StoreID, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(version string, quantity int) ManualOutcome {
		out, err := s.svc.SaveManual(ctx, s.actor, ManualInput{Key: uuid.NewString(), ID: draft.ID, ExpectedVersion: version,
			Order: ManualOrder{Status: "checkout-draft", Billing: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: quantity}}}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := rewrite(old.Version, 2); out.Status != "saved" {
		t.Fatalf("rewrite at the current version: %+v", out)
	}
	if out := rewrite(old.Version, 5); out.Status != "failed" || !strings.Contains(out.Message, "changed elsewhere") {
		t.Fatalf("rewrite at an older version: %+v", out)
	}
	if now, err := s.svc.ManualDraft(ctx, s.actor.StoreID, draft.ID); err != nil || now.Order.LineItems[0].Quantity != 2 || now.Version == old.Version {
		t.Fatalf("the draft after a refused rewrite: %+v %v", now, err)
	}
}

func TestManualWithdrawalLink(t *testing.T) {
	s := newShop(t)
	order := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	s.exec(`INSERT INTO commerce.withdrawal_receipts(request_key,intent,statement,locale,market,matched,customer_event,merchant_event) VALUES('request','digest','{"name":"Buyer","email":"a@example.test","order_reference":"other"}','de','de',false,gen_random_uuid(),gen_random_uuid())`)
	ctx := t.Context()
	open, err := s.svc.UnmatchedWithdrawals(ctx, s.actor.StoreID, WithdrawalQuery{Page: 1, PerPage: 5})
	if err != nil || !open.Available || len(open.Items) != 1 {
		t.Fatal(open, err)
	}
	s.exec(`UPDATE commerce.orders SET number='M-5001' WHERE id=$1`, order)
	id := open.Items[0].ReceiptID
	if _, err := s.svc.HandleWithdrawal(ctx, s.actor, id, order+99); err == nil {
		t.Fatal("linked to unknown order")
	}
	handled, err := s.svc.HandleWithdrawal(ctx, s.actor, id, order)
	if err != nil || handled.OrderID != order || handled.OrderNumber != "M-5001" || handled.HandledBy != s.actor.UserID.String() {
		t.Fatal(handled, err)
	}
	inbox, err := s.svc.UnmatchedWithdrawals(ctx, s.actor.StoreID, WithdrawalQuery{Status: "handled", Page: 1, PerPage: 5})
	if err != nil || len(inbox.Items) != 1 || inbox.Items[0].OrderID != order || inbox.Items[0].OrderNumber != "M-5001" {
		t.Fatal(inbox, err)
	}
	again, err := s.svc.HandleWithdrawal(ctx, s.actor, id, order)
	if err != nil || again != handled {
		t.Fatal(again, err)
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND kind='withdrawal_received' AND NOT customer_visible`, order); n != 1 {
		t.Fatal("withdrawal notes", n)
	}
	annotations, err := s.svc.Annotations(ctx, s.actor.StoreID, order)
	if err != nil || len(annotations.Withdrawals) != 1 || annotations.Withdrawals[0].Name != "Buyer" {
		t.Fatal(annotations, err)
	}
}

func TestPickupPostNumberInOrderDetail(t *testing.T) {
	point := pickupPoint([]byte(`{"id":"123","post_number":"0123456789"}`))
	if point == nil || point.PostNumber != "0123456789" {
		t.Fatal(point)
	}
}

func TestDisputeBlocksShipmentBeforeHoldProjection(t *testing.T) {
	s := newShop(t)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	s.paid(id)
	o := s.order(id)
	s.exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,disputes)
 VALUES(gen_random_uuid(),'native',gen_random_uuid()::text,1,1,'stripe','test','account',1,'paid','EUR',1000,$1,'{"a":"cleared","b":"open"}')`, id)
	in := ShipmentInput{Items: []ShipmentItem{{LineItemID: o.LineItems[0].ID, Quantity: 1}}, NotifyCustomer: true, MarkCompleted: true, IdempotencyKey: uuid.NewString()}
	for _, decision := range []string{"open", "lost"} {
		if decision == "lost" {
			s.exec(`UPDATE commerce.payment_captures SET disputes='{"b":"lost"}',dispute_revision=dispute_revision+1 WHERE woo_order_id=$1`, id)
		}
		_, err := s.svc.CreateShipment(t.Context(), s.actor, id, in)
		refused(t, err, 409, "fulfillment_held")
		_, err = s.svc.SetStatus(t.Context(), s.actor, id, "completed")
		refused(t, err, 409, "fulfillment_held")
		if current := s.order(id); len(current.PaymentAttention) != 1 || len(current.Shipments) != 0 || current.Status != o.Status {
			t.Fatal("dispute missing or shipment changed the order")
		}
	}
	s.exec(`UPDATE commerce.payment_captures SET disputes='{"b":"cleared"}',dispute_revision=dispute_revision+1 WHERE woo_order_id=$1`, id)
	if _, err := s.svc.CreateShipment(t.Context(), s.actor, id, in); err != nil {
		t.Fatal(err)
	}
}

func TestDisputePaymentDestination(t *testing.T) {
	for _, tc := range []struct{ provider, mode, payment, want string }{
		{"stripe", "live", "pi_123", "https://dashboard.stripe.com/payments/pi_123"},
		{"paypal", "live", "ABC123", "https://www.paypal.com/activity/payment/ABC123"},
		{"paypal", "test", "ABC123", "https://www.sandbox.paypal.com/activity/payment/ABC123"},
		{"stripe", "", "pi_123", ""},
		{"stripe", "live", "pi_abc/../settings", ""},
		{"stripe", "live", "pi_123?secret=abc", ""},
		{"paypal", "sandbox", "../", ""},
		{"mollie", "live", "tr_123", ""},
		{"example", "test", "pi_123", ""},
	} {
		if got := disputePaymentURL(tc.provider, tc.mode, tc.payment); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.provider, tc.mode, got, tc.want)
		}
	}
}
