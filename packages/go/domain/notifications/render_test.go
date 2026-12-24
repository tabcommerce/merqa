package notifications

import (
	"context"
	"errors"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestLiquidTemplates(t *testing.T) {
	tpl := EmailTemplate{Key: "fixture", Enabled: true, Subject: "Order {{ order.number }}", HTML: "{% for item in order.items %}<p>{{ item.name | escape }}</p>{% endfor %}"}
	vars := map[string]any{"order": map[string]any{"number": "42", "items": []any{map[string]any{"name": "<unsafe>"}}}}
	out, err := Render(context.Background(), tpl, vars)
	if err != nil || out.Subject != "Order 42" || out.HTML != "<p>&lt;unsafe&gt;</p>" {
		t.Fatalf("render %+v: %v", out, err)
	}
	tpl.Subject = "Hello {{ name }}"
	if _, err = Render(context.Background(), tpl, map[string]any{"name": "a\r\nBcc:bad@example.test"}); err == nil {
		t.Fatal("header injection accepted")
	}
	tpl.Subject = "Hello"
	tpl.HTML = "{% include '/etc/passwd' %}"
	if _, err = Render(context.Background(), tpl, nil); err == nil {
		t.Fatal("filesystem include allowed")
	}
	tpl.HTML = "{% for a in (1..50) %}{% for b in (1..50) %}{% for c in (1..50) %}x{% endfor %}{% endfor %}{% endfor %}"
	if _, err = Render(context.Background(), tpl, nil); err == nil {
		t.Fatal("unbounded rendering allowed")
	}
	tpl.HTML = "{% if true %}"
	if Validate(tpl) == nil {
		t.Fatal("invalid Liquid saved")
	}
	for _, builtin := range Defaults() {
		out, err := Render(context.Background(), builtin, Sample())
		if err != nil || strings.TrimSpace(out.Subject) == "" || out.HTML == "" {
			t.Fatalf("builtin %s: %v", builtin.Key, err)
		}
	}
}

func TestCoreWooEmailCoverage(t *testing.T) {
	for _, key := range []string{"customer_pos_completed_order", "customer_pos_refunded_order", "customer_fulfillment_created", "customer_fulfillment_updated", "customer_fulfillment_deleted", "admin_payment_gateway_enabled", "customer_verify_email"} {
		if _, ok := Default(key); !ok {
			t.Errorf("missing Woo Liquid template %s", key)
		}
	}
	tpl, _ := Default("customer_new_account")
	rendered, err := Render(context.Background(), tpl, map[string]any{"set_password_url": "https://example.test/setup"})
	if err != nil || !strings.Contains(rendered.HTML, "https://example.test/setup") {
		t.Fatal("new account has no password setup link", err)
	}
}

func TestStoreMailUsesBrand(t *testing.T) {
	tpl, _ := Default("customer_processing_order")
	out, err := Render(context.Background(), tpl, map[string]any{"shop": map[string]any{"name": "Example", "logo_url": "https://example.test/logo.png", "primary_color": "#123456"}, "order": map[string]any{"number": "42", "url": "https://example.test/orders/42"}})
	if err != nil || !strings.Contains(out.HTML, "https://example.test/logo.png") || !strings.Contains(out.HTML, "#123456") {
		t.Fatal("store brand missing from Liquid email", err)
	}
}

// Built-in templates open in the admin editor as written, so they stay formatted, never minified.
func TestDefaultsAreFormatted(t *testing.T) {
	for _, d := range Defaults() {
		lines := strings.Split(strings.TrimSpace(d.HTML), "\n")
		if len(lines) < 2 {
			t.Errorf("%s: body is a single line", d.Key)
		}
		for _, line := range lines {
			if len(line) > 200 {
				t.Errorf("%s: line longer than 200 characters: %q", d.Key, line)
			}
		}
	}
}

// Previews show the merchant's own brand; values that could not come from Settings › Brand are ignored.
func TestSampleForShop(t *testing.T) {
	shop := SampleFor(PreviewShop{Name: "Field Notes", LogoURL: "https://shop.example/logo.png", PrimaryColor: "#0A6E5C"}, usSample)["shop"].(map[string]any)
	if shop["name"] != "Field Notes" || shop["logo_url"] != "https://shop.example/logo.png" || shop["primary_color"] != "#0A6E5C" {
		t.Fatal(shop)
	}
	shop = SampleFor(PreviewShop{Name: "  ", LogoURL: "javascript:alert(1)", PrimaryColor: "red;background:url(x)"}, usSample)["shop"].(map[string]any)
	sample := Sample()["shop"].(map[string]any)
	if shop["name"] != sample["name"] || shop["logo_url"] != sample["logo_url"] || shop["primary_color"] != sample["primary_color"] {
		t.Fatal("invalid brand values must fall back to the sample", shop)
	}
}

// Every built-in email is fully assembled (no layout or part markers left) and renders with the
// sample; platform account mail renders with only its code.
func TestDefaultsAssembleAndRender(t *testing.T) {
	for _, d := range Defaults() {
		if strings.Contains(d.HTML, "<!-- slot:") || strings.Contains(d.HTML, "<!-- part:") || d.Subject == "" {
			t.Errorf("%s: not assembled", d.Key)
		}
		vars := Sample()
		if strings.HasPrefix(d.Key, "account_") {
			vars = PlatformSample()
		}
		out, err := Render(context.Background(), d, vars)
		if err != nil || !strings.Contains(out.HTML, "</html>") || strings.Contains(out.Subject, "{{") {
			t.Errorf("%s: %v", d.Key, err)
		}
	}
	if len(Defaults()) != 32 {
		t.Fatal("built-in template set changed", len(Defaults()))
	}
}

// Woo sends "" for what an order lacks, and "" is truthy in Liquid: absent details leave no
// empty rows, labels or image placeholders behind.
func TestEmptyFieldsLeaveNoTrace(t *testing.T) {
	vars := Sample()
	shop := vars["shop"].(map[string]any)
	shop["logo_url"] = ""
	order := vars["order"].(map[string]any)
	for _, key := range []string{"discount_formatted", "tax_formatted", "refunded_formatted", "shipping_formatted", "shipping_method", "shipping_address", "customer_note", "date"} {
		order[key] = ""
	}
	order["items"] = []any{map[string]any{"name": "Tee", "quantity": 1, "total_formatted": "$10.00", "variant": "", "image_url": ""}}
	for _, key := range []string{"customer_processing_order", "new_order"} {
		tpl, _ := Default(key)
		out, err := Render(context.Background(), tpl, vars)
		if err != nil {
			t.Fatal(err)
		}
		for _, absent := range []string{`src=""`, ">Discount<", ">Taxes<", ">Refunded<", ">Shipping<", "Shipping address", "Shipping method", "Note from customer", "You saved", " on .", `<div style="margin:2px 0 0;font-size:13px;color:#71717a;"></div>`} {
			if strings.Contains(out.HTML, absent) {
				t.Errorf("%s: empty field left %q", key, absent)
			}
		}
	}
}

// A test email renders with what the Bridge gave for the store and order, sample data for the rest;
// a real order replaces the sample order and customer whole, never mixed with sample lines.
func TestTestVariables(t *testing.T) {
	live := map[string]any{
		"shop":     map[string]any{"name": "Atelier", "url": "https://shop.test/"},
		"order":    map[string]any{"id": "8297", "number": "8259", "items": []any{map[string]any{"name": "Real tee"}}},
		"customer": map[string]any{"first_name": "Jana"},
	}
	vars := TestVariables(live, usSample)
	order := vars["order"].(map[string]any)
	if vars["shop"].(map[string]any)["name"] != "Atelier" || order["number"] != "8259" || len(order["items"].([]any)) != 1 || order["subtotal_formatted"] != nil {
		t.Fatalf("live order was mixed with the sample: %v", order)
	}
	if vars["customer"].(map[string]any)["email"] != nil || vars["code"] == nil {
		t.Fatalf("customer mixed or sample extras missing: %v", vars)
	}
	if bare := TestVariables(map[string]any{"shop": map[string]any{"name": "Atelier"}}, usSample); bare["order"].(map[string]any)["number"] != "1001" || bare["shop"].(map[string]any)["name"] != "Atelier" {
		t.Fatalf("without an order the sample order stays, in the store's brand: %v", bare)
	}
	if TestSubject("Your order") != "[Test] Your order" || TestSubject("[Test] Again") != "[Test] Again" {
		t.Fatal("test subject")
	}
	AdminLinks(vars, "https://admin.shop.example/", uuid.MustParse("0b5f1a7e-0000-4000-8000-000000000001"))
	if order["admin_url"] != "https://admin.shop.example/orders/8297" {
		t.Fatalf("admin link %v", order["admin_url"])
	}
	if !OrderTemplate("customer_refunded_order") || !OrderTemplate("new_order") || OrderTemplate("contact") || OrderTemplate("customer_reset_password") {
		t.Fatal("order templates")
	}
}

// Platform mail renders in the shared layout with Merqa as the brand, escaped.
func TestPlatformEmails(t *testing.T) {
	vars := PlatformSample()
	vars["store_name"] = "Tea & Co"
	out, err := RenderPlatform(context.Background(), "account_order_allowance", vars)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Tea &amp; Co", "412", "/ 300 included", "Orders in November 2026", "View plans", vars["billing_url"].(string), "Nothing changes automatically", "you own Tea &amp; Co on Merqa", ">Merqa<"} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("allowance email lacks %q", want)
		}
	}
	if out.Subject != "Tea & Co is over its Launch plan's monthly orders" {
		t.Errorf("subject %q", out.Subject)
	}
	if out, err = RenderPlatform(context.Background(), "account_email_test", vars); err != nil || !strings.Contains(out.HTML, "Merqa &lt;noreply@merqa.app&gt; (console settings)") {
		t.Errorf("test email: %v", err)
	}
	if _, err := RenderPlatform(context.Background(), "new_order", vars); !errors.Is(err, ErrNotPlatform) {
		t.Errorf("rendered a merchant template as platform mail: %v", err)
	}
}

