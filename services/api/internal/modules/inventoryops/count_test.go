package inventoryops

import (
	"testing"

	"github.com/google/uuid"
)

// The version a write must hand back changes with the owner version (an Admin command, the products
// module) and with the owner total (a sale, which leaves the owner version alone).
func TestReviewVersionFollowsVersionAndTotal(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-7", 5)
	f.location(1)
	review := func() CountReview {
		t.Helper()
		r, err := f.Observe(ctx, f.store, tee)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := review()
	if first.Store != f.store || first.Owner != tee || first.Version == uuid.Nil || first.Quantity != 5 || len(first.Balances) != 1 || first.Balances[0] != 5 {
		t.Fatalf("review %+v", first)
	}
	if again := review(); reviewVersion(again) != reviewVersion(first) {
		t.Fatal("an unchanged owner changed its version")
	}
	f.exec(`UPDATE commerce.stock_balances SET quantity=quantity-1 WHERE owner_id=$1 AND location_id=0`, tee)
	sold := review()
	if sold.Version != first.Version || sold.Quantity != 4 || reviewVersion(sold) == reviewVersion(first) {
		t.Fatalf("a sale kept the version: %+v", sold)
	}
	if err := f.Execute(ctx, f.store, NamedCommand{ID: uuid.New(), Version: sold.Version, Owner: tee, Location: 1, Expected: 4, Delta: 1, Allocate: true}); err != nil {
		t.Fatal(err)
	}
	moved := review()
	if moved.Version == sold.Version || moved.Quantity != 4 || moved.Balances[0] != 3 || moved.Balances[1] != 1 || reviewVersion(moved) == reviewVersion(sold) {
		t.Fatalf("a command kept the version: %+v", moved)
	}
	if none, err := f.Observe(ctx, f.store, tee+1000); err != nil || none.Version != uuid.Nil || none.Quantity != 0 || len(none.Balances) != 0 {
		t.Fatalf("an owner without stock: %+v, %v", none, err)
	}
}
