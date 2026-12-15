package reviews

import (
	"context"
	"crypto/sha256"
	"sort"
	"strings"
	"testing"
	"time"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/reviewtoken"
)

// Invitations are part of the store itself: with the policy on and no app installed anywhere, an
// order is invited once it has been completed for the policy's delay, an order that is not completed
// is never invited, and a customer who used the one-click unsubscribe link gets no email.
func TestInvitesFollowFulfilmentAndUnsubscribe(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	day := 24 * time.Hour
	f := &reminderStore{state: "accepted", purchase: purchaseAt(now.Add(-8*day), false),
		policy: model.InvitationPolicy{Enabled: true, DelayDays: 7, Version: 2, EnabledAt: now.Add(-30 * day).Unix()}}
	s, target, db, store := reminderFixture(t, f, &now)
	ctx := context.Background()

	recent := purchaseAt(now.Add(-2*day), false) // completed, but inside the delay
	recent.OrderID = 43
	seedInvitation(t, db, store, recent)
	open := purchaseAt(now.Add(-9*day), false) // old enough, never completed
	open.OrderID = 44
	seedInvitation(t, db, store, open)
	nativeExec(t, db, `UPDATE commerce.orders SET order_state='processing',completed_at=NULL WHERE id=44`)
	gone := purchaseAt(now.Add(-8*day), false) // due, but the customer unsubscribed
	gone.OrderID = 45
	gone.Binding = seedInvitation(t, db, store, gone)
	unsub, err := reviewtoken.IssueUnsubscribe([]byte(strings.Repeat("k", 32)), store.String(), gone.OrderID, gone.Binding)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(unsub))
	nativeExec(t, db, `INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed) VALUES ('reviews', $1, '\x00')`, hash[:])

	// A review written on the storefront is bound to its order ('order:<id>'), not to the link's
	// binding: that purchase is already reviewed and gets no invitation. A draft that only holds an
	// upload is not a review, so its order is still invited.
	written := purchaseAt(now.Add(-8*day), false)
	written.OrderID = 46
	seedInvitation(t, db, store, written)
	drafted := purchaseAt(now.Add(-8*day), false)
	drafted.OrderID = 47
	seedInvitation(t, db, store, drafted)
	for _, item := range written.Items {
		nativeExec(t, db, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,author,body) VALUES ($1, $2, 'order:46', 4, 'A', 'written on the storefront')`, store, item.ProductID)
		nativeExec(t, db, `INSERT INTO commerce.review_records(source_id,product_id,purchase_binding,rating,author,body,draft_expires_at) VALUES ($1, $2, 'order:47', 0, '', '', now()+interval '1 hour')`, store, item.ProductID)
	}

	orders := func() []int64 {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []int64{}
		for _, m := range f.mails {
			if m.Template != model.TemplateInvitation {
				t.Fatalf("unexpected mail: %+v", m)
			}
			out = append(out, m.OrderID)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}
	if err := s.Run(ctx, target); err != nil {
		t.Fatal(err)
	}
	if got := orders(); len(got) != 2 || got[0] != 42 || got[1] != 47 {
		t.Fatalf("first sweep invited %v, want the unreviewed orders completed past the delay (42, 47)", got)
	}
	var state string
	if err := db.QueryRow(ctx, `SELECT state FROM review_deliveries WHERE operation_id=$1`, model.InviteOperation(store.String(), gone.Binding)).Scan(&state); err != nil || state != "suppressed" {
		t.Fatalf("unsubscribed customer's delivery: %q %v", state, err)
	}

	// Six days on, the recent order has been completed for eight days: it is invited, once.
	now = now.Add(6 * day)
	for range 2 {
		if err := s.Run(ctx, target); err != nil {
			t.Fatal(err)
		}
	}
	if got := orders(); len(got) != 3 || got[0] != 42 || got[1] != 43 || got[2] != 47 {
		t.Fatalf("after the delay invited %v, want 42, 43 and 47; the order reviewed on the storefront (46) never", got)
	}
}
