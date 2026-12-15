package reviews

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestPublicReviewSummaryAndDetails(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	// Reviews the storefront reads and writes carry the store as their source.
	source := store
	product := PublicProduct{Store: store, ID: 13, Name: "Mug", ReviewsAllowed: true}
	reader := Projection{DB: db}
	list, err := reader.List(ctx, product, Filter{})
	if err != nil || list.Total != 0 || list.Items == nil || list.Page != 1 || list.Pages != 0 || !list.ReviewsAllowed || len(list.RatingCounts) != 5 {
		t.Fatalf("empty projection: %+v, %v", list, err)
	}
	add := func(st, src uuid.UUID, status, author, body string, rating int, parent *int64) int64 {
		t.Helper()
		var id int64
		err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,parent_id,status,author,body,rating,verified,created_at) VALUES($1,13,$2,$3,$4,$5,$6,true,now()) RETURNING id`, src, parent, status, author, body, rating).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := add(store, source, "approved", "Ann Middle Lovelace", "Blue", 2, nil)
	add(store, source, "approved", "Shop", "Thanks", 0, &first)
	add(store, source, "unapproved", "Shop", "secret reply", 0, &first)
	add(store, source, "approved", "Lee", "Green", 5, nil)
	add(store, source, "spam", "Hidden", "secret spam", 1, nil)
	list, err = reader.List(ctx, product, Filter{Rating: 2})
	if err != nil || list.Total != 1 || list.Average != 3.5 || list.RatingCounts["2"] != 1 || list.RatingCounts["5"] != 1 || len(list.Items) != 1 {
		t.Fatalf("filtered projection: %+v, %v", list, err)
	}
	r := list.Items[0]
	if r.ID != first || r.Reviewer != "Ann L." || len(r.Replies) != 1 || r.Replies[0].Text != "Thanks" || r.Text != "Blue" || r.ProductName != "Mug" {
		t.Fatalf("details: %+v", r)
	}
	raw, _ := json.Marshal(list)
	for _, private := range []string{"secret", "Lovelace", `"status"`, `"version"`, `"customer"`} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("private field %s in projection", private)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.review_records SET status='unapproved' WHERE source_id=$1 AND id=$2`, source, first); err != nil {
		t.Fatal(err)
	}
	list, err = reader.List(ctx, product, Filter{Rating: 2})
	if err != nil || list.Total != 0 || len(list.Items) != 0 || list.Average != 5 || list.RatingCounts["2"] != 0 {
		t.Fatalf("withdrawn review: %+v, %v", list, err)
	}
}
