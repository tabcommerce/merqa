package reviews

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestBuyerDraftIsNotAReview(t *testing.T) {
	db, ctx := pgtest.Pool(t), t.Context()
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	s := RecordStore{db}
	var id int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,draft_expires_at) VALUES($1,1,'buyer',0,'','',now()+interval '1 hour') RETURNING id`, scope.Source).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if page, err := s.List(ctx, scope, Filter{ReviewID: id}); err != nil || page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("draft appeared in moderation list: count=%d err=%v", page.Total, err)
	}
	if _, err := s.Moderate(ctx, scope, Moderation{ID: id, Version: "1", Key: strings.Repeat("a", 16), Action: "approve"}); err == nil {
		t.Fatal("moderated a draft")
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.review_public_records WHERE source_id=$1 AND id=$2`, scope.Source, id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("public draft: %d %v", n, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author) VALUES($1,2,'buyer',4,'submitted','A'), ($1,3,'other',5,'submitted','B')`, scope.Source); err != nil {
		t.Fatal(err)
	}
	got, err := s.SubmittedBuyerProducts(ctx, scope, "buyer", []int64{1, 2, 3})
	if err != nil || len(got) != 1 || got[0] != 2 {
		t.Fatalf("reviewed products include a draft, foreign purchase or omit a held submission: %v %v", got, err)
	}
}

func TestBuyerDraftConvertsOnlyOwnedReadyMedia(t *testing.T) {
	i, a, req := reviewUploadFixture(t)
	ctx := t.Context()
	scope := RecordScope{a.StoreID, a.SourceID}
	s := RecordStore{i.DB}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 11, Binding: "eligible-order", Status: "completed", Name: "Ann", Items: []model.Item{{ProductID: 12, Published: true, ReviewsAllowed: true, Quantity: 1}}}}
	issue := func(f BuyerPurchase, r MediaUploadRequest) (BuyerDraftGrant, error) {
		return i.IssueBuyerDraft(ctx, scope, f, 12, r)
	}
	bad := facts
	bad.Purchase.Status = "refunded"
	if _, err := issue(bad, req); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("refunded: %v", err)
	}
	g, err := issue(facts, req)
	if err != nil || g.MediaID < 1 || g.ReviewID < 1 {
		t.Fatalf("draft reservation: %v", err)
	}
	r2 := req
	r2.RequestID = uuid.New()
	pending, err := issue(facts, r2)
	if err != nil || pending.ReviewID != g.ReviewID {
		t.Fatal("requests did not share draft", err)
	}
	if _, err = i.CompleteBuyerDraft(ctx, scope, bad, 12, g.ID); !errors.Is(err, ErrNotEligible) {
		t.Fatal("revoked buyer queued validation")
	}
	if _, err = i.CompleteBuyerDraft(ctx, scope, facts, 12, g.ID); err != nil {
		t.Fatal(err)
	}
	other := facts
	other.Purchase.Binding = "another-order"
	in := BuyerSubmission{ProductID: 12, Rating: 5, Text: "Nice", Key: strings.Repeat("b", 16), MediaIDs: []int64{g.MediaID}}
	if _, err = s.SubmitBuyer(ctx, scope, facts, in); !errors.Is(err, ErrInvalidIntake) {
		t.Fatalf("retained unvalidated upload: %v", err)
	}
	d := sha256.Sum256([]byte("png"))
	if _, err = i.DB.Exec(ctx, `UPDATE commerce.review_media_uploads SET state='ready',actual_bytes=body_bytes,actual_sha256=$2 WHERE id=$1`, g.ID, d[:]); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitBuyer(ctx, scope, other, in); !errors.Is(err, ErrInvalidIntake) {
		t.Fatalf("adopted another purchase's media: %v", err)
	}
	for range 2 {
		got, err := s.SubmitBuyer(ctx, scope, facts, in)
		if err != nil || got.ID != g.ReviewID || got.Version != "1" || len(got.Media) != 1 || got.Media[0].ID != g.MediaID {
			t.Fatalf("draft conversion/retry: %+v %v", got, err)
		}
	}
	var used int64
	var state string
	if err = i.DB.QueryRow(ctx, `SELECT m.allocated_bytes,u.state FROM merchant_media_usage m CROSS JOIN commerce.review_media_uploads u WHERE u.id=$1`, pending.ID).Scan(&used, &state); err != nil || used != 3 || state != "canceled" {
		t.Fatalf("left pending bytes: %d %q %v", used, state, err)
	}
}

func TestBuyerDraftExpiryReleasesPurchaseWithoutWaitingForJobs(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		i, a, r := reviewUploadFixture(t)
		ctx := t.Context()
		scope := RecordScope{a.StoreID, a.SourceID}
		s := RecordStore{i.DB}
		facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 3, Binding: "eligible", Status: "completed", Items: []model.Item{{ProductID: 17, Published: true, ReviewsAllowed: true, Quantity: 1}}}}
		g, err := i.IssueBuyerDraft(ctx, scope, facts, 17, r)
		if err != nil {
			t.Fatal(err)
		}
		if revoke {
			err = s.RevokeBuyerDraft(ctx, scope, 17, g.ReviewID, facts.Purchase.Binding)
		} else {
			_, err = i.DB.Exec(ctx, `UPDATE commerce.review_records SET draft_expires_at=now()-interval '1 second' WHERE id=$1`, g.ReviewID)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err = i.CompleteBuyerDraft(ctx, scope, facts, 17, g.ID); err == nil {
			t.Fatal("retired lease completed")
		}
		r.RequestID = uuid.New()
		next, err := i.IssueBuyerDraft(ctx, scope, facts, 17, r)
		if err != nil || next.ReviewID == g.ReviewID {
			t.Fatal("retired draft reused or purchase blocked", err)
		}
		if err = s.RevokeBuyerDraft(ctx, scope, 17, g.ReviewID, facts.Purchase.Binding); err != nil {
			t.Fatal(err)
		}
		in := BuyerSubmission{ProductID: 17, Rating: 5, Text: "Fresh", Key: strings.Repeat("s", 16), MediaIDs: []int64{g.MediaID}}
		if _, err = s.SubmitBuyer(ctx, scope, facts, in); !errors.Is(err, ErrInvalidIntake) {
			t.Fatal("old upload accepted", err)
		}
		in.MediaIDs = nil
		if got, err := s.SubmitBuyer(ctx, scope, facts, in); err != nil || got.ID != next.ReviewID {
			t.Fatalf("new draft lost after stale revocation: %v", err)
		}
	}
}

func TestBuyerDraftDoesNotSignPastDraftExpiry(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	scope := RecordScope{a.StoreID, a.SourceID}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 3, Binding: "eligible", Status: "completed", Items: []model.Item{{ProductID: 17, Published: true, ReviewsAllowed: true, Quantity: 1}}}}
	var end time.Time
	if err := i.DB.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,draft_expires_at) VALUES($1,17,'eligible',0,'','',clock_timestamp()+interval '35 seconds') RETURNING draft_expires_at`, scope.Source).Scan(&end); err != nil {
		t.Fatal(err)
	}
	g, err := i.IssueBuyerDraft(ctx, scope, facts, 17, r)
	if err != nil || g.PutURL == "" || g.ExpiresAt.After(end) {
		t.Fatalf("reservation may outlive its root: end=%s upload=%s err=%v", end, g.ExpiresAt, err)
	}
}

