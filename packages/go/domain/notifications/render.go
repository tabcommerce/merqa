// Package notifications owns shared Liquid email templates, used by preview and delivery.
package notifications

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"tabcommerce.io/domain/notifications/catalog"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto/client"
)

type EmailTemplate struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
}
type Rendered struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
}

// Protocol v5 enforces these limits inside the email worker. Bound the
// request and response here too, including time spent waiting for a slot.
const (
	maxTemplateBytes = 256 << 10
	maxRenderSteps   = 20000
	maxRenderOutput  = 1 << 20
	renderTimeout    = time.Second
)

// ErrRenderWorker marks failures before delivery that the queue can retry.
var ErrRenderWorker = errors.New("email render worker unavailable")

func validateShape(t EmailTemplate) error {
	if len(t.Subject) == 0 || len(t.Subject) > 4096 || len(t.HTML) == 0 || len(t.HTML) > maxTemplateBytes || strings.ContainsAny(t.Subject, "\r\n") {
		return errors.New("invalid email template size or subject")
	}
	return nil
}

func Validate(t EmailTemplate) error {
	_, err := runEmail(context.Background(), t, nil, true)
	return err
}

func Render(ctx context.Context, t EmailTemplate, vars map[string]any) (Rendered, error) {
	return runEmail(ctx, t, vars, false)
}

