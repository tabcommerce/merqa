package storefront

import (
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/storefront/internal/modules/pages"
)

// Only the receipt pages download the purchase observer (analytics.md "Google tag purchase").
func TestReceiptTagScriptCarriesThePurchaseObserver(t *testing.T) {
	if n := strings.Count(string(googleTagScript), receiptTagSlot); n != 1 {
		t.Fatalf("google-tag.js has %d receipt slots, want 1", n)
	}
	receipt := string(receiptTagScript)
	if strings.Contains(receipt, receiptTagSlot) || !strings.Contains(receipt, strings.TrimSpace(googleTagReceipt)) {
		t.Fatal("receipt script does not carry the purchase observer in place of the slot")
	}
	for _, every := range []string{string(googleTagScript), string(analyticsScript)} {
		if strings.Contains(every, "orders/receipt") || strings.Contains(every, "merqa_gtm_purchases") {
			t.Fatal("an every-page script carries the receipt observer")
		}
	}
	w := httptest.NewRecorder()
	page := &pages.CheckoutPage{ReceiptKey: true, GoogleTagFrameURL: "https://shop.test/__merqa/google-tag-frame"}
	if err := writeCheckout(w, page, nil, true, false, false); err != nil {
		t.Fatal(err)
	}
	if want := `/__merqa/google-tag.js?v=` + contentVersion(receiptTagScript); !strings.Contains(w.Body.String(), want) {
		t.Fatalf("receipt page does not load %s", want)
	}
}
