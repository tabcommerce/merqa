package products

import "testing"

func TestVariationFulfillmentPartialWriteAndInheritance(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	var id int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,manage_stock,metadata) VALUES('Cloth','cloth','variable','active',true,'{"unit_measurement":{"unit":"m","quantity":"2","reference_quantity":"1"},"delivery_periods":[{"text":"Tomorrow"}]}') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var variant int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.product_variants(product_id,virtual,backorders,weight,width,height) VALUES($1,true,'notify',0,3,4) RETURNING id`, id).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	read := func() Variation {
		t.Helper()
		vs, err := s.Variations(ctx, a.StoreID, id)
		if err != nil || len(vs) != 1 {
			t.Fatal(vs, err)
		}
		return vs[0]
	}
	save := func(v VariationInput) Variation {
		t.Helper()
		v.ID = variant
		vs, err := s.UpdateVariations(ctx, a, id, []VariationInput{v})
		if err != nil || len(vs) != 1 {
			t.Fatal(vs, err)
		}
		return vs[0]
	}
	v := read()
	if v.ManageStock || !v.StockManagedByParent || !v.Virtual || v.Weight != "0" || v.Dimensions != (Dimensions{Width: "3", Height: "4"}) || v.Backorders != "notify" || v.PriceInformation == nil || v.PriceInformation.UnitMeasurement.Source != "product" {
		t.Fatalf("inherited %+v", v)
	}
	empty, zero, off := "", "0", false
	m := UnitMeasurement{Unit: "cm", Quantity: "20", ReferenceQuantity: "1"}
	periods := []DeliveryPeriod{{Text: "Next week"}}
	v = save(VariationInput{Weight: &zero, Dimensions: &Dimensions{Width: "3"}, Virtual: &off, UnitMeasurement: &m, DeliveryPeriods: &periods})
	if v.Virtual || v.Backorders != "notify" || v.Weight != "0" || v.Dimensions.Height != "" || *v.UnitMeasurement != m || v.PriceInformation.UnitMeasurement.Source != "own" || v.PriceInformation.UnitMeasurementFallback.Source != "product" || v.PriceInformation.DeliveryPeriodsFallback[0].Text != "Tomorrow" {
		t.Fatal(v)
	}
	v = save(VariationInput{Weight: &empty, UnitMeasurement: &UnitMeasurement{}, DeliveryPeriods: &[]DeliveryPeriod{}})
	if v.Weight != "" || v.UnitMeasurement != nil || v.PriceInformation.UnitMeasurement.Source != "product" || v.PriceInformation.DeliveryPeriods[0].Source != "product" || v.Dimensions.Width != "3" {
		t.Fatal(v)
	}
}