func TestFormVerificationCodeExplainsTheSubmission(t *testing.T) {
	template, ok := Default("form_email_code")
	if !ok {
		t.Fatal("missing form verification template")
	}
	vars := Sample()
	vars["code"] = "042315"
	msg, err := Render(context.Background(), template, vars)
	if err != nil || !strings.Contains(msg.Subject, "042315") || !strings.Contains(msg.HTML, "form submission") || strings.Contains(msg.Subject, "sign-in") {
		t.Fatal("form verification email does not identify its purpose", err)
	}
}

// Email templates are merchant input rendered inside the API and Jobs
// processes, so they get the theme engine's bounds: steps, output, nesting
// and filter result sizes. Each template would build hundreds of MiB; each
// fails, at save (Validate) where the shape alone is refused, and at render,
// after a bounded allocation.
func TestRenderRefusesAmplifyingTemplate(t *testing.T) {
	const allocationBound = 64 << 20
	// 8,000 nested blocks around 100 KB of whitespace: every level used to
	// buffer and copy the whitespace again (800 MB).
	depth := 8000
	nested := strings.Repeat("{%if 1%}", depth) + "x" + strings.Repeat(" ", 100_000) + strings.Repeat("{%endif%}", depth)
	// 4,096 references to one 64 KiB string encode to 256 MiB of JSON.
	shared := `{% assign big = "x" %}{% for i in (1..16) %}{% assign big = big | append: big %}{% endfor %}` +
		`{% assign arr = big | split: "," %}{% for i in (1..12) %}{% assign arr = arr | concat: arr %}{% endfor %}{{ arr | json }}`
	for name, html := range map[string]string{"deep nesting": nested, "filter amplification": shared} {
		t.Run(name, func(t *testing.T) {
			tpl := EmailTemplate{Key: "fixture", Enabled: true, Subject: "Hello", HTML: html}
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			_, err := Render(context.Background(), tpl, nil)
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Error("amplifying template rendered")
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > allocationBound {
				t.Errorf("allocated %d MiB, bound %d MiB (error: %v)", allocated>>20, allocationBound>>20, err)
			}
		})
	}
	tpl := EmailTemplate{Key: "fixture", Enabled: true, Subject: "Hello", HTML: nested}
	if err := Validate(tpl); err == nil {
		t.Error("saving a template nested past the limit was accepted")
	}
}

