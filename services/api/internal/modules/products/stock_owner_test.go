package products

import (
	"errors"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeProductAndVariantAllocateDistinctStockOwners(t *testing.T) {
	db := pgtest.DB(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	var product, variant, next int64
	createProduct := func(slug string) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind) VALUES ('Item',$1,'active','variable') RETURNING id`, slug).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	product = createProduct("first")
	if err := db.QueryRow(ctx, `INSERT INTO commerce.product_variants(product_id) VALUES ($1) RETURNING id`, product).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	next = createProduct("second")
	if !(product < variant && variant < next) {
		t.Fatalf("expected shared stock owner sequence: %d, %d, %d", product, variant, next)
	}
}

func TestConcurrentInventoryAdjustmentsCommitOneMovement(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	var product int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,status,product_kind,manage_stock) VALUES ('Item','item','active','simple',true) RETURNING id`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	result := make(chan error, 2)
	for _, qty := range []int{3, 5} {
		go func() {
			svc := New(Deps{DB: db, Audit: &recordedAudit{}})
			<-start
			_, err := svc.SetInventory(ctx, audit.Actor{StoreID: store}, product, 0, 0, qty)
			result <- err
		}()
	}
	close(start)
	var successes, conflicts int
	for range 2 {
		err := <-result
		var changed *adminerr.InventoryChangedError
		switch {
		case err == nil:
			successes++
		case errors.As(err, &changed):
			conflicts++
		default:
			t.Errorf("adjustment: %v", err)
		}
	}
	var movements int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.stock_movements WHERE owner_id=$1`, product).Scan(&movements); err != nil {
		t.Fatal(err)
	}
	if successes != 1 || conflicts != 1 || movements != 1 {
		t.Errorf("successes %d conflicts %d movements %d", successes, conflicts, movements)
	}
}
