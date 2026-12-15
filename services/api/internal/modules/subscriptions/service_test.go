package subscriptions

import (
	"errors"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/platform/pgtest"
)

func TestSubscriptionReadsNativeCustomerConsent(t *testing.T) {
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, peer := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	if _, err := peerDB.Exec(t.Context(), `INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(7,'other@example.test',true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES (7,'reader@example.test',NULL), (8,'member@example.test',true)`); err != nil {
		t.Fatal(err)
	}
	svc := New(db)
	for _, tc := range []Subscription{{ID: 7, Email: "reader@example.test", State: "unsubscribed"}, {ID: 8, Email: "member@example.test", State: "subscribed"}} {
		got, err := svc.Get(t.Context(), store, tc.ID)
		if err != nil || got != tc {
			t.Fatalf("customer %d: %+v %v", tc.ID, got, err)
		}
	}
	_, err := New(peerDB).Get(t.Context(), peer, 8)
	var absent *adminerr.Error
	if !errors.As(err, &absent) || absent.Status != 404 {
		t.Fatalf("missing customer: %v", err)
	}
}
