package storeexit

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestDiscountUsageRoundTrip(t *testing.T) {
	ctx := t.Context()
	source, target := pgtest.PristinePool(t), pgtest.PristinePool(t)
	const parents = `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES (9,'Offer','automatic','active',now(),'{"version":1}');INSERT INTO commerce.customers(id,discount_subject_id) VALUES (4,'00000000-0000-4000-8000-000000000004');INSERT INTO commerce.orders(id,customer_id,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate) VALUES(3,4,'CAD',2,'USD',2,'2');INSERT INTO commerce.order_lines(order_id,id) VALUES(3,8)`
	for _, db := range []*pgxpool.Pool{source, target} {
		if _, err := db.Exec(ctx, parents); err != nil {
			t.Fatal(err)
		}
	}

	_, err := source.Exec(ctx, `INSERT INTO commerce.discount_usage VALUES(9,1);INSERT INTO commerce.discount_redemptions(discount_id,order_id,subject_id) SELECT 9,3,discount_subject_id FROM commerce.customers WHERE id=4;INSERT INTO commerce.order_discount_allocations VALUES(8,9,17,5,2,true)`)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, c := range bundleCodecs {
		switch c.name {
		case "discount-usage.json", "discount-redemptions.json", "order-discount-allocations.json":
		default:
			continue
		}
		count++
		var before, after bytes.Buffer
		n, err := c.write(ctx, sqlc.New(source), uuid.Nil, time.Time{}, &before)
		if err != nil || n != 1 {
			t.Fatal(c.name, n, err)
		}
		if err = c.restore(ctx, exitrestore.New(target), uuid.Nil, time.Time{}, bytes.NewReader(before.Bytes()), n); err != nil {
			t.Fatal(c.name, err)
		}
		n, err = c.write(ctx, sqlc.New(target), uuid.Nil, time.Time{}, &after)
		if err != nil || n != 1 || !bytes.Equal(before.Bytes(), after.Bytes()) {
			t.Fatal(c.name, n, err)
		}
	}
	if count != 3 {
		t.Fatal(count)
	}
	var matched bool
	if err := target.QueryRow(ctx, `SELECT shop_amount_minor=9 AND shop_refunded_minor=3
		FROM commerce.order_discount_allocations WHERE order_line_id=8 AND discount_id=9`).Scan(&matched); err != nil || !matched {
		t.Fatalf("discount allocation lost the frozen monetary basis: %v", err)
	}
}

func TestRestoreDiscountClaimsChecksUsageAndFormat(t *testing.T) {
	ctx := t.Context()
	old := bytes.NewBufferString(`[
{"section":"discount_redemptions","row_key":[1],"fact":{"customer_key":"customer:4","status":"claimed"}}
]
`)
	if err := restoreDiscountRedemptions(ctx, nil, uuid.Nil, time.Time{}, checkOnly{old}, 1); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("accepted old redemption format: %v", err)
	}
	db := pgtest.PristinePool(t)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(9,'Offer','automatic','active',now(),'{"version":1}');
        INSERT INTO commerce.discount_usage VALUES(9,1)`); err != nil {
		t.Fatal(err)
	}
	if err := restoreDiscountRedemptions(ctx, exitrestore.New(db), uuid.Nil, time.Time{}, bytes.NewBufferString("[\n]\n"), 0); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("accepted a usage count without claims: %v", err)
	}
}
