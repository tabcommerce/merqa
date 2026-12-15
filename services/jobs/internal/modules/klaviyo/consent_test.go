package klaviyo

import (
	"bytes"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"testing"
)

func fixture(t *testing.T) *Service {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	sealed, _ := key.Public().Seal([]byte("pk_test"))
	_, err := db.Exec(ctx, "INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES($1,'test',true,now())", sealed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(20,'buyer@example.test',false)")
	if err != nil {
		t.Fatal(err)
	}
	queue, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{DB: db, Key: key, Queue: queue, StoreID: store}
}
func event(s *Service, id string) []byte {
	return []byte(fmt.Sprintf(`{"origin":"platform","store_id":"%s","id":"%s","type":"customer.updated","time":"2026-12-10T00:00:00Z","resource":{"kind":"customer","id":"20"}}`, s.StoreID, id))
}
func TestNoMarketingEgressWithoutConsent(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	for i, consent := range []bool{false, true, false} {
		if _, err := s.DB.Exec(ctx, "UPDATE commerce.customers SET accepts_marketing=$1 WHERE id=20", consent); err != nil {
			t.Fatal(err)
		}
		if err := s.Consume(ctx, event(s, uuid.NewString())); err != nil {
			t.Fatal(err)
		}
		var live, dead int
		if err := s.DB.QueryRow(ctx, "SELECT count(*) FILTER(WHERE status='pending'),count(*) FILTER(WHERE status='dead') FROM klaviyo_deliveries").Scan(&live, &dead); err != nil {
			t.Fatal(err)
		}
		if live != []int{0, 1, 0}[i] || dead != []int{0, 0, 1}[i] {
			t.Fatalf("step %d: pending %d dead %d", i, live, dead)
		}
	}
}

func TestConfirmedGuestVisitorEnqueueAndWithdrawal(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	var sub int64
	if err := s.DB.QueryRow(ctx, "INSERT INTO marketing_subscriptions(email,confirmed_at) VALUES('guest@example.test',now()) RETURNING id").Scan(&sub); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	raw := []byte(fmt.Sprintf(`{"origin":"platform","store_id":"%s","id":"%s","type":"product.viewed","time":"2026-12-10T00:00:00Z","resource":{"kind":"subscribed_product","id":"88","parent_id":"%d"}}`, s.StoreID, id, sub))
	if err := s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	var email string
	var customer *int64
	if err := s.DB.QueryRow(ctx, "SELECT payload#>>'{data,attributes,profile,data,attributes,email}',customer_id FROM klaviyo_deliveries WHERE event_id=$1", id).Scan(&email, &customer); err != nil || customer != nil || email != "guest@example.test" {
		t.Fatal("wrong guest identity", err)
	}
	if _, err := s.DB.Exec(ctx, "DELETE FROM marketing_subscriptions WHERE id=$1", sub); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := s.DB.QueryRow(ctx, "SELECT status FROM klaviyo_deliveries WHERE event_id=$1", id).Scan(&status); err != nil || status != "dead" {
		t.Fatal("guest withdrawal", err)
	}
}

func TestProducerAdmissionAndBusReplayUseOriginalConsent(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	api := roletest.Committed(t, s.DB, "../../../../../db/roles/api.sql", "g6_pub_")
	publish := func(id string, topic string) ([]byte, error) {
		raw := bytes.Replace(event(s, id), []byte(`"origin":"platform"`), []byte(`"klaviyo_evaluated":true,"origin":"platform"`), 1)
		raw = bytes.Replace(raw, []byte("customer.updated"), []byte(topic), 1)
		return raw, pgx.BeginFunc(ctx, api, func(tx pgx.Tx) error { return s.EnqueueTx(ctx, tx, raw) })
	}
	suppressed, err := publish(uuid.NewString(), "customer.updated")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(ctx, "UPDATE commerce.customers SET accepts_marketing=true WHERE id=20"); err != nil {
		t.Fatal(err)
	}
	if err = s.Consume(ctx, suppressed); err != nil {
		t.Fatal(err)
	}
	raw, err := publish(uuid.NewString(), "customer.created")
	if err != nil {
		t.Fatal(err)
	}
	var rows, jobs int
	counts := func(wantRows, wantJobs int) {
		t.Helper()
		if err := s.DB.QueryRow(ctx, "SELECT (SELECT count(*) FROM klaviyo_deliveries),(SELECT count(*) FROM river_job WHERE kind='klaviyo')").Scan(&rows, &jobs); err != nil || rows != wantRows || jobs != wantJobs {
			t.Fatalf("rows %d jobs %d: %v", rows, jobs, err)
		}
	}
	counts(1, 0)
	if err = s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	counts(1, 1)
	if err = s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	counts(1, 1)
}

func TestVisitorProducerCanRecordGuestUsingStorefrontRole(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	var id int64
	if err := s.DB.QueryRow(ctx, "INSERT INTO marketing_subscriptions(email,confirmed_at) VALUES('visitor@example.test',now()) RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	sf := roletest.Committed(t, s.DB, "../../../../../db/roles/storefront.sql", "g6_visit_")
	eventID := uuid.NewString()
	raw := []byte(fmt.Sprintf(`{"origin":"platform","store_id":"%s","id":"%s","type":"cart.added","time":"2026-12-10T00:00:00Z","klaviyo_evaluated":true,"resource":{"kind":"subscribed_product","id":"2","parent_id":"%d"}}`, s.StoreID, eventID, id))
	if err := pgx.BeginFunc(ctx, sf, func(tx pgx.Tx) error { return s.EnqueueTx(ctx, tx, raw) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	var jobs int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM river_job WHERE kind='klaviyo'").Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("expected one job, got %d: %v", jobs, err)
	}
	if _, err := sf.Exec(ctx, "SELECT sealed_api_key FROM klaviyo_settings"); err == nil {
		t.Fatal("storefront can read Klaviyo credential")
	}
}
