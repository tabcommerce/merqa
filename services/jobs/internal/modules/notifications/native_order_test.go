package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/themeproto/client"
)

func TestNativeOrderEventsDeliverOnce(t *testing.T) {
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

	if _, err = db.Exec(ctx, `INSERT INTO commerce.orders(id,number,total_amount,currency,price_decimals,locale,billing_address) VALUES(9,'R9',1234.56,'EUR',2,'de_DE','{"email":"buyer@example.test","address_1":"Markt 1","postcode":"10115","city":"Berlin","country":"DE"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.order_refunds(id,order_id,amount) VALUES(3,9,10.25)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"primary":true,"languages":["zh-CN"]}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `WITH p AS (INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Shirt','shirt','active','simple') RETURNING id),
 l AS (INSERT INTO commerce.order_lines(id,order_id,product_id,title,quantity,total_net) SELECT 31,9,id,'Shirt',2,1234.56 FROM p)
 INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'product',id,'','de_DE','title','Hemd',repeat('a',64),gen_random_uuid() FROM p`, store); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES('shop.example.test','platform',true);
 UPDATE commerce.orders SET order_key='digital-receipt',order_state='processing',funds_state='paid',paid_at=now() WHERE id=9;
 INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'guide.pdf',3,repeat('0',64));
 INSERT INTO commerce.download_grants(line_id,file_id) SELECT 31,id FROM commerce.digital_files`); err != nil {
		t.Fatal(err)
	}
	var recipients []string
	var html string
	svc := New(Deps{DB: db, Queue: queue, Key: key, Sender: &email.Client{HTTP: &http.Client{Transport: mailFixture(func(r *http.Request) (*http.Response, error) {
		var mail struct {
			To            []string
			Subject, HTML string
		}
		if err := json.NewDecoder(r.Body).Decode(&mail); err != nil || len(mail.To) != 1 {
			t.Fatal(mail, err)
		}
		html = mail.HTML
		recipients = append(recipients, mail.To[0])
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`)), Header: http.Header{}}, nil
	})}}})
	for _, tc := range []struct{ topic, template, to string }{
		{"order.created", "new_order", "owner@example.test"},
		{"order.paid", "customer_processing_order", "buyer@example.test"},
		{"order.refunded", "customer_refunded_order", "buyer@example.test"},
		{"shipment.created", "customer_fulfillment_created", "buyer@example.test"},
	} {
		event := uuid.New()
		if tc.topic == "shipment.created" {
			if _, err = db.Exec(ctx, `WITH f AS (INSERT INTO commerce.order_fulfillments(id,order_id,tracking_number,notify_customer) VALUES($1,9,'TRACK-9',true) RETURNING id)
            INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity) SELECT 9,id,31,1,1 FROM f`, event); err != nil {
				t.Fatal(err)
			}
		}
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			switch tc.topic {
			case "order.refunded":
				return platformevents.PublishRefund(ctx, tx, 9, 3)
			case "shipment.created":
				return platformevents.PublishShipment(ctx, tx, 9, event)
			default:
				return platformevents.Publish(ctx, tx, tc.topic, 0, 9)
			}
		}); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		if err := db.QueryRow(ctx, `SELECT payload FROM watermill_platform_events WHERE payload->>'type'=$1`, tc.topic).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := svc.Consume(ctx, raw); err != nil {
				t.Fatal(err)
			}
		}
		var jobs int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM river_job j JOIN notification_deliveries d ON d.event_id::text=j.args->>'event_id' WHERE d.template=$1`, tc.template).Scan(&jobs); err != nil || jobs != 1 {
			t.Fatalf("%s queued %d jobs: %v", tc.topic, jobs, err)
		}
		var id uuid.UUID
		if err := db.QueryRow(ctx, `SELECT event_id FROM notification_deliveries WHERE template=$1 AND order_id=9`, tc.template).Scan(&id); err != nil {
			t.Fatalf("%s: %v", tc.topic, err)
		}
		recipients = nil
		if tc.topic == "order.paid" {
			failed := client.WithExecutor(ctx, func(context.Context, string, func() ([]byte, error)) ([]byte, error) {
				return nil, errors.New("worker unavailable")
			})
			err := svc.Work(failed, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: id}})
			if err == nil || len(recipients) != 0 {
				t.Fatalf("render failure: %v, recipients %v", err, recipients)
			}
		}
		for range 2 {
			if err := svc.Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: id}}); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(html, "https://shop.example.test/checkouts/thank-you?key=digital-receipt") != (tc.topic == "order.paid") {
			t.Fatalf("wrong download audience: %s", tc.topic)
		}
		if tc.topic == "order.paid" && (!strings.Contains(html, "10115 Berlin") || !strings.Contains(html, "1.234,56") || !strings.Contains(html, "€")) {
			t.Fatal("missing localized order total or address")
		}
		// The shopper ordered in German; the team reads the store's main language. The goods follow the letter.
		language, goods := "de", "Hemd"
		if tc.template == "new_order" {
			language, goods = "zh", "Shirt"
		}
		if !strings.Contains(html, `<html lang="`+language+`">`) {
			t.Errorf("%s is not written in %s", tc.template, language)
		}
		if !strings.Contains(html, goods) {
			t.Errorf("%s does not name its goods %s", tc.template, goods)
		}
		if tc.topic == "order.refunded" && !strings.Contains(html, "10,25") || tc.topic == "shipment.created" && !strings.Contains(html, "TRACK-9") {
			t.Fatalf("%s missing event context", tc.topic)
		}
		if tc.topic != "order.created" {
			var copies int
			err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.order_notes WHERE order_id=9 AND NOT customer_visible AND email_meta->>'template'=$1 AND email_meta->'to'->>0=$2 AND email_html=$3`, tc.template, tc.to, html).Scan(&copies)
			if err != nil || copies != 1 {
				t.Errorf("%s: want one private copy, got %d: %v", tc.template, copies, err)
			}
		}
		if len(recipients) != 1 || recipients[0] != tc.to {
			t.Fatalf("%s sent to %v", tc.topic, recipients)
		}
	}
}

// A language without a letter falls back to the store's main language, and the goods with it.
func TestOrderEmailFallsBackToTheStoresLanguage(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	config, err := key.Public().Seal([]byte(`{"provider":"resend","from":"store@example.test","api_key":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	event := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, []any{config}},
		{`INSERT INTO store_markets(markets) VALUES('[{"primary":true,"languages":["de_DE","hu_HU"]}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`, nil},
		{`INSERT INTO commerce.orders(id,number,total_amount,currency,price_decimals,locale,billing_address) VALUES(9,'R9',10,'EUR',2,'hu_HU','{"email":"buyer@example.test"}')`, nil},
		{`WITH p AS (INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Hemd','hemd','active','simple') RETURNING id),
 l AS (INSERT INTO commerce.order_lines(id,order_id,product_id,title,quantity,total_net) SELECT 31,9,id,'Hemd',1,10 FROM p)
 INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'product',id,'','hu_HU','title','Ing',repeat('a',64),gen_random_uuid() FROM p`, []any{store}},
		{`INSERT INTO notification_deliveries(event_id,order_id,template) VALUES($1,9,'customer_processing_order')`, []any{event}},
	} {
		if _, err := db.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	var html string
	svc := New(Deps{DB: db, Key: key, Sender: &email.Client{HTTP: &http.Client{Transport: mailFixture(func(r *http.Request) (*http.Response, error) {
		var mail struct{ HTML string }
		if err := json.NewDecoder(r.Body).Decode(&mail); err != nil {
			t.Fatal(err)
		}
		html = mail.HTML
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"accepted"}`)), Header: http.Header{}}, nil
	})}}})
	if err := svc.Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: event}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, `<html lang="de">`) || !strings.Contains(html, "Hemd") || strings.Contains(html, "Ing<") {
		t.Fatal("the fallback letter is not wholly in the store's language")
	}
}

func TestDisabledOrderConfirmationSkipsDelivery(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	event := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id) VALUES(9);
 INSERT INTO notification_templates(key,enabled,subject,html) VALUES('customer_processing_order',false,'test','test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,order_id,template) VALUES($1,9,'customer_processing_order')`, event); err != nil {
		t.Fatal(err)
	}
	if err := New(Deps{DB: db}).Work(ctx, &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: event}}); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := db.QueryRow(ctx, `SELECT failure_reason FROM notification_deliveries WHERE event_id=$1 AND state='skipped' AND accepted_at IS NULL`, event).Scan(&reason); err != nil || reason != "disabled" {
		t.Fatalf("disabled confirmation: %s %v", reason, err)
	}
}

func TestRefundNoticeUsesRunningTotal(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,total_amount,price_decimals,refunded_total) VALUES(44,168,2,168);
 INSERT INTO commerce.order_refunds(id,order_id,amount) VALUES(17,44,56),(18,44,112)`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]sqlc.NativeNotificationRefundRow{17: {Amount: "56.00", Cumulative: "56.00", Partial: true}, 18: {Amount: "112.00", Cumulative: "168.00"}} {
		notice, err := sqlc.New(db).NativeNotificationRefund(ctx, sqlc.NativeNotificationRefundParams{OrderID: 44, RefundID: id})
		if err != nil || notice != want {
			t.Fatalf("refund %d: %+v %v", id, notice, err)
		}
	}
}
