package purchases

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/sealedbox"
)

func TestPlanVersionsAndControls(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	svc := New(roletest.Committed(t, db, "../../../../../db/roles/api.sql", "purchadmin_"))
	if err := svc.Configure(ctx, Switches{Charging: true}); err != ErrConflict {
		t.Fatalf("enabled without capability: %v", err)
	}
	w, err := svc.Workspace(ctx, 0)
	if err != nil || w.Settings.Enrolling || w.Settings.Charging || w.Settings.Extensions || w.Settings.Notices {
		t.Fatal(w, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,regular_price,manage_stock,sku) VALUES (801,'Food','food','active','simple',39.99,true,'FOOD')`); err != nil {
		t.Fatal(err)
	}
	p := Plan{ProductID: 801, Market: "US", Currency: "USD", Weeks: 4, Discount: 1000, Shipping: "standard", Terms: "Test replenishment", Enrolling: true}
	first, err := svc.Publish(ctx, p)
	if err != nil || first.ID == uuid.Nil || first.Version != 1 {
		t.Fatal(first, err)
	}
	first.Discount = 1500
	first.Enrolling = false
	second, err := svc.Publish(ctx, first)
	if err != nil || second.Version != 2 {
		t.Fatal(second, err)
	}
	if _, err := svc.Publish(ctx, first); err == nil {
		t.Fatal("stale update")
	}
	var old int
	if err := db.QueryRow(ctx, "SELECT discount_bps FROM commerce.purchase_plan_versions WHERE plan_id=$1 AND version=1", first.ID).Scan(&old); err != nil || old != 1000 {
		t.Fatal(old, err)
	}
	if err := svc.Stop(ctx, uuid.New(), uuid.New(), 1, "cancel", " "); err == nil {
		t.Fatal("empty reason accepted")
	}

	var id uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status,next_due_at)
 VALUES(78,$1,1,2,'{}','UTC',current_date,'09:00',4,'active',now()+interval '3 days') RETURNING id`, first.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'private','en',3599,500,8000 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id,quote)
 SELECT id,1,now()-interval '40 days',1,1,'paid',101,jsonb_build_object('first_due_at',now()-interval '12 days','second_due_at',now()+interval '16 days') FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor) SELECT id,1,1,'activated','payments' FROM commerce.purchase_contracts`); err != nil {
		t.Fatal(err)
	}
	w, err = svc.Workspace(ctx, 0)
	if err != nil || len(w.Forecast) != 1 || w.Forecast[0].ShortSeven != 2 || w.Forecast[0].FourWeeks != 2 || len(w.Cohorts) != 2 || w.Cohorts[0].Mature != 1 || w.Cohorts[1].Observing != 1 {
		t.Fatal(w, err)
	}
	if _, err = svc.Read(ctx, id); err != ErrConflict {
		t.Fatalf("extensions were disabled: %v", err)
	}
	if err = svc.Configure(ctx, Switches{Extensions: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Read(ctx, id); err != nil || len(got.Orders) != 1 || got.Orders[0] != 101 {
		t.Fatal(got, err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.purchase_settings SET charging=true;
 UPDATE commerce.purchase_contracts SET next_due_at=now()-interval '1 minute';
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id)
 SELECT id,2,next_due_at,1,1,'pending',102 FROM commerce.purchase_contracts`); err != nil {
		t.Fatal(err)
	}
	if err = svc.Configure(ctx, Switches{}); err != nil {
		t.Fatal(err)
	}
	w, err = svc.Workspace(ctx, 0)
	if err != nil || len(w.Forecast) != 0 || w.Contracts[0].CycleStatus != "blocked" || w.Contracts[0].Reason != "charging_stopped" {
		t.Fatal(w, err)
	}
	if err = svc.Stop(ctx, uuid.New(), id, 1, "pause", "stale"); err != ErrConflict {
		t.Fatalf("stale stop: %v", err)
	}
	if err = svc.Stop(ctx, uuid.New(), id, 2, "cancel", "customer request"); err != nil {
		t.Fatal(err)
	}
	w, err = svc.Workspace(ctx, 0)
	if err != nil || w.Contracts[0].Status != "cancelled" || w.Cohorts[0].Mature != 1 || w.Cohorts[0].Fulfilled != 0 {
		t.Fatal(w, err)
	}
}

