package bootstrap

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/api/internal/modules/customers"
)

// The reviews page opens a reviewer's customer record through /customers/by-review/{id}: the Admin
// resolves the author of the store's own review to the customer id, so the email stays on the server.
func TestReviewCustomerResolvesWithoutLeavingThePlatform(t *testing.T) {
	w := newStoreFixture(t)
	w.seedReview()

	rec := w.admin("GET", "/api/v1/customers/by-review/77", "")
	var found struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &found) != nil {
		t.Fatalf("by-review = %d %s", rec.Code, rec.Body.String())
	}
	ids, err := customers.NewIDs(customers.IDKey(w.sc.SealingKey.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if found.Data.ID != ids.ID("ada@example.com") {
		t.Fatalf("customer id = %q, want the customer list id for ada@example.com", found.Data.ID)
	}
	if rec := w.admin("GET", "/api/v1/customers/by-review/78", ""); rec.Code != 404 {
		t.Fatalf("review without a customer = %d %s, want 404", rec.Code, rec.Body.String())
	}
}

func (w *storeFixture) seedReview() {
	w.t.Helper()
	tag, err := w.db.Exec(w.t.Context(), `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email,verified)
VALUES($1,77,10,5,'Built to last','Ada','ada@example.com',true)`, w.store)
	if err != nil || tag.RowsAffected() != 1 {
		w.t.Fatalf("seed review: %v, %d rows", err, tag.RowsAffected())
	}
}
