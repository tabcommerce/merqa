package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/reviews"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/assetstore"
)

type enrolledReviews struct {
	*publicHarness
	token          string
	inst, source   uuid.UUID
	afterAdmission func()
}

func newEnrolledReviews(t *testing.T) *enrolledReviews {
	r := &enrolledReviews{}
	r.publicHarness = newReviewsHarness(t, &assetstore.R2{}, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("enrolled reviews reached Woo")
		w.WriteHeader(502)
	}, func(handler *publicapi.Handler) {
		handler.WithFeatureCheck(func(context.Context, uuid.UUID, string) error {
			if f := r.afterAdmission; f != nil {
				r.afterAdmission = nil
				f()
			}
			return nil
		})
	})
	r.token, r.inst = r.credential("reviews.read", "reviews.write")
	r.source = r.store // built-in reviews live at the store's own source
	r.exec(`INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES($1,410001,9,5,'Held text','Buyer','private@example.test')`, r.source)
	return r
}

func (r *enrolledReviews) exec(stmt string, args ...any) {
	r.t.Helper()
	if _, err := r.db.Exec(r.t.Context(), stmt, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *enrolledReviews) list(query string, status int) model.List {
	r.t.Helper()
	w := r.call("GET", "/reviews"+query, "", r.token)
	var out struct{ Data model.List }
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private@example.test") || w.Header().Get("Cache-Control") != "private, no-store" {
		r.t.Fatalf("list %s: %d %s", query, w.Code, w.Body)
	}
	if status == 503 && errorCode(w) != "reviews_source_unavailable" {
		r.t.Fatal(w.Body)
	}
	return out.Data
}

func (r *enrolledReviews) moderate(id int64, cmd reviews.Moderation, status int) model.Review {
	r.t.Helper()
	body := map[string]any{"action": cmd.Action, "expected_version": cmd.Version, "idempotency_key": cmd.Key, "text": cmd.Text, "media_id": cmd.MediaID, "reply_id": cmd.ReplyID}
	raw, err := json.Marshal(body)
	if err != nil {
		r.t.Fatal(err)
	}
	w := r.call("POST", fmt.Sprintf("/reviews/%d/moderate", id), string(raw), r.token)
	var out struct{ Data model.Review }
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private@example.test") {
		r.t.Fatalf("%s %d: want %d got %d %s", cmd.Action, id, status, w.Code, w.Body)
	}
	if code := map[int]string{401: "invalid_credential", 403: "insufficient_scope", 404: "not_found", 409: "conflict", 422: "unprocessable_entity"}[status]; code != "" && errorCode(w) != code {
		r.t.Fatalf("expected %s: %s", code, w.Body)
	}
	return out.Data
}

