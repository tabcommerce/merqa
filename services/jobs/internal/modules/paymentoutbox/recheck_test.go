package paymentoutbox

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"

	"tabcommerce.io/platform/pgtest"
)

// The payments-side version allocation is a separate ledger slice. Seed its
// confirmed refund and expected native version directly at the Jobs boundary.
func TestNativeRefundProjectionReplaysOnlyTheOriginalReceipt(t *testing.T) {
	db := pgtest.PristinePool(t)
	f := fixture{db}
	ctx := t.Context()
	store := pgtest.Store(t, db)
	cmd, receipt, checkout := uuid.New(), uuid.New(), uuid.New()
	ref := Args{StoreID: store, EventID: uuid.New()}
	wake := uuid.NewString()
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,currency,price_decimals,total_amount,refunded_total) VALUES(51,$1,'payment',7,'EUR',3,1.632,0.544)`, checkout)
	f.exec(t, `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(8,'Discount','automatic','active',now(),'{"version":1,"action":{"kind":"fixed","amount_minor":30}}')`)
	f.exec(t, `INSERT INTO commerce.order_lines(id,order_id,quantity,total_net) VALUES(83,51,3,1.632); INSERT INTO commerce.order_discount_allocations VALUES(83,8,30,0)`)
	f.exec(t, `INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1);
		INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
		INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(7,1,0);
		INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,total_net,deducted_qty) VALUES(84,51,7,1,0,1);
		INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor,is_gift) VALUES(84,8,50,true);
		INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder) VALUES(51,1,84,7,1,1,false)`)
	f.exec(t, `INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
		VALUES(51,gen_random_uuid(),'order.refund.request','completed',jsonb_build_object('Command',$1::uuid,'Restock',true))`, cmd)
	f.exec(t, `INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id) VALUES(51,100,gen_random_uuid()),(51,9,gen_random_uuid())`)
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale) VALUES($1,'native',$2,2,1,'test','test','account',1,'payment','EUR',1632,51,7,3)`, receipt, checkout.String())
	f.exec(t, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version) VALUES($1,$2,gen_random_uuid(),sha256('intent'),544,544,'{"83":{"quantity":1,"net":544,"taxes":{}},"84":{"quantity":1,"net":0,"taxes":{}}}','external','confirmed','bank',7)`, receipt, cmd)
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state,due_at,job_id,wake_hash) VALUES($1,$2,'payment.recheck','fact','working',now()+interval '60 seconds',4,sha256(convert_to($3,'UTF8'))) RETURNING digest`, ref.EventID, "refund:"+cmd.String(), wake).Scan(&ref.Digest); err != nil {
		t.Fatal(err)
	}
	var first checkoutwire.RefundWitness
	calls := 0
	cash := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e struct {
			Args
			Projection *checkoutwire.RefundWitness
		}
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		if e.Projection == nil || r.Header.Get("Authorization") != "Bearer "+wake || e.Args != ref {
			w.WriteHeader(403)
			return
		}
		v := *e.Projection
		if v.Command != cmd.String() || v.Order != 51 || v.PriorRefundsSHA256 != "a46049063f113f7ea60c202671b8ae663ad52a928a867444df8613f0e6257636" || v.Version != 8 || v.Refund <= 0 {
			t.Errorf("unexpected witness %+v", v)
		}
		calls++
		if calls == 1 {
			first = v
			w.WriteHeader(503)
			return
		}
		if v.Refund != first.Refund || v.ObservedVersion != 10 {
			t.Errorf("lost persisted witness %+v", v)
		}
		w.WriteHeader(204)
	}))
	defer cash.Close()
	drive, err := RecheckClient(strings.TrimPrefix(cash.URL, "http://"), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := drive(ctx, ref, uuid.NewString()); err == nil {
		t.Fatal("wrong wake accepted")
	}
	if err := drive(ctx, ref, wake); err == nil {
		t.Fatal("failed acknowledgement accepted")
	}
	f.exec(t, `UPDATE commerce.orders SET version=10`)
	if err := drive(ctx, ref, wake); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.stock_balances WHERE owner_id=7 AND quantity=1`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_lines WHERE id=84 AND deducted_qty=0`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_discount_allocations WHERE order_line_id=83 AND refunded_minor=10`)
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE id=51 AND refunded_total=1.088 AND funds_state='partially_refunded'`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1`, cmd)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_notes WHERE order_id=51 AND event_key=$1`, cmd.String())
}

// The hold is written at the version payments reserved for it and replays its first witness.
func TestNativeHoldConsumesVersionedWorkAndReplaysWitness(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	f := fixture{db}
	store := pgtest.Store(t, db)
	capture, checkout := uuid.New(), uuid.New()
	ref := Args{StoreID: store, EventID: uuid.New()}
	wake := uuid.NewString()
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,fulfillment_holds) VALUES(51,$1,'paid',8,ARRAY['manual_review','dispute'])`, checkout)
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor) VALUES($1,'native',$2,1,1,'test','test','account',1,'paid','EUR',1000)`, capture, checkout.String())
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body,state,due_at,job_id,wake_hash,hold_receipt,hold_required,hold_version) VALUES($1,'payment.recheck','hold:one','fact','working',now()+interval '1 minute',4,sha256(convert_to($2,'UTF8')),$3,false,7) RETURNING digest`, ref.EventID, wake, capture).Scan(&ref.Digest); err != nil {
		t.Fatal(err)
	}
	var attempts int
	cash := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e struct {
			Args
			Authorize bool `json:"authorize_hold_write"`
			Hold      *checkoutwire.HoldWitness
		}
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		if e.Args != ref || r.Header.Get("Authorization") != "Bearer "+wake {
			w.WriteHeader(403)
			return
		}
		if e.Authorize {
			next := uuid.NewString()
			if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET wake_hash=sha256(convert_to($2,'UTF8')) WHERE event_id=$1`, ref.EventID, next); err != nil {
				t.Error(err)
			}
			wake = next
			json.NewEncoder(w).Encode(checkoutwire.HoldPermit{Policy: "retain_dispute", Wake: next})
			return
		}
		if e.Hold == nil {
			// The order moved after the version was reserved. Only Payments
			// can reserve the new version. No write was witnessed.
			if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET hold_version=8 WHERE event_id=$1 AND hold_version=7`, ref.EventID); err != nil {
				t.Error(err)
			}
			w.WriteHeader(503)
			return
		}
		if e.Hold == nil || !e.Hold.Retained || e.Hold.Command != ref.EventID.String() || e.Hold.Version != 9 || strings.Join(e.Hold.Reasons, ",") != "dispute,manual_review" {
			t.Error("wrong hold witness", e.Hold)
		}
		attempts++
		if attempts == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer cash.Close()
	drive, err := RecheckClient(strings.TrimPrefix(cash.URL, "http://"), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := drive(ctx, ref, wake); err == nil {
		t.Fatal("stale version completed")
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.payment_outbox WHERE hold_version=8`)
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE id=51 AND version=8`)
	if err := drive(ctx, ref, wake); err == nil {
		t.Fatal("lost acknowledgement accepted")
	}
	if err := drive(ctx, ref, wake); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE version=9 AND fulfillment_holds=ARRAY['dispute','manual_review']`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_notes WHERE order_id=51 AND event_key=$1`, ref.EventID.String())
}
