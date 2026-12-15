package starter_test

import (
	"encoding/json"
	"strings"
	"testing"

	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/values"
)

func withdrawalLocale(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := starter.LocaleFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Withdrawal map[string]string }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file.Withdrawal
}

// Article 11a of Directive (EU) 2023/2673 in its official language versions
// (and BGB § 356a for German): the entry and the confirmation button default
// to these words. Arabic and Japanese are not EU languages.
// Dutch and Polish follow the directive's label ("herroep hier de
// overeenkomst", "odstąp od umowy tutaj").
func TestStarterWithdrawalLegalLabels(t *testing.T) {
	official := map[string][2]string{
		"en.default": {"Withdraw from contract here", "Confirm withdrawal"},
		"de":         {"Vertrag widerrufen", "Widerruf bestätigen"},
		"fr":         {"Renoncer au contrat ici", "Confirmer la rétractation"},
		"es":         {"Desistir del contrato aquí", "Confirmar desistimiento"},
		"nl":         {"Herroep hier de overeenkomst", "Herroeping bevestigen"},
		"pl":         {"Odstąp od umowy tutaj", "Potwierdź odstąpienie"},
		"it":         {"Recedere dal contratto qui", "Confermare il recesso"},
		"pt":         {"Retratar-se do contrato aqui", "Confirmar a retratação"},
		"sv":         {"Frånträd avtalet här", "Bekräfta frånträdande"},
		"da":         {"Fortryd aftalen her", "Bekræft fortrydelse"},
		"nb":         {"Gå fra avtalen her", "Bekreft bruk av angreretten"},
		"fi":         {"Peruuta sopimus tästä", "Vahvista peruuttaminen"},
		"cs":         {"Odstoupit od smlouvy zde", "Potvrdit odstoupení"},
	}
	english := withdrawalLocale(t, "en.default")
	for _, name := range []string{"en.default", "de", "fr", "es", "ar", "ja", "nl", "pl", "it", "pt", "sv", "da", "nb", "fi", "cs"} {
		labels := withdrawalLocale(t, name)
		for key := range english {
			if strings.TrimSpace(labels[key]) == "" {
				t.Errorf("%s: withdrawal.%s is missing", name, key)
			}
		}
		if len(labels) != len(english) {
			t.Errorf("%s: %d withdrawal keys, English has %d", name, len(labels), len(english))
		}
		if want, ok := official[name]; ok && (labels["entry"] != want[0] || labels["confirm"] != want[1]) {
			t.Errorf("%s: entry %q confirm %q, official %q", name, labels["entry"], labels["confirm"], want)
		}
	}
}

func withdrawalBindings(t *testing.T, locale, language, reference string) values.Bindings {
	direction := "ltr"
	if language == "ar" {
		direction = "rtl"
	}
	name := language
	if language == "en" {
		name = "en.default"
	}
	return values.Bindings{"withdrawal": map[string]any{
		"language": language, "direction": direction, "market": "de", "locale": locale,
		"order_reference": reference, "labels": withdrawalLocale(t, name), "direct_proof": true,
	}}
}

// The published template takes the theme's head (fonts, colours, theme.css)
// but none of the sections that need page data. The server renders the same
// file as the stock form with only withdrawal bindings and no theme reader:
// it must still be a whole document.
func TestStarterWithdrawalPage(t *testing.T) {
	r, _ := reader(t)
	b := withdrawalBindings(t, "de_DE", "de", `DE-42"><script>`)
	out, err := client.RenderPage(workerContext(t), r, "withdrawal", b, client.Options{Locale: "de_DE"})
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{`<html lang="de" dir="ltr"`, `<title>Vertrag widerrufen</title>`, `theme.css`, `--merqa-font-body`, `<h1`, `>Vertrag widerrufen</h1>`, `Widerruf bestätigen`, `value="DE-42&#34;&gt;&lt;script&gt;"`, `/__merqa/withdrawal.js`, `/__merqa/challenge/client.js`, `name="referrer" content="no-referrer"`} {
		if !strings.Contains(html, want) {
			t.Errorf("published page lacks %q", want)
		}
	}
	for _, unwanted := range []string{`data-merqa-section-group="header-group"`, `data-merqa-section-group="footer-group"`, `cart.js`, `<script>`, "translation missing", "Liquid error"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("published page has %q", unwanted)
		}
	}
	if strings.Count(html, "Widerruf bestätigen") != 1 {
		t.Error("the confirmation words belong to the final button only")
	}

	stock, err := starter.WithdrawalTemplate()
	if err != nil {
		t.Fatal(err)
	}
	// A page always supplies settings, even with no config. Clear them
	// to reproduce the standalone template context.
	fallback := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"templates/withdrawal.liquid": append([]byte("{% assign settings = nil %}"), stock...),
		"layout/theme.liquid":         []byte("{{ content_for_layout }}"),
	}}
	out, err = client.RenderPage(workerContext(t), fallback, "withdrawal", withdrawalBindings(t, "ar", "ar", "A-1"))
	if err != nil {
		t.Fatal(err)
	}
	html = string(out)
	for _, want := range []string{`<!doctype html>`, `<html lang="ar" dir="rtl"`, `<style>`, `name="viewport"`, `value="A-1"`, `/__merqa/withdrawal.js`, `</html>`} {
		if !strings.Contains(html, want) {
			t.Errorf("stock page lacks %q", want)
		}
	}
	if strings.Contains(html, "theme.css") {
		t.Error("the stock page has no theme assets")
	}
}

