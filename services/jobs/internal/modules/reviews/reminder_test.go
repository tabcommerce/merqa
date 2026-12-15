package reviews

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// reminderStore is a store's Bridge: a policy, one completed order, and a mail transport answering state.
type reminderStore struct {
	mu       sync.Mutex
	policy   model.InvitationPolicy
	purchase model.Purchase
	state    string
	mails    []model.Mail
	// extra: raw Bridge orders listed before purchase, as a Bridge release may write them.
	extra []json.RawMessage
}

func reminderFixture(t *testing.T, f *reminderStore, now *time.Time) (*Service, uuid.UUID, *pgxpool.Pool, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	raw := []byte(strings.Repeat("k", 32))
	sealed, _ := key.Public().Seal(raw)
	if _, err := db.Exec(ctx, `INSERT INTO review_settings(admin_key,storefront_key,enabled,delay_days,version,enabled_at,reminder_days) VALUES ($1, $1, $2, $3, $4, $5, $6)`, sealed, f.policy.Enabled, f.policy.DelayDays, f.policy.Version, time.Unix(f.policy.EnabledAt, 0), f.policy.ReminderDays); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES ($1, 'platform')`, "r"+strings.ReplaceAll(uuid.NewString(), "-", "")[:10]+".example.test"); err != nil {
		t.Fatal(err)
	}
	f.purchase.Binding = seedInvitation(t, db, store, f.purchase)
	for _, raw := range f.extra {
		var extra model.Purchase
		if err := json.Unmarshal(raw, &extra); err != nil {
			t.Fatal(err)
		}
		seedInvitation(t, db, store, extra)
	}
	return &Service{DB: db, Key: key, Now: func() time.Time { return *now }, Scheme: "https", sendMail: func(_ context.Context, _ uuid.UUID, _, _ string, m model.Mail) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.mails = append(f.mails, m)
		return f.state, nil
	}}, store, db, store
}

func purchaseAt(completed time.Time, reviewed bool) model.Purchase {
	item := model.Item{ProductID: 5, Published: true, ReviewsAllowed: true, Quantity: 1}
	if reviewed {
		item.Review = &model.Review{ID: 9}
	}
	return model.Purchase{OrderID: 42, Status: "completed", CompletedAt: completed.Unix(), Binding: strings.Repeat("c", 64), Items: []model.Item{item}}
}

func TestReminderSentOnceAfterStoredDelay(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := &reminderStore{state: "accepted", purchase: purchaseAt(now.Add(-8*24*time.Hour), false),
		policy: model.InvitationPolicy{Enabled: true, DelayDays: 7, Version: 2, EnabledAt: now.Add(-30 * 24 * time.Hour).Unix(), ReminderDays: 3}}
	s, target, db, store := reminderFixture(t, f, &now)
	ctx := context.Background()
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 1 || f.mails[0].Template != model.TemplateInvitation || f.mails[0].Unsubscribe == "" {
		t.Fatalf("invitation: %v %+v", err, f.mails)
	}
	// The invitation was accepted now; two days later no reminder yet.
	if _, err := db.Exec(ctx, `UPDATE review_deliveries SET updated_at=$1`, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * 24 * time.Hour)
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 1 {
		t.Fatalf("early reminder: %v %d", err, len(f.mails))
	}
	now = now.Add(24*time.Hour + time.Minute)
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 2 {
		t.Fatalf("reminder: %v %d", err, len(f.mails))
	}
	reminder := f.mails[1]
	if reminder.Template != model.TemplateReminder || reminder.Key != model.ReminderOperation(store.String(), f.purchase.Binding) || !strings.Contains(reminder.URL, "#token=") {
		t.Fatalf("reminder mail %+v", reminder)
	}
	for range 3 {
		now = now.Add(24 * time.Hour)
		if err := s.Run(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.mails) != 2 {
		t.Fatalf("reminder repeated: %d mails", len(f.mails))
	}
}

func TestReminderSkippedWhenReviewed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := &reminderStore{state: "accepted", purchase: purchaseAt(now.Add(-8*24*time.Hour), false),
		// Automatic invitations off: the merchant invited by hand; the reminder still follows.
		policy: model.InvitationPolicy{Enabled: false, DelayDays: 7, Version: 2, ReminderDays: 3}}
	s, target, db, store := reminderFixture(t, f, &now)
	ctx := context.Background()
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 0 {
		t.Fatalf("no automatic invitation: %v %d", err, len(f.mails))
	}
	if _, err := db.Exec(ctx, `INSERT INTO review_deliveries(operation_id,state,updated_at) VALUES ($1, 'accepted', $2)`, model.InviteOperation(store.String(), f.purchase.Binding), now.Add(-4*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	nativeExec(t, db, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,author,body) VALUES ($1, 5, $2, 5, 'A', 'review')`, store, f.purchase.Binding)
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 0 {
		t.Fatalf("reviewed order reminded: %v %d", err, len(f.mails))
	}
	nativeExec(t, db, `DELETE FROM commerce.review_records WHERE product_id=5`)
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 1 || f.mails[0].Template != model.TemplateReminder {
		t.Fatalf("manual invitation's reminder: %v %+v", err, f.mails)
	}
}

