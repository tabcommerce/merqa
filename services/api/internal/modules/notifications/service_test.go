package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestNotificationSettings(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	key, _ := sealedbox.GenerateKey()
	s := New(Deps{DB: db, Key: key})
	ctx := context.Background()
	cfg := email.Config{Provider: "resend", From: "shop@example.test", APIKey: "secret-test"}
	saved, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.APIKey != "" || !saved.HasAPIKey || saved.Revision != 1 {
		t.Fatal("secret exposed or revision missing")
	}
	if _, err = s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update accepted: %v", err)
	}
	peerDeps := s.deps
	peerDeps.DB = peerDB
	peer := New(peerDeps)
	read, err := peer.Settings(ctx, other)
	if err != nil || read.Config.Provider != "" || read.HasAPIKey || read.Verified {
		t.Fatal("settings crossed stores")
	}
	if saved.Verified {
		t.Fatal("a saved provider is unverified until a test is accepted")
	}
	cfg.APIKey = ""
	if _, err = s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg, Revision: 1}); err != nil {
		t.Fatal("omitted secret was lost", err)
	}
	template, _ := domain.Default("customer_processing_order")
	template.Subject = "Hello {{ customer.first_name }}"
	if _, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: template}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: template}); !errors.Is(err, ErrConflict) {
		t.Fatal("template stale write accepted", err)
	}
	rendered, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: template})
	if err != nil || rendered.Subject != "Hello Alex" {
		t.Fatal(rendered, err)
	}
}

func TestRetryOnlyConfirmedFailure(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	s := New(Deps{DB: db})
	for _, state := range []string{"failed", "unknown"} {
		id := uuid.New()
		if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider)VALUES($1,'customer_code',$2,'smtp')`, id, state); err != nil {
			t.Fatal(err)
		}
		err := s.Resolve(ctx, store, id, "pending")
		if state == "unknown" {
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("uncertain delivery retry = %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err = db.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE args->>'event_id'=$1 AND state='available'`, id.String()).Scan(&count); err != nil || count != 1 {
			t.Fatal(count, err)
		}
		if err = s.Resolve(ctx, store, id, "pending"); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate retry = %v", err)
		}
		_, _ = db.Exec(ctx, `DELETE FROM river_job WHERE args->>'event_id'=$1`, id.String())
	}
}

func TestResolveTerminalDoesNotEnqueueJob(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	s := New(Deps{DB: db})
	for _, target := range []string{"accepted", "skipped"} {
		id := uuid.New()
		if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider)VALUES($1,'customer_code','unknown','smtp')`, id); err != nil {
			t.Fatal(err)
		}
		if err := s.Resolve(ctx, store, id, target); err != nil {
			t.Fatalf("resolve %s: %v", target, err)
		}
		var count int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE args->>'event_id'=$1`, id.String()).Scan(&count); err != nil || count != 0 {
			t.Fatalf("resolve %s enqueued %d jobs (err=%v), want 0", target, count, err)
		}
	}
}

type fakeSender struct{ sent []email.Message }

func (f *fakeSender) Send(_ context.Context, _ email.Config, m email.Message) (email.Result, error) {
	f.sent = append(f.sent, m)
	return email.Result{Status: "accepted", ID: "re_1"}, nil
}

