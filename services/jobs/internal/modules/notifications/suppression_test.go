package notifications

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// R1: order mail completes a purchase, so a complaint does not stop it; a permanent bounce does, and the
// receipt fails visibly with the reason, so the merchant can remove the address and send again.
func TestOrderMailFollowsTheSuppressionList(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, _ := sealedbox.GenerateKey()
	config, _ := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if _, err := db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, config); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,number,total_amount,currency,price_decimals,billing_address) VALUES(9,'R9',10,'EUR',2,'{"email":"Buyer@Example.test"}')`); err != nil {
		t.Fatal(err)
	}
	sent := 0
	svc := New(Deps{DB: db, Key: key, Sender: &email.Client{HTTP: &http.Client{Transport: mailFixture(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`)), Header: http.Header{}}, nil
	})}}})
	deliver := func() (string, string) {
		t.Helper()
		event := uuid.New()
		if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,order_id,template) VALUES($1,9,'customer_processing_order')`, event); err != nil {
			t.Fatal(err)
		}
		if err := svc.Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: event}}); err != nil {
			t.Fatal(err)
		}
		var state, reason string
		if err := db.QueryRow(ctx, `SELECT state,failure_reason FROM notification_deliveries WHERE event_id=$1`, event).Scan(&state, &reason); err != nil {
			t.Fatal(err)
		}
		return state, reason
	}
	if _, err := db.Exec(ctx, `INSERT INTO email_suppressions(address,reason) VALUES('buyer@example.test','complained')`); err != nil {
		t.Fatal(err)
	}
	if state, reason := deliver(); state != "accepted" || sent != 1 {
		t.Fatalf("a complaint stopped order mail: %s %s %d", state, reason, sent)
	}
	if _, err := db.Exec(ctx, `UPDATE email_suppressions SET reason='bounced'`); err != nil {
		t.Fatal(err)
	}
	if state, reason := deliver(); state != "failed" || reason != "recipient_suppressed" || sent != 1 {
		t.Fatalf("order mail went to a bounced address: %s %s %d", state, reason, sent)
	}
}
