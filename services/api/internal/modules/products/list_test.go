package products

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestNativeProductGetAndTermFilters(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,regular_price) VALUES (7,'Mug','mug','simple','active',false,12.5), (8,'Other','other','simple','draft',true,null)`,
		`INSERT INTO commerce.product_brands(id,name) VALUES(4,'Northwind')`,
		`INSERT INTO commerce.product_tags(id,name) VALUES(5,'sale')`,
		`INSERT INTO commerce.product_brand_links(product_id,brand_id) VALUES(7,4)`,
		`INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES(7,5)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	p, err := s.Get(ctx, store, 7)
	if err != nil || p.Status != "private" || p.Publication.OnlineStore || p.Price != "12.5" || len(p.Tags) != 1 || p.Tags[0].Name != "sale" {
		t.Fatalf("product %+v: %v", p, err)
	}
	if _, err = New(Deps{DB: peerDB}).Get(ctx, other, 7); err == nil {
		t.Fatal("cross-store read succeeded")
	}
	in := ListQuery{Page: 1, PerPage: 1, Brand: 4, Tag: 5}
	rows, res, err := s.List(ctx, store, in)
	if err != nil || len(rows) != 1 || res.Total != 1 || rows[0].Brands[0].Name != "Northwind" {
		t.Fatalf("list %+v %+v: %v", rows, res, err)
	}
	in.Page = 2
	rows, res, err = s.List(ctx, store, in)
	if err != nil || len(rows) != 0 || res.Total != 1 {
		t.Fatalf("past end %+v %+v: %v", rows, res, err)
	}
}
