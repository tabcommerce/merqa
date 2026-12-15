package reviews

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestPrivateReviewMediaAndApprovalWithdrawal(t *testing.T) {
	i, a, req := reviewUploadFixture(t)
	ctx := t.Context()
	store := RecordStore{i.DB}
	scope := RecordScope{a.StoreID, a.SourceID}
	g, err := i.Issue(ctx, a, req)
	if err != nil {
		t.Fatal(err)
	}
	var mid int64
	sum := sha256.Sum256([]byte("png"))
	if err = i.DB.QueryRow(ctx, `UPDATE commerce.review_media_uploads SET state='ready',actual_sha256=$2,actual_bytes=3 WHERE id=$1 RETURNING media_id`, g.ID, sum[:]).Scan(&mid); err != nil {
		t.Fatal(err)
	}
	if _, err = i.DB.Exec(ctx, `UPDATE commerce.review_records SET purchase_binding='buyer-only' WHERE source_id=$1 AND id=$2`, scope.Source, a.ReviewID); err != nil {
		t.Fatal(err)
	}
	reads := 0
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reads++; w.Write([]byte("png")) }))
	defer up.Close()
	r2 := assetstore.R2{Bucket: "ugc", Endpoint: up.URL, HTTP: up.Client(), AccessKeyID: "reader", SecretAccessKey: "server-only"}
	for _, bind := range []string{"", "not-owner"} {
		if _, err := store.BuyerMedia(ctx, scope, a.ReviewID, mid, bind, r2); err == nil {
			t.Fatal("foreign preview allowed")
		}
	}
	p, err := store.BuyerMedia(ctx, scope, a.ReviewID, mid, "buyer-only", r2)
	if err != nil || p.Bytes != base64.StdEncoding.EncodeToString([]byte("png")) || reads != 1 {
		t.Fatalf("private preview: %+v, %v, reads=%d", p, err, reads)
	}
	visible := func(want int) {
		t.Helper()
		var n int
		if err := i.DB.QueryRow(ctx, `SELECT count(*) FROM commerce.review_public_media WHERE source_id=$1 AND media_id=$2`, a.SourceID, mid).Scan(&n); err != nil || n != want {
			t.Fatalf("public media count=%d want=%d err=%v", n, want, err)
		}
	}
	visible(0)
	cmd := Moderation{ID: a.ReviewID, Action: "approve", Version: "1", Key: strings.Repeat("a", 16)}
	approved, err := store.Moderate(ctx, scope, cmd)
	if err != nil || len(approved.Media) != 1 {
		t.Fatalf("media approval: %+v %v", approved, err)
	}
	visible(1)
	cmd.Action = "remove_media"
	cmd.MediaID = mid
	cmd.Version = approved.Version
	cmd.Key = strings.Repeat("b", 16)
	for range 2 {
		if _, err = store.Moderate(ctx, scope, cmd); err != nil {
			t.Fatal(err)
		}
	}
	visible(0)
	if _, err := store.BuyerMedia(ctx, scope, a.ReviewID, mid, "buyer-only", r2); err == nil {
		t.Fatal("removed object remained readable")
	}
	var used int64
	if err = i.DB.QueryRow(ctx, `SELECT allocated_bytes FROM merchant_media_usage WHERE true`).Scan(&used); err != nil || used != 0 {
		t.Fatalf("after removal: %d %v", used, err)
	}
}

func TestModerationCommitsReceiptAndProjectionIntent(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	s := RecordStore{db}
	var id int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,rating,body,author) VALUES($1,21,5,'Blue','Ann') RETURNING id`, scope.Source).Scan(&id); err != nil {
		t.Fatal(err)
	}
	in := Moderation{ID: id, Version: "1", Key: strings.Repeat("a", 16), Action: "approve"}
	approved, err := s.Moderate(ctx, scope, in)
	if err != nil || approved.Status != "approved" || approved.Version != "2" {
		t.Fatalf("approval: %+v %v", approved, err)
	}
	peerDB := pgtest.IsolatedPool(t)
	peer := pgtest.Store(t, peerDB)
	for _, sc := range []RecordScope{{scope.Store, uuid.New()}, {peer, scope.Source}} {
		records := s
		if sc.Store == peer {
			records = RecordStore{peerDB}
		}
		if _, err = records.Moderate(ctx, sc, in); err == nil {
			t.Fatal("foreign scope accepted")
		}
	}
	changed := in
	changed.Action = "hold"
	if _, err = s.Moderate(ctx, scope, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed retry: %v", err)
	}
	changed.Key = strings.Repeat("b", 16)
	if _, err = s.Moderate(ctx, scope, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	changed.Version = approved.Version
	changed.Action = "reply"
	changed.Text = "Thanks"
	replied, err := s.Moderate(ctx, scope, changed)
	if err != nil || len(replied.Replies) != 1 || replied.Replies[0].Text != "Thanks" {
		t.Fatalf("reply: %+v %v", replied, err)
	}
	replay, err := s.Moderate(ctx, scope, in)
	if err != nil || replay.Version != "2" || len(replay.Replies) != 0 {
		t.Fatalf("lost original receipt: %+v %v", replay, err)
	}
}