// With the store's page data the withdrawal page wears the store's header, footer and privacy controls, keeps its
// own title and referrer policy; without it (the platform could not read the store) it stays bare.
func TestStarterWithdrawalPageWearsTheStoreChrome(t *testing.T) {
	b := consentBindings("required")
	b["withdrawal"] = withdrawalBindings(t, "de_DE", "de", "DE-42")["withdrawal"]
	b["localization"] = map[string]interface{}{"language": map[string]interface{}{"iso_code": "de", "dir": "ltr", "locale": "de_DE"}}
	html := renderWith(t, nil, "withdrawal", b)
	for _, want := range []string{`data-merqa-section-group="header-group"`, `data-merqa-section-group="footer-group"`, `<merqa-consent`, `<title>Vertrag widerrufen &ndash; Demo &amp; Co</title>`, `name="referrer" content="no-referrer"`, `value="DE-42"`, `/__merqa/withdrawal.js`} {
		if !strings.Contains(html, want) {
			t.Errorf("withdrawal page with store data lacks %q", want)
		}
	}
	r, _ := reader(t)
	out, err := client.RenderPage(workerContext(t), r, "withdrawal", withdrawalBindings(t, "de_DE", "de", "DE-42"), client.Options{Locale: "de_DE"})
	if err != nil {
		t.Fatal(err)
	}
	if bare := string(out); strings.Contains(bare, `data-merqa-section-group="header-group"`) || strings.Contains(bare, "<merqa-consent") || !strings.Contains(bare, "<title>Vertrag widerrufen</title>") {
		t.Error("without store data the page must stay bare")
	}
}

// The entry is a footer link on every themed page of an enabled market
// (routes.withdrawal_url), in the Policies and links section and in the
// footer's own policy row; a market with the function off has none.
func TestStarterWithdrawalFooterLink(t *testing.T) {
	on := bindings()
	on["routes"].(map[string]interface{})["withdrawal_url"] = "/de/withdrawal/"
	link := `href="/de/withdrawal/"`
	if html := renderWith(t, nil, "page", on); strings.Count(html, link) != 1 || !strings.Contains(html, ">Withdraw from contract here</a>") {
		t.Errorf("footer link: %d", strings.Count(html, link))
	}
	if html := renderWith(t, nil, "page", bindings()); strings.Contains(html, "/withdrawal/") {
		t.Error("a market without the function shows a withdrawal link")
	}
	own := map[string][]byte{"sections/footer-group.json": []byte(`{"type":"footer","name":"Footer","sections":{"footer":{"type":"footer","settings":{"show_policies":true}}},"order":["footer"]}`)}
	if html := renderWith(t, own, "page", on); strings.Count(html, link) != 1 {
		t.Errorf("footer policy row: %d", strings.Count(html, link))
	}
}

// A statement whose reference and email match no order gets no customer
// email, and the receipt must not reveal whether one matched
// (withdrawal.md "Recording, acknowledgement and abuse controls"): the line
// is conditional in every language. The summary names the items field
// without the form's "(optional)".
func TestStarterWithdrawalReceiptRevealsNoMatch(t *testing.T) {
	english := withdrawalLocale(t, "en.default")
	if english["email_sent"] != "If these details match an order, an acknowledgement is emailed to the address on that order. Keep this receipt." {
		t.Errorf("receipt line: %q", english["email_sent"])
	}
	unconditional := map[string]string{
		"en.default": "An acknowledgement is emailed to the address on the order.",
		"de":         "Eine Eingangsbestätigung geht per E-Mail an die Adresse der Bestellung.",
		"fr":         "Un accusé de réception est envoyé par e-mail à l’adresse de la commande.",
		"es":         "Se envía un acuse de recibo por correo electrónico a la dirección del pedido.",
		"ar":         "يُرسل إشعار الاستلام بالبريد الإلكتروني إلى عنوان الطلب.",
		"ja":         "受領確認は注文時のメールアドレスに送信されます。",
	}
	for name, old := range unconditional {
		labels := withdrawalLocale(t, name)
		if labels["email_sent"] == old || strings.TrimSpace(labels["email_sent"]) == "" {
			t.Errorf("%s: the receipt still promises an email: %q", name, labels["email_sent"])
		}
		if labels["items"] == "" || labels["items"] == labels["part"] {
			t.Errorf("%s: summary label %q", name, labels["items"])
		}
	}
	html := renderWith(t, nil, "withdrawal", withdrawalBindings(t, "en_US", "en", ""))
	if !strings.Contains(html, `<dt>Items</dt><dd data-field="part"`) || strings.Contains(html, `<dt>Which items (optional)</dt>`) {
		t.Errorf("summary label: %s", between(html, "<dl>", "</dl>"))
	}
	if !strings.Contains(html, `>Which items (optional)</label>`) {
		t.Error("the form keeps its own label")
	}
}