func TestOrderConfirmationPolicies(t *testing.T) {
	vars := Sample()
	vars["order"].(map[string]any)["confirmation_policies"] = []any{
		map[string]any{"title": "Fixture policy", "text": "One & two", "url": "https://example.test/terms/"},
		map[string]any{"title": "Full policy", "url": "https://example.test/returns/"},
	}
	for _, key := range []string{"customer_processing_order", "customer_on_hold_order", "customer_completed_order"} {
		tpl, _ := Default(key)
		out, err := Render(context.Background(), tpl, vars)
		if err != nil || !strings.Contains(out.HTML, "One &amp; two") || !strings.Contains(out.HTML, "https://example.test/returns/") {
			t.Errorf("%s missing escaped policy text or policy link, err=%v", key, err)
		}
	}
}

// transferOrder is Sample's order with the facts the Bridge sends for an order awaiting a Mollie bank transfer.
func transferOrder(state string) map[string]any {
	vars := Sample()
	order := vars["order"].(map[string]any)
	order["payment_method"] = "Bank transfer"
	order["bank_transfer_state"] = state
	// A Mollie transfer is in euros: the whole order is, so a rendered fixture reads as one order.
	order["currency"] = "EUR"
	for key, value := range order {
		if text, ok := value.(string); ok && strings.HasSuffix(key, "_formatted") {
			order[key] = strings.ReplaceAll(text, "$", "€")
		}
	}
	for _, item := range order["items"].([]any) {
		line := item.(map[string]any)
		line["total_formatted"] = strings.ReplaceAll(line["total_formatted"].(string), "$", "€")
	}
	if state == "awaiting" {
		order["bank_transfer"] = map[string]any{"reference": "RF12-3456-7890-1234", "amount": "121.70", "amount_formatted": "€121.70", "currency": "EUR",
			"account_holder": "Stichting Mollie Payments & Co", "iban": "NL53ABNA0627535577", "iban_formatted": "NL53 ABNA 0627 5355 77", "bic": "ABNANL2A"}
	}
	return vars
}

