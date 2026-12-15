package seo

import (
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestAlternateSlugsFollowStoreAndEffectiveLocale(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := uuid.New()
	_, err := db.Exec(ctx, `INSERT INTO commerce.translation_fields (source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
	 SELECT $1::uuid,'product',11,m,l,'slug',v,repeat('a',64),gen_random_uuid() FROM (VALUES
	 ('','fr_FR','chaise'),('ca','fr_FR','siege')
	 ) AS rows(m,l,v)`, source)
	if err != nil {
		t.Fatal(err)
	}
	dir := &data.MarketDirectory{Markets: []data.Market{{ID: "ca", Countries: []string{"CA"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/ca"}}}, {ID: "fr", Countries: []string{"FR"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}}}}}
	visible := map[string]int{"ca": 1, "fr": 2}
	q := sqlc.New(db)
	read := func() []data.Alternate {
		t.Helper()
		links, err := ReadCatalogAlternates(ctx, q, store, CatalogResource{Type: "product", ID: 11, Path: "/products/chair"}, dir, visible)
		if err != nil {
			t.Fatal(err)
		}
		return links
	}
	if links := read(); len(links) != 2 || links[0].URL != "/ca/products/siege" || links[1].URL != "/fr/products/chaise" {
		t.Fatalf("current source: %+v", links)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.translation_fields SET value='' WHERE source_id=$1 AND object_id=11 AND market_id='ca'`, source); err != nil {
		t.Fatal(err)
	}
	if links := read(); len(links) != 2 || links[0].URL != "/ca/products/chaise" || links[1].URL != "/fr/products/chaise" {
		t.Fatalf("cleared market override shadowed global language: %+v", links)
	}
	delete(visible, "fr")
	if links := read(); len(links) != 1 || links[0].URL != "/ca/products/chaise" {
		t.Fatalf("France hidden: %+v", links)
	}
}
