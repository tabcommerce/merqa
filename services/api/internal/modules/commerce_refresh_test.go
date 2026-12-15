package modules

import (
	"log/slog"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestAssembledAdminRefreshAccountsForSellableSKUTransitions(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	role := roletest.Committed(t, db, "../../../../db/roles/api.sql", "nativeapi_")
	s := New(&svc.ServiceContext{DB: role, Now: time.Now, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{PreviewOrigin: "https://{token}.preview.example"}})
	a := audit.Actor{StoreID: store}
	name, sku, kind := "Product", "parent", "variable"
	p, err := s.Products.Create(ctx, a, products.ProductInput{Name: &name, SKU: &sku, Publication: &products.ProductPublication{Status: "active", OnlineStore: true}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(skus, parents, children int, revision int64) {
		t.Helper()
		var sellable, rows, variants int
		var ver int64
		if err := role.QueryRow(ctx, `SELECT count(*) FILTER(WHERE p.product_kind='simple' AND p.status='active')+(SELECT count(*) FROM commerce.product_variants v JOIN commerce.products q ON q.id=v.product_id WHERE q.status='active' AND v.status='publish'), count(*),(SELECT count(*) FROM commerce.product_variants WHERE true),coalesce(max(p.version),0) FROM commerce.products p WHERE true`).Scan(&sellable, &rows, &variants, &ver); err != nil {
			t.Fatal(err)
		}
		summary, total, err := s.Products.List(ctx, store, products.ListQuery{Page: 1, PerPage: 10})
		if err != nil || sellable != skus || rows != parents || variants != children || ver != revision || total.Total != parents || len(summary) != parents || parents != 0 && summary[0].VariationsCount != children {
			t.Fatalf("skus=%d products=%d variants=%d revision=%d list=%+v total=%+v err=%v", sellable, rows, variants, ver, summary, total, err)
		}
	}
	check(1, 1, 0, 1)
	opts := []products.ProductOptionInput{{Name: "Color", Values: []products.ProductOptionValueInput{{Name: "Red"}}}}
	if _, err = s.Products.Update(ctx, a, p.ID, products.ProductInput{Type: &kind, Options: &opts}); err != nil {
		t.Fatal(err)
	}
	check(0, 1, 0, 2)
	if _, err = s.Products.CreateNativeVariation(ctx, a, p.ID, products.NativeVariationInput{SelectedOptions: []products.SelectedOptionInput{{Name: "Color", Value: "Red"}}, SKU: "red"}); err != nil {
		t.Fatal(err)
	}
	check(1, 1, 1, 3)
	if err = s.Products.Trash(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	check(0, 0, 0, 0)
}
