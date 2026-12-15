package notifications

import (
	"context"
	"strings"
	"testing"
)

// s6 follow-up: the admin's email preview showed a German store "$121.70" — a fixed US-dollar sample.
// It now reads in the store's default market, as that market's emails print money.
func TestSampleReadsInTheStoreMarket(t *testing.T) {
	for _, c := range []struct {
		market                          Market
		total, item, refund, plainTotal string
	}{
		{usSample, "$121.70", "$68.00", "$68.00", "121.70"},
		{Market{Currency: "EUR", Decimals: 2, Locale: "de_DE"}, "121,70 €", "68,00 €", "68,00 €", "121.70"},
		{Market{Currency: "EUR", Decimals: 2, Locale: "zh_CN"}, "€121.70", "€68.00", "€68.00", "121.70"},
		{Market{Currency: "JPY", Decimals: 0, Locale: "ja"}, "¥122", "¥68", "¥68", "122"},
		{Market{Currency: "KWD", Decimals: 3, Locale: "en"}, "121.700", "68.000", "68.000", "121.700"},
	} {
		vars := SampleIn(c.market)
		order := vars["order"].(map[string]any)
		item := order["items"].([]any)[0].(map[string]any)
		if !strings.Contains(order["total_formatted"].(string), c.total) || !strings.Contains(item["total_formatted"].(string), c.item) ||
			!strings.Contains(vars["refund"].(map[string]any)["amount_formatted"].(string), c.refund) || order["total"] != c.plainTotal || order["currency"] != c.market.Currency {
			t.Errorf("%+v: total %q item %q refund %q plain %q currency %q", c.market, order["total_formatted"], item["total_formatted"],
				vars["refund"].(map[string]any)["amount_formatted"], order["total"], order["currency"])
		}
		if c.market.Currency != "USD" {
			for _, k := range []string{"subtotal_formatted", "discount_formatted", "shipping_formatted", "tax_formatted"} {
				if strings.Contains(order[k].(string), "$") {
					t.Errorf("%+v: %s still in dollars: %q", c.market, k, order[k])
				}
			}
		}
	}
	// The shipment shares the sample shirt, so it reads in the same money.
	vars := SampleFor(PreviewShop{Name: "Köln Kaffee"}, Market{Currency: "EUR", Decimals: 2, Locale: "de_DE"})
	if shirt := vars["shipment"].(map[string]any)["items"].([]any)[0].(map[string]any); shirt["total_formatted"] != "68,00 €" || vars["shop"].(map[string]any)["name"] != "Köln Kaffee" {
		t.Fatalf("branded German sample: %v", vars)
	}
	rendered, err := Render(context.Background(), mustDefault(t, "customer_processing_order"), SampleIn(Market{Currency: "EUR", Decimals: 2, Locale: "de_DE"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rendered.HTML, "$") || !strings.Contains(rendered.HTML, "121,70") {
		t.Fatalf("German preview still prints dollars")
	}
}

// A preview or test of a real order prints its amounts as its delivery does: in its own currency and
// language, else the store market's, never as PostgreSQL's plain "1239.40".
func TestTestVariablesPrintTheOrderAsItsEmailDoes(t *testing.T) {
	de := Market{Currency: "EUR", Decimals: 2, Locale: "de_DE"}
	live := func(locale string) map[string]any {
		return map[string]any{"order": map[string]any{"id": "2", "currency": "EUR", "locale": locale, "payment_method": "Cash on delivery",
			"total_formatted": "1239.40", "subtotal_formatted": "1234.50", "items": []any{map[string]any{"name": "Canvas Tote", "total_formatted": "1234.50"}}}}
	}
	for _, c := range []struct{ locale, total, item, payment string }{
		{"", "1.239,40 €", "1.234,50 €", "Nachnahme"},
		{"zh_CN", "€1,239.40", "€1,234.50", "货到付款"},
	} {
		l := live(c.locale)
		FormatLive(l, de)
		order := TestVariables(l, de)["order"].(map[string]any)
		item := order["items"].([]any)[0].(map[string]any)
		if order["total_formatted"] != c.total || order["subtotal_formatted"] != c.item || item["total_formatted"] != c.item || order["payment_method"] != c.payment {
			t.Errorf("locale %q: %v", c.locale, order)
		}
	}
}

func mustDefault(t *testing.T, key string) EmailTemplate {
	t.Helper()
	tpl, ok := Default(key)
	if !ok {
		t.Fatalf("no default %s", key)
	}
	return tpl
}
