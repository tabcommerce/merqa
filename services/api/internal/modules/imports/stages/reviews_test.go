package stages

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestReviewRerunKeepsNativeIdentity(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	sample := json.RawMessage(`{"body":"First","created_at":"2024-01-03 12:45:00","rating":4,"verified":true,"moderation_state":"1"}`)
	id, err := WriteReview(ctx, tx, store, 0, 23, sample)
	if err != nil {
		t.Fatal(err)
	}
	sample = json.RawMessage(`{"body":"Edited","created_at":"2024-01-03 12:45:00","rating":null,"verified":false,"moderation_state":"0"}`)
	updated, err := WriteReview(ctx, tx, store, id, 23, sample)
	if err != nil || updated != id {
		t.Fatal(updated, err)
	}
	var matched int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM commerce.review_records WHERE id=$1 AND product_id=23 AND body='Edited' AND rating=0 AND NOT verified AND status='unapproved' AND created_at='2024-01-03T12:45:00Z'`, id).Scan(&matched)
	if err != nil || matched != 1 {
		t.Fatal(matched, err)
	}
}
