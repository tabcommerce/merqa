package reviews

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

// The Storefront's buyer intake: a photo goes to private staging under the purchase's own draft and
// is answered only once validated, the buyer alone can read it back, the review that keeps it waits
// for moderation, and the photo is public only after the review is approved.
func TestBuyerIntakeStagesPrivatelyAndPublishesOnlyAfterApproval(t *testing.T) {
	db, ctx := pgtest.Pool(t), t.Context()
	store := pgtest.Store(t, db)
	var mu sync.Mutex
	objects, puts := map[string][]byte{}, 0
	bucket := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("X-Amz-Signature") == "" || !strings.Contains(r.URL.Path, "/stores/"+store.String()+"/reviews/") || !strings.Contains(r.URL.Path, "/stage/") {
				t.Errorf("staging PUT outside the store's private review prefix: %s", r.URL.Path)
			}
			puts++
			objects[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]] = body
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			if !strings.Contains(r.URL.Path, "/validated/") || r.Header.Get("Authorization") == "" {
				t.Errorf("unexpected private read: %s", r.URL.Path)
			}
			parts := strings.Split(r.URL.Path, "/")
			w.Write(objects[parts[len(parts)-2]]) // …/validated/<upload>/<digest>
		}
	}))
	defer bucket.Close()
	r2 := assetstore.R2{Endpoint: bucket.URL, HTTP: bucket.Client(), Bucket: "private", AccessKeyID: "signer", SecretAccessKey: "server-only"}
	issuer := MediaIssuer{DB: db, Stage: r2, Quota: func(context.Context, uuid.UUID) (int64, error) { return 1 << 20, nil }, TxLimit: func(context.Context, pgx.Tx, uuid.UUID) (int64, error) { return 1 << 20, nil }}
	intake := BuyerIntake{DB: db, Media: &issuer, Private: r2, Wait: 5 * time.Second}

	// Jobs validates queued uploads; here every queued upload becomes what the verdict says.
	verdict := make(chan string, 1)
	validate := func(state string) {
		verdict <- state
		go func() {
			for range 200 {
				tag, err := db.Exec(context.Background(), `UPDATE commerce.review_media_uploads SET state=$1,actual_bytes=CASE WHEN $1='ready' THEN body_bytes ELSE 0 END,
					actual_sha256=CASE WHEN $1='ready' THEN source_sha256 END WHERE state='queued'`, state)
				if err != nil || tag.RowsAffected() > 0 {
					<-verdict
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			<-verdict
		}()
	}
	count := func(query string, args ...any) (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	purchase := model.Purchase{OrderID: 11, Binding: "order:11", Status: "completed", Name: "Ada Buyer", Email: "ada@example.test",
		Items: []model.Item{{ProductID: 12, Published: true, ReviewsAllowed: true, Quantity: 1}}}
	photo := model.BuyerUpload{ProductID: 12, Key: "upload-key-0001", Name: "front.png", MIME: "image/png", Body: []byte("\x89PNG photo")}

	// Refusals come before anything is stored or staged.
	refunded := purchase
	refunded.Status = "refunded"
	for name, tc := range map[string]struct {
		intake   BuyerIntake
		purchase model.Purchase
		upload   model.BuyerUpload
		want     error
	}{
		"no review storage":  {BuyerIntake{DB: db}, purchase, photo, model.ErrBuyerMediaUnavailable},
		"not a photo":        {intake, purchase, model.BuyerUpload{ProductID: 12, MIME: "application/pdf", Body: []byte("%PDF")}, model.ErrBuyerMediaRejected},
		"empty file":         {intake, purchase, model.BuyerUpload{ProductID: 12, MIME: "image/png"}, model.ErrBuyerMediaRejected},
		"refunded purchase":  {intake, refunded, photo, model.ErrBuyerNotEligible},
		"product not bought": {intake, purchase, model.BuyerUpload{ProductID: 13, MIME: "image/png", Body: photo.Body}, model.ErrBuyerNotEligible},
	} {
		if _, err := tc.intake.Upload(ctx, store, tc.purchase, tc.upload); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if puts != 0 || count(`SELECT count(*) FROM commerce.review_records WHERE true`) != 0 {
		t.Fatal("a refused upload staged an object or opened a draft")
	}

	// Still being checked: the buyer is told so, and sending the same file again is the same upload.
	slow := intake
	slow.Wait = 150 * time.Millisecond
	if _, err := slow.Upload(ctx, store, purchase, photo); !errors.Is(err, model.ErrBuyerMediaPending) {
		t.Fatalf("unvalidated upload: %v", err)
	}
	validate("ready")
	media, err := intake.Upload(ctx, store, purchase, photo)
	if err != nil || media.ID < 1 || media.MIME != "image/png" || media.Name != "front.png" || media.URL != "" {
		t.Fatalf("validated upload: %+v %v", media, err)
	}
	if puts != 1 || count(`SELECT count(*) FROM commerce.review_media_uploads WHERE true`) != 1 {
		t.Fatalf("the repeated upload was staged again: %d PUTs", puts)
	}
	if n := count(`SELECT count(*) FROM commerce.review_records WHERE source_id=$1 AND product_id=12 AND purchase_binding='order:11' AND draft_expires_at>now()`, store); n != 1 {
		t.Fatalf("drafts of the purchase: %d", n)
	}
	if count(`SELECT count(*) FROM commerce.review_public_records WHERE true`)+count(`SELECT count(*) FROM commerce.review_public_media WHERE true`) != 0 {
		t.Fatal("a draft or its upload is public")
	}

	// A file Jobs refuses is not an attachment.
	validate("rejected")
	bad := photo
	bad.Key, bad.Body = "upload-key-0002", []byte("not really a png")
	if _, err := intake.Upload(ctx, store, purchase, bad); !errors.Is(err, model.ErrBuyerMediaRejected) {
		t.Fatalf("rejected upload: %v", err)
	}

	// Only the buyer of that purchase reads the validated bytes back.
	preview, err := intake.Preview(ctx, store, purchase, 12, media.ID)
	if err != nil || preview.MIME != "image/png" || string(preview.Body) != string(photo.Body) {
		t.Fatalf("buyer preview: %+v %v", preview, err)
	}
	other := purchase
	other.OrderID, other.Binding = 12, "order:12"
	if _, err := intake.Preview(ctx, store, other, 12, media.ID); !errors.Is(err, model.ErrBuyerMediaNotFound) {
		t.Fatalf("another purchase read the attachment: %v", err)
	}
	if _, err := intake.Preview(ctx, store, refunded, 12, media.ID); !errors.Is(err, model.ErrBuyerNotEligible) {
		t.Fatalf("a refunded purchase read the attachment: %v", err)
	}

	// The review keeps the attachment and waits for moderation.
	submission := model.BuyerReview{ProductID: 12, Rating: 5, Text: "Lovely", Key: "submit-key-000001", MediaIDs: []int64{media.ID}}
	if _, err := intake.Submit(ctx, store, other, submission); !errors.Is(err, model.ErrBuyerInvalid) {
		t.Fatalf("another purchase adopted the attachment: %v", err)
	}
	if _, err := intake.Submit(ctx, store, purchase, model.BuyerReview{ProductID: 12, Rating: 9, Text: "x", Key: "submit-key-000002"}); !errors.Is(err, model.ErrBuyerInvalid) {
		t.Fatalf("invalid rating: %v", err)
	}
	review, err := intake.Submit(ctx, store, purchase, submission)
	if err != nil || review.ID < 1 || review.Rating != 5 || review.Reviewer != "Ada Buyer" || len(review.Media) != 1 || review.Media[0].ID != media.ID {
		t.Fatalf("submitted review: %+v %v", review, err)
	}
	if again, err := intake.Submit(ctx, store, purchase, submission); err != nil || again.ID != review.ID || again.Version != review.Version {
		t.Fatalf("repeated submission: %+v %v", again, err)
	}
	if count(`SELECT count(*) FROM commerce.review_records WHERE status='unapproved' AND draft_expires_at IS NULL AND verified`) != 1 {
		t.Fatal("the submitted review is not held for moderation")
	}
	if count(`SELECT count(*) FROM commerce.review_public_records WHERE true`)+count(`SELECT count(*) FROM commerce.review_public_media WHERE true`) != 0 {
		t.Fatal("an unapproved review or its photo is public")
	}
	// Attachments are added while first writing the review only.
	late := photo
	late.Key = "upload-key-0003"
	if _, err := intake.Upload(ctx, store, purchase, late); !errors.Is(err, model.ErrBuyerConflict) {
		t.Fatalf("upload to a submitted review: %v", err)
	}

	scope := NativeScope(store)
	list, err := (RecordStore{db}).List(ctx, scope, Filter{ReviewID: review.ID})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("moderation list: %+v %v", list, err)
	}
	if _, err := (RecordStore{db}).Moderate(ctx, scope, Moderation{ID: review.ID, Action: "approve", Version: list.Items[0].Version, Key: "approve-key-00001"}); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM commerce.review_public_records WHERE id=$1`, review.ID) != 1 || count(`SELECT count(*) FROM commerce.review_public_media WHERE review_id=$1`, review.ID) != 1 {
		t.Fatal("the approved review and its photo are not public")
	}

	// The buyer rewrites the text at the version they read; it returns to moderation and leaves the list.
	edit := model.BuyerReview{ProductID: 12, Rating: 4, Text: "Lovely, mostly", Key: "submit-key-000003", MediaIDs: []int64{media.ID}}
	if _, err := intake.Submit(ctx, store, purchase, edit); !errors.Is(err, model.ErrBuyerConflict) {
		t.Fatalf("rewrite without the version read: %v", err)
	}
	current, _ := (RecordStore{db}).List(ctx, scope, Filter{ReviewID: review.ID})
	edit.Version = current.Items[0].Version
	if rewritten, err := intake.Submit(ctx, store, purchase, edit); err != nil || rewritten.Rating != 4 || len(rewritten.Media) != 1 {
		t.Fatalf("rewrite: %+v %v", rewritten, err)
	}
	if count(`SELECT count(*) FROM commerce.review_public_records WHERE true`)+count(`SELECT count(*) FROM commerce.review_public_media WHERE true`) != 0 {
		t.Fatal("a rewritten review stayed public before it was approved again")
	}
}
