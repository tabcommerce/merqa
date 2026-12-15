package storeexit

import (
	"bytes"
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
	const parents = `INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES (9,'Offer','automatic','active',now(),'{"version":1}');INSERT INTO commerce.orders(id) VALUES(3);INSERT INTO commerce.order_lines(order_id,id) VALUES(3,8)`
	for _, db := range []*pgxpool.Pool{source, target} {
		if _, err := db.Exec(ctx, parents); err != nil {
			t.Fatal(err)
		}
	}

	_, err := source.Exec(ctx, `INSERT INTO commerce.discount_usage VALUES(9,1);INSERT INTO commerce.discount_redemptions(discount_id,order_id,customer_key) VALUES(9,3,'customer:4');INSERT INTO commerce.order_discount_allocations VALUES(8,9,17,5,2,true)`)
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
}
