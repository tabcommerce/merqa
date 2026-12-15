package orders

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/platformevents"
)

func TestIntegratedWooWriterImportsAndUpdatesSilently(t *testing.T) {
	s := newShop(t)
	s.exec(`INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','key',true,now());
		INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(20,'buyer@example.test',true)`)
	customer := int64(20)
	in := HistoricalOrder{Number: "hist-1", CustomerID: &customer, State: "completed", Funds: "paid", Currency: "EUR", Decimals: 2, Subtotal: "12", Discount: "0", DiscountTax: "0", Freight: "0", FreightTax: "0", Tax: "0", Total: "12", Refunded: "0", Created: time.Now().AddDate(-3, 0, 0)}
	var id int64
	for range 2 {
		ctx := platformevents.WithImportContext(t.Context())
		err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			var err error
			id, err = ImportHistoricalOrder(ctx, tx, id, in)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if s.count(`SELECT count(*) FROM commerce.orders WHERE source='woo_import'`) != 1 || s.count(`SELECT (SELECT count(*) FROM klaviyo_deliveries) + (SELECT count(*) FROM watermill_platform_events)`) != 0 {
		t.Fatal("historical order emitted an event")
	}
}
