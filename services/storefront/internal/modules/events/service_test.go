package events

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
)

// intakeFixture is a verified store on a platform host with its event verification secret.
type intakeFixture struct {
	db    *pgxpool.Pool
	store uuid.UUID
}

func newIntakeFixture(t *testing.T) intakeFixture {
	t.Helper()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM watermill_platform_events WHERE payload->>'store_id'=$1`, store.String())
	})
	return intakeFixture{db: db, store: store}
}

func (f intakeFixture) stored(t *testing.T, id string) (receipts, messages int) {
	t.Helper()
	ctx := context.Background()
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM event_receipts WHERE event_id=$1`, id).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM watermill_platform_events WHERE uuid=$1`, id).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	return receipts, messages
}