func TestSuppressedReceiptIsTerminal(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := &reminderStore{state: "suppressed", purchase: purchaseAt(now.Add(-8*24*time.Hour), false),
		policy: model.InvitationPolicy{Enabled: true, DelayDays: 7, Version: 2, EnabledAt: now.Add(-30 * 24 * time.Hour).Unix(), ReminderDays: 1}}
	s, target, db, _ := reminderFixture(t, f, &now)
	ctx := context.Background()
	if err := s.Run(ctx, target); err != nil || len(f.mails) != 1 {
		t.Fatalf("first: %v %d", err, len(f.mails))
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM review_deliveries`).Scan(&state); err != nil || state != "suppressed" {
		t.Fatalf("state %q %v", state, err)
	}
	for range 3 {
		now = now.Add(2 * 24 * time.Hour)
		if err := s.Run(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.mails) != 1 {
		t.Fatalf("an unsubscribed customer was emailed again: %d", len(f.mails))
	}
}

// The demo store's hourly sweep failed on 2026-11-28 with "unreadable Bridge update response": its
// Bridge answered "status":false for reviews of trashed products (product-reviews.md "Private review
// status"). Such an order is read, counts as reviewed, and the rest of the page is still invited.
func TestSweepReadsReviewOfTrashedProduct(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	trashed := json.RawMessage(`{"order_id":264,"status":"completed","completed_at":` + strconv.FormatInt(now.Add(-8*24*time.Hour).Unix(), 10) + `,"binding":"` + strings.Repeat("d", 64) + `","email":"a@example.test","items":[{"product_id":7,"published":false,"reviews_allowed":true,"quantity":1,"review":{"id":31,"product_id":7,"reviewer":"A","text":"t","rating":4,"verified":true,"media":[],"replies":[],"status":false,"version":"v"}}]}`)
	f := &reminderStore{state: "accepted", purchase: purchaseAt(now.Add(-8*24*time.Hour), false), extra: []json.RawMessage{trashed},
		policy: model.InvitationPolicy{Enabled: true, DelayDays: 7, Version: 2, EnabledAt: now.Add(-30 * 24 * time.Hour).Unix(), ReminderDays: 3}}
	s, target, _, store := reminderFixture(t, f, &now)
	if err := s.Run(context.Background(), target); err != nil {
		t.Fatalf("sweep failed on a review of a trashed product: %v", err)
	}
	if len(f.mails) != 1 || f.mails[0].Key != model.InviteOperation(store.String(), f.purchase.Binding) {
		t.Fatalf("mails = %+v", f.mails)
	}
}

func seedInvitation(t *testing.T, db *pgxpool.Pool, store uuid.UUID, p model.Purchase) string {
	t.Helper()
	const email = "buyer@example.test"
	key := fmt.Sprintf("order-key-%d", p.OrderID)
	binding := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\n%s\n%s", p.OrderID, email, key))))
	nativeExec(t, db, `INSERT INTO commerce.orders(id,number,order_key,order_state,billing_address,completed_at) VALUES ($1, $1::bigint::text, $2, 'completed', jsonb_build_object('email',$3::text), $4)`, p.OrderID, key, email, time.Unix(p.CompletedAt, 0))
	for _, item := range p.Items {
		nativeExec(t, db, `INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store) VALUES ($1, 'test', $1::bigint::text, 'simple', 'active', $2) ON CONFLICT DO NOTHING`, item.ProductID, item.Published)
		nativeExec(t, db, `INSERT INTO commerce.order_lines(order_id,product_id,quantity) VALUES ($1, $2, $3)`, p.OrderID, item.ProductID, item.Quantity)
		if item.Review != nil {
			nativeExec(t, db, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,author,body) VALUES ($1, $2, $3, 5, 'A', 'review')`, store, item.ProductID, binding)
		}
	}
	return binding
}
