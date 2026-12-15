package reviews

import (
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/pgtest"
)

func TestBuyerWriteRequiresCurrentPurchaseAndModeratesEveryEdit(t *testing.T) {
	db, ctx := pgtest.Pool(t), t.Context()
	s := RecordStore{db}
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 4, Status: "completed", Binding: "purchase-identity", Name: "Ann L.", Email: "ann@example.org", Items: []model.Item{{ProductID: 11, Quantity: 1, Published: true, ReviewsAllowed: true}}}}
	in := BuyerSubmission{ProductID: 11, Rating: 4, Text: "Nice", Key: strings.Repeat("a", 16)}
	for _, other := range []RecordScope{{scope.Store, uuid.New()}, {uuid.New(), scope.Source}} {
		if _, err := s.SubmitBuyer(ctx, other, facts, in); !errors.Is(err, ErrNotEligible) {
			t.Fatalf("foreign purchase: %v", err)
		}
	}
	p := facts
	p.Purchase.Status = "refunded"
	if _, err := s.SubmitBuyer(ctx, scope, p, in); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("refunded order: %v", err)
	}
	wrong := in
	wrong.ProductID++
	if _, err := s.SubmitBuyer(ctx, scope, facts, wrong); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("unpurchased item: %v", err)
	}
	first, err := s.SubmitBuyer(ctx, scope, facts, in)
	if err != nil || first.ID < 1 || first.Version != "1" || !first.Verified || first.Reviewer != "Ann L." || first.Status != "" {
		t.Fatalf("buyer create: %+v %v", first, err)
	}
	retry, err := s.SubmitBuyer(ctx, scope, facts, in)
	if err != nil || retry.ID != first.ID || retry.Version != first.Version {
		t.Fatalf("buyer retry: %+v %v", retry, err)
	}
	edit := in
	edit.Text = "Updated"
	if _, err = s.SubmitBuyer(ctx, scope, facts, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed retry: %v", err)
	}
	edit.Key = strings.Repeat("b", 16)
	if _, err = s.SubmitBuyer(ctx, scope, facts, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create: %v", err)
	}
	approved, err := s.Moderate(ctx, scope, Moderation{ID: first.ID, Action: "approve", Version: first.Version, Key: strings.Repeat("m", 16)})
	if err != nil {
		t.Fatal(err)
	}
	edit.Version = first.Version
	if _, err = s.SubmitBuyer(ctx, scope, facts, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	edit.Version = approved.Version
	stolen := edit
	stolen.MediaIDs = []int64{123}
	if _, err = s.SubmitBuyer(ctx, scope, facts, stolen); !errors.Is(err, ErrInvalidIntake) {
		t.Fatalf("unowned media: %v", err)
	}
	other := facts
	other.Purchase.Binding = "different-purchase"
	if _, err = s.SubmitBuyer(ctx, scope, other, edit); !errors.Is(err, ErrConflict) {
		t.Fatalf("different purchase edited record: %v", err)
	}
	updated, err := s.SubmitBuyer(ctx, scope, facts, edit)
	if err != nil || updated.ID != first.ID || updated.Version != "3" || updated.Text != "Updated" {
		t.Fatalf("buyer edit: %+v %v", updated, err)
	}
	var status, email string
	if err = db.QueryRow(ctx, `SELECT status,author_email FROM commerce.review_records WHERE source_id=$1 AND id=$2`, scope.Source, updated.ID).Scan(&status, &email); err != nil || status != "unapproved" || email != facts.Purchase.Email {
		t.Fatalf("private facts: %q %q %v", status, email, err)
	}
	removed, err := s.Moderate(ctx, scope, Moderation{ID: first.ID, Action: "trash", Version: updated.Version, Key: strings.Repeat("t", 16)})
	if err != nil {
		t.Fatal(err)
	}
	edit.Version = removed.Version
	edit.Key = strings.Repeat("c", 16)
	if _, err = s.SubmitBuyer(ctx, scope, facts, edit); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("removed review edited: %v", err)
	}
	if _, err = s.SubmitBuyer(ctx, scope, facts, in); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("removed review replayed: %v", err)
	}
}

