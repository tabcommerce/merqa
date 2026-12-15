package reviews

import (
	"encoding/json"
	"testing"
)

// A Bridge released before 2026-11-28 answers "status":false for a review whose product is in the
// trash (product-reviews.md "Private review status"). One such review must not fail the whole page.
func TestPurchasePageReadsNonStringReviewStatus(t *testing.T) {
	page := []byte(`{"items":[
		{"order_id":264,"status":"completed","binding":"b1","items":[
			{"product_id":7,"published":false,"reviews_allowed":true,"quantity":1,"review":{"id":31,"product_id":7,"rating":4,"status":false,"version":"v"}},
			{"product_id":8,"published":true,"reviews_allowed":true,"quantity":1,"review":{"id":32,"product_id":8,"rating":5,"status":"approved"}},
			{"product_id":9,"published":true,"reviews_allowed":true,"quantity":1,"review":{"id":33,"product_id":9,"rating":3,"status":null}}]},
		{"order_id":265,"status":"completed","binding":"b2","items":[{"product_id":8,"published":true,"reviews_allowed":true,"quantity":1,"review":null}]}],"pages":1}`)
	var out struct {
		Items []Purchase `json:"items"`
		Pages int        `json:"pages"`
	}
	if err := json.Unmarshal(page, &out); err != nil {
		t.Fatalf("page with a non-string review status failed: %v", err)
	}
	if len(out.Items) != 2 || out.Pages != 1 {
		t.Fatalf("page = %+v", out)
	}
	items := out.Items[0].Items
	if items[0].Review == nil || items[0].Review.ID != 31 || items[0].Review.Status != "" || items[0].Review.Rating != 4 || items[0].Review.Version != "v" {
		t.Fatalf("non-string status review = %+v", items[0].Review)
	}
	if items[1].Review.Status != "approved" || items[2].Review.Status != "" || items[2].Review.ID != 33 {
		t.Fatalf("statuses = %q %q", items[1].Review.Status, items[2].Review.Status)
	}
	// The purchase still counts the trashed product's review: only order 265 awaits one.
	if Reviewable(out.Items[0]) || !Reviewable(out.Items[1]) {
		t.Fatalf("reviewable = %v %v", Reviewable(out.Items[0]), Reviewable(out.Items[1]))
	}
	// Other fields keep their strict types.
	var bad Review
	if err := json.Unmarshal([]byte(`{"id":"x","status":"approved"}`), &bad); err == nil {
		t.Fatal("a non-numeric id was accepted")
	}
	// Encoding is unchanged.
	if raw, _ := json.Marshal(Review{ID: 1, Status: "trash"}); !json.Valid(raw) || string(raw) != `{"id":1,"product_id":0,"product_name":"","reviewer":"","text":"","rating":0,"verified":false,"created_at":"","media":null,"replies":null,"status":"trash"}` {
		t.Fatalf("encoded = %s", raw)
	}
}
