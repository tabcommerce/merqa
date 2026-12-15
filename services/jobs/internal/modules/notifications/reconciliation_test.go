package notifications

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"io"
	"net/http"
	"strings"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"testing"
)

type mailFixture func(*http.Request) (*http.Response, error)

func (f mailFixture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestReconciliationMailReachesStoreOwnerOnce(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	queue, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	config, err := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, config); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `WITH owner AS(INSERT INTO users(email,name,password_hash) VALUES ('owner@example.test','Owner','test') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM owner`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.payment_reconciliation_findings(provider,mode,merchant,provider_txn_id,kind,occurred_at) VALUES ('paypal','test','a','capture','missing_in_ledger',now())`); err != nil {
		t.Fatal(err)
	}
	sent := 0
	svc := New(Deps{DB: db, Queue: queue, Key: key, Sender: &email.Client{HTTP: &http.Client{Transport: mailFixture(func(r *http.Request) (*http.Response, error) {
		sent++
		var mail struct {
			To      []string
			Subject string
		}
		if err := json.NewDecoder(r.Body).Decode(&mail); err != nil || len(mail.To) != 1 || mail.To[0] != "owner@example.test" || mail.Subject != "Payment reconciliation finding" {
			t.Error(mail, err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`)), Header: http.Header{}}, nil
	})}}})
	for range 2 {
		if _, err = svc.QueueReconciliationMail(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var event uuid.UUID
	if err = db.QueryRow(ctx, `SELECT event_id FROM notification_deliveries WHERE template='payment_reconciliation_finding'`).Scan(&event); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = svc.Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: event}}); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatal("deliveries", sent)
	}
}

func TestUnmatchedWithdrawalSendsConfirmationOnce(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	queue, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	config, err := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, config); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `WITH owner AS(INSERT INTO users(email,name,password_hash) VALUES ('owner@example.test','Owner','test') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM owner`); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO commerce.withdrawal_receipts(request_key,intent,statement,locale,market,matched,customer_event,merchant_event) VALUES('key','digest','{"name":"Buyer","email":"buyer@example.test","order_reference":"R-123","part":"Blue shirt"}','en_US','us',false,$1,gen_random_uuid())`, id); err != nil {
		t.Fatal(err)
	}
	sent := 0
	svc := New(Deps{DB: db, Queue: queue, Key: key, Sender: &email.Client{HTTP: &http.Client{Transport: mailFixture(func(r *http.Request) (*http.Response, error) {
		sent++
		var mail struct {
			To            []string
			Subject, HTML string
		}
		if err := json.NewDecoder(r.Body).Decode(&mail); err != nil || len(mail.To) != 1 || mail.To[0] != "buyer@example.test" || !strings.Contains(mail.HTML, "R-123") || !strings.Contains(mail.HTML, "Blue shirt") {
			t.Error(mail, err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`)), Header: http.Header{}}, nil
	})}}})
	raw, _ := json.Marshal(map[string]any{"id": id, "store_id": store, "type": "email.requested", "resource": map[string]string{"kind": "withdrawal", "id": "1"}, "changes": map[string]string{"template": "customer_withdrawal"}})
	for range 2 {
		if err := svc.Consume(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err = svc.Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: id}}); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatal("deliveries", sent)
	}
}
