package translations

import (
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestCatalogEditorSavesProductAndCollectionFields(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"fr_FR"}]}]}',1)`,
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(71,'Chair','chair','simple','active')`,
		`INSERT INTO commerce.collections(id,title,slug,mode) VALUES(71,'Season','season','manual')`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	for _, kind := range []string{"product", "collection"} {
		initial, err := s.Get(ctx, store, kind, 71, "fr_FR")
		if err != nil {
			t.Fatal(err)
		}
		title, desc := "Titre", "<p>Texte</p>"
		updated, err := s.catalogEdit(ctx, store, kind, 71, "fr_FR", initial.Version, map[string]*string{"title": &title, "description": &desc})
		if err != nil || updated.Version == initial.Version {
			t.Fatalf("%+v %v", updated, err)
		}
		got, err := s.Get(ctx, store, kind, 71, "fr_FR")
		if err != nil || got.Version != updated.Version {
			t.Fatalf("%+v %v", got, err)
		}
		if _, err := s.catalogEdit(ctx, store, kind, 71, "fr_FR", initial.Version, map[string]*string{"title": nil}); err != ErrFieldConflict {
			t.Fatal(err)
		}
		listing, err := s.List(ctx, store, kind, "fr_FR", "", 1, 10)
		if err != nil || len(listing.Items) != 1 || listing.Items[0].Translated != 2 {
			t.Fatalf("%+v %v", listing, err)
		}
	}
}
