package notifications

import (
	"context"
	"flag"
	"html"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/platform/email"
)

// go test ./packages/go/domain/notifications -run PlainText -update rewrites the golden files.
var update = flag.Bool("update", false, "rewrite plain-text golden files")

// goldenVars is realistic delivery data: the preview sample with a logo, checkout policies and
// acknowledgements on the order; platform emails get the platform sample with Merqa as the brand.
func goldenVars(key string) map[string]any {
	vars := Sample()
	shop := vars["shop"].(map[string]any)
	shop["logo_url"] = "https://cdn.example.test/northwind/logo.png"
	order := vars["order"].(map[string]any)
	order["confirmation_policies"] = []any{
		map[string]any{"type": "terms", "title": "Terms of service", "url": "https://example.test/policies/terms", "mode": "text", "text": "Orders ship within two business days.\nYou can return unworn items within 30 days."},
		map[string]any{"type": "privacy", "title": "Privacy policy", "url": "https://example.test/policies/privacy", "mode": "link"},
	}
	order["acknowledgements"] = []any{map[string]any{"text": "I have read and agree to the terms of service."}}
	if IsPlatform(key) {
		maps.Copy(vars, PlatformSample())
	}
	return vars
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "plaintext", name+".txt")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("%s text part differs from %s:\n%s", name, path, got)
	}
}

func renderFixture(t *testing.T, tpl EmailTemplate, vars map[string]any) Rendered {
	t.Helper()
	out, err := Render(context.Background(), tpl, vars)
	if err != nil {
		t.Fatalf("%s: %v", tpl.Key, err)
	}
	return out
}

// notifications.md "Plain-text part": every built-in template's text part, from the same rendering.
func TestPlainTextGolden(t *testing.T) {
	for _, tpl := range Defaults() {
		t.Run(tpl.Key, func(t *testing.T) {
			golden(t, tpl.Key, email.PlainText(renderFixture(t, tpl, goldenVars(tpl.Key)).HTML))
		})
	}
	// The variants a template words differently: a paid invoice with the merchant's message, a full
	// refund, a store without a logo.
	invoice, _ := Default("customer_invoice")
	vars := goldenVars("customer_invoice")
	vars["order"].(map[string]any)["needs_payment"] = false
	vars["custom_message"] = "Thanks for visiting the pop-up!\nYour receipt is below."
	t.Run("customer_invoice_paid", func(t *testing.T) {
		golden(t, "customer_invoice_paid", email.PlainText(renderFixture(t, invoice, vars).HTML))
	})
	refund, _ := Default("customer_refunded_order")
	vars = goldenVars("customer_refunded_order")
	vars["refund"] = map[string]any{"amount_formatted": "$121.70", "partial": false}
	vars["order"].(map[string]any)["refunded_formatted"] = "$121.70"
	t.Run("customer_refunded_order_full", func(t *testing.T) {
		golden(t, "customer_refunded_order_full", email.PlainText(renderFixture(t, refund, vars).HTML))
	})
	// A bank transfer's emails (notifications.md "Payment details"): each value on its own unbroken line.
	for _, c := range []struct{ name, key, state string }{
		{"customer_on_hold_order_bank_transfer", "customer_on_hold_order", "awaiting"},
		{"customer_processing_order_transfer_paid", "customer_processing_order", "paid"},
		{"customer_failed_order_transfer_expired", "customer_failed_order", "expired"},
	} {
		tpl, _ := Default(c.key)
		t.Run(c.name, func(t *testing.T) {
			golden(t, c.name, email.PlainText(renderFixture(t, tpl, transferOrder(c.state)).HTML))
		})
	}
	onHold, _ := Default("customer_on_hold_order")
	vars = goldenVars("customer_on_hold_order")
	vars["order"].(map[string]any)["payment_instructions"] = "Use your order number as the payment reference."
	vars["order"].(map[string]any)["bank_accounts"] = []any{map[string]any{"account_name": "Northwind Goods", "bank_name": "Example Bank", "account_number": "", "sort_code": "", "iban": "DE89370400440532013000", "bic": "COBADEFFXXX"}}
	t.Run("customer_on_hold_order_store_instructions", func(t *testing.T) {
		golden(t, "customer_on_hold_order_store_instructions", email.PlainText(renderFixture(t, onHold, vars).HTML))
	})
	processing, _ := Default("customer_processing_order")
	vars = goldenVars("customer_processing_order")
	delete(vars["shop"].(map[string]any), "logo_url")
	t.Run("customer_processing_order_no_logo", func(t *testing.T) {
		golden(t, "customer_processing_order_no_logo", email.PlainText(renderFixture(t, processing, vars).HTML))
	})
}

