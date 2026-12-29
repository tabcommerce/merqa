package paymentoutbox

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/platform/pgtest"
)

// nativeCheckout is one store with one stocked owner and the relay in front of it.
type nativeCheckout struct {
	t       *testing.T
	db      *pgxpool.Pool
	store   uuid.UUID
	handler http.Handler
}

func newNativeCheckout(t *testing.T, stock int) nativeCheckout {
	return nativeCheckoutOn(t, pgtest.Pool(t), stock)
}

func nativeCheckoutOn(t *testing.T, db *pgxpool.Pool, stock int) nativeCheckout {
	n := nativeCheckout{t: t, db: db, store: pgtest.Store(t, db), handler: NativeCheckoutHandler(db)}

	n.exec(`INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1)`)
	n.exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES(7)`)
	n.exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(7,1,$1)`, stock)
	return n
}

func (n nativeCheckout) exec(query string, args ...any) {
	n.t.Helper()
	if _, err := n.db.Exec(n.t.Context(), query, args...); err != nil {
		n.t.Fatal(err)
	}
}

func (n nativeCheckout) scan(query string, args []any, dest ...any) {
	n.t.Helper()
	if err := n.db.QueryRow(n.t.Context(), query, args...).Scan(dest...); err != nil {
		n.t.Fatal(err)
	}
}

