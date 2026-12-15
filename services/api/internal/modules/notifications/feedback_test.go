package notifications

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/commerce/nativesource"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

var feedbackSecret = "whsec_" + base64.StdEncoding.EncodeToString([]byte("resend-stand-in-signing-secret!!"))

// resendStandIn posts an event the way Resend (Svix) signs it; nothing leaves the test.
func resendStandIn(t *testing.T, h http.Handler, secret, id string, at time.Time, event any) int {
	t.Helper()
	body, _ := json.Marshal(event)
	key, _ := base64.StdEncoding.DecodeString(secret[len("whsec_"):])
	stamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + stamp + "." + string(body)))
	r := httptest.NewRequest(http.MethodPost, ResendWebhookPath, bytes.NewReader(body))
	r.Header.Set("svix-id", id)
	r.Header.Set("svix-timestamp", stamp)
	r.Header.Set("svix-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func bounce(emailID string, kind string, to ...string) map[string]any {
	return map[string]any{"type": "email.bounced", "created_at": "2026-12-11T10:00:00Z", "data": map[string]any{
		"email_id": emailID, "to": to, "bounce": map[string]any{"type": kind, "subType": "General", "message": "mailbox does not exist"},
	}}
}

func complaint(emailID string, to ...string) map[string]any {
	return map[string]any{"type": "email.complained", "created_at": "2026-12-11T10:00:00Z", "data": map[string]any{"email_id": emailID, "to": to}}
}