func TestDraftReadyPreviewAndSubmitRequireActiveStore(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	scope := RecordScope{a.StoreID, a.SourceID}
	s := RecordStore{i.DB}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 3, Binding: "eligible", Status: "completed", Items: []model.Item{{ProductID: 17, Published: true, ReviewsAllowed: true, Quantity: 1}}}}
	g, err := i.IssueBuyerDraft(ctx, scope, facts, 17, r)
	if err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256([]byte("png"))
	if _, err := i.DB.Exec(ctx, `UPDATE commerce.review_media_uploads SET state='ready',actual_bytes=body_bytes,actual_sha256=$2 WHERE id=$1`, g.ID, d[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := i.DB.Exec(ctx, `UPDATE stores SET suspended_at=now() WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuyerMedia(ctx, scope, g.ReviewID, g.MediaID, facts.Purchase.Binding, assetstore.R2{}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("suspended store reached private object reader: %v", err)
	}
	in := BuyerSubmission{ProductID: 17, Rating: 5, Text: "Fresh", Key: strings.Repeat("s", 16), MediaIDs: []int64{g.MediaID}}
	if _, err = s.SubmitBuyer(ctx, scope, facts, in); !errors.Is(err, ErrInvalidIntake) {
		t.Fatal("suspended store supplied retained media", err)
	}
	in.MediaIDs = nil
	if _, err = s.SubmitBuyer(ctx, scope, facts, in); err != nil {
		t.Fatal(err)
	}
}