// order places an unpaid order of quantity units the way the Storefront leaves it for an online payment.
func (n nativeCheckout) order(quantity int) (uuid.UUID, int64) {
	n.t.Helper()
	checkout := uuid.New()
	var order, line int64
	n.scan(`INSERT INTO commerce.orders(id,number,checkout_id,order_state,funds_state,stock_state,currency,price_decimals,total_amount,fulfillment_holds)
 VALUES(nextval('commerce.orders_id_seq'),$1,$2,'pending','unpaid','none','EUR',2,12.50,'{}') RETURNING id`, []any{"N-" + checkout.String()[:8], checkout}, &order)
	n.scan(`INSERT INTO commerce.order_lines(order_id,id,owner_id,quantity,deducted_qty) VALUES($1,nextval('commerce.order_lines_id_seq'),7,$2,0) RETURNING id`, []any{order, quantity}, &line)
	n.exec(`INSERT INTO commerce.order_shipping_lines(order_id,id,rate_id,amount) VALUES($1,nextval('commerce.order_shipping_lines_id_seq'),'flat',2.50)`, order)
	n.exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder) VALUES($1,1,$2,7,1,$3,false)`, order, line, quantity)
	n.exec(`INSERT INTO commerce.checkout_attempts(checkout_id,attempt_id,quote_revision,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation)
 VALUES($1,1,1,'native',1,'{}','{}',gen_random_uuid(),now(),'stripe','test','account',1)`, checkout.String())
	return checkout, order
}

func (n nativeCheckout) projection(checkout uuid.UUID, command uuid.UUID, operation string) checkoutwire.CheckoutProjection {
	return checkoutwire.CheckoutProjection{Store: n.store.String(), Checkout: checkout.String(), Command: command.String(), Operation: operation, Revision: 1, Attempt: 1,
		Reference: "pi_" + checkout.String(), Expires: time.Now().UTC().Truncate(time.Second).Add(10 * time.Minute),
		Quote: checkoutwire.PrepareQuote{Currency: "EUR", Totals: map[string]string{"total": "12.50"}}}
}

// send journals the command under a live lease with a fresh one-use permit, as
// payments does before every delivery, and posts it.
func (n nativeCheckout) send(p checkoutwire.CheckoutProjection, want int) checkoutwire.CheckoutWitness {
	n.t.Helper()
	nonce := uuid.NewString()
	body, _ := json.Marshal(p)
	digest := checkoutwire.CheckoutRelayDigest(nonce, body)
	n.exec(`INSERT INTO commerce.checkout_commands(checkout_id,attempt_id,quote_revision,command_id,semantic_digest,operation,expected_version,actor,state,lease_id,lease_until,native_permit_hash)
 VALUES($1,1,1,$2,sha256('intent'),$3,1,'payments','claimed',gen_random_uuid(),now()+interval '1 minute',$4)
 ON CONFLICT(command_id) DO UPDATE SET native_claimed=false,native_permit_hash=EXCLUDED.native_permit_hash,lease_until=EXCLUDED.lease_until`, p.Checkout, p.Command, p.Operation, digest[:])
	return n.post(nonce, body, want)
}

func (n nativeCheckout) post(nonce string, body []byte, want int) checkoutwire.CheckoutWitness {
	n.t.Helper()
	req := httptest.NewRequest(http.MethodPost, checkoutwire.CheckoutRelayPath, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:49152"
	req.Header.Set("Authorization", "Bearer "+nonce)
	rr := httptest.NewRecorder()
	n.handler.ServeHTTP(rr, req)
	if rr.Code != want {
		n.t.Fatalf("status %d, want %d", rr.Code, want)
	}
	var w checkoutwire.CheckoutWitness
	if want == http.StatusOK && json.Unmarshal(rr.Body.Bytes(), &w) != nil {
		n.t.Fatal("witness is not JSON")
	}
	return w
}

// stock reads what the relay may have changed: the balance, the live hold, the movements, the order.
func (n nativeCheckout) stock(order int64) (balance, held, movements int64, state, funds string, version int64) {
	n.t.Helper()
	n.scan(`SELECT (SELECT quantity FROM commerce.stock_balances WHERE owner_id=7),
 (SELECT coalesce(sum(quantity),0) FROM commerce.stock_holds WHERE order_id=$1 AND expires_at>now()),
 (SELECT count(*) FROM commerce.stock_movements WHERE reference_id=$1::text),
 o.order_state,o.funds_state,o.version FROM commerce.orders o WHERE o.id=$1`, []any{order}, &balance, &held, &movements, &state, &funds, &version)
	return
}

func TestNativeCheckoutPermitFencesPayloadPairExpiryAndRepeat(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, _ := n.order(2)
	p := n.projection(checkout, uuid.New(), "prepare")
	body, _ := json.Marshal(p)
	nonce := uuid.NewString()
	digest := checkoutwire.CheckoutRelayDigest(nonce, body)
	n.exec(`INSERT INTO commerce.checkout_commands(checkout_id,attempt_id,quote_revision,command_id,semantic_digest,operation,expected_version,actor,state,lease_id,lease_until,native_permit_hash)
 VALUES($1,1,1,$2,sha256('intent'),'prepare',1,'payments','claimed',gen_random_uuid(),now()+interval '1 minute',$3)`, p.Checkout, p.Command, digest[:])
	n.post(uuid.NewString(), body, 403)
	changed := p
	changed.ReadOnly = true
	other, _ := json.Marshal(changed)
	n.post(nonce, other, 403)
	n.exec(`UPDATE commerce.checkout_commands SET lease_until=now()`)
	n.post(nonce, body, 403)
	n.exec(`UPDATE commerce.checkout_commands SET lease_until=now()+interval '1 minute'`)
	// A command that does not apply consumes its permit and writes nothing.
	n.exec(`UPDATE commerce.orders SET currency='USD'`)
	n.post(nonce, body, 503)
	n.post(nonce, body, 403)
	n.exec(`UPDATE commerce.orders SET currency='EUR'`)
	n.exec(`UPDATE commerce.checkout_commands SET native_claimed=false`)
	if w := n.post(nonce, body, 200); w.Stock != "reserved" || w.Projection != "pending" {
		t.Fatalf("witness %+v", w)
	}
	n.post(nonce, body, 403)
	// Another store's identical command reaches no order of this one.
	foreign := p
	foreign.Store = pgtest.Store(t, n.db).String()
	raw, _ := json.Marshal(foreign)
	n.post(uuid.NewString(), raw, 403)
}

func TestEachCheckoutCommandWitnessesStockOnce(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, order := n.order(2)
	prepare := n.projection(checkout, uuid.New(), "prepare")
	first := n.send(prepare, 200)
	if first.Order != order || first.Version != 2 || first.Stock != "reserved" || first.Projection != "pending" || !first.Until.Equal(prepare.Expires) ||
		len(first.OriginalLines.Items) != 1 || len(first.OriginalLines.Shipping) != 1 {
		t.Fatalf("prepare witness %+v", first)
	}
	if balance, held, moves, state, funds, version := n.stock(order); balance != 5 || held != 2 || moves != 0 || state != "pending" || funds != "unpaid" || version != 2 {
		t.Fatal("prepare", balance, held, moves, state, funds, version)
	}
	var heldQuantity int64
	n.scan(`SELECT (response->'Reservations'->0->>'quantity')::bigint FROM commerce.order_operation_receipts WHERE intent_key=$1 AND order_id=$2 AND response->'Reservations'->0->>'owner_id'='7'`, []any{prepare.Command, order}, &heldQuantity)
	if heldQuantity != 2 {
		t.Fatalf("witness reserved %d", heldQuantity)
	}
	// The same command again, as after a lost reply or as the read-only lookup, is answered and changes nothing.
	lookup := prepare
	lookup.ReadOnly = true
	for _, again := range []checkoutwire.CheckoutProjection{prepare, lookup} {
		if w := n.send(again, 200); w.Version != first.Version || w.Stock != "reserved" || !w.Until.Equal(first.Until) {
			t.Fatalf("repeated prepare %+v", w)
		}
	}
	if balance, held, _, _, _, version := n.stock(order); balance != 5 || held != 2 || version != 2 {
		t.Fatal("repeated prepare changed stock", balance, held, version)
	}

	// A competing order cannot reserve what this one holds.
	otherCheckout, other := n.order(4)
	if w := n.send(n.projection(otherCheckout, uuid.New(), "prepare"), 200); w.Stock != "stock_shortfall" || len(w.Holds) != 1 || w.Holds[0] != "stock_shortfall" {
		t.Fatalf("oversold hold %+v", w)
	}
	if _, held, _, _, _, _ := n.stock(other); held != 0 {
		t.Fatal("shortfall left a hold", held)
	}

	renew := n.projection(checkout, uuid.New(), "renew")
	renew.Expires = renew.Expires.Add(5 * time.Minute)
	if w := n.send(renew, 200); !w.Renewed || w.Stock != "reserved" || !w.Until.Equal(renew.Expires) {
		t.Fatalf("renew witness %+v", w)
	}
	n.send(renew, 200)
	var until time.Time
	n.scan(`SELECT min(expires_at) FROM commerce.stock_holds WHERE order_id=$1`, []any{order}, &until)
	if !until.Equal(renew.Expires) {
		t.Fatal("hold not extended once", until)
	}

	settle := n.projection(checkout, uuid.New(), "settle_paid")
	paid := n.send(settle, 200)
	if paid.Stock != "deducted" || paid.Projection != "paid" || !paid.Paid || paid.Version != 4 {
		t.Fatalf("settle witness %+v", paid)
	}
	for range 2 {
		if w := n.send(settle, 200); w.Version != paid.Version || !w.Paid {
			t.Fatalf("repeated settle %+v", w)
		}
	}
	if balance, held, moves, state, funds, version := n.stock(order); balance != 3 || held != 0 || moves != 1 || state != "processing" || funds != "paid" || version != 4 {
		t.Fatal("settle", balance, held, moves, state, funds, version)
	}
	var reference string
	var deducted int
	n.scan(`SELECT o.provider_reference,(SELECT sum(deducted_qty) FROM commerce.order_lines l WHERE l.order_id=o.id) FROM commerce.orders o WHERE o.id=$1 AND o.paid_at IS NOT NULL`, []any{order}, &reference, &deducted)
	if reference != settle.Reference || deducted != 2 {
		t.Fatal("paid order", reference, deducted)
	}
	// A paid order is not released or failed by a later command.
	for _, op := range []string{"release", "settle_failed"} {
		n.send(n.projection(checkout, uuid.New(), op), 503)
	}

	// A declined payment returns the hold and leaves the order payable again.
	declinedCheckout, declined := n.order(3)
	n.send(n.projection(declinedCheckout, uuid.New(), "prepare"), 200)
	failed := n.projection(declinedCheckout, uuid.New(), "settle_failed")
	for range 2 {
		if w := n.send(failed, 200); w.Stock != "released" || w.Projection != "failed" || w.Version != 3 {
			t.Fatalf("settle_failed witness %+v", w)
		}
	}
	if balance, held, moves, state, funds, _ := n.stock(declined); balance != 3 || held != 0 || moves != 0 || state != "failed" || funds != "unpaid" {
		t.Fatal("settle_failed", balance, held, moves, state, funds)
	}
	// An abandoned payment cancels its order and returns the hold.
	abandonedCheckout, abandoned := n.order(3)
	if w := n.send(n.projection(abandonedCheckout, uuid.New(), "prepare"), 200); w.Stock != "reserved" {
		t.Fatalf("prepare %+v", w)
	}
	release := n.projection(abandonedCheckout, uuid.New(), "release")
	for range 2 {
		if w := n.send(release, 200); w.Stock != "released" || w.Projection != "cancelled" {
			t.Fatalf("release witness %+v", w)
		}
	}
	if balance, held, moves, state, _, _ := n.stock(abandoned); balance != 3 || held != 0 || moves != 0 || state != "cancelled" {
		t.Fatal("release", balance, held, moves, state)
	}
}

func TestSettlementWithoutStockHoldsTheOrderInsteadOfOverselling(t *testing.T) {
	n := newNativeCheckout(t, 2)
	checkout, order := n.order(2)
	n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
	n.exec(`UPDATE commerce.stock_balances SET quantity=1`)
	w := n.send(n.projection(checkout, uuid.New(), "settle_paid"), 200)
	if w.Stock != "stock_shortfall" || w.Projection != "on-hold" || w.Paid {
		t.Fatalf("witness %+v", w)
	}
	if balance, _, moves, state, funds, _ := n.stock(order); balance != 1 || moves != 0 || state != "on-hold" || funds != "unpaid" {
		t.Fatal(balance, moves, state, funds)
	}
}

func TestFirstPaymentAnnouncesThePendingConversionOnce(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, order := n.order(1)
	event := uuid.New()
	n.exec(`INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response) VALUES($1,$2,'order.conversion','pending','{}')`, order, event)
	n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
	count := func() (events int, status string) {
		n.scan(`SELECT (SELECT count(*) FROM watermill_platform_events WHERE uuid=$2::uuid::text AND payload->>'type'='order.conversion' AND payload#>>'{resource,id}'=($1::bigint)::text),
 (SELECT status FROM commerce.order_operation_receipts WHERE intent_key=$2)`, []any{order, event}, &events, &status)
		return
	}
	if events, status := count(); events != 0 || status != "pending" {
		t.Fatal("announced before payment", events, status)
	}
	settle := n.projection(checkout, uuid.New(), "settle_paid")
	n.send(settle, 200)
	n.send(settle, 200)
	if events, status := count(); events != 1 || status != "completed" {
		t.Fatal("conversion", events, status)
	}
}

func TestCompanyDepositRejectsProviderCommands(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, order := n.order(2)
	// A journaled command must still respect the order's offline terms.
	n.exec(`UPDATE commerce.orders SET payment_method='company_terms',
 business_purchase='{"location_id":"91","terms":30,"deposit_percent":20,"deposit_amount":"2.50","balance_amount":"10.00","deposit_received":true}'
 WHERE id=$1`, order)
	for _, operation := range []string{"prepare", "settle_paid", "release"} {
		n.send(n.projection(checkout, uuid.New(), operation), http.StatusServiceUnavailable)
	}
	if b, h, m, state, funds, version := n.stock(order); b != 5 || h != 0 || m != 0 || state != "pending" || funds != "unpaid" || version != 1 {
		t.Fatal("provider changed deposit order", b, h, m, state, funds, version)
	}
}

func TestLookupAndStaleCommandLeaveOrderUntouched(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, order := n.order(2)
	lookup := n.projection(checkout, uuid.New(), "prepare")
	lookup.ReadOnly = true
	n.send(lookup, 503)
	stale := lookup
	stale.ReadOnly = false
	stale.Order, stale.Version = order, 12
	n.send(stale, 503)
	if b, h, m, _, _, v := n.stock(order); b != 5 || h != 0 || m != 0 || v != 1 {
		t.Fatalf("stock %d held %d moves %d version %d", b, h, m, v)
	}
}

func TestLateSettlementPreservesNewerReservation(t *testing.T) {
	n := newNativeCheckout(t, 2)
	late, oldOrder := n.order(2)
	n.send(n.projection(late, uuid.New(), "prepare"), 200)
	n.exec(`UPDATE commerce.stock_holds SET expires_at=now()-interval '1 second' WHERE order_id=$1`, oldOrder)
	fresh, newOrder := n.order(2)
	n.send(n.projection(fresh, uuid.New(), "prepare"), 200)
	if w := n.send(n.projection(late, uuid.New(), "settle_paid"), 200); w.Stock != "stock_shortfall" {
		t.Fatalf("late settlement consumed another reservation: %+v", w)
	}
	if b, h, _, _, _, _ := n.stock(newOrder); b != 2 || h != 2 {
		t.Fatalf("new reservation has %d held against balance %d", h, b)
	}
}

func TestAbandonedPaymentKeepsManualAllocation(t *testing.T) {
	n := newNativeCheckout(t, 3)
	checkout, id := n.order(2)
	n.exec(`UPDATE commerce.orders SET source='admin',stock_state='reduced' WHERE id=$1`, id)
	n.exec(`UPDATE commerce.order_lines SET deducted_qty=2 WHERE order_id=$1`, id)
	for _, op := range []string{"prepare", "renew"} {
		if w := n.send(n.projection(checkout, uuid.New(), op), 200); w.Stock != "reserved" || w.Projection != "pending" {
			t.Fatalf("%s: %+v", op, w)
		}
	}
	release := n.projection(checkout, uuid.New(), "release")
	for range 2 {
		if w := n.send(release, 200); w.Stock != "released" || w.Projection != "cancelled" {
			t.Fatalf("release did not close the payment attempt: %+v", w)
		}
	}
	if balance, held, moves, state, funds, _ := n.stock(id); balance != 3 || held != 0 || moves != 0 || state != "failed" || funds != "unpaid" {
		t.Fatal(balance, held, moves, state, funds)
	}
	var stock string
	n.scan(`SELECT stock_state FROM commerce.orders WHERE id=$1`, []any{id}, &stock)
	if stock != "reduced" {
		t.Fatal(stock)
	}
}