// A signed hard bounce and a complaint list their recipients and mark the delivery that carried them;
// unsigned, foreign, temporary and replayed events change nothing; Admin removes an address again.
func TestResendFeedbackListsBouncesAndComplaints(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, _ := sealedbox.GenerateKey()
	s := New(Deps{DB: db, Key: key})
	now := time.Now()
	h := s.ResendWebhook(func() time.Time { return now })

	if code := resendStandIn(t, h, feedbackSecret, "msg_0", now, bounce("re_1", "Permanent", "gone@example.test")); code != http.StatusNotFound {
		t.Fatalf("an event was accepted with no secret saved: %d", code)
	}
	if _, err := s.SaveEmailFeedbackWebhook(ctx, store, EmailFeedbackWebhookInput{Secret: "not-a-secret"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an invalid secret was saved: %v", err)
	}
	out, err := s.SaveEmailFeedbackWebhook(ctx, store, EmailFeedbackWebhookInput{Secret: feedbackSecret})
	if err != nil || !out.WebhookConfigured || out.WebhookPath != ResendWebhookPath || out.LastEventAt != nil {
		t.Fatalf("save %+v %v", out, err)
	}
	var sealed []byte
	if err = db.QueryRow(ctx, `SELECT sealed_secret FROM email_feedback_settings`).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(feedbackSecret)) {
		t.Fatalf("the secret is stored in the clear: %v", err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider,provider_id,recipient) VALUES ($1,'customer_completed_order','accepted','resend','re_1','Gone@Example.test'),($2,'customer_completed_order','accepted','resend','re_2','spam@example.test')`, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}

	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("another-accounts-signing-secret!"))
	for name, code := range map[string]int{
		"other secret": resendStandIn(t, h, other, "msg_x", now, bounce("re_1", "Permanent", "gone@example.test")),
		"too old":      resendStandIn(t, h, feedbackSecret, "msg_x", now.Add(-10*time.Minute), bounce("re_1", "Permanent", "gone@example.test")),
	} {
		if code != http.StatusUnauthorized {
			t.Fatalf("%s: %d", name, code)
		}
	}
	for _, event := range []map[string]any{
		bounce("re_3", "Transient", "full@example.test"),
		{"type": "email.delivered", "data": map[string]any{"email_id": "re_1", "to": []string{"gone@example.test"}}},
	} {
		if code := resendStandIn(t, h, feedbackSecret, "msg_t", now, event); code != http.StatusNoContent {
			t.Fatalf("an ignored event was refused: %d", code)
		}
	}
	if code := resendStandIn(t, h, feedbackSecret, "msg_bad", now, map[string]any{"data": "x"}); code != http.StatusBadRequest {
		t.Fatalf("a malformed event: %d", code)
	}
	if out, _ = s.EmailFeedback(ctx, store, ""); out.Total != 0 || out.LastEventAt == nil {
		t.Fatalf("ignored events listed an address: %+v", out)
	}

	for range 2 { // Resend delivers at least once.
		if code := resendStandIn(t, h, feedbackSecret, "msg_1", now, bounce("re_1", "Permanent", "Gone <GONE@example.test>")); code != http.StatusNoContent {
			t.Fatalf("bounce: %d", code)
		}
	}
	if code := resendStandIn(t, h, feedbackSecret, "msg_2", now, complaint("re_2", "spam@example.test")); code != http.StatusNoContent {
		t.Fatalf("complaint: %d", code)
	}
	// A later complaint does not weaken a bounce.
	if code := resendStandIn(t, h, feedbackSecret, "msg_3", now, complaint("re_9", "gone@example.test")); code != http.StatusNoContent {
		t.Fatalf("complaint after bounce: %d", code)
	}
	out, err = s.EmailFeedback(ctx, store, "")
	if err != nil || out.Total != 2 || len(out.Suppressions) != 2 {
		t.Fatalf("list %+v %v", out, err)
	}
	reasons := map[string]Suppression{}
	for _, row := range out.Suppressions {
		reasons[row.Address] = row
	}
	if r := reasons["gone@example.test"]; r.Reason != domain.SuppressionBounced || r.Detail != "Permanent/General" {
		t.Fatalf("bounce row %+v", r)
	}
	if r := reasons["spam@example.test"]; r.Reason != domain.SuppressionComplained {
		t.Fatalf("complaint row %+v", r)
	}
	// The total counts what the search matches, as the list does.
	if found, _ := s.EmailFeedback(ctx, store, "SPAM"); len(found.Suppressions) != 1 || found.Total != 1 {
		t.Fatalf("search %+v", found)
	}
	if found, _ := s.EmailFeedback(ctx, store, "nobody"); len(found.Suppressions) != 0 || found.Total != 0 {
		t.Fatalf("search without a match %+v", found)
	}
	var feedback []string
	rows, _ := db.Query(ctx, `SELECT feedback FROM notification_deliveries ORDER BY provider_id`)
	for rows.Next() {
		var f string
		_ = rows.Scan(&f)
		feedback = append(feedback, f)
	}
	if len(feedback) != 2 || feedback[0] != "bounced" || feedback[1] != "complained" {
		t.Fatalf("delivery feedback %v", feedback)
	}
	if err = s.RemoveSuppression(ctx, store, "nobody@example.test"); !errors.Is(err, ErrSuppressionNotFound) {
		t.Fatalf("remove unknown: %v", err)
	}
	if err = s.RemoveSuppression(ctx, store, "GONE@example.test"); err != nil {
		t.Fatal(err)
	}
	if out, _ = s.EmailFeedback(ctx, store, ""); out.Total != 1 {
		t.Fatalf("after remove %+v", out)
	}
	if out, err = s.SaveEmailFeedbackWebhook(ctx, store, EmailFeedbackWebhookInput{}); err != nil || out.WebhookConfigured {
		t.Fatalf("clear %+v %v", out, err)
	}
	if code := resendStandIn(t, h, feedbackSecret, "msg_4", now, complaint("re_2", "x@example.test")); code != http.StatusNotFound {
		t.Fatalf("an event was accepted after the secret was removed: %d", code)
	}
}

// A sign-in code is the customer's own request: a complaint does not stop it, a permanent bounce does,
// and the receipt says why.
func TestCustomerCodeFollowsTheSuppressionList(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	key, _ := sealedbox.GenerateKey()
	raw, _ := json.Marshal(email.Config{Provider: "resend", From: "shop@example.test", APIKey: "fixture"})
	sealed, _ := key.Public().Seal(raw)
	if _, err := db.Exec(ctx, `INSERT INTO notification_settings(sealed_config,verified_revision) VALUES($1,1)`, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO email_suppressions(address,reason) VALUES ('gone@example.test','bounced'),('spam@example.test','complained')`); err != nil {
		t.Fatal(err)
	}
	sender := &fakeSender{}
	s := New(Deps{DB: db, Key: key, Sender: sender})
	letter := func(to string) domain.CustomerLetter {
		return domain.CustomerLetter{Store: store, Source: nativesource.ID(store), Delivery: uuid.New(), At: time.Now().Unix(), Email: to, Code: "165283"}
	}
	bounced, complained := letter("Gone@Example.test"), letter("spam@example.test")
	for _, l := range []domain.CustomerLetter{bounced, complained} {
		if err := s.CustomerCode(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.sent) != 1 || sender.sent[0].To[0] != "spam@example.test" {
		t.Fatalf("sent %+v", sender.sent)
	}
	var state, reason string
	if err := db.QueryRow(ctx, `SELECT state,failure_reason FROM notification_deliveries WHERE event_id=$1`, bounced.Delivery).Scan(&state, &reason); err != nil || state != "failed" || reason != "recipient_suppressed" {
		t.Fatalf("bounced receipt %q %q %v", state, reason, err)
	}
}
