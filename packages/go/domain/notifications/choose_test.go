package notifications

import (
	"strings"
	"tabcommerce.io/domain/notifications/catalog"
	"testing"
)

func TestChooseOrderEmail(t *testing.T) {
	const key = "customer_invoice"
	legacy, _ := Default(key)
	legacy.Subject = "old legal copy"
	de := legacy
	de.Subject = "new German text"
	ja := legacy
	ja.Subject = "Japanese text"
	for _, tc := range []struct {
		lang, def           string
		texts               map[string]EmailTemplate
		legacy              bool
		kind, used, subject string
	}{
		{"ja_JP", "de", map[string]EmailTemplate{"ja": ja}, true, "own", "ja", ja.Subject},
		{"de_AT", "de", map[string]EmailTemplate{"de": de}, true, "own", "de", de.Subject},
		{"", "de", nil, true, "own", "de", legacy.Subject},
		{"pl_PL", "de", nil, true, "built_in", "pl", ""},
		{"ja", "de", nil, true, "default_language", "de", legacy.Subject},
		{"ja", "de", nil, false, "default_language", "de", ""},
		{"ar", "ja", nil, false, "english", "en", ""},
	} {
		live, _ := Default(key)
		if tc.legacy {
			live = legacy
		}
		got, src := ChooseOrderEmail(key, tc.lang, tc.def, tc.texts, live, ShippedOrderEmails)
		if got.Subject == "" || (tc.subject != "" && got.Subject != tc.subject) || src.Kind != tc.kind || src.Language != tc.used {
			t.Errorf("%s/%s: %q %+v", tc.lang, tc.def, got.Subject, src)
		}
	}
	broken := NewOrderEmails(map[string]catalog.Phrases{"qps": {}})
	got, src := ChooseOrderEmail(key, "qps", "de", nil, legacy, broken)
	if got != legacy || src.Kind != "default_language" || src.FallbackReason != "order_email_catalog_fallback" {
		t.Fatalf("broken catalog skipped the merchant default: %+v", src)
	}
	for locale, want := range map[string]string{"DE_AT_formal": "de", "zh-TW": "zh", "abc": "abc", "d": "", "d1": "", "abcd": ""} {
		if got := BaseLanguage(locale); got != want {
			t.Errorf("%s => %s", locale, got)
		}
	}
}

func TestLocalizedOrderLegalText(t *testing.T) {
	for lang := range ShippedOrderEmails.languages {
		for _, key := range []string{"customer_processing_order", "customer_on_hold_order", "customer_completed_order", "customer_withdrawal"} {
			live, _ := Default(key)
			live.HTML = "legacy body"
			defaultLang := "de"
			if lang == "de" {
				defaultLang = "en"
			}
			tpl, src := ChooseOrderEmail(key, lang, defaultLang, nil, live, ShippedOrderEmails)
			if src.Language != lang || src.Kind != "built_in" {
				t.Fatalf("expected shipped %s/%s", key, lang)
			}
			vars := Sample()
			vars["order"].(map[string]any)["confirmation_policies"] = []map[string]any{{"title": "Terms & returns", "url": "https://shop.example/terms", "text": "Merchant clause <A>"}, {"title": "Withdrawal", "text": "Merchant withdrawal instructions"}}
			vars["order"].(map[string]any)["acknowledgements"] = []map[string]any{{"text": "Buyer agreed <B>"}}
			vars["withdrawal"] = map[string]any{"name": "Buyer <C>", "email": "buyer@example.test", "order_reference": "REF-47", "part": "Only item D", "received_at": "2026-11-30T12:00:00Z"}
			out, err := Render(t.Context(), tpl, vars)
			if err != nil {
				t.Fatal(err)
			}
			facts := []string{"Terms &amp; returns", "https://shop.example/terms", "Merchant clause &lt;A&gt;", "Merchant withdrawal instructions", "Buyer agreed &lt;B&gt;"}
			if key == "customer_withdrawal" {
				facts = []string{"Buyer &lt;C&gt;", "buyer@example.test", "REF-47", "Only item D", "2026-11-30T12:00:00Z"}
			}
			for _, fact := range facts {
				if !strings.Contains(out.HTML, fact) {
					t.Errorf("%s/%s missing %q", lang, key, fact)
				}
			}
		}
	}
}

func TestNorwegianOrderEmail(t *testing.T) {
	const key = "customer_invoice"
	live, _ := Default(key)
	nb := live
	nb.Subject = "Bokmål merchant text"
	exact := live
	exact.Subject = "Exact merchant text"
	for _, locale := range []string{"nb_NO", "no", "no_NO", "nn_NO"} {
		t.Run(locale, func(t *testing.T) {
			code := BaseLanguage(locale)
			if got := ShippedOrderEmails.Language(locale); got != "nb" {
				t.Fatalf("built-in language = %q", got)
			}
			chosen, source := ChooseOrderEmail(key, locale, "de", nil, live, ShippedOrderEmails)
			builtin, err := ShippedOrderEmails.Template("nb", key)
			if err != nil || chosen != builtin || source.Kind != "built_in" || source.Language != "nb" {
				t.Fatalf("built-in: %+v, %v", source, err)
			}
			texts := map[string]EmailTemplate{"nb": nb}
			chosen, source = ChooseOrderEmail(key, locale, "de", texts, live, ShippedOrderEmails)
			// Older Bridge contexts only take an explicit default text (Kind == "own").
			if code != "nb" {
				_, legacy := ChooseOrderEmail(key, "", code, texts, live, ShippedOrderEmails)
				if legacy.Kind == "own" {
					t.Fatalf("inherited text marked as an explicit default: %+v", legacy)
				}
			}
			item := OrderEmailEditor(code, "de", texts, live, ShippedOrderEmails)
			if chosen != nb || source.Language != "nb" || source.BuiltIn || item.Template != nb || !item.BuiltIn || item.Customized != (code == "nb") || (code != "nb" && (item.Uses == nil || *item.Uses != "nb")) {
				t.Fatalf("merchant Bokmål: %+v, customized=%v, uses=%v", source, item.Customized, item.Uses)
			}
			texts[code] = exact
			chosen, source = ChooseOrderEmail(key, locale, "de", texts, live, ShippedOrderEmails)
			if chosen != exact || source.Kind != "own" || source.Language != code {
				t.Fatalf("exact merchant text: %+v", source)
			}
			_, source = ChooseOrderEmail(key, locale, "de", nil, live, ShippedOrderEmails, "nb")
			if source.Language != "de" {
				t.Fatalf("failed Bokmål built-in was not skipped: %+v", source)
			}
		})
	}
}
