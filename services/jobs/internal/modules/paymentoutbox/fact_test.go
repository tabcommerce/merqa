package paymentoutbox

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestBoundIdentityOnlyFacts(t *testing.T) {
	store, id := uuid.New(), uuid.New()
	base := fmt.Sprintf(`{"id":%q,"store_id":%q,"version":1,"origin":"platform","type":"order.paid","time":"2026-12-06T00:00:00Z","resource":{"kind":"order","id":"42"}}`, id, store)
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"payment", base, true},
		{"refund", strings.ReplaceAll(strings.ReplaceAll(base, "order.paid", "order.refunded"), `"42"`, `"42","refund_id":"12"`), true},
		{"opaque checkout", strings.NewReplacer("order.paid", "payment.recheck", `"order"`, `"checkout"`, `"42"`, `"checkout_42"`).Replace(base), true},
		{"foreign store", strings.ReplaceAll(base, store.String(), uuid.NewString()), false},
		{"other event", strings.ReplaceAll(base, id.String(), uuid.NewString()), false},
		{"projection", strings.ReplaceAll(base, "platform", "woo"), false},
		{"command", strings.ReplaceAll(base, "order.paid", "payment.refund"), false},
		{"funds field", strings.ReplaceAll(base, `"42"`, `"42","amount":1088`), false},
		{"arbitrary payload", strings.ReplaceAll(base, `"version"`, `"provider_body":{},"version"`), false},
		{"refund on wrong topic", strings.ReplaceAll(base, `"42"`, `"42","refund_id":"12"`), false},
		{"trailing document", base + `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := Args{store, id, fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body)))}
			if _, ok := decodeFact(ref, []byte(tc.body)); ok != tc.valid {
				t.Errorf("valid=%v want %v", ok, tc.valid)
			}
		})
	}
}
