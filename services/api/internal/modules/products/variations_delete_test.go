package products

import (
	"errors"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeVariationBatchScopesWritesAndReportsPartialResults(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(1,'Parent','p','variable','active'), (2,'Other','o','variable','active')`,
		`INSERT INTO commerce.product_variants(id,product_id,sku) VALUES(7,1,'before'), (8,1,'remove'), (9,2,'foreign'), (10,1,'taken')`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db, Audit: &recordedAudit{}})
	a := audit.Actor{StoreID: store}
	weight := "0"
	status := "private"
	price := "9"
	periods := []DeliveryPeriod{{Text: "Two days"}}
	in := VariationsChange{Update: []VariationInput{{ID: 7, RegularPrice: &price, Weight: &weight, Status: &status, DeliveryPeriods: &periods}}, Delete: []int64{8, 9}}
	out, err := s.ChangeVariations(ctx, a, 1, in)
	if err != nil || len(out.Saved) != 1 || out.Saved[0].RegularPrice != "9" || out.Saved[0].Weight != "0" || out.Saved[0].Status != "private" || len(out.Saved[0].DeliveryPeriods) != 1 || len(out.Deleted) != 1 || out.Deleted[0] != 8 || len(out.Failed) != 1 || out.Failed[0].ID != 9 {
		t.Fatalf("batch %+v: %v", out, err)
	}
	sku := "taken"
	_, err = s.UpdateVariations(ctx, a, 1, []VariationInput{{ID: 7, SKU: &sku}})
	if !errors.As(err, new(*PartialError)) {
		t.Fatalf("duplicate sku: %v", err)
	}
	foreign, err := s.Variations(ctx, store, 2)
	if err != nil || len(foreign) != 1 || foreign[0].ID != 9 {
		t.Fatalf("foreign rows %+v: %v", foreign, err)
	}
}

func TestVariationChangeRefusesInvalidSelections(t *testing.T) {
	many := make([]int64, 101)
	for _, in := range []VariationsChange{{}, {Delete: many}, {Delete: []int64{0}}, {Delete: []int64{7, 7}}, {Delete: []int64{7}, Update: []VariationInput{{ID: 7}}}} {
		if !errors.Is(in.validate(), ErrVariationsInvalid) {
			t.Fatalf("accepted %+v", in)
		}
	}
}