// storeOrder writes one of the store's own orders, as the checkout leaves it, with one line.
func storeOrder(t *testing.T, db *pgxpool.Pool, store uuid.UUID, id int64, number, firstName string, created time.Time) {
	t.Helper()
	billing, _ := json.Marshal(map[string]string{"first_name": firstName, "last_name": "Novak", "email": "buyer@example.test"})
	if _, err := db.Exec(context.Background(), `INSERT INTO commerce.orders(id,number,currency,price_decimals,total_amount,subtotal_amount,payment_method_title,billing_address,created_at) VALUES($1,$2,'EUR',2,24.5,20,'Card',$3,$4)`, id, number, billing, created); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(context.Background(), `INSERT INTO commerce.order_lines(order_id,title,variant_title,quantity,total_net) VALUES($1,'Mug','Red',2,20)`, id); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewFormatsLiveOrderAddresses(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	if _, err := db.Exec(ctx, `UPDATE commerce.orders SET locale='de_DE',
		shipping_address='{"address_1":"Markt 1","postcode":"10115","city":"Berlin","country":"DE"}' WHERE id=8297`); err != nil {
		t.Fatal(err)
	}
	draft := domain.EmailTemplate{Key: "customer_processing_order", Subject: "Order",
		HTML: "{{ order.billing_address }}|{{ order.shipping_address }}"}
	got, err := New(Deps{DB: db}).Preview(ctx, store, PreviewInput{EmailTemplate: draft, OrderID: "8297"})
	if err != nil || got.HTML != "Jana Novak|Markt 1\n10115 Berlin\nDeutschland" {
		t.Fatalf("preview addresses %q, err %v", got.HTML, err)
	}
}

// A preview and a test email read their context from the store's own rows, with no connection to any
// other system: the shop, and the chosen order's variables as a delivery of it gets them. An order email
// without a chosen order uses the store's latest; a store without orders shows sample data; an order the
// store does not hold is refused.
func TestMailContextReadsTheStoresOwnOrders(t *testing.T) {
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	ctx := t.Context()
	s := New(Deps{DB: db})
	var connections int
	if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("the stores must have no connection: %d %v", connections, err)
	}
	if _, err := db.Exec(ctx, `UPDATE stores SET name='Atelier' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	draft := domain.EmailTemplate{Key: "customer_processing_order", Enabled: true, Subject: "{{ shop.name }}: order {{ order.number }} for {{ customer.first_name }}",
		HTML: "<p>{{ order.total_formatted }} {{ order.payment_method }}</p>{% for item in order.items %}<p>{{ item.quantity }} x {{ item.name }} ({{ item.variant }}) {{ item.total_formatted }}</p>{% endfor %}"}
	preview := func(order string) (RenderedEmail, error) {
		return s.Preview(ctx, store, PreviewInput{EmailTemplate: draft, OrderID: order})
	}
	if got, err := preview(""); err != nil || got.Subject != "Atelier: order 1001 for Alex" {
		t.Fatalf("a store without orders previews the sample order under its own name: %+v %v", got, err)
	}
	now := time.Now()
	storeOrder(t, db, store, 8297, "8259", "Jana", now.Add(-time.Hour))
	storeOrder(t, db, store, 8298, "8260", "Petr", now)
	storeOrder(t, peerDB, other, 9000, "9000", "Theirs", now.Add(time.Hour))
	if got, err := preview(""); err != nil || got.Subject != "Atelier: order 8260 for Petr" {
		t.Fatalf("the latest order: %+v %v", got, err)
	}
	got, err := preview("8297")
	if err != nil || got.Subject != "Atelier: order 8259 for Jana" || !strings.Contains(got.HTML, "€24.50 Card") || !strings.Contains(got.HTML, "2 x Mug (Red) €20.00") {
		t.Fatalf("the chosen order: %+v %v", got, err)
	}
	for _, missing := range []string{"9000", "404", "0", "99999999999999999999"} {
		if _, err := preview(missing); !errors.Is(err, ErrNoOrder) {
			t.Errorf("order %s of another store or of none: %v", missing, err)
		}
	}
	if _, err := preview("12 OR 1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a malformed order id: %v", err)
	}
	// An email that is not about an order takes the shop alone.
	contact, _ := domain.Default("contact")
	contact.Subject = "{{ shop.name }}"
	if got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: contact, OrderID: "8297"}); err != nil || got.Subject != "Atelier" {
		t.Fatalf("a non-order email with an order: %+v %v", got, err)
	}
	invoice, err := s.InvoicePreview(ctx, store, 8297, "Thank you, Jana", "")
	if err != nil || !strings.Contains(invoice.HTML, "Thank you, Jana") || !strings.Contains(invoice.Subject+invoice.HTML, "8259") {
		t.Fatalf("invoice preview: %+v %v", invoice, err)
	}
	if _, err := s.InvoicePreview(ctx, store, 9000, "", ""); !errors.Is(err, ErrNoOrder) {
		t.Fatalf("invoice preview of another store's order: %v", err)
	}
}

// A customer's letter names the goods in the language the order was placed in and the team's in the
// store's, as their deliveries do; the invoice is the one that order gets.
func TestMailContextFollowsTheOrdersLanguage(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db})
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"id":"us","primary":true,"languages":["en_US","de_DE"]}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `WITH p AS (INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Mug','mug','active','simple') RETURNING id),
 o AS (UPDATE commerce.orders SET locale='de_DE'), l AS (UPDATE commerce.order_lines SET product_id=(SELECT id FROM p))
 INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'product',id,'','de_DE','title','Becher',repeat('a',64),gen_random_uuid() FROM p`, store); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"customer_processing_order": "Becher", "new_order": "Mug"} {
		draft := domain.EmailTemplate{Key: key, Enabled: true, Subject: "x", HTML: "{% for item in order.items %}{{ item.name }}{% endfor %}"}
		if got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: draft, OrderID: "8297"}); err != nil || got.HTML != want {
			t.Errorf("%s: %q %v", key, got.HTML, err)
		}
	}
	if got, err := s.InvoicePreview(ctx, store, 8297, "", ""); err != nil || !strings.Contains(got.HTML, `<html lang="de">`) || !strings.Contains(got.HTML, "Becher") {
		t.Errorf("invoice is not German: %v", err)
	}
}

// A test email is the draft rendered with the chosen order's live context, sent at once through the
// store's provider to the one typed address, and leaves no delivery behind.
func TestSendTest(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now().Add(-time.Hour))
	sender := &fakeSender{}
	s := New(Deps{DB: db, Key: key, Sender: sender})
	ctx := context.Background()
	draft := domain.EmailTemplate{Key: "customer_processing_order", Enabled: true, Subject: "Order {{ order.number }} for {{ customer.first_name }}", HTML: "<p>{{ order.admin_url }}</p>"}

	// No provider saved: nothing to send through.
	if _, err := s.SendTest(ctx, store, "https://admin.test", TestInput{EmailTemplate: draft, To: "me@example.test", OrderID: "8297"}); !errors.Is(err, ErrProviderRequired) || len(sender.sent) != 0 {
		t.Fatalf("test without a provider: %v", err)
	}

	// A configured provider sends it from the API, with a one-off key.
	if _, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: email.Config{Provider: "resend", From: "Shop <hello@example.test>", APIKey: "re_test"}}); err != nil {
		t.Fatal(err)
	}
	out, err := s.SendTest(ctx, store, "https://admin.test", TestInput{EmailTemplate: draft, To: "me@example.test", OrderID: "8297"})
	if err != nil || out.Status != "accepted" || out.Provider != "resend" || len(sender.sent) != 1 {
		t.Fatalf("resend test: %+v %v", out, err)
	}
	m := sender.sent[0]
	if len(m.To) != 1 || m.To[0] != "me@example.test" || m.From != "Shop <hello@example.test>" || !strings.HasPrefix(m.Key, "test/") || m.Subject != "[Test] Order 8259 for Jana" || !strings.Contains(m.HTML, "https://admin.test/orders/8297") {
		t.Fatalf("message %+v", m)
	}
	storeOrder(t, db, store, 8300, "8262", "Petr", time.Now())
	if _, err = s.SendTest(ctx, store, "", TestInput{EmailTemplate: draft, To: "me@example.test"}); err != nil || len(sender.sent) != 2 || sender.sent[1].Subject != "[Test] Order 8262 for Petr" {
		t.Fatalf("an order email without an order uses the latest: %+v %v", sender.sent, err)
	}
	if _, err = s.SendTest(ctx, store, "", TestInput{EmailTemplate: draft, To: "me@example.test", OrderID: "404"}); !errors.Is(err, ErrNoOrder) || len(sender.sent) != 2 {
		t.Fatalf("a test for an order the store does not hold: %v", err)
	}
	sender.sent = sender.sent[:1]

	for _, bad := range []TestInput{
		{EmailTemplate: draft, To: "a@example.test, b@example.test"},
		{EmailTemplate: draft, To: "not an address"},
		{EmailTemplate: draft, To: "me@example.test\r\nBcc: x@example.test"},
		{EmailTemplate: draft, To: "me@example.test", OrderID: "12 OR 1"},
		{EmailTemplate: domain.EmailTemplate{Key: "x", Subject: "{% if %}", HTML: "x"}, To: "me@example.test"},
	} {
		if _, err := s.SendTest(ctx, store, "", bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad.To, err)
		}
	}
	if len(sender.sent) != 1 {
		t.Fatal("a refused test was sent")
	}
	if rows, err := s.Deliveries(ctx, store, false); err != nil || len(rows) != 0 {
		t.Fatalf("test sends are answered in place, never listed: %v %v", rows, err)
	}

	// Preview with an order renders the same live context.
	if rendered, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: draft, OrderID: "8297"}); err != nil || rendered.Subject != "Order 8259 for Jana" {
		t.Fatalf("preview with order: %+v %v", rendered, err)
	}
}

// Test sends are recorded with their recipient, order and result, answered in place, and never
// listed, resolved or retried; an order email without a chosen order uses the store's latest.
func TestTestSendsAreRecorded(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	s := New(Deps{DB: db, Key: key, Sender: &fakeSender{}})
	ctx := context.Background()
	if _, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: email.Config{Provider: "resend", From: "Shop <hello@example.test>", APIKey: "re_test"}}); err != nil {
		t.Fatal(err)
	}
	draft, _ := domain.Default("customer_completed_order")
	if out, err := s.SendTest(ctx, store, "", TestInput{EmailTemplate: draft, To: "me@example.test"}); err != nil || out.Status != "accepted" {
		t.Fatalf("test send %+v %v", out, err)
	}
	var id uuid.UUID
	var recipient, number, state string
	if err := db.QueryRow(ctx, `SELECT event_id,recipient,order_number,state FROM notification_deliveries WHERE test`).Scan(&id, &recipient, &number, &state); err != nil || recipient != "me@example.test" || number != "8259" || state != "accepted" {
		t.Fatalf("test row %q %q %q %v", recipient, number, state, err)
	}
	if err := s.Resolve(ctx, store, id, "pending"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a test send was retried: %v", err)
	}
	if rows, err := s.Deliveries(ctx, store, false); err != nil || len(rows) != 0 {
		t.Fatalf("a test send was listed: %v %v", rows, err)
	}
	contact, _ := domain.Default("contact")
	if _, err := s.SendTest(ctx, store, "", TestInput{EmailTemplate: contact, To: "me@example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT order_number FROM notification_deliveries WHERE test AND template='contact'`).Scan(&number); err != nil || number != "" {
		t.Fatalf("a non-order email recorded an order: %q %v", number, err)
	}
}

// The list is what needs the merchant: failed and unknown sends, however many accepted ones came after.
func TestDeliveriesListOnlyWhatNeedsResolving(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db})
	ctx := context.Background()
	add := func(state string, test bool) {
		t.Helper()
		if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider,test)VALUES($1,'customer_code',$2,'smtp',$3)`, uuid.New(), state, test); err != nil {
			t.Fatal(err)
		}
	}
	add("failed", false)
	add("unknown", false)
	for range 60 {
		add("accepted", false)
	}
	add("pending", false)
	add("skipped", false)
	add("failed", true)
	rows, err := s.Deliveries(ctx, store, false)
	if err != nil || len(rows) != 2 {
		t.Fatalf("listed %v %v", rows, err)
	}
	for _, r := range rows {
		if r.Test || (r.State != "failed" && r.State != "unknown") {
			t.Fatalf("listed %+v", r)
		}
	}
}

func TestPreviewInvalidLiquidIsValidationErrorWithOrWithoutOrder(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	for _, orderID := range []string{"", "8297"} {
		s := New(Deps{DB: db})
		template, _ := domain.Default("customer_processing_order")
		template.Subject = "{% if %}"
		_, err := s.Preview(context.Background(), store, PreviewInput{EmailTemplate: template, OrderID: orderID})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("order %q: got %v, want invalid template", orderID, err)
		}
	}
}

// notifications.md "Plain-text part": the preview answers the text part a send of the same
// rendering carries, without a provider.
func TestPreviewTextPart(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db})
	template, _ := domain.Default("customer_code")
	out, err := s.Preview(context.Background(), store, PreviewInput{EmailTemplate: template})
	if err != nil {
		t.Fatal(err)
	}
	if out.HTML == "" || out.Text != email.PlainText(out.HTML) || !strings.Contains(out.Text, "\n482913\n") || strings.Contains(out.Text, "<") {
		t.Fatalf("preview text = %q", out.Text)
	}
	raw, _ := json.Marshal(out)
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	if len(fields) != 3 || fields["text"] != out.Text || fields["subject"] == nil || fields["html"] == nil {
		t.Fatalf("preview JSON = %s", raw)
	}
}

// notifications.md "Provider": an accepted test verifies exactly the tested revision; saving again,
// clearing the provider or a stored provider that no longer exists leaves the store unverified.
func TestProviderVerification(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	s := New(Deps{DB: db, Key: key, Sender: &fakeSender{}})
	ctx := context.Background()
	cfg := email.Config{Provider: "resend", From: "Shop <hello@example.test>", APIKey: "re_test"}
	if _, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg}); err != nil {
		t.Fatal(err)
	}
	contact, _ := domain.Default("contact")
	if _, err := s.SendTest(ctx, store, "", TestInput{EmailTemplate: contact, To: "me@example.test"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Settings(ctx, store); !got.Verified || got.Revision != 1 {
		t.Fatalf("accepted test did not verify: %+v", got)
	}
	cfg.APIKey = ""
	saved, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg, Revision: 1})
	if err != nil || saved.Verified {
		t.Fatalf("a new revision must be unverified: %+v %v", saved, err)
	}
	if got, _ := s.Settings(ctx, store); got.Verified {
		t.Fatal("verification survived a save")
	}
	if cleared, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: email.Config{}, Revision: 2}); err != nil || cleared.Config.Provider != "" || cleared.Verified {
		t.Fatalf("clearing the provider: %+v %v", cleared, err)
	}
	if _, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: email.Config{Provider: "woo", From: "shop@example.test"}, Revision: 3}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("woo transport saved: %v", err)
	}
	legacy, _ := json.Marshal(email.Config{Provider: "woo"})
	sealed, _ := key.Public().Seal(legacy)
	if _, err := db.Exec(ctx, `UPDATE notification_settings SET sealed_config=$1,verified_revision=revision WHERE true`, sealed); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Settings(ctx, store); err != nil || got.Config.Provider != "" || got.Verified {
		t.Fatalf("stored woo transport reads as configured: %+v %v", got, err)
	}
}

// A saved SMTP password goes only to the server it was entered for: changing
// the host, port or user needs the password again, while other fields keep it.
func TestSMTPHostChangeRequiresPassword(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	s := New(Deps{DB: db, Key: key})
	ctx := context.Background()
	cfg := email.Config{Provider: "smtp", From: "shop@example.test", Host: "smtp.example.test", Port: 587, TLS: "starttls", Username: "shop", Password: "smtp-secret"}
	saved, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*email.Config){
		"host": func(c *email.Config) { c.Host = "attacker.example.test" },
		"port": func(c *email.Config) { c.Port = 2525 },
		"user": func(c *email.Config) { c.Username = "other" },
	} {
		next := cfg
		next.Password = ""
		change(&next)
		if _, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: next, Revision: saved.Revision}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s change kept the saved password: %v", name, err)
		}
	}
	next := cfg
	next.Password = ""
	next.From = "orders@example.test"
	next.TLS = "tls"
	if saved, err = s.SaveSettings(ctx, store, NotificationSettingsInput{Config: next, Revision: saved.Revision}); err != nil || !saved.HasPassword {
		t.Fatalf("from/TLS change must keep the password: %+v %v", saved, err)
	}
	next.Host = "smtp2.example.test"
	next.Password = "new-secret"
	if saved, err = s.SaveSettings(ctx, store, NotificationSettingsInput{Config: next, Revision: saved.Revision}); err != nil || !saved.HasPassword {
		t.Fatalf("host change with a new password: %+v %v", saved, err)
	}
}

func TestOrderEmailDeliverability(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	ctx := context.Background()
	key, _ := sealedbox.GenerateKey()
	s := New(Deps{DB: db, Key: key})
	check := func(reason string, recent, waiting int64, last *time.Time) {
		t.Helper()
		got, err := s.OrderEmailDeliverability(ctx, store)
		sameTime := last == nil && got.LastDeliveredAt == nil || last != nil && got.LastDeliveredAt != nil && got.LastDeliveredAt.Equal(*last)
		if err != nil || string(got.Reason) != reason || got.Deliverable != (reason == "ready") || got.FailedLast7Days != recent || got.AwaitingRetry != waiting || !sameTime {
			t.Fatalf("summary %+v, err %v; want %s, %d, %d, %v", got, err, reason, recent, waiting, last)
		}
	}
	check("no_provider", 0, 0, nil)
	legacy, err := key.Public().Seal([]byte(`{"provider":"woo"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, legacy); err != nil {
		t.Fatal(err)
	}
	check("no_provider", 0, 0, nil)
	cfg := email.Config{Provider: "resend", From: "sender@example.test", APIKey: "fixture"}
	saved, err := s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg, Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	check("provider_unverified", 0, 0, nil)
	if _, err = db.Exec(ctx, `UPDATE notification_settings SET verified_revision=revision WHERE true`); err != nil {
		t.Fatal(err)
	}
	check("ready", 0, 0, nil)
	if _, err = s.SaveSettings(ctx, store, NotificationSettingsInput{Config: cfg, Revision: saved.Revision}); err != nil {
		t.Fatal(err)
	}
	check("provider_unverified", 0, 0, nil)
	when := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	retry, ambiguous := uuid.New(), uuid.New()
	if _, err := other.Exec(t.Context(), `INSERT INTO notification_deliveries(event_id,template,state,test,last_failed_at,accepted_at) VALUES
	(gen_random_uuid(),'new_order','accepted',false,now(),now())`); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,test,last_failed_at,accepted_at) VALUES
	($1,'new_order','failed',false,now(),NULL), (gen_random_uuid(),'customer_note','failed',false,now()-interval '8 days',NULL), (gen_random_uuid(),'customer_processing_order','accepted',false,now(),$2), ($3,'customer_note','unknown',false,NULL,NULL), (gen_random_uuid(),'customer_note','accepted',false,NULL,NULL), (gen_random_uuid(),'new_order','failed',true,now(),NULL), (gen_random_uuid(),'customer_code','accepted',false,now(),now())`, retry, when, ambiguous)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(ctx, store, ambiguous, "accepted"); err != nil {
		t.Fatal(err)
	}
	check("provider_unverified", 2, 2, &when)
	if _, err = db.Exec(ctx, `UPDATE notification_settings SET verified_revision=revision WHERE true`); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve(ctx, store, retry, "pending"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, `DELETE FROM river_job WHERE args->>'event_id'=$1`, retry.String()) })
	check("ready", 2, 1, &when)
	if _, err = db.Exec(ctx, `UPDATE notification_settings SET sealed_config='broken' WHERE true`); err != nil {
		t.Fatal(err)
	}
	check("provider_state_unknown", 2, 1, &when)
}

// A listed delivery names its order by the number the store's order has now: the store's own order, never
// another store's with the same id, and nothing for a delivery without an order or whose order is gone.
func TestOrderDeliveryReferences(t *testing.T) {
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	first, numberless, gone, old := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, r := range []struct {
		store, event uuid.UUID
		template     string
		id           int64
		number       string
	}{
		{store, first, "new_order", 42, "stale"}, {store, numberless, "customer_processing_order", 43, ""}, {store, gone, "customer_completed_order", 44, "DE-044"},
		{store, old, "customer_invoice", 0, ""}, {other, uuid.New(), "new_order", 42, ""}, {store, uuid.New(), "contact", 0, ""},
	} {
		if _, err := map[uuid.UUID]*pgxpool.Pool{store: db, other: peerDB}[r.store].Exec(t.Context(), `INSERT INTO notification_deliveries(event_id,template,state,order_id,order_number)VALUES($1,$2,'failed',$3,$4)`, r.event, r.template, r.id, r.number); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.orders(id,number) VALUES(42,'DE-007'), (43,NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := peerDB.Exec(t.Context(), `INSERT INTO commerce.orders(id,number) VALUES(42,'THEIRS'),(44,'THEIRS-44')`); err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	for _, filtered := range []bool{false, true} {
		rows, err := svc.Deliveries(t.Context(), store, filtered)
		if err != nil || len(rows) != map[bool]int{false: 5, true: 4}[filtered] {
			t.Fatal(rows, err)
		}
		want := map[uuid.UUID]NotificationDelivery{first: {OrderID: 42, OrderNumber: "DE-007"}, numberless: {OrderID: 43, OrderNumber: "43"}, gone: {OrderID: 44, OrderNumber: "DE-044"}}
		for _, r := range rows {
			if w := want[r.EventID]; r.OrderID != w.OrderID || r.OrderNumber != w.OrderNumber {
				t.Fatalf("%s delivery names order %d %q, want %d %q", r.Template, r.OrderID, r.OrderNumber, w.OrderID, w.OrderNumber)
			}
		}
	}
}

// The template read says whether a template is the merchant's (notifications.md "Templates"): its subject or body
// differs from the built-in. A template never saved, one saved unchanged and one only switched off read as built-in.
func TestTemplatesSayWhichAreCustomized(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db})
	ctx := context.Background()
	customizedOf := func(key string) bool {
		t.Helper()
		list, err := s.Templates(ctx, store)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range list {
			if item.Template.Key == key {
				return item.Customized
			}
		}
		t.Fatalf("no %s", key)
		return false
	}
	if customizedOf("customer_processing_order") {
		t.Fatal("a template never saved reads as customized")
	}
	builtIn, _ := domain.Default("customer_processing_order")
	off := builtIn
	off.Enabled = false
	saved, err := s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: off})
	if err != nil || saved.Customized || customizedOf("customer_processing_order") {
		t.Fatalf("switched off, otherwise built-in, reads as customized: %v %+v", err, saved)
	}
	body := off
	body.HTML = strings.Replace(builtIn.HTML, "Thank you for your purchase", "Thanks!", 1)
	if saved, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: body, Revision: saved.Revision}); err != nil || !saved.Customized || !customizedOf("customer_processing_order") {
		t.Fatalf("an edited body reads as built-in: %v %+v", err, saved.Customized)
	}
	subject := builtIn
	subject.Subject = "Order {{ order.number }} is in"
	if saved, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: subject, Revision: saved.Revision}); err != nil || !saved.Customized {
		t.Fatalf("an edited subject reads as built-in: %v", err)
	}
	if saved, err = s.SaveTemplate(ctx, store, NotificationTemplateInput{Template: builtIn, Revision: saved.Revision}); err != nil || saved.Customized || customizedOf("customer_processing_order") {
		t.Fatalf("the built-in saved back reads as customized: %v", err)
	}
}

// s6 follow-up: the admin's preview printed a German store's sample order as "$121.70". Sample money
// reads in the store's default market (currency, precision, first language) and a real order's as its
// delivery prints it: in the order's own language, else the market's.
func TestPreviewMoneyReadsInTheStoresMarket(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO commerce.store_settings(currency, price_decimals, weight_unit, base_country, prices_include_tax, tax_based_on, shipping_tax_class, manage_stock_enabled, checkout_settings) VALUES ('EUR', 2, 'kg', 'DE', true, 'shipping', 'inherit', true, '{}')`,
		`INSERT INTO store_markets(markets) VALUES ('[{"id":"de","name":"Deutschland","primary":true,"active":true,"countries":["DE"],"currency":"EUR","currency_decimals":2,"languages":["de_DE","zh_CN"]}]'::jsonb)`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	money := domain.EmailTemplate{Key: "customer_processing_order", Enabled: true, Subject: "{{ order.currency }}",
		HTML: "<p>{{ order.total_formatted }}|{{ order.payment_method }}</p>{% for item in order.items %}<p>{{ item.total_formatted }}</p>{% endfor %}<p>{{ refund.amount_formatted }}</p>"}
	got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: money})
	if err != nil || got.Subject != "EUR" || strings.Contains(got.HTML, "$") || !strings.Contains(got.HTML, "121,70") || !strings.Contains(got.HTML, "68,00") {
		t.Fatalf("a German store without orders previews the sample in euros, German style: %+v %v", got, err)
	}
	// A template that is not about an order still shows sample money in the store's market.
	contact := money
	contact.Key = "contact"
	if got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: contact, Shop: &domain.PreviewShop{Name: "Köln Kaffee"}}); err != nil || strings.Contains(got.HTML, "$") || !strings.Contains(got.HTML, "121,70") {
		t.Fatalf("a non-order preview: %+v %v", got, err)
	}
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	if got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: money, OrderID: "8297"}); err != nil || !strings.Contains(got.HTML, "24,50") || !strings.Contains(got.HTML, "20,00") || !strings.Contains(got.HTML, "|Card<") {
		t.Fatalf("an order without its own language reads in the market's: %+v %v", got, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.orders SET locale='zh_CN', payment_method_title='Cash on delivery' WHERE id=8297`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Preview(ctx, store, PreviewInput{EmailTemplate: money, OrderID: "8297"}); err != nil || !strings.Contains(got.HTML, "€24.50|货到付款") || !strings.Contains(got.HTML, "€20.00") {
		t.Fatalf("an order in Chinese reads as its delivery does: %+v %v", got, err)
	}
	invoice, err := s.InvoicePreview(ctx, store, 8297, "", "")
	if err != nil || strings.Contains(invoice.HTML, "24.50 EUR") || !strings.Contains(invoice.HTML, "€24.50") {
		t.Fatalf("invoice preview prints the order's money: %v", err)
	}
}

func TestManagedTestNeedsActingUser(t *testing.T) {
	t.Setenv("MERQA_HOST_MAIL_URL", "http://unsafe.invalid")
	svc := New(Deps{DB: pgtest.Pool(t)})
	_, err := svc.SendTest(t.Context(), uuid.New(), "", TestInput{EmailTemplate: domain.EmailTemplate{Key: "customer_processing_order", Enabled: true, Subject: "Order {{ order.number }} for {{ customer.first_name }}", HTML: "<p>{{ order.admin_url }}</p>"}, To: "other@shop.test"})
	if !errors.Is(err, ErrManaged) {
		t.Fatalf("test recipient not restricted: %v", err)
	}
}

func TestManagedSenderSettings(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	db.Exec(ctx, "UPDATE stores SET name='Acme'")
	if _, err := db.Exec(ctx, `INSERT INTO commerce.store_settings (checkout_settings) VALUES ('{"general":{"contact_email":"help@acme.test"}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`); err != nil {
		t.Fatal(err)
	}
	status := `{"from":"acme@notify.test"}`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(status)) }))
	defer server.Close()
	t.Setenv("MERQA_HOST_MAIL_URL", server.URL)
	t.Setenv("MERQA_HOST_EDGE_TOKEN", "store")
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	s := New(Deps{DB: db})
	st, err := s.Settings(ctx, store)
	if err != nil || st.Sender == nil || st.DefaultName != "Acme" || st.DefaultReplyTo != "help@acme.test" || st.Config.From != "acme@notify.test" {
		t.Fatal(st, err)
	}
	in := NotificationSettingsInput{Config: st.Config, Sender: &email.SenderProfile{Name: "Brand", ReplyTo: "care@acme.test", LocalPart: "other"}}
	if _, err = s.SaveSettings(ctx, store, in); !errors.Is(err, ErrInvalid) {
		t.Fatal("prefix on shared domain", err)
	}
	in.Sender.LocalPart = ""
	saved, err := s.SaveSettings(ctx, store, in)
	if err != nil || saved.Revision != 1 || saved.Sender.Name != "Brand" {
		t.Fatal(saved, err)
	}
	if _, err = s.SaveSettings(ctx, store, in); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision", err)
	}
	status = `{"from":"hello@acme.test","custom_domain":"acme.test"}`
	st, err = s.Settings(ctx, store)
	if err != nil || st.Config.From != "hello@acme.test" || st.Sender.Domain != "acme.test" {
		t.Fatal(st, err)
	}
	in.Config = st.Config
	in.Revision = 1
	in.Sender.Domain = "acme.test"
	in.Sender.LocalPart = "support"
	saved, err = s.SaveSettings(ctx, store, in)
	if err != nil || saved.Config.From != "support@acme.test" {
		t.Fatal(saved, err)
	}
	status = `{"from":"acme@notify.test"}`
	st, err = s.Settings(ctx, store)
	if err != nil || st.Sender.LocalPart != "" || st.Config.From != "acme@notify.test" || st.Sender.ReplyTo != "care@acme.test" {
		t.Fatal(st, err)
	}
}

