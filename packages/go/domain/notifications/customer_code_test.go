package notifications

import (
	"strings"
	"testing"
)

// The subject and body use the shopper's language. The footer keeps the code private.
func TestCustomerCodeReadsInTheShoppersLanguage(t *testing.T) {
	vars := map[string]any{"shop": map[string]any{"name": "Laden & Co"}, "code": "117277"}
	for _, c := range []struct{ lang, subject, body string }{
		{"en", "117277 is your Laden & Co sign-in code", "Enter this code to sign in to Laden &amp; Co. It expires in 10 minutes."},
		{"de", "117277 ist Ihr Anmeldecode für Laden & Co", "Geben Sie diesen Code ein, um sich bei Laden &amp; Co anzumelden."},
		{"zh", "117277 是您在 Laden & Co 的登录验证码", "输入此验证码即可登录 Laden &amp; Co。"},
	} {
		tpl, err := ShippedOrderEmails.Template(c.lang, "customer_code")
		if err != nil {
			t.Fatal(err)
		}
		got, err := Render(t.Context(), tpl, vars)
		if err != nil {
			t.Fatalf("%s: %v", c.lang, err)
		}
		if c.lang == "en" && (strings.Contains(got.HTML, "reply to this email") || !strings.Contains(got.HTML, "share this code")) {
			t.Error("sign-in email needs a private-code reminder without a reply request")
		}
		if got.Subject != c.subject || !strings.Contains(got.HTML, c.body) || !strings.Contains(got.HTML, "117277") || !strings.Contains(got.HTML, `<html lang="`+c.lang+`">`) {
			t.Fatalf("%s: subject %q\n%s", c.lang, got.Subject, got.HTML)
		}
	}
}
