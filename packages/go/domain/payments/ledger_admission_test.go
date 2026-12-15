package payments

import (
	"github.com/google/uuid"
	"testing"
)

func TestCheckoutSourceUsesStoreAndIPv6Prefix(t *testing.T) {
	store := uuid.New()
	source := func(s uuid.UUID, address string) [32]byte {
		ctx, err := WithCheckoutShopper(t.Context(), []byte("original secret"), s, address, "none")
		if err != nil {
			t.Fatal(err)
		}
		return ctx.Value(checkoutAdmissionKey{}).(CheckoutAdmission).Source
	}
	a := source(store, "2001:db8:0:1::1")
	if a != source(store, "2001:db8:0:1::abcd") || a == source(store, "2001:db8:0:2::1") || a == source(uuid.New(), "2001:db8:0:1::1") {
		t.Fatal("incorrect shopper partition")
	}
	if source(store, "::ffff:192.0.2.1") != source(store, "192.0.2.1") {
		t.Fatal("mapped address escaped limit")
	}
	if _, err := WithCheckoutShopper(t.Context(), []byte("secret"), store, "invalid", "verified"); err == nil {
		t.Fatal("unidentified source accepted")
	}
}
