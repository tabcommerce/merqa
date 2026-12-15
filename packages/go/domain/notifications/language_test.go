package notifications

import (
	"strings"
	"sync"
	"testing"

	"tabcommerce.io/domain/notifications/catalog"
	"tabcommerce.io/domain/notifications/catalog/testcatalog"
)

func TestOrderCatalog(t *testing.T) {
	for _, lang := range []string{"it", "pt", "sv", "da", "nb", "fi", "cs"} {
		if got := ShippedOrderEmails.Language(lang); got != lang {
			t.Errorf("shipped language %q resolved to %q", lang, got)
		}
	}
	catalogs := NewOrderEmails(map[string]catalog.Phrases{"qps": testcatalog.Phrases})
	seen := map[string]bool{}
	for _, en := range Defaults() {
		if !LocalizedOrderTemplate(en.Key) {
			continue
		}
		pseudo, err := catalogs.Template("qps", en.Key)
		if err != nil {
			t.Fatal(err)
		}
		for _, phrase := range testcatalog.Phrases {
			if strings.Contains(pseudo.Subject+pseudo.HTML, "«"+phrase.ID+"»") {
				seen[phrase.ID] = true
			}
		}
		got, err := Render(t.Context(), pseudo, Sample())
		if err != nil || !strings.Contains(got.Subject, "«") || !strings.Contains(got.HTML, "«") || strings.Contains(got.HTML, "[[") {
			t.Fatalf("%s: %s, %v", en.Key, got.Subject, err)
		}
		if en.Key == "customer_invoice" && (!strings.Contains(got.Subject, "1001") || !strings.Contains(got.HTML, "Alex")) {
			t.Fatal("lost interpolation")
		}
	}
	for _, p := range testcatalog.Phrases {
		if !seen[p.ID] {
			t.Errorf("unused phrase %s", p.ID)
		}
	}
	for _, tc := range []struct{ text string }{{""}, {"wrong {unknown}"}, {"{{ customer.email }}"}} {
		bad := testcatalog.Phrases
		for i, p := range bad {
			if p.ID == "invoice.subject" {
				bad[i].Text = tc.text
			}
		}
		emails := NewOrderEmails(map[string]catalog.Phrases{"qps": bad})
		if _, err := emails.Template("qps", "customer_invoice"); err == nil || err.Error() != "missing or invalid order email phrase invoice.subject" {
			t.Errorf("broken phrase %q: %v", tc.text, err)
		}
	}
}

func TestShippedEmailTemplates(t *testing.T) {
	for lang := range catalog.Shipped {
		if got := ShippedOrderEmails.Language(lang); got != lang {
			t.Errorf("shipped %q resolved to %q", lang, got)
		}
		for _, key := range keys {
			t.Run(lang+"/"+key, func(t *testing.T) {
				tpl, err := ShippedOrderEmails.Template(lang, key)
				if lang != "en" && !LocalizedOrderTemplate(key) {
					if tpl != (EmailTemplate{}) || err == nil || err.Error() != "missing order email "+lang+"/"+key {
						t.Fatalf("unexpected translation or error: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := Validate(tpl); err != nil {
					t.Fatal(err)
				}
				if _, err := Render(t.Context(), tpl, Sample()); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestConcurrentOrderEmailFirstUse(t *testing.T) {
	languages := map[string]catalog.Phrases{"nb": catalog.Bokmal, "de": catalog.German}
	emails := NewOrderEmails(languages)
	clear(languages) // Construction takes a snapshot, even before first use.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, locale := range []string{"no_NO", "nn_NO", "de_AT"} {
		for _, key := range []string{"customer_invoice", "customer_code"} {
			lang := ShippedOrderEmails.Language(locale)
			want, err := ShippedOrderEmails.Template(lang, key)
			if err != nil {
				t.Fatal(err)
			}
			for range 8 {
				wg.Go(func() {
					<-start
					got, err := emails.Template(emails.Language(locale), key)
					if err != nil || got != want {
						t.Errorf("%s/%s: wrong template or error: %v", locale, key, err)
					}
				})
			}
		}
	}
	close(start)
	wg.Wait()
}

func TestOrderCustomization(t *testing.T) {
	current, _ := Default("customer_invoice")
	older := current
	// Before the summary named included tax, this shared part had one tax label.
	older.HTML = strings.Replace(older.HTML, "{% if order.tax_included %}Taxes (included){% else %}Taxes{% endif %}", "Taxes", 1)
	if older.HTML == current.HTML {
		t.Fatal("missing baseline fixture")
	}
	disabled := current
	disabled.Enabled = false
	for _, v := range []EmailTemplate{current, disabled, older} {
		if Customized(v) {
			t.Error("built-in classified as edited")
		}
	}
	for _, v := range []EmailTemplate{current, older} {
		v.Subject += "!"
		if !Customized(v) {
			t.Error("subject edit lost")
		}
		v.Subject = current.Subject
		v.HTML += " "
		if !Customized(v) {
			t.Error("body edit lost")
		}
	}
}

// An order shown with tax names the tax its total already holds; any other order keeps the plain tax row.
func TestOrderSummaryNamesIncludedTax(t *testing.T) {
	for _, c := range []struct {
		lang, included, plain string
	}{{"en", ">Taxes (included)<", ">Taxes<"}, {"de", ">Inkl. MwSt.<", ">Steuern<"}, {"zh", ">含税<", ">税费<"}} {
		tpl, err := ShippedOrderEmails.Template(c.lang, "customer_processing_order")
		if err != nil {
			t.Fatal(err)
		}
		for _, included := range []bool{true, false} {
			vars := Sample()
			vars["order"].(map[string]any)["tax_included"] = included
			out, err := Render(t.Context(), tpl, vars)
			if err != nil {
				t.Fatal(err)
			}
			want, absent := c.plain, c.included
			if included {
				want, absent = c.included, c.plain
			}
			if !strings.Contains(out.HTML, want) || strings.Contains(out.HTML, absent) {
				t.Errorf("%s included=%t: want %s without %s", c.lang, included, want, absent)
			}
		}
	}
}
