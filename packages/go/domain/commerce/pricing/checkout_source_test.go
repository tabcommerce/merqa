package pricing

import (
	"crypto/sha256"
	"encoding/hex"

	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCheckoutSourceVector(t *testing.T) {
	store := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	source := sha256.Sum256([]byte("https://woo.example.test"))
	now := time.Now()
	a, b := stringDigest("parent"), stringDigest("variant")
	fact := PriceFact{Store: store, Source: source, Generation: 7, Product: 205, Variant: 301, ProductInputs: a, VariantInputs: b, Price: "5.00", Currency: "USD", Scale: 2}
	proof := CheckoutSource{Store: store, Source: source, Generation: 7, Checkout: "cart-123", Revision: 2, Attempt: 1, Issued: now, Expires: now.Add(time.Minute), Lines: []CheckoutSourceLine{{Price: fact, Quantity: 3}}, CouponRecords: map[int64]string{12: a}, TaxRecords: map[int64]string{19: b, 3: a}, Shipping: []string{"merqa_shipping:7"}}
	got, err := proof.Fingerprint(now)
	if err != nil {
		t.Fatal(err)
	}
	if got != "ef73628cbf69f074aba08357417f019b6e2596a6eb3d97973fd04dacd12abfc6" {
		t.Fatalf("unstable original source vector: %s", got)
	}
	proof.DeliveryPolicy = stringDigest("original native shipping policy")
	withPolicy, err := proof.Fingerprint(now)
	if err != nil || withPolicy == got {
		t.Fatal("shipping policy missing", err)
	}
	proof.Lines[0].Quantity++
	changed, _ := proof.Fingerprint(now)
	if changed == got {
		t.Fatal("quantity unbound")
	}
	proof.Generation++
	if _, err := proof.Fingerprint(now); err == nil {
		t.Fatal("accepted stale generation")
	}
}

func stringDigest(v string) string { d := sha256.Sum256([]byte(v)); return hex.EncodeToString(d[:]) }
