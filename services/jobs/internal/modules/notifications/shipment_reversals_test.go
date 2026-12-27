package notifications

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestQueuedEmailSkipsReversedShipment(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	event := uuid.New()
	if _, err := db.Exec(ctx, `WITH o AS (INSERT INTO commerce.orders(id) VALUES(9) RETURNING id)
	 INSERT INTO commerce.order_fulfillments(id,order_id,status,tracking_number,notify_customer)
	 SELECT $1,id,'reversed','OLD',true FROM o`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlc.New(db).NativeNotificationShipment(ctx, sqlc.NativeNotificationShipmentParams{OrderID: 9, EventID: event}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("reversed shipment still eligible for email", err)
	}
}
