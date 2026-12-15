package products

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeVariationsReadAllRowsAndPrivateMetadata(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	ctx := t.Context()
	var parent int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,manage_stock) VALUES('Hat','hat','variable','active',true) RETURNING id`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.product_variants(product_id,position,status,weight,metadata) SELECT $1,i,'private',0,'{"delivery_periods":[{"text":"Soon"}],"unit_measurement":{"unit":"g","quantity":"3","reference_quantity":"100"}}' FROM generate_series(1,111)i`, parent); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db})
	vs, err := s.Variations(ctx, store, parent)
	if err != nil || len(vs) != 111 {
		t.Fatalf("rows %d: %v", len(vs), err)
	}
	v := vs[110]
	if v.Status != "private" || !v.StockManagedByParent || v.Weight != "0" || v.UnitMeasurement == nil || v.UnitMeasurement.Unit != "g" || len(v.DeliveryPeriods) != 1 || v.DeliveryPeriods[0].Text != "Soon" {
		t.Fatalf("variant %+v", v)
	}
	if _, err = New(Deps{DB: peerDB}).Variations(ctx, other, parent); err == nil {
		t.Fatal("cross-store read succeeded")
	}
}

func colorVariationFixture(t *testing.T) (*Service, audit.Actor, int64) {
	t.Helper()
	s, a := catalogFixture(t)
	name, kind := "Hat", "variable"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name, Type: &kind, Options: &opts})
	if err != nil {
		t.Fatal(err)
	}
	return s, a, p.ID
}

func TestNativeVariationCreateValidatesParentOptions(t *testing.T) {
	s, a, parent := colorVariationFixture(t)
	ctx := t.Context()
	in := NativeVariationInput{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}, SKU: "red-hat", RegularPrice: "12.50"}
	row, err := s.CreateNativeVariation(ctx, a, parent, in)
	if err != nil || row.Status != "publish" || row.SKU != in.SKU || row.RegularPrice != "12.5" || len(row.SelectedOptions) != 1 || row.SelectedOptions[0].Value != "Red" {
		t.Fatalf("created %+v: %v", row, err)
	}
	if _, err = s.CreateNativeVariation(ctx, a, parent, in); err == nil {
		t.Fatal("duplicate option combination accepted")
	}
	in.SelectedOptions[0].Value = "Unknown"
	if _, err = s.CreateNativeVariation(ctx, a, parent, in); err == nil {
		t.Fatal("unknown option accepted")
	}
}

func TestNativeVariationLimitIncludesExistingVariants(t *testing.T) {
	s, a, parent := colorVariationFixture(t)
	ctx := t.Context()
	db := s.deps.DB
	if _, err := db.Exec(ctx, `WITH v AS (INSERT INTO commerce.product_variants(product_id) SELECT $1 FROM generate_series(1,2048) RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id
 WHERE o.product_id=$1 AND x.name='Red'`, parent); err != nil {
		t.Fatal(err)
	}
	in := NativeVariationInput{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Blue"}}}
	if _, err := s.CreateNativeVariation(ctx, a, parent, in); err == nil {
		t.Fatal("2049th variant accepted")
	}
}

func TestVariationSelectedOptionsWireName(t *testing.T) {
	var v Variation
	if err := json.Unmarshal([]byte(`{"selected_options":[{"option_id":1,"name":"Size","value_id":2,"value":"Large"}]}`), &v); err != nil || len(v.SelectedOptions) != 1 || v.SelectedOptions[0].Value != "Large" {
		t.Fatal(v, err)
	}
	raw, err := json.Marshal(v)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &fields) != nil || fields["attributes"] != nil || fields["selected_options"] == nil {
		t.Fatal(string(raw), err)
	}
}
