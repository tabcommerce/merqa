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
		err := s.deps.DB.QueryRow(ctx, `SELECT v.id, commerce.product_images(p.id)->0 @> '{"width":800,"height":600}', commerce.media_image(v.image_id) @> '{"width":800,"height":600}'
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

func TestVariantRequiresProductMedia(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	if _, err := s.deps.DB.Exec(ctx, `INSERT INTO commerce.media_files(id,mime_type,url) VALUES(71,'image/png','/one'),(72,'image/png','/two')`); err != nil {
		t.Fatal(err)
	}
	name, kind := "Hat", "variable"
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}}}}
	in := ProductInput{Name: &name, Type: &kind, Options: &opts, ImageIDs: &[]int64{71}}
	file := int64(72)
	v := NewVariation{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}, RegularPrice: "12", ImageID: &file}
	if _, err := s.CreateWithVariations(ctx, a, in, []NewVariation{v}, "foreign"); err == nil {
		t.Fatal("accepted a variant image outside the gallery")
	}

	file = 71
	product, err := s.CreateWithVariations(ctx, a, in, []NewVariation{v}, "valid")
	if err != nil {
		t.Fatal(err)
	}
	variants, err := s.Variations(ctx, a.StoreID, product.ID)
	if err != nil || len(variants) != 1 {
		t.Fatal(variants, err)
	}
	file = 72
	if _, err := s.UpdateVariations(ctx, a, product.ID, []VariationInput{{ID: variants[0].ID, ImageID: &file}}); err == nil {
		t.Fatal("accepted an unrelated file on update")
	}
	for _, ids := range [][]int64{{72, 72}, {72, 999}} {
		if _, err := s.Update(ctx, a, product.ID, ProductInput{ImageIDs: &ids}); err == nil {
			t.Fatalf("accepted invalid gallery %v", ids)
		}
	}
	// Invalid replacements must roll back the variant link as well.
	for _, ids := range [][]int64{{71, 72}, {72, 71}, {72}, {71}, {}} {
		got, err := s.Update(ctx, a, product.ID, ProductInput{ImageIDs: &ids})
		if err != nil || len(got.Images) != len(ids) || (len(ids) > 0 && got.Images[0].ID != ids[0]) {
			t.Fatalf("gallery %v: %+v %v", ids, got.Images, err)
		}
		vars, err := s.Variations(ctx, a.StoreID, product.ID)
		if err != nil || len(vars) != 1 {
			t.Fatal(vars, err)
		}
		img := vars[0].Image
		if (len(ids) == 2 && (img == nil || img.ID != 71)) || (len(ids) < 2 && img != nil) {
			t.Fatalf("gallery %v, variant image %+v", ids, img)
		}
	}
	var count int
	if err := s.deps.DB.QueryRow(ctx, "SELECT count(*) FROM commerce.media_files WHERE id IN (71,72)").Scan(&count); err != nil || count != 2 {
		t.Fatalf("files after unlink: %d %v", count, err)
	}
}