func TestEnrolledReviewModerationUsesValidatedAttachmentsAndAtomicReceipts(t *testing.T) {
	r := newEnrolledReviews(t)
	const id = 410001
	r.exec(`INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,status) VALUES($1,410002,9,3,'Published','Buyer','approved'), ($1,410003,9,4,'Spam','Buyer','spam')`, r.source)
	r.exec(`INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,draft_expires_at) VALUES($1,410004,9,0,'','',now()+interval '1 hour')`, r.source)
	r.exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,media_id,state,content_type,body_bytes,source_sha256,reserved_at,expires_at,actual_sha256,actual_bytes)
		SELECT $1,410001,gen_random_uuid(),gen_random_uuid(),m,st,'image/png',3,sha256('png'),now(),now()+interval '4 minutes',CASE WHEN st='ready' THEN sha256('png') END,CASE WHEN st='ready' THEN 3 ELSE 0 END FROM (VALUES(510001,'ready'),(510002,'queued')) AS v(m,st)`, r.source)
	r.exec(`INSERT INTO merchant_media_usage(allocated_bytes) VALUES(6)`)
	p := r.list("?product_id=9&status=hold&media_only=true&rating=5", 200)
	if p.Total != 1 || len(p.Items) != 1 || p.Items[0].ID != id || p.Items[0].Status != "unapproved" || !p.Items[0].Customer || len(p.Items[0].Media) != 1 || p.Items[0].Media[0].ID != 510001 || p.Average != 3 || p.RatingCounts["3"] != 1 {
		t.Fatalf("filtered private list: %+v", p)
	}
	for filter, total := range map[string]int{"": 2, "?status=approve": 1, "?review_id=410003": 1, "?review_id=410004": 0, "?product_id=8&review_id=410001": 0} {
		if got := r.list(filter, 200); got.Total != total || len(got.Items) != total || got.Items == nil {
			t.Fatalf("%q: %+v", filter, got)
		}
	}
	seq := 0
	cmd := func(action, version string) reviews.Moderation {
		seq++
		return reviews.Moderation{Action: action, Version: version, Key: fmt.Sprintf("review-operation-%02d", seq)}
	}
	v := p.Items[0].Version
	approve := cmd("approve", v)
	r.moderate(410004, approve, 404)
	r.moderate(410005, cmd("approve", "unknown"), 404)
	// Reject the last write on this disposable database. Approval, media and the
	// projection intent must all roll back, not just the receipt.
	r.exec(`ALTER TABLE commerce.review_moderation_receipts ADD CONSTRAINT fail_receipt CHECK (false) NOT VALID`)
	r.moderate(id, approve, 500)
	r.exec(`ALTER TABLE commerce.review_moderation_receipts DROP CONSTRAINT fail_receipt`)
	var clean bool
	if err := r.db.QueryRow(t.Context(), `SELECT NOT EXISTS (SELECT FROM commerce.review_media_uploads WHERE approved_version>0) AND (SELECT version=1 AND status='unapproved' FROM commerce.review_records WHERE source_id=$1 AND id=410001)`, r.source).Scan(&clean); err != nil || !clean {
		t.Fatalf("receipt failure left a partial decision: %v", err)
	}
	a := r.moderate(id, approve, 200)
	if a.Status != "approved" || a.Version == v {
		t.Fatalf("approval: %+v", a)
	}
	changed := approve
	changed.Action = "hold"
	r.moderate(id, changed, 409)
	r.moderate(id, cmd("hold", v), 409)
	v = a.Version
	publicMedia := func(want int) {
		t.Helper()
		var n int
		if err := r.db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.review_public_media WHERE source_id=$1`, r.source).Scan(&n); err != nil || n != want {
			t.Fatalf("public media %d want %d: %v", n, want, err)
		}
	}
	publicMedia(1)
	for _, step := range []struct{ action, status string }{{"hold", "unapproved"}, {"spam", "spam"}, {"trash", "trash"}, {"approve", "approved"}} {
		got := r.moderate(id, cmd(step.action, v), 200)
		if got.Status != step.status || got.Version == v {
			t.Fatal(got)
		}
		v = got.Version
		if step.action != "approve" {
			publicMedia(0)
		}
	}
	publicMedia(1)
	add := cmd("reply", v)
	add.Text = "   "
	r.moderate(id, add, 422)
	add.Text = "Thanks"
	got := r.moderate(id, add, 200)
	if len(got.Replies) != 1 || got.Replies[0].Text != "Thanks" {
		t.Fatal(got)
	}
	edit := cmd("edit_reply", got.Version)
	r.exec(`INSERT INTO commerce.review_records(source_id,id,product_id,parent_id,rating,body,author,status,merchant_reply) VALUES($1,410006,9,410002,0,'other parent','Store','approved',true), ($1,410007,9,410001,0,'not approved','Store','unapproved',true), ($1,410008,9,410002,0,'not staff','Visitor','approved',false)`, r.source)
	edit.Text = "Updated"
	for _, child := range []int64{410006, 410007} {
		edit.ReplyID = child
		r.moderate(id, edit, 404)
	}
	other := r.list("?review_id=410002", 200).Items[0]
	nonstaff := cmd("delete_reply", other.Version)
	nonstaff.ReplyID = 410008
	r.moderate(other.ID, nonstaff, 404)
	edit.ReplyID = got.Replies[0].ID
	got = r.moderate(id, edit, 200)
	if len(got.Replies) != 1 || got.Replies[0].Text != "Updated" {
		t.Fatal(got)
	}
	del := cmd("delete_reply", got.Version)
	del.ReplyID = edit.ReplyID
	got = r.moderate(id, del, 200)
	if len(got.Replies) != 0 {
		t.Fatal(got)
	}
	remove := cmd("remove_media", got.Version)
	r.moderate(id, remove, 422)
	remove.MediaID = 510002 // queued, not validated
	r.moderate(id, remove, 404)
	remove.MediaID = 510001
	foreign := remove
	foreign.Version = other.Version
	r.moderate(other.ID, foreign, 404) // validated, but on a different review
	got = r.moderate(id, remove, 200)
	if len(got.Media) != 0 || r.moderate(id, remove, 200).Version != got.Version || r.moderate(id, approve, 200).Version != a.Version {
		t.Fatal("lost original moderation receipt")
	}
	publicMedia(0)
	if w := r.call("GET", "/reviews/media/510001", "", r.token); w.Code != 404 {
		t.Fatalf("detached preview: %d %s", w.Code, w.Body)
	}
	var used, receipts, version int
	err := r.db.QueryRow(t.Context(), `SELECT (SELECT allocated_bytes FROM merchant_media_usage WHERE true),(SELECT count(*) FROM commerce.review_moderation_receipts WHERE true),(SELECT version FROM commerce.review_records WHERE source_id=$1 AND id=410001)`, r.source).Scan(&used, &receipts, &version)
	if err != nil || used != 3 || receipts != 9 || version != 10 {
		t.Fatalf("ledger/receipts/version: %d/%d/%d %v", used, receipts, version, err)
	}
}

func TestEnrolledReviewConcurrentCAS(t *testing.T) {
	r := newEnrolledReviews(t)
	const path = "/reviews/410001/moderate"
	version := r.list("", 200).Items[0].Version
	start := make(chan struct{})
	result := make(chan int, 2)
	for _, text := range []string{"First", "Second"} {
		body := fmt.Sprintf(`{"action":"reply","text":%q,"idempotency_key":%q,"expected_version":%q}`, text, "competing-reply-"+text, version)
		go func() { <-start; result <- r.call("POST", path, body, r.token).Code }()
	}
	close(start)
	a, b := <-result, <-result
	if min(a, b) != 200 || max(a, b) != 409 {
		t.Fatalf("competing replies: %d, %d", a, b)
	}
	got := r.list("", 200).Items[0]
	if len(got.Replies) != 1 || got.Version == version {
		t.Fatalf("after competition: %+v", got)
	}
}