func TestManagedHistoricalSuppression(t *testing.T) {
	t.Setenv("MERQA_HOST_MAIL_URL", "https://host.example.test")
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO email_suppressions(address,reason) VALUES ('gone@example.test','bounced')`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	list, err := s.EmailFeedback(ctx, store, "")
	if err != nil || list.Total != 1 || list.WebhookPath != "" || list.WebhookConfigured {
		t.Fatal(list, err)
	}
	if err = s.RemoveSuppression(ctx, store, "gone@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveEmailFeedbackWebhook(ctx, store, EmailFeedbackWebhookInput{}); !errors.Is(err, ErrManaged) {
		t.Fatal("webhook editable", err)
	}
}

func TestInvoiceAmountsUseOrderTaxBasis(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	storeOrder(t, db, store, 8297, "8259", "Jana", time.Now())
	if _, err := db.Exec(ctx, `UPDATE commerce.order_lines SET subtotal_tax=4,total_net=18,total_tax=3.6;
 UPDATE commerce.orders SET locale='en',total_amount=27.6,shipping_total=5,shipping_tax=1,discount_total=2,discount_tax=0.4,tax_total=4.6,prices_include_tax=true`); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	for _, tc := range []struct {
		included                           bool
		subtotal, line, shipping, discount string
	}{
		{true, "€24.00", "€21.60", "€6.00", "€2.40"},
		{false, "€20.00", "€18.00", "€5.00", "€2.00"},
	} {
		if _, err := db.Exec(ctx, "UPDATE commerce.orders SET prices_include_tax=$1", tc.included); err != nil {
			t.Fatal(err)
		}
		got, err := s.InvoicePreview(ctx, store, 8297, "", "https://shop.example.test/checkouts/pay?key=order_8297")
		if err != nil {
			t.Fatal(err)
		}
		for _, amount := range []string{tc.subtotal, tc.line, tc.shipping, tc.discount, "€4.60", "€27.60"} {
			if !strings.Contains(got.HTML, amount) {
				t.Fatalf("invoice missing %s (prices include tax %v)", amount, tc.included)
			}
		}
	}
}
