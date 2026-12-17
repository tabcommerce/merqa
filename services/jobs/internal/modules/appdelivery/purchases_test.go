package appdelivery

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPurchaseDeliveryUsesOriginalFactsAndCanBeStopped(t *testing.T) {
	ctx := t.Context()
	w := newHooks(t)
	s := w.service(nil, true)
	const secret = "purchase_test_signing_secret_12345"
	const topic = "purchase_contract.renewed"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := w.db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE integration_tokens SET scopes='{purchase_contracts.read}';
 INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES(1,'main','USD');
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,1000,'standard','private terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status)
 SELECT 1,id,1,1,'{"street":"private"}','UTC',current_date,'09:00',4,'active' FROM commerce.purchase_plans;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'private','en',3599,0,3599 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id,checkout_id)
 SELECT id,2,now(),1,1,'paid',42,'private' FROM commerce.purchase_contracts`)
	webhook := w.webhook(w.endpoint.URL+"/purchase", secret, topic)
	other := w.webhook(w.endpoint.URL+"/other", secret, "subscription.changed")
	insert := func(kind string) (uuid.UUID, uuid.UUID) {
		t.Helper()
		var id, contract uuid.UUID
		err := w.db.QueryRow(ctx, `INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor,reason,created_at)
 SELECT id,2,2,$1,'payments','private',$2 FROM commerce.purchase_contracts RETURNING id,contract_id`, kind, w.clock).Scan(&id, &contract)
		if err != nil {
			t.Fatal(err)
		}
		return id, contract
	}
	sweep := func() {
		t.Helper()
		if err := s.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	event, contract := insert("renewed")
	sweep()
	if len(w.records(webhook, event)) > 0 {
		t.Fatal("queued while disabled")
	}
	exec("UPDATE commerce.purchase_settings SET extensions=true")
	ignored, _ := insert("authorized")
	sweep()
	sweep()
	if len(w.records(webhook, event)) != 1 || len(w.records(other, event)) != 0 || len(w.records(webhook, ignored)) != 0 {
		t.Fatal("incorrect fanout")
	}
	w.deliver(s)
	hits := w.received()
	expected := fmt.Sprintf(`{"id":"%s","version":1,"type":"%s","store_id":"%s","time":"%s","resource":{"id":"%s","version":2,"cycle":2,"order_id":42}}`, event, topic, w.store, w.clock.Format(time.RFC3339), contract)
	if len(hits) != 1 || string(hits[0].body) != expected || !verified(secret, w.clock, hits[0].body, hits[0].header.Get(HeaderSignature)) {
		t.Fatalf("unexpected purchase delivery: %v", hits)
	}
	next, _ := insert("renewed")
	raw, _ := json.Marshal(map[string]any{"id": next, "type": topic, "origin": "platform", "store_id": w.store, "resource": map[string]any{"kind": "purchase_contract", "id": uuid.New(), "order_id": 123}})
	if err := s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if got := w.records(webhook, next); len(got) != 1 || got[0].state != "pending" {
		t.Fatal(got)
	}
	exec("UPDATE commerce.purchase_settings SET extensions=false")
	w.deliver(s)
	if got := w.records(webhook, next); len(got) != 1 || got[0].state != "cancelled" || len(w.received()) != 1 {
		t.Fatal("sent after stop", got)
	}
	exec("UPDATE commerce.purchase_settings SET extensions=true,quarantined=true")
	held, _ := insert("renewed")
	sweep()
	if len(w.records(webhook, held)) > 0 {
		t.Fatal("queued in quarantine")
	}
}
