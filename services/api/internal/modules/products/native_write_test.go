package products

import (
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeProductWritesPreserveOmittedFieldsAndReplay(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	a := audit.Actor{StoreID: store}
	s := New(Deps{DB: db, Audit: &recordedAudit{}})
	name, sku := "Mug", "mug"
	tags := []string{"Red"}
	price := "11.25"
	in := ProductInput{Name: &name, SKU: &sku, Tags: &tags, RegularPrice: &price, Publication: &ProductPublication{Status: "active", OnlineStore: false}}
	p, err := s.CreateWithVariations(ctx, a, in, nil, "create-mug-123456")
	if err != nil || p.ID <= 0 || p.Slug != "mug" || p.Status != "private" || len(p.Tags) != 1 || p.Price != price {
		t.Fatalf("created %+v: %v", p, err)
	}
	renamed := "Cup"
	changed, err := s.Update(ctx, a, p.ID, ProductInput{Name: &renamed})
	if err != nil || changed.Name != "Cup" || changed.SKU != "mug" || len(changed.Tags) != 1 {
		t.Fatalf("updated %+v: %v", changed, err)
	}
	replay, err := s.CreateWithVariations(ctx, a, in, nil, "create-mug-123456")
	if err != nil || replay.ID != p.ID || replay.Name != name {
		t.Fatalf("replayed %+v: %v", replay, err)
	}
	if err = s.Trash(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(ctx, store, p.ID); err == nil {
		t.Fatal("deleted product returned")
	}
}

func TestProductDeletionPrunesManualCollectionSource(t *testing.T) {
	s, a := catalogFixture(t)
	p := makeItem(t, s, a, "Item")
	ctx := t.Context()
	var collection int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.collections(title,slug,mode,sources) VALUES('Manual','manual','manual',jsonb_build_array(jsonb_build_object('product_ids',jsonb_build_array($1::bigint)))) RETURNING id`, p.ID).Scan(&collection); err != nil {
		t.Fatal(err)
	}
	if err := s.Trash(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.deps.DB.QueryRow(ctx, `SELECT jsonb_array_length(sources->0->'product_ids') FROM commerce.collections WHERE id=$1`, collection).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
