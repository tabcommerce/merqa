package reviews_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// recordingIntake is the store's intake as the Storefront sees it: it records the purchase facts
// each call carries and answers what the test sets.
type recordingIntake struct {
	store     uuid.UUID
	purchases []model.Purchase
	uploads   []model.BuyerUpload
	submitted []model.BuyerReview
	previews  [][2]int64
	err       error
}

func (r *recordingIntake) Submit(_ context.Context, store uuid.UUID, p model.Purchase, in model.BuyerReview) (model.Review, error) {
	r.store, r.purchases, r.submitted = store, append(r.purchases, p), append(r.submitted, in)
	media := []model.Media{}
	for _, id := range in.MediaIDs {
		media = append(media, model.Media{ID: id, MIME: "image/png"})
	}
	return model.Review{ID: 41, ProductID: in.ProductID, Reviewer: p.Name, Text: in.Text, Rating: in.Rating, Verified: true, Version: "1", Media: media, Replies: []model.Reply{}}, r.err
}

func (r *recordingIntake) Upload(_ context.Context, store uuid.UUID, p model.Purchase, in model.BuyerUpload) (model.Media, error) {
	r.store, r.purchases, r.uploads = store, append(r.purchases, p), append(r.uploads, in)
	return model.Media{ID: 7, MIME: in.MIME, Name: in.Name, Size: int64(len(in.Body))}, r.err
}

func (r *recordingIntake) Attachments(ctx context.Context, store uuid.UUID, ids []int64) (map[int64][]model.Media, error) {
	return map[int64][]model.Media{ids[0]: {{ID: 7, MIME: "image/png"}}}, nil
}

func (r *recordingIntake) Preview(_ context.Context, store uuid.UUID, p model.Purchase, product, media int64) (model.BuyerPreview, error) {
	r.store, r.purchases, r.previews = store, append(r.purchases, p), append(r.previews, [2]int64{product, media})
	return model.BuyerPreview{MIME: "image/png", Body: []byte("validated bytes")}, r.err
}

type linkStore struct {
	nativefixture.Store
	tee    int64
	order  int64
	number string
	key    []byte
	token  func(expires time.Time) string
}

