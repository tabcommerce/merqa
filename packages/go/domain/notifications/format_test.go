package notifications

import "testing"

// Order mails print amounts and the built-in payment method as the shop's theme does in the order's
// language (s6 regression follow-up): "1.234,50 €" and "Nachnahme" in German, "€1,234.50" and "货到付款"
// in Chinese. A payment title the merchant wrote stays as written.
func TestOrderMailFormatsAmountsAndPaymentInTheOrderLanguage(t *testing.T) {
	for _, tc := range []struct {
		locale, method, total, line, refund, payment string
	}{
		{"de_DE", "Cash on delivery", "1.234,50 €", "70,21 €", "75,11 €", "Nachnahme"},
		{"zh_CN", "Cash on delivery", "€1,234.50", "€70.21", "€75.11", "货到付款"},
		{"en_US", "Cash on delivery", "€1,234.50", "€70.21", "€75.11", "Cash on delivery"},
		{"de_DE", "Rechnung (14 Tage)", "1.234,50 €", "70,21 €", "75,11 €", "Rechnung (14 Tage)"},
	} {
		vars := map[string]any{"order": map[string]any{
			"currency": "EUR", "total_formatted": "1234.50", "payment_method": tc.method,
			"items": []any{map[string]any{"total_formatted": "70.21"}},
		}}
		f := FormatOrderVariables(vars, tc.locale)
		o := vars["order"].(map[string]any)
		line := o["items"].([]any)[0].(map[string]any)["total_formatted"]
		if o["total_formatted"] != tc.total || line != tc.line || f.Amount("75.11") != tc.refund || o["payment_method"] != tc.payment {
			t.Errorf("%s: total %q, line %q, refund %q, payment %q; want %q, %q, %q, %q", tc.locale,
				o["total_formatted"], line, f.Amount("75.11"), o["payment_method"], tc.total, tc.line, tc.refund, tc.payment)
		}
	}
}
