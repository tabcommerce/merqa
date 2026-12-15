package integrations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// XS-02: the limit of five counts live webhooks only. Removed identities stay for
// 90 days and fill the store's 200, so one app can lock everybody else out.
func TestReviewAppCannotExhaustStoreWebhookIdentities(t *testing.T) {
	s, a, user := appHookFixture(t)
	ctx := t.Context()
	owner := integrationWith(t, s, user, a.StoreID, time.Now(), "products.read")
	in := activeHook("product.changed")
	made := 0
	for range MaxWebhooks {
		hook, err := s.AppCommandWebhook(ctx, a, uuid.New(), in)
		if err != nil {
			break // The app ran into a limit of its own. That is the wanted result.
		}
		made++
		if _, err = s.AppSetWebhookState(ctx, a, hook.ID, hook.Revision, "removed"); err != nil {
			t.Fatal(err)
		}
	}
	if made != 20 {
		t.Fatalf("created %d identities, want 20", made)
	}
	if _, err := s.CommandWebhook(ctx, user, a.StoreID, owner.Credential.ID, uuid.New(), in); err != nil {
		t.Fatalf("after %d create/remove cycles of one app the owner cannot add a webhook: %v", made, err)
	}
}

// XS-05: a request without the scope is refused only under the store lock and is
// never charged. A live token can repeat it without limit, and every copy holds a
// database connection while it waits for the lock.
func TestReviewMissingScopeIsRefusedWithoutStoreLock(t *testing.T) {
	s, db, user, _, _ := fixture(t)
	raw, _ := seedApp(t, s, user)
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = sqlc.New(tx).LockIntegrationStore(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err = s.Begin(ctx, raw, "orders.write", "probe", uuid.New()); !errors.Is(err, ErrScope) {
		t.Fatalf("the refusal waited for the store lock: %v", err)
	}
}
