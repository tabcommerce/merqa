package orders

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/notifications"
	module "tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/sealedbox"
)

type invoiceSink struct {
	site   *site
	id     int64
	sent   []email.Message
	result string
	during func()
}

func (m *invoiceSink) Send(ctx context.Context, _ email.Config, msg email.Message) (email.Result, error) {
	var state string
	if err := m.site.db.QueryRow(ctx, "SELECT order_state FROM commerce.orders WHERE id=$1 FOR UPDATE NOWAIT", m.id).Scan(&state); err != nil || state != "pending" {
		m.site.t.Fatalf("send requires committed placement without row lock, state=%s, err=%v", state, err)
	}
	m.sent = append(m.sent, msg)
	if m.during != nil {
		callback := m.during
		m.during = nil
		callback()
	}
	return email.Result{Status: m.result, ID: "receipt"}, nil
}

func invoiceSite(t *testing.T) (*site, *invoiceSink) {
	t.Helper()
	s := newSite(t)
	sink := &invoiceSink{site: s, result: "accepted"}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	mail := notifications.New(notifications.Deps{DB: s.db, Key: key, Sender: sink})
	if _, err = mail.SaveSettings(t.Context(), s.store, notifications.NotificationSettingsInput{Config: email.Config{Provider: "resend", From: "Shop <sender@example.test>", APIKey: "re_test"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(t.Context(), `UPDATE notification_settings SET verified_revision=revision;
 INSERT INTO domains(host,kind,is_primary) VALUES('shop.example.test','custom',true);
 UPDATE commerce.store_settings SET checkout_settings='{"payments":{"bacs.enabled":"yes"}}'`); err != nil {
		t.Fatal(err)
	}
	s.invoiceExec("INSERT INTO users(id,email,name,password_hash) VALUES($1,'staff@example.test','Staff','fixture')", s.user)
	r := chi.NewRouter()
	s.api = humachi.New(r, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{DB: s.db, Audit: audit.New(audit.Deps{DB: s.db, Logger: slog.Default()})})).WithMail(mail).Register(s.api)
	s.router = r
	return s, sink
}

func (s *site) invoiceDraft() int64 {
	s.t.Helper()
	body := strings.Replace(s.manual(2), `"pending"`, `"checkout-draft"`, 1)
	out := s.want(s.call(s.owner, "POST", "/api/v1/orders/manual", body), 200, "").data()
	if out["status"] != "saved" {
		s.t.Fatal(out)
	}
	return int64(out["id"].(float64))
}

func invoiceInput(key, version string) string {
	return fmt.Sprintf(`{"key":%q,"expected_version":%q,"to":"other@example.test","bcc":["sender@example.test"],"custom_message":"Hello <Ada>"}`, key, version)
}

func TestNativeOrderInvoice(t *testing.T) {
	s, sink := invoiceSite(t)
	id := s.invoiceDraft()
	sink.id = id
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	version := s.version(id)
	preview := func() string {
		t.Helper()
		a := s.want(s.call(s.owner, "POST", path+"/invoice/preview", `{"custom_message":"Hello <Ada>"}`), 200, "").data()
		html := a["html"].(string)
		if !strings.Contains(html, "Hello &lt;Ada&gt;") || !strings.Contains(html, "Shirt") {
			t.Fatal("invoice did not render order and escaped message")
		}
		return html
	}
	if strings.Contains(preview(), "/checkouts/pay") || len(sink.sent) != 0 || s.version(id) != version || s.count("SELECT quantity FROM commerce.stock_balances") != 8 {
		t.Fatal("preview exposed payment or changed the draft")
	}
	body := invoiceInput(uuid.NewString(), version)
	send := func() {
		t.Helper()
		a := s.want(s.call(s.owner, "POST", path+"/invoice", body), 200, "").data()
		if a["status"] != "saved" {
			t.Fatal(a)
		}
	}
	sink.during = func() {
		mail := notifications.New(notifications.Deps{DB: s.db})
		if err := mail.Resolve(t.Context(), s.store, uuid.MustParse(sink.sent[0].Key), "skipped"); err != notifications.ErrConflict {
			t.Fatal("in-flight delivery resolved before provider replied", err)
		}
		replay := s.want(s.call(s.owner, "POST", path+"/invoice", body), 200, "").data()
		if replay["status"] != "unknown" {
			t.Fatal("in-flight send was not protected")
		}
	}
	send()
	send()
	if len(sink.sent) != 1 || s.count("SELECT quantity FROM commerce.stock_balances") != 6 || s.count("SELECT count(*) FROM commerce.orders WHERE id=$1 AND order_state='pending' AND funds_state='unpaid' AND paid_at IS NULL AND billing_address->>'email'='ada@example.test'", id) != 1 {
		t.Fatal("draft not placed once, paid early or wrong recipient persisted")
	}
	state := s.want(s.call(s.owner, "GET", path+"/operations", ""), 200, "").data()
	link := state["payment_url"].(string)
	readOnly := staff(s.store, "orders.read")
	if state := s.want(s.call(readOnly, "GET", path+"/operations", ""), 200, "").data(); state["payment_url"] != "" || state["can_send_invoice"] != false {
		t.Fatal("read-only access exposed checkout")
	}
	note := s.count("SELECT id FROM commerce.order_notes WHERE email_meta->>'template'='customer_invoice'")
	s.want(s.call(readOnly, "GET", fmt.Sprintf("%s/emails/%d", path, note), ""), 403, "permission_required")
	msg := sink.sent[0]
	if !strings.HasPrefix(link, "https://shop.example.test/checkouts/pay?key=") || !strings.Contains(msg.HTML, link) || msg.HTML != preview() || !msg.Transactional || strings.Join(msg.To, ",") != "other@example.test" || strings.Join(msg.Bcc, ",") != "sender@example.test" {
		t.Fatal("sent email does not match the native checkout, recipient or preview")
	}
	if s.count("SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND email_meta->>'template'='customer_invoice' AND email_html=$2 AND NOT customer_visible", id, msg.HTML) != 1 || s.count("SELECT count(*) FROM notification_deliveries WHERE order_id=$1 AND state='accepted' AND accepted_at IS NOT NULL", id) != 1 {
		t.Fatal("missing accepted email record")
	}
	s.want(s.call(s.owner, "POST", path+"/invoice", strings.Replace(body, "other@", "new@", 1)), 409, "idempotency_conflict")
	body = invoiceInput(uuid.NewString(), state["version"].(string))
	send()
	if len(sink.sent) != 2 || s.count("SELECT quantity FROM commerce.stock_balances") != 6 {
		t.Fatal("placed order invoice failed")
	}
}

func (s *site) invoiceExec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(s.t.Context(), sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

func TestDueOnReceiptCompanyInvoice(t *testing.T) {
	s, sink := invoiceSite(t)
	s.invoiceExec(`INSERT INTO commerce.customers(id,email) VALUES(20,'ada@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES (88,NULL,'Acme','{}'),(89,88,'HQ','{"buyers":{"20":"ordering"},"terms":0,"review":false,"flexible":true}');
 UPDATE commerce.store_settings SET checkout_settings='{}';
 INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_publishable_key,checkout_selection)
 SELECT 'stripe','test',2,encode(sha256(convert_to('native:'||store_id::text,'UTF8')),'hex'),'acct_fixture','fixture','pk_test_shop','selected' FROM store_identity`)
	body := strings.NewReplacer(`"pending"`, `"checkout-draft"`, `"customer_id":"0"`, `"customer_id":"20","company_location_id":"89"`).Replace(s.manual(1))
	draft := s.want(s.call(s.owner, "POST", "/api/v1/orders/manual", body), 200, "").data()
	if draft["status"] != "saved" {
		t.Fatal(draft)
	}
	id := int64(draft["id"].(float64))
	sink.id = id
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	ops := func() map[string]any { return s.want(s.call(s.owner, "GET", path+"/operations", ""), 200, "").data() }
	if ops()["can_send_invoice"] != true || ops()["payment_url"] != "" {
		t.Fatal("due on receipt company draft cannot be invoiced")
	}
	input := invoiceInput(uuid.NewString(), s.version(id))
	writer := func(ctx context.Context) context.Context {
		return identity.WithAccess(ctx, accounts.Access{UserID: s.user, StoreID: s.store, Role: "staff", Permissions: []string{"orders.write"}})
	}
	if writerOps := s.want(s.call(writer, "GET", path+"/operations", ""), 200, "").data(); writerOps["can_send_invoice"] != false {
		t.Fatal("customer-restricted draft offered to staff without permission")
	}
	s.want(s.call(writer, "POST", path+"/invoice", input), 403, "permission_required")
	s.want(s.call(s.owner, "POST", path+"/invoice/preview", "{}"), 200, "")
	for _, change := range []string{`{"review":true}`, `{"terms":30,"deposit_percent":25}`} {
		s.invoiceExec("UPDATE commerce.company_records SET purchasing=purchasing||$1::jsonb WHERE id=89", change)
		s.want(s.call(s.owner, "POST", path+"/invoice", input), 409, "")
		if len(sink.sent) > 0 || s.count("SELECT quantity FROM commerce.stock_balances") != 8 || s.count("SELECT count(*) FROM commerce.orders WHERE order_state='checkout-draft'") != 1 {
			t.Fatal("company terms changed without review")
		}
		s.invoiceExec(`UPDATE commerce.company_records SET purchasing=purchasing||'{"review":false,"terms":0,"deposit_percent":0}' WHERE id=89`)
	}
	if s.want(s.call(s.owner, "POST", path+"/invoice", input), 200, "").data()["status"] != "saved" || len(sink.sent) != 1 {
		t.Fatal("company invoice not accepted")
	}
	link := ops()["payment_url"].(string)
	if ops()["can_send_invoice"] != true || link == "" || !strings.Contains(sink.sent[0].HTML, link) || s.count("SELECT count(*) FROM commerce.orders WHERE customer_id=20 AND business_purchase->>'location_id'='89' AND funds_state='unpaid'") != 1 {
		t.Fatal("company location, customer or payment link missing")
	}
	s.invoiceExec("UPDATE commerce.payment_grants SET checkout_selection='disabled'")
	if ops()["payment_url"] != "" {
		t.Fatal("disabled payment method remains available")
	}
}

func TestInvoiceRefusalsLeaveDraftUntouched(t *testing.T) {
	s, sink := invoiceSite(t)
	id := s.invoiceDraft()
	sink.id = id
	path := fmt.Sprintf("/api/v1/orders/%d", id)
	version := s.version(id)
	input := invoiceInput(uuid.NewString(), version)
	post := func(body string) answer { return s.call(s.owner, "POST", path+"/invoice", body) }
	reader := staff(s.store, "orders.read")
	s.want(s.call(reader, "POST", path+"/invoice/preview", "{}"), 403, "permission_required")
	s.want(s.call(reader, "POST", path+"/invoice", input), 403, "permission_required")
	s.want(post(strings.Replace(input, "other@", "bad,other@", 1)), 422, "")
	s.want(post(strings.Replace(input, "sender@", "third@", 1)), 422, "bcc_not_allowed")
	s.want(post(strings.Replace(input, version, strings.Repeat("0", 64), 1)), 409, "edit_conflict")
	s.invoiceExec("UPDATE notification_settings SET verified_revision=0")
	s.want(post(input), 409, "email_provider_required")
	s.invoiceExec("UPDATE notification_settings SET verified_revision=revision;INSERT INTO email_suppressions(address,reason) VALUES('sender@example.test','bounced')")
	s.want(post(input), 409, "recipient_suppressed")
	s.invoiceExec("DELETE FROM email_suppressions;UPDATE commerce.stock_balances SET quantity=0")
	s.want(post(input), 422, "draft_invalid")
	s.invoiceExec("UPDATE commerce.stock_balances SET quantity=8;UPDATE commerce.products SET regular_price=30")
	s.want(post(input), 409, "draft_changed")
	s.invoiceExec("UPDATE commerce.products SET regular_price=20;INSERT INTO notification_templates(key,enabled,subject,html) VALUES('customer_invoice',true,'Notice','<p>No link</p>')")
	s.want(post(input), 409, "invoice_template_invalid")
	if len(sink.sent) > 0 || s.version(id) != version || s.count("SELECT quantity FROM commerce.stock_balances") != 8 || s.count("SELECT count(*) FROM notification_deliveries") != 0 || s.count("SELECT count(*) FROM commerce.orders WHERE order_state='checkout-draft'") != 1 {
		t.Fatal("refused request placed a draft or sent mail")
	}
}

func TestInvoiceDeliveryOutcomeSurvivesReplay(t *testing.T) {
	for _, status := range []string{"failed", "unknown"} {
		t.Run(status, func(t *testing.T) {
			s, sink := invoiceSite(t)
			id := s.invoiceDraft()
			sink.id, sink.result = id, status
			path := fmt.Sprintf("/api/v1/orders/%d", id)
			key := uuid.NewString()
			body := invoiceInput(key, s.version(id))
			for range 2 {
				out := s.want(s.call(s.owner, "POST", path+"/invoice", body), 200, "").data()
				if out["status"] != status || !strings.Contains(out["message"].(string), "created") {
					t.Fatal(out)
				}
			}
			check := s.want(s.call(s.owner, "POST", path+"/operations/recheck", fmt.Sprintf(`{"key":%q}`, key)), 200, "").data()
			if check["status"] != status || len(sink.sent) != 1 || s.count("SELECT count(*) FROM commerce.order_notes WHERE email_meta IS NOT NULL") != 0 || s.count("SELECT count(*) FROM commerce.orders WHERE order_state='pending' AND funds_state='unpaid'") != 1 {
				t.Fatal("unconfirmed invoice lost its claim, logged acceptance or reversed placement")
			}
			if s.count("SELECT count(*) FROM audit_events WHERE user_id=$1 AND action='order.invoice' AND outcome=$2 AND changes::text NOT LIKE '%@%' AND changes::text NOT LIKE '%checkouts%'", s.user, status) != 2 {
				t.Fatal("delivery result not audited")
			}
			mail := notifications.New(notifications.Deps{DB: s.db})
			if list, err := mail.Deliveries(t.Context(), s.store, true); err != nil || len(list) > 0 {
				t.Fatal("custom invoice offered for automatic retry")
			}
			if err := mail.Resolve(t.Context(), s.store, uuid.MustParse(sink.sent[0].Key), "pending"); err != notifications.ErrConflict {
				t.Fatal("generic retry could send to billing address", err)
			}
		})
	}
}

func TestInvoiceProviderRevisionMustStillBeVerifiedAtClaim(t *testing.T) {
	s, sink := invoiceSite(t)
	id := s.invoiceDraft()
	sink.id = id
	version := s.version(id)
	s.invoiceExec(`CREATE FUNCTION revoke_invoice_provider() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN UPDATE notification_settings SET revision=revision+1; RETURN NEW; END $$;
 CREATE TRIGGER revoke_invoice_provider AFTER UPDATE OF order_state ON commerce.orders
 FOR EACH ROW EXECUTE FUNCTION revoke_invoice_provider()`)
	path := fmt.Sprintf("/api/v1/orders/%d/invoice", id)
	s.want(s.call(s.owner, "POST", path, invoiceInput(uuid.NewString(), version)), 409, "email_provider_required")
	if len(sink.sent) > 0 || s.version(id) != version || s.count("SELECT quantity FROM commerce.stock_balances") != 8 {
		t.Fatal("unverified provider claimed the invoice")
	}
}

func TestResendStoredOrderMail(t *testing.T) {
	s, sink := invoiceSite(t)
	id := int64(s.want(s.call(s.owner, "POST", "/api/v1/orders/manual", s.manual(1)), 200, "").data()["id"].(float64))
	sink.id = id
	s.invoiceExec(`INSERT INTO commerce.order_notes(id,order_id,author_kind,body,customer_visible,email_meta,email_html)
 VALUES(8801,$1,'system','Sent',false,'{"template":"customer_refunded_order","subject":"Refund processed","to":["ada@example.test"],"bcc":["old@example.test"]}','<p>Stored refund</p>'),
 (8802,$1,'system','Sent',false,'{"template":"customer_invoice","subject":"Invoice","to":["ada@example.test"]}','<p>Invoice</p>')`, id)
	path := fmt.Sprintf("/api/v1/orders/%d/emails/8801/resend", id)
	body := func(target string) string { return fmt.Sprintf(`{"key":%q,"recipient":%q}`, uuid.NewString(), target) }
	first := body("customer")
	s.want(s.call(staff(s.store, "orders.read"), "POST", path, first), 403, "permission_required")
	s.want(s.call(s.owner, "POST", strings.Replace(path, "8801", "8802", 1), first), 409, "order_mail_unsupported")
	sink.during = func() { s.want(s.call(s.owner, "POST", path, first), 503, "order_mail_unconfirmed") }
	for range 2 {
		out := s.want(s.call(s.owner, "POST", path, first), 200, "").data()
		if out["to"] != "ada@example.test" {
			t.Fatal(out)
		}
	}
	s.want(s.call(s.owner, "POST", path, strings.Replace(first, "customer", "me", 1)), 409, "idempotency_conflict")
	s.want(s.call(s.owner, "POST", path, body("me")), 200, "")
	if len(sink.sent) != 2 || sink.sent[0].HTML != "<p>Stored refund</p>" || sink.sent[0].Subject != "Refund processed" || len(sink.sent[0].Bcc) != 0 || sink.sent[1].To[0] != "staff@example.test" {
		t.Fatal(sink.sent)
	}
	for _, tc := range []struct {
		result string
		status int
		code   string
	}{{"failed", 409, "order_mail_failed"}, {"unknown", 503, "order_mail_unconfirmed"}} {
		sink.result = tc.result
		again := body("customer")
		for range 2 {
			s.want(s.call(s.owner, "POST", path, again), tc.status, tc.code)
		}
	}
	if len(sink.sent) != 4 || s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND email_html='<p>Stored refund</p>' AND NOT customer_visible`, id) != 3 {
		t.Fatal("delivery attempts leaked into the timeline or were sent twice")
	}
}
