package storefront_test

import (
	"context"
	"testing"

	"tabcommerce.io/domain/storefront"
	bridge "tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	themevalues "tabcommerce.io/themeproto/values"
)

// N-4 (s6 regression): a German market printed theme prices as "€70.21" while cart, checkout and
// mail wrote "70,21 €". The shop's money style now follows its locale.
func TestMoneyFollowsTheMarketLocale(t *testing.T) {
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	for _, tc := range []struct {
		locale, currency, symbol string
		want                     string
	}{
		{"de_DE", "EUR", "€", "70,21 €|1.234,50 €"},
		{"de", "EUR", "€", "70,21 €|1.234,50 €"},
		{"zh_CN", "EUR", "€", "€70.21|€1,234.50"},
		{"zh-CN", "CNY", "¥", "¥70.21|¥1,234.50"},
		{"en_US", "USD", "$", "$70.21|$1,234.50"},
		{"en_US", "CHF", "CHF", "CHF 70.21|CHF 1,234.50"},
		{"fr_FR", "EUR", "€", "70,21 €|1 234,50 €"},
		{"es_ES", "EUR", "€", "70,21 €|1.234,50 €"},
		{"es_MX", "MXN", "MX$", "MX$70.21|MX$1,234.50"},
		{"nl_NL", "EUR", "€", "€ 70,21|€ 1.234,50"},
		{"de_CH", "CHF", "CHF", "CHF 70.21|CHF 1'234.50"},
		{"pt_BR", "BRL", "R$", "R$ 70,21|R$ 1.234,50"},
		{"", "USD", "$", "$70.21|$1,234.50"},
		{"not a locale", "USD", "$", "$70.21|$1,234.50"},
	} {
		shop := bridge.Shop{Locale: tc.locale, Currency: tc.currency, CurrencySymbol: tc.symbol, CurrencyDecimals: 2}
		storefront.LocalizeMoney(&shop)
		format := storefront.MoneyFormat(shop)
		got := render(t, ctx, format, 7021, 2) + "|" + render(t, ctx, format, 123450, 2)
		if got != tc.want {
			t.Errorf("%s %s: money_format %q renders %q, want %q", tc.locale, tc.currency, format, got, tc.want)
		}
	}
}

func render(t *testing.T, ctx context.Context, format string, minor, decimals int) string {
	t.Helper()
	files := themeproto.OverlayReader{Base: themeproto.FSReader{}, Files: map[string][]byte{
		"layout/theme.liquid":         []byte(`{{ content_for_layout }}`),
		"templates/index.liquid":      []byte(`{{ price | money }}`),
		"config/settings_schema.json": []byte(`[]`),
		"config/settings_data.json":   []byte(`{"current":{}}`),
	}}
	out, err := client.RenderPage(ctx, files, "index",
		themevalues.Bindings{"price": minor, "shop": map[string]interface{}{"money_format": format, "currency_decimals": decimals}})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// Mails and the order pages' formatted totals print amounts with FormatMoney and FormatAmount (s6
// regression follow-up): they read exactly as the theme's money filter prints the same shop.
func TestFormatMoneyReadsAsTheThemePrintsIt(t *testing.T) {
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	for _, locale := range []string{"de_DE", "zh_CN", "en_US", "fr_FR", "es_ES", "es_MX", "nl_NL", "de_CH", "pt_BR", "pt_PT", "pl_PL", "sv_SE", "ja_JP", "ar", ""} {
		for _, currency := range []string{"EUR", "USD", "CHF", "JPY", "PLN", "SEK", "XYZ"} {
			decimals := 2
			if currency == "JPY" {
				decimals = 0
			}
			shop := bridge.Shop{Locale: locale, Currency: currency, CurrencySymbol: storefront.CurrencySymbol(currency), CurrencyDecimals: decimals}
			storefront.LocalizeMoney(&shop)
			format := storefront.MoneyFormat(shop)
			for _, minor := range []int64{0, 5, 7021, 123450, 100000000, -7021} {
				want := render(t, ctx, format, int(minor), decimals)
				if got := storefront.FormatMoney(minor, decimals, currency, locale); got != want {
					t.Errorf("FormatMoney(%d, %d, %s, %q) = %q, the theme prints %q", minor, decimals, currency, locale, got, want)
				}
			}
		}
	}
	for _, tc := range []struct{ raw, currency, locale, want string }{
		{"1234.50", "EUR", "de_DE", "1.234,50\u00a0€"},
		{"69.02", "EUR", "zh_CN", "€69.02"},
		{"0.00", "EUR", "fr_FR", "0,00\u00a0€"},
		{"-5.90", "EUR", "de_DE", "-5,90\u00a0€"},
		{"123456789012345678901.25", "EUR", "de_DE", "123.456.789.012.345.678.901,25\u00a0€"},
		{"", "EUR", "de_DE", ""},
		{"n/a", "EUR", "de_DE", "n/a EUR"},
	} {
		if got := storefront.FormatAmount(tc.raw, tc.currency, tc.locale); got != tc.want {
			t.Errorf("FormatAmount(%q, %s, %s) = %q, want %q", tc.raw, tc.currency, tc.locale, got, tc.want)
		}
	}
}

// Built-in payment methods named by Merqa read in the shopper's language; a merchant's own title is theirs.
func TestPaymentTitleFollowsTheLocale(t *testing.T) {
	for _, tc := range []struct{ method, title, locale, want string }{
		{"cod", "Cash on delivery", "de_DE", "Nachnahme"},
		{"cod", "", "zh_CN", "货到付款"},
		{"cod", "Cash on delivery", "en_US", "Cash on delivery"},
		{"cod", "Barzahlung bei Abholung", "zh_CN", "Barzahlung bei Abholung"},
		{"bacs", "Direct bank transfer", "fr_FR", "Virement bancaire"},
		{"merqa_stripe", "Credit / debit card", "de_DE", "Kredit- / Debitkarte"},
		{"merqa_paypal", "PayPal", "de_DE", "PayPal"},
		{"", "Cash on delivery", "de_DE", "Nachnahme"},
		{"", "Rechnung", "de_DE", "Rechnung"},
		{"cod", "Cash on delivery", "xx", "Cash on delivery"},
		{"cod", "Cash on delivery", "", "Cash on delivery"},
	} {
		if got := storefront.PaymentTitle(tc.method, tc.title, tc.locale); got != tc.want {
			t.Errorf("PaymentTitle(%q, %q, %q) = %q, want %q", tc.method, tc.title, tc.locale, got, tc.want)
		}
	}
}