func renderDefault(t *testing.T, key string, vars map[string]any) Rendered {
	t.Helper()
	tpl, _ := Default(key)
	out, err := Render(context.Background(), tpl, vars)
	if err != nil {
		t.Fatal(key, err)
	}
	return out
}

// The on-hold email of an order awaiting a bank transfer is how the shopper pays later from a banking app: every value
// the app asks for, one per line, and no line saying the payment only needs confirming.
func TestBankTransferOnHoldEmail(t *testing.T) {
	out := renderDefault(t, "customer_on_hold_order", transferOrder("awaiting"))
	if out.Subject != "Complete your bank transfer for order #1001" {
		t.Errorf("subject %q", out.Subject)
	}
	for _, want := range []string{"Transfer the amount below", "Bank transfer details", ">Amount<", "€121.70", ">Reference<", "RF12-3456-7890-1234", ">Account holder<", "Stichting Mollie Payments &amp; Co", ">IBAN<", "NL53 ABNA 0627 5355 77", ">BIC<", "ABNANL2A", "once the money arrives"} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("on-hold transfer email lacks %q", want)
		}
	}
	for _, absent := range []string{"as soon as your payment is confirmed", "How to pay"} {
		if strings.Contains(out.HTML, absent) {
			t.Errorf("on-hold transfer email says %q", absent)
		}
	}
	// Any other on-hold order keeps its wording and shows no transfer block.
	plain := renderDefault(t, "customer_on_hold_order", Sample())
	if plain.Subject != "Order #1001 is on hold" || strings.Contains(plain.HTML, "Bank transfer details") || !strings.Contains(plain.HTML, "as soon as your payment is confirmed") {
		t.Errorf("plain on-hold email changed: %q", plain.Subject)
	}
}

// After the transfer: the next email says the money arrived, or that it didn't arrive in time and nothing is owed.
func TestBankTransferFollowUpEmails(t *testing.T) {
	paid := renderDefault(t, "customer_processing_order", transferOrder("paid"))
	if paid.Subject != "Payment received for order #1001" || !strings.Contains(paid.HTML, "We've received your payment") || !strings.Contains(paid.HTML, "your bank transfer arrived") {
		t.Errorf("paid transfer email: %q", paid.Subject)
	}
	// Expired: the order is failed and still payable from its pay page (as the receipt and the account page say), so
	// the email says nothing is owed and offers another way to pay; never that the order was cancelled.
	expired := renderDefault(t, "customer_failed_order", transferOrder("expired"))
	if expired.Subject != "Your bank transfer for order #1001 didn't arrive" || !strings.Contains(expired.HTML, "You don't owe anything") || !strings.Contains(expired.HTML, "Pay another way") ||
		!strings.Contains(expired.HTML, "https://example.test/orders/1001/pay") || strings.Contains(expired.HTML, "cancelled") {
		t.Errorf("expired transfer email: %q", expired.Subject)
	}
	// An order that can no longer be paid gets no pay button.
	closed := transferOrder("expired")
	closed["order"].(map[string]any)["needs_payment"] = false
	if got := renderDefault(t, "customer_failed_order", closed); strings.Contains(got.HTML, "/pay") || !strings.Contains(got.HTML, "Visit our store") {
		t.Error("unpayable expired order offers payment")
	}
	// Card and other orders keep their wording.
	if got := renderDefault(t, "customer_processing_order", Sample()); got.Subject != "Order #1001 confirmed" || strings.Contains(got.HTML, "bank transfer arrived") {
		t.Errorf("processing changed: %q", got.Subject)
	}
	if got := renderDefault(t, "customer_failed_order", Sample()); got.Subject != "Payment for order #1001 didn't go through" || !strings.Contains(got.HTML, "Complete your payment") {
		t.Errorf("failed changed: %q", got.Subject)
	}
}