// A merchant's customised templates need no second template: unusual markup and the bank transfer
// details of an order awaiting payment read correctly as text.
func TestPlainTextCustomGolden(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "custom", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	unusual := EmailTemplate{Key: "customer_processing_order", Enabled: true, Subject: "Bestellung #{{ order.number }} bestätigt", HTML: read("unusual.liquid")}
	vars := goldenVars("customer_processing_order")
	vars["shop"] = map[string]any{"name": "Köln Kaffee", "url": "https://kaffee.example"}
	vars["customer"] = map[string]any{"first_name": "Jürgen", "name": "Jürgen Groß", "email": "juergen@example.test"}
	order := vars["order"].(map[string]any)
	order["number"], order["url"], order["subtotal_formatted"], order["total_formatted"] = "10482", "https://kaffee.example/bestellungen/10482", "38,50 €", "43,40 €"
	order["items"] = []any{
		map[string]any{"name": "Espresso Röstung „Ehrenfeld“", "variant": "500 g · ganze Bohne", "quantity": 2, "total_formatted": "29,80 €", "image_url": "https://cdn.example.test/kaffee/espresso.jpg"},
		map[string]any{"name": "Filterpapier", "variant": "", "quantity": 1, "total_formatted": "8,70 €"},
	}
	t.Run("unusual_markup", func(t *testing.T) {
		golden(t, "custom_unusual_markup", email.PlainText(renderFixture(t, unusual, vars).HTML))
	})

	// The built-in on-hold email, which carries the payment details part (notifications.md "Payment details").
	transfer, _ := Default("customer_on_hold_order")
	vars = germanOrder(goldenVars("customer_on_hold_order"))
	order = vars["order"].(map[string]any)
	order["bank_transfer_state"] = "awaiting"
	order["bank_transfer"] = map[string]any{"reference": "RF18 5390 0754 7034", "amount": "249.90", "amount_formatted": "249,90 €", "currency": "EUR", "account_holder": "Stichting Mollie Payments", "iban": "NL53INGB0654422370", "iban_formatted": "NL53 INGB 0654 4223 70", "bic": "INGBNL2A"}
	t.Run("bank_transfer", func(t *testing.T) {
		text := email.PlainText(renderFixture(t, transfer, vars).HTML)
		golden(t, "custom_bank_transfer", text)
		// Every value a shopper copies sits alone on its line.
		for _, value := range []string{"249,90 €", "RF18 5390 0754 7034", "Stichting Mollie Payments", "NL53 INGB 0654 4223 70", "INGBNL2A"} {
			if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(value) + `$`).MatchString(text) {
				t.Errorf("%q is not on its own line", value)
			}
		}
	})
	// Woo's own Direct bank transfer: the store's instructions and accounts.
	delete(order, "bank_transfer")
	order["payment_instructions"] = "Use your order number as the payment reference.\nYour order ships once the money arrives."
	order["bank_accounts"] = []any{map[string]any{"account_name": "Köln Kaffee GmbH", "bank_name": "Sparkasse KölnBonn", "iban": "DE89 3704 0044 0532 0130 00", "bic": "COLSDE33"}}
	t.Run("store_bank_accounts", func(t *testing.T) {
		golden(t, "custom_store_bank_accounts", email.PlainText(renderFixture(t, transfer, vars).HTML))
	})
}

