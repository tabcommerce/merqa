package reviews

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
)

// The public list and the public media lookup show approved reviews and their approved, validated
// attachments only: nothing held, marked as spam or trashed, nothing still queued or unapproved,
// and nothing of another store, however the row is addressed.
func TestOnlyApprovedReviewsAndMediaArePublic(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	product := PublicProduct{Store: store, ID: 13, Name: "Mug", ReviewsAllowed: true}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(13,'Mug','mug','active','simple')`); err != nil {
		t.Fatal(err)
	}
	reader := Projection{DB: db, UGCHost: "ugc.example"}
	review := func(st uuid.UUID, status, body string) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,status,author,body,rating,verified) VALUES($1,13,$2,'Ada',$3,4,true) RETURNING id`, st, status, body).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	digest := sha256.Sum256([]byte("pixels"))
	media := func(st uuid.UUID, reviewID int64, state string, approved int64) int64 {
		t.Helper()
		var id int64
		var actual []byte
		size := 0
		if state == "ready" {
			actual, size = digest[:], 6
		}
		if err := db.QueryRow(ctx, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256,approved_version)
			VALUES($1,$2,$3,$4,'image/png',6,$5,now(),now()+interval '5 minutes',$6,$7,$8,$9) RETURNING media_id`, st, reviewID, uuid.New(), uuid.New(), digest[:], state, size, actual, approved).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	approved := review(store, "approved", "Public words")
	shown := media(store, approved, "ready", 1)
	hidden := map[string]int64{
		"validated but not approved": media(store, approved, "ready", 0),
		"queued for validation":      media(store, approved, "queued", 0),
		"rejected":                   media(store, approved, "rejected", 0),
	}
	for _, status := range []string{"unapproved", "spam", "trash"} {
		hidden["of a review that is "+status] = media(store, review(store, status, "secret "+status), "ready", 1)
	}

	for _, f := range []Filter{{}, {MediaOnly: true}, {Rating: 4}} {
		list, err := reader.List(ctx, product, f)
		if err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != approved || list.RatingCounts["4"] != 1 || list.Average != 4 {
			t.Fatalf("public list %+v: %+v, %v", f, list, err)
		}
		got := list.Items[0].Media
		if len(got) != 1 || got[0].ID != shown || !strings.HasPrefix(got[0].URL, "https://ugc.example/reviews/"+store.String()+"/") {
			t.Fatalf("public media %+v: %+v", f, got)
		}
		raw, _ := json.Marshal(list)
		if strings.Contains(string(raw), "secret") {
			t.Fatalf("a private review is in the public list: %s", raw)
		}
	}
	if obj, err := reader.DownloadObject(ctx, store, shown); err != nil || obj.StoreID != store || obj.ReviewID != approved || obj.SHA256 != digest || obj.Key == "" {
		t.Fatalf("approved media object: %+v, %v", obj, err)
	}
	for name, id := range hidden {
		if obj, err := reader.DownloadObject(ctx, store, id); !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, ErrMediaNotVisible) {
			t.Errorf("media %s is public: %+v, %v", name, obj, err)
		}
	}
	// Approved media is public for one product only, and leaves with the review's approval.
	for _, change := range []struct{ set, undo string }{
		{"UPDATE commerce.products SET online_store=false", "UPDATE commerce.products SET online_store=true"},
		{"UPDATE commerce.products SET status='draft'", "UPDATE commerce.products SET status='active'"},
		{"UPDATE stores SET password_enabled=true WHERE singleton", "UPDATE stores SET password_enabled=false WHERE singleton"},
	} {
		if _, err := db.Exec(ctx, change.set); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.DownloadObject(ctx, store, shown); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("media still public after %s: %v", change.set, err)
		}
		if _, err := db.Exec(ctx, change.undo); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.review_records SET status='unapproved' WHERE id=$1`, approved); err != nil {
		t.Fatal(err)
	}
	list, err := reader.List(ctx, product, Filter{})
	if err != nil || list.Total != 0 || len(list.Items) != 0 {
		t.Fatalf("held review still listed: %+v, %v", list, err)
	}
	if _, err := reader.DownloadObject(ctx, store, shown); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("media of a held review still public: %v", err)
	}
}