// WooCommerce's own offline gateways print the merchant's instructions (and Direct bank transfer its accounts) in the
// email Woo would; the Bridge sends them only then. A provider transfer never shows them beside its own values.
func TestOfflineInstructionsInOrderEmails(t *testing.T) {
	vars := Sample()
	order := vars["order"].(map[string]any)
	order["payment_instructions"] = "Use your order number <b>as</b> reference."
	order["bank_accounts"] = []any{map[string]any{"account_name": "Northwind Goods", "bank_name": "Example Bank", "account_number": "", "sort_code": "", "iban": "DE89370400440532013000", "bic": "COBADEFFXXX"}}
	out := renderDefault(t, "customer_on_hold_order", vars)
	for _, want := range []string{"How to pay", "Use your order number &lt;b&gt;as&lt;/b&gt; reference.", "Northwind Goods", "Example Bank", "DE89370400440532013000", "COBADEFFXXX"} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("offline on-hold email lacks %q", want)
		}
	}
	if strings.Contains(out.HTML, ">Account number<") || strings.Contains(out.HTML, ">Sort code<") {
		t.Error("empty account fields left labels")
	}
	// Cash on delivery: Woo prints its instructions in the processing email.
	delete(order, "bank_accounts")
	order["payment_instructions"] = "Pay the courier in cash."
	if got := renderDefault(t, "customer_processing_order", vars); !strings.Contains(got.HTML, "Pay the courier in cash.") {
		t.Error("processing email lacks cash on delivery instructions")
	}
	// Both sent by mistake: the transfer's values win, the store's instructions stay out.
	both := transferOrder("awaiting")
	both["order"].(map[string]any)["payment_instructions"] = "Store instructions"
	if got := renderDefault(t, "customer_on_hold_order", both); strings.Contains(got.HTML, "Store instructions") || !strings.Contains(got.HTML, "RF12-3456-7890-1234") {
		t.Error("transfer and store instructions mixed")
	}
}

// misplacedInTable lists elements and text a built-in email puts straight into a table or a row, where HTML
// allows only rows and cells: mail clients move such content out of the table or render it as gaps.
func misplacedInTable(html string) []string {
	html = regexp.MustCompile(`(?s)<!--.*?-->|<style[^>]*>.*?</style>`).ReplaceAllString(html, "")
	tag := regexp.MustCompile(`<(/?)([a-zA-Z][a-zA-Z0-9]*)[^>]*>`)
	void := map[string]bool{"br": true, "img": true, "meta": true, "link": true, "hr": true, "input": true}
	allowed := map[string]map[string]bool{
		"table": {"tr": true, "tbody": true, "thead": true, "tfoot": true, "colgroup": true, "caption": true},
		"tbody": {"tr": true}, "thead": {"tr": true}, "tfoot": {"tr": true},
		"tr": {"td": true, "th": true},
	}
	var stack, bad []string
	last := 0
	for _, m := range tag.FindAllStringSubmatchIndex(html, -1) {
		top := ""
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if text := strings.TrimSpace(html[last:m[0]]); text != "" && allowed[top] != nil {
			bad = append(bad, "text in <"+top+">: "+text)
		}
		last = m[1]
		closing, name := html[m[2]:m[3]] == "/", strings.ToLower(html[m[4]:m[5]])
		if closing {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == name {
					stack = stack[:i]
					break
				}
			}
			continue
		}
		if allowed[top] != nil && !allowed[top][name] {
			bad = append(bad, "<"+name+"> in <"+top+">")
		}
		if !void[name] {
			stack = append(stack, name)
		}
	}
	return bad
}

