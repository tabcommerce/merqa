package customers

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

// A review's customer is read from the store's own review record, never from a Woo comment, another
// source's record or another store.
func TestReviewCustomerReadsTheStoresOwnReview(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	previous := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES
	 ($1,91,19,4,'current','a','new@example.test'), ($2,92,24,3,'previous','b','old@example.test')`, store, previous); err != nil {
		t.Fatal(err)
	}
	if _, err := peerDB.Exec(ctx, `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES($1,91,19,5,'other','c','else@example.test')`, other); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, IDs: testIDs(t, 3)})
	id, err := s.ReviewCustomer(ctx, store, 91)
	if err != nil || id != s.ID("new@example.test") {
		t.Fatalf("customer of the store's review: %q, %v", id, err)
	}
	for _, missing := range []int64{7, 92} { // a native ID, and a record of a former source
		if _, err := s.ReviewCustomer(ctx, store, missing); !errors.Is(err, ErrNotFound) {
			t.Fatalf("review %d: %v", missing, err)
		}
	}
}

func TestIDRoundTripsLowerCasedEmail(t *testing.T) {
	ids := testIDs(t, 7)
	id := ids.ID("Ann.Lee+shop@Example.test")
	email, ok := ids.Email(id)
	if !ok || email != "ann.lee+shop@example.test" {
		t.Fatalf("Email(ID) = %q, %v", email, ok)
	}
	if _, ok := ids.Email("not base64!"); ok {
		t.Fatal("garbage accepted")
	}
	if _, ok := ids.Email(ids.ID("no-at-sign")); ok {
		t.Fatal("non-email accepted")
	}
}