func TestBuyerAttachmentReplacementRefundsOnlyDetachedReadyBytes(t *testing.T) {
	i, a, r := reviewUploadFixture(t)
	ctx := t.Context()
	s := RecordStore{i.DB}
	scope := RecordScope{a.StoreID, a.SourceID}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 4, Binding: "buyer", Status: "completed", Items: []model.Item{{ProductID: 1, Quantity: 1, Published: true, ReviewsAllowed: true}}}}
	if _, err := i.DB.Exec(ctx, `UPDATE commerce.review_records SET purchase_binding='buyer',verified=true WHERE source_id=$1 AND id=$2`, scope.Source, a.ReviewID); err != nil {
		t.Fatal(err)
	}
	var selected, detached int64
	for _, dest := range []*int64{&selected, &detached} {
		r.RequestID = uuid.New()
		grant, err := i.Issue(ctx, a, r)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte("png"))
		if err = i.DB.QueryRow(ctx, `UPDATE commerce.review_media_uploads SET state='ready',actual_bytes=3,actual_sha256=$2,approved_version=1 WHERE id=$1 RETURNING media_id`, grant.ID, digest[:]).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	in := BuyerSubmission{ProductID: 1, Text: "New text", Rating: 5, Version: "1", Key: strings.Repeat("d", 16), MediaIDs: []int64{selected}}
	other := facts
	other.Purchase.Binding = "other-purchase"
	other.Purchase.OrderID++
	attempt := in
	attempt.Version = ""
	if _, err := s.SubmitBuyer(ctx, scope, other, attempt); !errors.Is(err, ErrInvalidIntake) {
		t.Fatalf("another buyer attached this private upload: %v", err)
	}
	for range 2 {
		got, err := s.SubmitBuyer(ctx, scope, facts, in)
		if err != nil || len(got.Media) != 1 || got.Media[0].ID != selected || got.Version != "2" {
			t.Fatalf("media edit: %+v %v", got, err)
		}
	}
	var used, approved int64
	var removed string
	if err := i.DB.QueryRow(ctx, `SELECT u.allocated_bytes,a.approved_version,d.state FROM merchant_media_usage u JOIN commerce.review_media_uploads a ON true JOIN commerce.review_media_uploads d ON true WHERE a.media_id=$1 AND d.media_id=$2`, selected, detached).Scan(&used, &approved, &removed); err != nil || used != 3 || approved != 0 || removed != "canceled" {
		t.Fatalf("used=%d approved=%d removed=%q err=%v", used, approved, removed, err)
	}
}

func TestBuyerConcurrentWritesKeepOneReviewAndRejectLosingEdit(t *testing.T) {
	db, ctx := pgtest.Pool(t), t.Context()
	s := RecordStore{db}
	scope := RecordScope{pgtest.Store(t, db), uuid.New()}
	facts := BuyerPurchase{Scope: scope, Purchase: model.Purchase{OrderID: 7, Status: "completed", Binding: "order-seven", Name: "Ann L.", Items: []model.Item{{ProductID: 54, Published: true, ReviewsAllowed: true, Quantity: 1}}}}
	request := BuyerSubmission{ProductID: 54, Rating: 2, Text: "Too small", Key: strings.Repeat("a", 16)}
	var id int64
	for _, edit := range []bool{false, true} {
		if edit {
			request.Version = "1"
		}
		const n = 6
		results := make([]model.Review, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range n {
			wg.Go(func() {
				in := request
				if edit {
					in.Key = uuid.NewString()
					in.Rating = 3
				}
				<-start
				results[i], errs[i] = s.SubmitBuyer(ctx, scope, facts, in)
			})
		}
		close(start)
		wg.Wait()
		successes := 0
		for i, result := range results {
			if edit && errors.Is(errs[i], ErrConflict) {
				continue
			}
			if errs[i] != nil || result.ID <= 0 || (id != 0 && result.ID != id) {
				t.Fatalf("edit=%v result=%+v err=%v", edit, result, errs[i])
			}
			id = result.ID
			successes++
		}
		if (!edit && successes != n) || (edit && successes != 1) {
			t.Fatalf("edit=%v got %d successes", edit, successes)
		}
	}
}