// Every built-in email, with the order's policies, ticked checkboxes and a withdrawal statement, puts only rows
// between the layout's rows (no <p>, <h1> or <dl> between them).
func TestBuiltInEmailsPutOnlyRowsBetweenRows(t *testing.T) {
	if bad := misplacedInTable(`<table><tr><td>ok</td></tr><p>gap</p><tr><td>x</td></tr></table>`); len(bad) != 1 {
		t.Fatalf("the check misses a paragraph between rows: %v", bad)
	}
	vars := Sample()
	order := vars["order"].(map[string]any)
	order["confirmation_policies"] = []any{
		map[string]any{"title": "Terms", "text": "One & two", "url": "https://example.test/terms/"},
		map[string]any{"title": "Returns", "url": "https://example.test/returns/"},
	}
	order["acknowledgements"] = []any{map[string]any{"text": "I agree to the terms."}}
	for _, tpl := range Defaults() {
		out, err := Render(context.Background(), tpl, vars)
		if err != nil {
			t.Fatalf("%s: %v", tpl.Key, err)
		}
		if bad := misplacedInTable(out.HTML); len(bad) > 0 {
			t.Errorf("%s: %v", tpl.Key, bad)
		}
	}
}

// A merchant editing the on-hold email sees the transfer block when the store takes Mollie bank transfers; an order
// that is already a transfer keeps its own values, other templates and stores without it are untouched.
func TestPreviewShowsTheTransferBlock(t *testing.T) {
	vars := TestVariables(map[string]any{"shop": map[string]any{"name": "Northwind Goods", "url": "https://example.test", "mollie_bank_transfer": true}}, usSample)
	PreviewTransfer("customer_on_hold_order", vars)
	out := renderDefault(t, "customer_on_hold_order", vars)
	if !strings.Contains(out.HTML, "Bank transfer details") || !strings.Contains(out.HTML, "NL00 MOLL 0000 0000 00") || !strings.Contains(out.HTML, "$121.70") {
		t.Error("on-hold preview lacks the sample transfer")
	}
	// A store without orders: the sample transfer is in the store's currency, as the Bridge formats it.
	euro := TestVariables(map[string]any{"shop": map[string]any{"name": "Köln Kaffee", "mollie_bank_transfer": true, "currency": "EUR", "sample_amount": "121.70", "sample_amount_formatted": "121,70 €"}}, usSample)
	PreviewTransfer("customer_on_hold_order", euro)
	if got := euro["order"].(map[string]any)["bank_transfer"].(map[string]any); got["amount_formatted"] != "121,70 €" || got["currency"] != "EUR" {
		t.Errorf("sample transfer not in the store currency: %v", got)
	}
	if Sample()["order"].(map[string]any)["bank_transfer"] != nil {
		t.Error("the shared sample was changed")
	}
	own := transferOrder("awaiting")
	own["shop"].(map[string]any)["mollie_bank_transfer"] = true
	PreviewTransfer("customer_on_hold_order", own)
	if own["order"].(map[string]any)["bank_transfer"].(map[string]any)["reference"] != "RF12-3456-7890-1234" {
		t.Error("a real transfer was replaced")
	}
	for _, c := range []struct {
		key     string
		offered bool
	}{{"customer_processing_order", true}, {"customer_on_hold_order", false}} {
		other := TestVariables(map[string]any{"shop": map[string]any{"mollie_bank_transfer": c.offered}}, usSample)
		PreviewTransfer(c.key, other)
		if other["order"].(map[string]any)["bank_transfer"] != nil {
			t.Errorf("%s offered=%v got a sample transfer", c.key, c.offered)
		}
	}
}

func TestDigitalConfirmation(t *testing.T) {
	tpl, _ := Default("customer_processing_order")
	vars := Sample()
	order := vars["order"].(map[string]any)
	order["download_url"] = "https://store.test/checkouts/thank-you?key=demo"
	order["digital_only"] = true
	out, err := Render(t.Context(), tpl, vars)
	if err != nil || !strings.Contains(out.HTML, "thank-you?key=demo") || strings.Contains(out.HTML, "when it ships") {
		t.Fatalf("missing delivery or inaccurate shipping advice: %v", err)
	}
}
