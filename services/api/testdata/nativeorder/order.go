// Package nativeorder places the unpaid native order a payment attempt is for.
package nativeorder

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Place inserts a pending, unpaid order of the given total for a fresh checkout
// and returns the checkout ID a payment intent must carry and the order's ID.
func Place(t *testing.T, db *pgxpool.Pool, store uuid.UUID, currency, total string) (checkout string, order int64) {
	t.Helper()
	id := uuid.New()
	err := db.QueryRow(t.Context(), `INSERT INTO commerce.orders(id,number,order_key,checkout_id,order_state,funds_state,stock_state,currency,price_decimals,total_amount,refunded_total,fulfillment_holds)
 VALUES(nextval('commerce.orders_id_seq'),$1,$2,$3,'pending','unpaid','none',$4,2,$5::numeric,0,'{}') RETURNING id`, "T-"+id.String()[:8], "key_"+id.String(), id, currency, total).Scan(&order)
	if err != nil {
		t.Fatal(err)
	}
	return id.String(), order
}

// At puts the store's paid order of the given ID at the given version, placing
// it first if it is not there. A receipt's hold or refund is written against the
// version the order has when Jobs is woken.
func At(t *testing.T, db *pgxpool.Pool, store uuid.UUID, id, version int64) {
	t.Helper()
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.orders(id,number,order_key,checkout_id,order_state,funds_state,stock_state,currency,price_decimals,total_amount,refunded_total,fulfillment_holds,version)
 VALUES($1,$2,$3,gen_random_uuid(),'processing','paid','deducted','USD',2,0,0,'{}',$4)
 ON CONFLICT (id) DO UPDATE SET version=excluded.version`, id, "T-"+uuid.NewString()[:8], "key_"+uuid.NewString(), version)
	if err != nil {
		t.Fatal(err)
	}
}
