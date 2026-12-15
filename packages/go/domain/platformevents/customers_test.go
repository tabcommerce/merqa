package platformevents

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestCustomerPublishAndHookRollbackTogether(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	stop := errors.New("stop")
	var id string
	for _, fail := range []bool{true, false} {
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return PublishCustomers(ctx, tx, store, "customer.updated", func(ctx context.Context, tx pgx.Tx, _ uuid.UUID, raw []byte) error {
				var e struct{ ID string }
				if err := json.Unmarshal(raw, &e); err != nil {
					return err
				}
				id = e.ID
				if fail {
					return stop
				}
				return nil
			}, 12)
		})
		if fail && !errors.Is(err, stop) || !fail && err != nil {
			t.Fatal(err)
		}
		found, err := eventbus.Messages(ctx, db, eventbus.Topic, []string{id})
		if err != nil || (len(found) > 0) == fail {
			t.Fatal("commit boundary", err)
		}
	}
}
