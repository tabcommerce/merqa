package integrations

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// A request admitted before the owner uninstalls, revokes or reduces may finish,
// but it must not bring back a subscription, a topic or a destination.
func TestReviewEarlierAdmissionCannotRestoreSubscriptions(t *testing.T) {
	for change, want := range map[string]error{
		`WITH a AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '30 days' RETURNING token_id)
 UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM a)`: ErrUnauthorized,
		`WITH a AS (UPDATE external_apps SET credential_state='reauthorization_required',family_hash=NULL,refresh_hash=NULL RETURNING token_id)
 UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM a)`: ErrUnauthorized,
		`UPDATE external_apps SET scopes='{orders.read}'`:                                 ErrScope,
		`UPDATE external_apps SET metadata='{"merqa":{"webhook_hosts":["new.example"]}}'`: ErrInvalid,
	} {
		s, a, _ := appHookFixture(t)
		ctx := t.Context()
		hook, err := s.AppCommandWebhook(ctx, a, uuid.New(), activeHook("product.changed"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.deps.DB.Exec(ctx, change); err != nil {
			t.Fatal(err)
		}
		if _, err = s.AppCommandWebhook(ctx, a, uuid.New(), activeHook("product.changed")); !errors.Is(err, want) {
			t.Errorf("create after %.60s: %v", change, err)
		}
		in := activeHook("product.changed")
		in.ExpectedRevision = hook.Revision
		if _, err = s.AppCommandWebhook(ctx, a, hook.ID, in); !errors.Is(err, want) {
			t.Errorf("update after %.60s: %v", change, err)
		}
		if want == ErrUnauthorized {
			if _, err = s.AppWebhooks(ctx, a); !errors.Is(err, want) {
				t.Error("list", err)
			}
			if _, err = s.AppDeliveries(ctx, a, hook.ID, ""); !errors.Is(err, want) {
				t.Error("history", err)
			}
			if _, err = s.AppRetryDelivery(ctx, a, hook.ID, uuid.New()); !errors.Is(err, want) {
				t.Error("retry", err)
			}
		}
	}
}

// A failed delivery belongs to the topics and the destination it was queued under.
// Retrying it must not carry it to a later destination or past a reduction.
func TestReviewRetryIsBoundToItsRevision(t *testing.T) {
	s, a, _ := appHookFixture(t)
	ctx := t.Context()
	if _, err := s.deps.DB.Exec(ctx, `UPDATE external_apps SET scopes='{products.read,orders.read}'`); err != nil {
		t.Fatal(err)
	}
	hook, err := s.AppCommandWebhook(ctx, a, uuid.New(), activeHook("product.changed", "order.paid"))
	if err != nil {
		t.Fatal(err)
	}
	failed := queue(t, s, a.StoreID, hook.ID, hook.Revision, "failed", s.deps.Now())
	if err = TrimAppWebhooks(ctx, sqlc.New(s.deps.DB), a.ID, []string{"products.read"}, nil, nil, s.deps.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppRetryDelivery(ctx, a, hook.ID, failed); !errors.Is(err, ErrWebhookConflict) {
		t.Fatal("retry after reduction", err)
	}
	if state, _ := queuedState(t, s, failed); state != "failed" {
		t.Fatal(state)
	}
}
