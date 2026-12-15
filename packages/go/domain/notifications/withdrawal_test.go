package notifications

import (
	"context"
	"strings"
	"testing"
)

func TestWithdrawalTemplates(t *testing.T) {
	for _, key := range []string{"customer_withdrawal", "merchant_withdrawal"} {
		tpl, ok := Default(key)
		if !ok || !tpl.Enabled || !OrderTemplate(key) {
			t.Fatalf("missing editable order template %s", key)
		}
		out, err := Render(context.Background(), tpl, map[string]any{"withdrawal": map[string]any{"name": "Ada <A>", "email": "ada@example.test", "order_reference": "DE-42", "part": "Blue shirt", "received_at": "2026-11-29T12:00:00Z", "matched": false}})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"Ada &lt;A&gt;", "ada@example.test", "DE-42", "Blue shirt", "2026-11-29T12:00:00Z"} {
			if !strings.Contains(out.HTML, s) {
				t.Fatalf("%s omitted %s", key, s)
			}
		}
		if strings.Contains(out.HTML, "Unmatched") != (key == "merchant_withdrawal") {
			t.Fatal("matching result in wrong audience")
		}
	}
}