func runEmail(ctx context.Context, t EmailTemplate, vars map[string]any, check bool) (Rendered, error) {
	if err := validateShape(t); err != nil {
		return Rendered{}, err
	}
	if client.ExecutorFrom(ctx) == nil {
		pool, err := renderworker.Shared()
		if err != nil {
			return Rendered{}, fmt.Errorf("%w: %w", ErrRenderWorker, err)
		}
		ctx = client.WithExecutor(ctx, pool.Run)
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	results, err := client.Email(ctx, []client.EmailTemplate{{Subject: t.Subject, HTML: t.HTML}}, vars, check)
	if err != nil {
		return Rendered{}, fmt.Errorf("%w: %w", ErrRenderWorker, err)
	}
	result := results[0]
	if result.Error != "" {
		return Rendered{}, errors.New(result.Error)
	}
	if check {
		return Rendered{}, nil
	}
	if len(result.Subject) == 0 || len(result.Subject) > 998 || strings.ContainsAny(result.Subject, "\r\n") || len(result.HTML) > maxRenderOutput {
		return Rendered{}, fmt.Errorf("%w: invalid email result", ErrRenderWorker)
	}
	return Rendered{Subject: result.Subject, HTML: result.HTML}, nil
}

// templates are the built-in emails: one layout, shared parts and a short file per email.
//
//go:embed templates
var templates embed.FS

// keys are the built-in templates, in the order the admin lists them.
var keys = []string{"new_order", "cancelled_order", "failed_order", "customer_cancelled_order", "customer_failed_order", "customer_on_hold_order", "customer_processing_order", "customer_completed_order", "customer_refunded_order", "customer_invoice", "customer_note", "customer_pos_completed_order", "customer_pos_refunded_order", "customer_fulfillment_created", "customer_fulfillment_updated", "customer_fulfillment_deleted", "customer_new_account", "customer_reset_password", "customer_verify_email", "admin_payment_gateway_enabled", "customer_code", "form_email_code", "customer_withdrawal", "merchant_withdrawal", "contact", "subscription_confirmation", "review_invitation", "review_reminder", "account_verify", "account_reset", "account_order_allowance", "account_email_test"}

// Defaults are the built-in templates. Each email file names its subject, preheader, header
// label and content; the layout and parts are expanded here, so a merchant edits one complete,
// readable email and every default shares one style.
func Defaults() []EmailTemplate {
	out := make([]EmailTemplate, 0, len(keys))
	for _, key := range keys {
		t, _ := Default(key)
		out = append(out, t)
	}
	return out
}

var englishDefaults = newTemplateLoaders("en", catalog.English)

func assemble(key, lang string, lexicon catalog.Lexicon) (EmailTemplate, error) {
	var phraseErr error
	localized := func(name string) string {
		text, err := lexicon.Expand(read(name))
		if err != nil {
			phraseErr = err
		}
		return text
	}
	layout := strings.Replace(read("layout.liquid"), `<html lang="en">`, `<html lang="`+lang+`">`, 1)
	sections := split(localized("emails/" + key + ".liquid"))
	if sections["footer"] == "" {
		sections["footer"] = "<!-- part:footer_customer -->"
	}
	html := layout
	for _, slot := range []string{"preheader", "meta", "content", "footer"} {
		html = expand(html, "<!-- slot:"+slot+" -->", sections[slot])
	}
	for strings.Contains(html, "<!-- part:") {
		start := strings.Index(html, "<!-- part:")
		name := html[start+len("<!-- part:") : start+strings.Index(html[start:], " -->")]
		html = expand(html, "<!-- part:"+name+" -->", strings.TrimSuffix(localized("parts/"+name+".liquid"), "\n"))
	}

	return EmailTemplate{Key: key, Enabled: true, Subject: sections["subject"], HTML: html}, phraseErr
}

func read(name string) string {
	b, err := templates.ReadFile("templates/" + name)
	if err != nil {
		panic(err) // the embedded set is fixed at build time; TestDefaults renders every email
	}
	return string(b)
}

// split reads an email file's `<!-- name -->` sections.
func split(file string) map[string]string {
	out, name := map[string]string{}, ""
	for _, line := range strings.Split(strings.TrimSuffix(file, "\n"), "\n") {
		if strings.HasPrefix(line, "<!-- ") && strings.HasSuffix(line, " -->") && !strings.Contains(line, ":") {
			name = strings.TrimSuffix(strings.TrimPrefix(line, "<!-- "), " -->")
			continue
		}
		if out[name] != "" {
			out[name] += "\n"
		}
		out[name] += line
	}
	return out
}

// expand replaces each line holding marker with text, indented to the marker; inline markers
// (inside a capture) are replaced in place.
func expand(html, marker, text string) string {
	lines := strings.Split(html, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == marker {
			pad := line[:len(line)-len(strings.TrimLeft(line, " "))]
			var b []string
			for _, l := range strings.Split(text, "\n") {
				if strings.TrimSpace(l) == "" {
					b = append(b, "")
				} else {
					b = append(b, pad+l)
				}
			}
			lines[i] = strings.Join(b, "\n")
		} else if strings.Contains(line, marker) {
			lines[i] = strings.ReplaceAll(line, marker, strings.TrimSpace(text))
		}
	}
	return strings.Join(lines, "\n")
}

func Default(key string) (EmailTemplate, bool) {
	load, ok := englishDefaults[key]
	if !ok {
		return EmailTemplate{}, false
	}
	t, err := load()
	if err != nil {
		panic(err) // The English source is verified with all built-ins at build/test time.
	}
	return t, true
}

// Sample is the synthetic context previews render with: no customer data, every field a template may use.
// Its money is in US dollars; SampleIn prints it in a store's own market.
func Sample() map[string]any { return SampleIn(usSample) }

// SampleIn is Sample with its amounts in the market's currency, printed in the market's language
// ("121,70 €" for a German store), as an email to that market reads.
func SampleIn(m Market) map[string]any {
	address := "Alex Chen\n123 Market Street\nSan Francisco, CA 94105\nUnited States"
	shirt := map[string]any{"name": "Linen shirt", "variant": "Size: M · Color: Sand", "quantity": 1, "total": m.decimal(6800), "total_formatted": m.money(6800), "image_url": sampleImage("d8cdb8")}
	tote := map[string]any{"name": "Canvas tote", "variant": "Natural", "quantity": 2, "total": m.decimal(4800), "total_formatted": m.money(4800), "image_url": sampleImage("ebe5d8")}
	return map[string]any{
		"withdrawal": map[string]any{"name": "Alex Chen", "email": "alex@example.test", "order_reference": "1001", "part": "Linen shirt, size M", "received_at": "2026-11-29T12:30:01Z", "matched": true},
		"shop":       map[string]any{"name": "Northwind Goods", "url": "https://example.test", "primary_color": "#18181b"},
		"customer":   map[string]any{"first_name": "Alex", "name": "Alex Chen", "email": "alex@example.test", "phone": "+1 415 555 0100"},
		"order": map[string]any{
			"number": "1001", "status": "processing", "date": "November 9, 2026", "needs_payment": true,
			"total": m.decimal(12170), "currency": m.Currency, "url": "https://example.test/orders/1001", "payment_url": "https://example.test/orders/1001/pay",
			"admin_url":          "https://example.test/admin/orders/1001",
			"subtotal_formatted": m.money(11600), "discount_formatted": m.money(1160), "shipping_formatted": m.money(800), "tax_formatted": m.money(930), "total_formatted": m.money(12170),
			"shipping_address": address, "billing_address": address, "shipping_method": "Standard shipping", "payment_method": "Visa ending in 4242",
			"customer_note": "Please leave the parcel with the front desk.",
			"items":         []any{shirt, tote},
		},
		"refund":     map[string]any{"amount_formatted": m.money(6800), "partial": true},
		"shipment":   map[string]any{"carrier": "UPS", "tracking_number": "1Z999AA10123456784", "tracking_url": "https://example.test/track/1Z999AA10123456784", "partial": true, "items": []any{shirt}},
		"verify_url": "https://example.test/verify", "set_password_url": "https://example.test/setup", "gateway_title": "Stripe", "username": "Jordan", "gateway_settings_url": "https://example.test/settings",
		"code": "482913", "note": "Your order is packed and will ship tomorrow morning.", "confirm_url": "https://example.test/confirm", "unsubscribe_url": "https://example.test/unsubscribe", "reset_url": "https://example.test/reset", "review_url": "https://example.test/review",
		"message": "Name: Sam Rivera\nEmail: sam@example.test\n\nDo you ship to Canada, and how long does it usually take?",
	}
}

// PreviewShop is the store's own brand for previews, as Settings › Brand shows it.
type PreviewShop struct {
	Name         string `json:"name,omitempty" maxLength:"200"`
	LogoURL      string `json:"logo_url,omitempty" maxLength:"2048"`
	PrimaryColor string `json:"primary_color,omitempty" maxLength:"7"`
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// SampleFor is SampleIn the store's market with the store's brand; values that are not a name, an http(s) URL or a
// hex colour are ignored.
func SampleFor(brand PreviewShop, m Market) map[string]any {
	vars := SampleIn(m)
	shop := vars["shop"].(map[string]any)
	if name := strings.TrimSpace(brand.Name); name != "" {
		shop["name"] = name
	}
	if u, err := url.Parse(brand.LogoURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		shop["logo_url"] = brand.LogoURL
	}
	if hexColor.MatchString(brand.PrimaryColor) {
		shop["primary_color"] = brand.PrimaryColor
	}
	return vars
}

// sampleImage is a flat product placeholder, inline so previews never fetch anything.
func sampleImage(hex string) string {
	return "data:image/svg+xml,%3Csvg xmlns=%27http://www.w3.org/2000/svg%27 width=%2756%27 height=%2756%27%3E%3Crect width=%2756%27 height=%2756%27 fill=%27%23" + hex + "%27/%3E%3C/svg%3E"
}