// germanOrder is a German shop's order paid in euros, as a bank transfer email carries it.
func germanOrder(vars map[string]any) map[string]any {
	address := "Jürgen Groß\nVenloer Straße 210\n50823 Köln\nDeutschland"
	vars["shop"] = map[string]any{"name": "Köln Kaffee", "url": "https://kaffee.example"}
	vars["customer"] = map[string]any{"first_name": "Jürgen", "name": "Jürgen Groß", "email": "juergen@example.test"}
	vars["order"] = map[string]any{
		"number": "10483", "status": "on-hold", "date": "29. November 2026", "currency": "EUR",
		"url": "https://kaffee.example/mein-konto/bestellungen/10483", "subtotal_formatted": "239,90 €", "shipping_formatted": "10,00 €",
		"tax_formatted": "39,90 €", "total_formatted": "249,90 €", "shipping_address": address, "billing_address": address,
		"shipping_method": "DHL Paket", "payment_method": "Banküberweisung",
		"items": []any{
			map[string]any{"name": "Siebträgermaschine Classic", "variant": "Edelstahl", "quantity": 1, "total_formatted": "219,90 €"},
			map[string]any{"name": "Espresso Röstung „Ehrenfeld“", "variant": "500 g · ganze Bohne", "quantity": 1, "total_formatted": "20,00 €"},
		},
	}
	return vars
}

var preheader = regexp.MustCompile(`(?s)<div style="display:none;max-height:0;overflow:hidden;opacity:0;">\s*(.*?)\s*</div>`)

// The text part adds nothing the HTML does not carry: every word occurs in the decoded HTML (its
// text, link addresses and alt text), and the hidden preheader is not repeated.
func TestPlainTextAddsNothing(t *testing.T) {
	for _, tpl := range Defaults() {
		out := renderFixture(t, tpl, goldenVars(tpl.Key))
		text := email.PlainText(out.HTML)
		source := strings.ReplaceAll(html.UnescapeString(out.HTML), "\u00a0", " ")
		for _, word := range strings.Fields(text) {
			word = strings.Trim(word, "():.,")
			if word == "" || strings.Trim(word, "=-") == "" {
				continue
			}
			if !strings.Contains(source, word) {
				t.Errorf("%s: %q is not in the HTML", tpl.Key, word)
			}
		}
		if m := preheader.FindStringSubmatch(out.HTML); m == nil {
			t.Errorf("%s: no preheader found", tpl.Key)
		} else if m[1] != "" && strings.Contains(text, html.UnescapeString(m[1])) {
			t.Errorf("%s: preheader repeated in the text part", tpl.Key)
		}
		if strings.ContainsAny(text, "<>") && !strings.Contains(source, "<") {
			t.Errorf("%s: markup left in the text part", tpl.Key)
		}
		for _, entity := range []string{"&amp;", "&nbsp;", "&times;", "&minus;", "&#"} {
			if strings.Contains(text, entity) {
				t.Errorf("%s: entity %s left in the text part", tpl.Key, entity)
			}
		}
	}
}

// A pickup order (pickup-points.md "While the order is unpaid"): its emails name the point as where the parcel goes, in the
// HTML and the text part, from the first one (pending, on hold, the merchant's new order sent while it is being paid).
func TestPickupPointInOrderEmails(t *testing.T) {
	// customer_failed_order shows no address at all.
	for _, key := range []string{"new_order", "customer_on_hold_order", "failed_order", "customer_processing_order", "customer_invoice"} {
		tpl, _ := Default(key)
		vars := goldenVars(key)
		order := vars["order"].(map[string]any)
		order["shipping_address"] = "Lena Vogel\nPackstation 105\nInvalidenstraße 1\nPostnummer 12345678\n10115 Berlin\nGermany"
		order["pickup_point"] = map[string]any{"carrier_name": "DHL", "name": "Packstation 105", "type": "locker", "street": "Invalidenstraße", "house_number": "1", "postcode": "10115", "city": "Berlin", "country": "DE"}
		html := renderFixture(t, tpl, vars).HTML
		text := email.PlainText(html)
		for _, part := range []string{html, text} {
			if !strings.Contains(part, "Pickup point") || !strings.Contains(part, "Packstation 105") || !strings.Contains(part, "Invalidenstraße 1") || strings.Contains(part, "Shipping address") {
				t.Errorf("%s does not name the pickup point as the destination:\n%s", key, text)
				break
			}
		}
	}
}
