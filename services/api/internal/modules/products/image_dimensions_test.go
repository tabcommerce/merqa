package products

import "testing"

func TestProductAndVariantImageDimensions(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	var id int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.media_files(mime_type,url,width,height) VALUES('image/png','/hat.png',800,600) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	name, kind := "Hat", "variable"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}}}}
	in := ProductInput{Name: &name, Type: &kind, Options: &opts, ImageIDs: &[]int64{id}}
	v := NewVariation{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}, RegularPrice: "12", ImageID: &id}
	p, err := s.CreateWithVariations(ctx, a, in, []NewVariation{v}, "hat")
	if err != nil {
		t.Fatal(err)
	}
	var variant int64
	check := func() {
		t.Helper()
		var productOK, variantOK bool
		err := s.deps.DB.QueryRow(ctx, `SELECT v.id, p.images->0 @> '{"width":800,"height":600}', v.image @> '{"width":800,"height":600}'
		FROM commerce.products p JOIN commerce.product_variants v ON v.product_id=p.id WHERE p.id=$1`, p.ID).Scan(&variant, &productOK, &variantOK)
		if err != nil || !productOK || !variantOK {
			t.Errorf("dimensions on product=%v variant=%v: %v", productOK, variantOK, err)
		}
	}
	check()
	if _, err := s.UpdateVariations(ctx, a, p.ID, []VariationInput{{ID: variant, ImageID: &id}}); err != nil {
		t.Fatal(err)
	}
	check()
}