// newLinkStore is a store with one completed guest order of a product and the review links for it.
func newLinkStore(t *testing.T) linkStore {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	s := nativefixture.New(t, db)
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.Gateways("cod")
	out := linkStore{Store: s, tee: s.Product("Tee", "tee", "10"), key: make([]byte, 32)}
	rand.Read(out.key)
	var orderKey string
	out.order, out.number, orderKey = completedOrder(t, db, s, out.tee)
	out.token = func(expires time.Time) string {
		t.Helper()
		token, err := reviewtoken.Issue(out.key, reviewtoken.Claims{Store: s.ID.String(), Order: out.order, Binding: invitationBinding(out.order, "ada@example.test", orderKey), Expires: expires.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	return out
}

func (l linkStore) service(d reviews.Deps) *reviews.Service {
	d.DB = l.DB
	d.Host = func(context.Context, string) (uuid.UUID, error) { return l.ID, nil }
	d.Key = func(context.Context, uuid.UUID) ([]byte, error) { return l.key, nil }
	if d.Now == nil {
		d.Now = time.Now
	}
	return reviews.New(d)
}

func code(err error) (int, string) {
	var e *storeapi.Error
	if errors.As(err, &e) {
		return e.Status, e.Code
	}
	return 0, ""
}

// A buyer's photo, its preview and a review that keeps it go to the store's intake with the purchase
// the Storefront proved, never with anything the browser claims; without that proof nothing reaches
// the intake, and without an intake the Storefront takes text reviews only.
func TestBuyerUploadsAndPreviewsGoThroughTheStoreIntake(t *testing.T) {
	ctx := t.Context()
	l := newLinkStore(t)
	token := l.token(time.Now().Add(time.Hour))
	photo := reviews.Input{ProductID: l.tee, Token: token, Name: "front.png", MIME: "image/png", Bytes: base64.StdEncoding.EncodeToString([]byte("\x89PNG")), Key: "upload-key-0001"}

	textOnly := l.service(reviews.Deps{})
	if _, err := textOnly.Upload(ctx, "shop.test", "", photo); err == nil {
		t.Fatal("upload without an intake")
	} else if status, _ := code(err); status < 500 {
		t.Fatalf("upload without an intake: %v", err)
	}
	if _, err := textOnly.Media(ctx, "shop.test", "", reviews.Input{ProductID: l.tee, Token: token, ID: 7}); err == nil {
		t.Fatal("preview without an intake")
	}

	intake := &recordingIntake{}
	svc := l.service(reviews.Deps{})
	svc.SetIntake(intake)

	// Mutate a full byte. A fixed replacement suffix can match the original token.
	tampered, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatal(err)
	}
	tampered[len(tampered)-1] ^= 1
	// No proof of purchase, a product not on the order, a file that is not base64: the intake is not asked.
	for name, in := range map[string]reviews.Input{
		"no link":            {ProductID: l.tee, MIME: "image/png", Bytes: photo.Bytes},
		"tampered link":      {ProductID: l.tee, Token: base64.RawURLEncoding.EncodeToString(tampered), MIME: "image/png", Bytes: photo.Bytes},
		"product not bought": {ProductID: l.tee + 999, Token: token, MIME: "image/png", Bytes: photo.Bytes},
		"not base64":         {ProductID: l.tee, Token: token, MIME: "image/png", Bytes: "%%%"},
		"empty file":         {ProductID: l.tee, Token: token, MIME: "image/png"},
	} {
		if _, err := svc.Upload(ctx, "shop.test", "", in); err == nil {
			t.Fatalf("%s: upload accepted", name)
		}
	}
	if _, err := svc.Media(ctx, "shop.test", "", reviews.Input{ProductID: l.tee, ID: 7}); !errors.Is(err, reviews.ErrIdentity) {
		t.Fatalf("preview without a link: %v", err)
	}
	if len(intake.purchases) != 0 {
		t.Fatalf("an unproved request reached the intake: %+v", intake.purchases)
	}

	media, err := svc.Upload(ctx, "shop.test", "", photo)
	if err != nil || media.ID != 7 || media.Name != "front.png" || media.URL != "" {
		t.Fatalf("upload: %+v %v", media, err)
	}
	facts := intake.purchases[0]
	if intake.store != l.ID || facts.OrderID != l.order || facts.Binding != "order:"+strconv.FormatInt(l.order, 10) || facts.Status != "completed" || facts.Email != "ada@example.test" || facts.Name != "Ada Lovelace" ||
		len(facts.Items) != 1 || facts.Items[0].ProductID != l.tee || !facts.Items[0].Published || !facts.Items[0].ReviewsAllowed || facts.Items[0].Quantity != 2 {
		t.Fatalf("purchase facts handed to the intake: %+v", facts)
	}
	if up := intake.uploads[0]; up.ProductID != l.tee || up.MIME != "image/png" || string(up.Body) != "\x89PNG" || up.Key != "upload-key-0001" {
		t.Fatalf("upload handed to the intake: %+v", up)
	}

	preview, err := svc.Media(ctx, "shop.test", "", reviews.Input{ProductID: l.tee, Token: token, ID: 7})
	if err != nil || preview.MIME != "image/png" || preview.Bytes != base64.StdEncoding.EncodeToString([]byte("validated bytes")) || intake.previews[0] != [2]int64{l.tee, 7} {
		t.Fatalf("preview: %+v %v", preview, err)
	}

	saved, err := svc.Submit(ctx, "shop.test", "", reviews.Input{ProductID: l.tee, Token: token, Rating: 5, Text: " Fits well. ", MediaIDs: []int64{7}, Key: "submit-key-000001"})
	if err != nil || saved.ID != 41 || saved.Status != "unapproved" || saved.ProductName != "Tee" || len(saved.Media) != 1 {
		t.Fatalf("review with a photo: %+v %v", saved, err)
	}
	if got := intake.submitted[0]; got.ProductID != l.tee || got.Rating != 5 || got.Version != "" || len(got.MediaIDs) != 1 || got.MediaIDs[0] != 7 || got.Key != "submit-key-000001" {
		t.Fatalf("review handed to the intake: %+v", got)
	}

	l.Exec(`INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,body,author,status)
		VALUES($1,$2,$3,5,'Good','Ada','unapproved')`, l.ID, l.tee, facts.Binding)
	reopened, err := svc.Context(ctx, "shop.test", "", reviews.Input{Token: token})
	if err != nil || len(reopened.Orders[0].Items[0].Review.Media) != 1 {
		t.Fatalf("reopened review is missing its attachment: %+v %v", reopened, err)
	}

	// What the intake refuses is told to the buyer as their own mistake or a retry, not as an outage.
	for want, refusal := range map[string]error{
		"review_changed":         model.ErrBuyerConflict,
		"invalid_review":         model.ErrBuyerInvalid,
		"review_media_limit":     model.ErrBuyerMediaLimit,
		"invalid_media_upload":   model.ErrBuyerMediaRejected,
		"in_progress":            model.ErrBuyerMediaPending,
		"review_media_not_found": model.ErrBuyerMediaNotFound,
	} {
		intake.err = refusal
		_, err := svc.Upload(ctx, "shop.test", "", photo)
		if status, got := code(err); got != want || status < 400 || status > 499 {
			t.Fatalf("%v reached the buyer as %d %q", refusal, status, got)
		}
	}
	intake.err = model.ErrBuyerNotEligible
	if _, err := svc.Upload(ctx, "shop.test", "", photo); !errors.Is(err, reviews.ErrPurchase) {
		t.Fatalf("a purchase the intake no longer accepts: %v", err)
	}
	intake.err = model.ErrBuyerMediaUnavailable
	if _, err := svc.Upload(ctx, "shop.test", "", photo); err == nil {
		t.Fatal("a store without review storage accepted an upload")
	} else if status, _ := code(err); status < 500 {
		t.Fatalf("a store without review storage: %v", err)
	}

	// A theme preview is read-only.
	readOnly := reviews.New(reviews.Deps{DB: pgtest.Pool(t), Intake: intake, ReadHost: func(context.Context, string) (uuid.UUID, bool, error) { return l.ID, true, nil }})
	if _, err := readOnly.Upload(ctx, "shop.test", "", photo); !errors.Is(err, reviews.ErrPreviewReadOnly) {
		t.Fatalf("upload in a theme preview: %v", err)
	}
}

// One review link and one client address submit only so often to a store. Attempts with a bad link
// count against the address, the window slides, and neither another store nor another buyer's address is held back.
func TestReviewSubmissionsAreLimitedPerLinkAndAddress(t *testing.T) {
	ctx := t.Context()
	l := newLinkStore(t)
	now := time.Now()
	svc := l.service(reviews.Deps{Now: func() time.Time { return now }, Limits: reviews.SubmitLimits{PerLink: 2, PerAddress: 4, Window: 10 * time.Minute}})
	submit := func(token, ip string) error {
		_, err := svc.Submit(ctx, "shop.test", "", reviews.Input{ProductID: l.tee, Token: token, Rating: 5, Text: "Fits well.", Shopper: storeapi.Shopper{IP: ip}})
		return err
	}
	limited := func(err error) bool { status, c := code(err); return status == 429 && c == "review_rate_limited" }
	reviewCount := func() int64 {
		return l.Count(`SELECT count(*) FROM commerce.review_records`)
	}

	first, second := l.token(now.Add(time.Hour)), l.token(now.Add(2*time.Hour))
	if err := submit(first, "203.0.113.1"); err != nil {
		t.Fatalf("first submission: %v", err)
	}
	if err := submit(first, "203.0.113.1"); err != nil {
		t.Fatalf("a rewrite within the allowance: %v", err)
	}
	// The link is spent, from any address.
	if err := submit(first, "203.0.113.1"); !limited(err) {
		t.Fatalf("third submission by one link: %v", err)
	}
	if err := submit(first, "203.0.113.2"); !limited(err) {
		t.Fatalf("the spent link from another address: %v", err)
	}
	if err := submit(first+"\n", "203.0.113.4"); !limited(err) {
		t.Fatalf("same link with equivalent base64 encoding: %v", err)
	}
	// The refused third try counted against the address, leaving one submission.
	if err := submit(second, "203.0.113.1"); err != nil {
		t.Fatalf("another link within the address allowance: %v", err)
	}
	if err := submit(l.token(now.Add(4*time.Hour)), "203.0.113.1"); !limited(err) {
		t.Fatalf("fifth submission from one address: %v", err)
	}
	// Invented links from one address stop at the address allowance and are never looked up further.
	for i := range 4 {
		err := submit("invalid!"+strconv.Itoa(i), "203.0.113.9")
		if !errors.Is(err, reviews.ErrIdentity) {
			t.Fatalf("invented link %d: %v", i, err)
		}
	}
	if err := submit("invented-more", "203.0.113.9"); !limited(err) {
		t.Fatalf("invented links past the address allowance: %v", err)
	}
	// Another buyer's address with a fresh link is not held back, nor is another store.
	if err := submit(l.token(now.Add(3*time.Hour)), "203.0.113.3"); err != nil {
		t.Fatalf("a fresh link from another address: %v", err)
	}
	other := newLinkStore(t)
	elsewhere := other.service(reviews.Deps{Now: func() time.Time { return now }, Limits: reviews.SubmitLimits{PerLink: 2, PerAddress: 4, Window: 10 * time.Minute}})
	if _, err := elsewhere.Submit(ctx, "other.test", "", reviews.Input{ProductID: other.tee, Token: other.token(now.Add(time.Hour)), Rating: 4, Text: "Good.", Shopper: storeapi.Shopper{IP: "203.0.113.1"}}); err != nil {
		t.Fatalf("the same address at another store: %v", err)
	}
	before := reviewCount()
	if before != 1 {
		t.Fatalf("reviews of the one purchase: %d", before)
	}
	// The window slides: after it the link and the address submit again.
	now = now.Add(10*time.Minute + time.Second)
	if err := submit(first, "203.0.113.1"); err != nil {
		t.Fatalf("after the window: %v", err)
	}
	if reviewCount() != 1 {
		t.Fatal("a rewrite created a second review")
	}
}