func TestPurchaseReadinessAndEmergencyStop(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	k, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := k.Public().Seal([]byte(`{"provider":"resend","from":"orders@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,revision,verified_revision) VALUES($1,2,1)
 ON CONFLICT(singleton) DO UPDATE SET sealed_config=excluded.sealed_config,revision=2,verified_revision=1`, sealed); err != nil {
		t.Fatal(err)
	}
	ready := true
	svc := New(roletest.Committed(t, db, "../../../../../db/roles/api.sql", "purchaseowner_")).WithReadiness(k, func(context.Context) ([]string, error) {
		if !ready {
			return nil, errors.New("payment service offline")
		}
		return nil, nil
	})
	all := Switches{Charging: true, Enrolling: true, Notices: true}
	if err := svc.Configure(ctx, all); err != ErrConflict {
		t.Fatalf("unverified mail enabled: %v", err)
	}
	if _, err = db.Exec(ctx, `UPDATE notification_settings SET verified_revision=revision`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Configure(ctx, all); err != nil {
		t.Fatal(err)
	}
	ready = false
	if err := svc.Configure(ctx, Switches{Notices: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Configure(ctx, all); err != ErrConflict {
		t.Fatalf("reopened with provider offline: %v", err)
	}
}

func TestPlanTermsByLanguage(t *testing.T) {
	ctx := t.Context()
	db, svc := purchaseHistory(t)
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets,fx) VALUES('[{"id":"us","languages":["en_US","fr_FR"]}]','{}')`); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Workspace(ctx, 0)
	if err != nil || len(w.Plans) != 1 {
		t.Fatal(w.Plans, err)
	}
	original := w.Plans[0]
	for _, invalid := range []map[string]string{
		{"fr_FR": "  "}, {"en_CA": "Not a market language"}, {"fr_FR": strings.Repeat("x", 8193)},
	} {
		original.TermsTranslations = invalid
		if _, err := svc.Publish(ctx, original); err != ErrConflict {
			t.Fatalf("invalid translation accepted: %v", err)
		}
	}
	original.TermsTranslations = map[string]string{"fr_FR": "Livraison toutes les quatre semaines"}
	first, err := svc.Publish(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	first.TermsTranslations = nil
	updated, err := svc.Publish(ctx, first)
	if err != nil || updated.TermsTranslations["fr_FR"] != original.TermsTranslations["fr_FR"] {
		t.Fatal("an unrelated edit discarded translations", err, updated)
	}
	w, err = svc.Workspace(ctx, 0)
	if err != nil || w.Plans[0].TermsTranslations["fr_FR"] != original.TermsTranslations["fr_FR"] {
		t.Fatal("missing saved translation", err)
	}
	updated.TermsTranslations = map[string]string{}
	cleared, err := svc.Publish(ctx, updated)
	if err != nil || len(cleared.TermsTranslations) != 0 {
		t.Fatal("failed to clear", err)
	}
	cleared.TermsTranslations = original.TermsTranslations
	retranslated, err := svc.Publish(ctx, cleared)
	if err != nil {
		t.Fatal(err)
	}
	retranslated.Terms = "New delivery terms"
	retranslated.TermsTranslations = nil
	changed, err := svc.Publish(ctx, retranslated)
	if err != nil || len(changed.TermsTranslations) != 0 {
		t.Fatal("unreviewed translation applied to changed source", err)
	}
	var preserved string
	if err := db.QueryRow(ctx, `SELECT terms_translations->>'fr_FR' FROM commerce.purchase_plan_versions WHERE plan_id=$1 AND version=$2`, first.ID, first.Version).Scan(&preserved); err != nil || preserved != original.TermsTranslations["fr_FR"] {
		t.Fatal("changed a previous version", err)
	}
}

func TestForecastSubtractsPermanentHoldsFromSharedStock(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	svc := New(roletest.Committed(t, db, "../../../../../db/roles/api.sql", "purchadmin_"))
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,manage_stock) VALUES (801,'Food','food','active','variable',true);
 INSERT INTO commerce.product_variants(id,product_id,status,manage_stock,regular_price) VALUES (802,801,'publish',true,39.99);
 INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(1,1,true),(2,2,false);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(801);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(801,1,4),(801,2,20);
 INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES(801,1,2,NULL),(801,1,1,now()+interval '1 day'),(801,1,1,now()-interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Publish(ctx, Plan{ProductID: 801, VariantID: 802, Market: "US", Currency: "USD", Weeks: 4, Discount: 1000, Shipping: "standard", Terms: "Test replenishment", Enrolling: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status,next_due_at)
 VALUES(78,$1,1,2,'{}','UTC',current_date,'09:00',4,'active',now()+interval '3 days')`, p.ID); err != nil {
		t.Fatal(err)
	}
	// Replenishment follows a variant switched from its own stock to its parent's.
	if _, err = db.Exec(ctx, "UPDATE commerce.product_variants SET manage_stock=false WHERE id=802"); err != nil {
		t.Fatal(err)
	}
	w, err := svc.Workspace(ctx, 0)
	if err != nil || len(w.Forecast) != 1 || w.Forecast[0].Available != 1 || w.Forecast[0].ShortSeven != 1 {
		t.Fatal(w.Forecast, err)
	}
}
