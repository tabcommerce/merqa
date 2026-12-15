package discounts

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/starter"
)

// Install the real starter and seal its revision, just as the live reader expects.
func (s *store) publishStarter() {
	s.t.Helper()
	s.exec("UPDATE stores SET password_enabled=false")
	var id uuid.UUID
	if err := s.scalar(&id, "INSERT INTO themes(name,role) VALUES('Base','main') RETURNING id"); err != nil {
		s.t.Fatal(err)
	}
	files, err := starter.Files()
	if err != nil {
		s.t.Fatal(err)
	}
	for path, body := range files {
		sum := sha256.Sum256(body)
		kind, err := themedev.Classify(path)
		if err != nil {
			s.t.Fatalf("classify starter path %q: %v", path, err)
		}
		if kind != themedev.Asset {
			s.exec("INSERT INTO theme_blobs(sha256,body) VALUES($1,$2) ON CONFLICT DO NOTHING", sum[:], body)
		}
		s.exec("INSERT INTO theme_files(theme_id,path,sha256,size) VALUES($1,$2,$3,$4)", id, path, sum[:], len(body))
	}
	s.exec(`WITH r AS (
 INSERT INTO theme_revisions(theme_id,theme_version,source,digest)
 SELECT t.id,t.version,'baseline',sha256((SELECT string_agg(convert_to(f.path,'UTF8')||decode('00','hex')||f.sha256,''::bytea ORDER BY f.path COLLATE "C") FROM theme_files f WHERE f.theme_id=t.id))
 FROM themes t WHERE t.id=$1 RETURNING id,theme_id
 ) INSERT INTO theme_revision_files(revision_id,path,sha256,size)
 SELECT r.id,f.path,f.sha256,f.size FROM r JOIN theme_files f ON f.theme_id=r.theme_id`, id)
}

func TestDiscoveryToStorefront(t *testing.T) {
	s := startStore(t)
	s.publishStarter()
	type object = map[string]any
	admin := func(method, path string, body, out any) {
		t.Helper()
		if err := s.adminCall(method, path, body, out); err != nil {
			t.Fatal(err)
		}
	}
	html := func(path string) string {
		t.Helper()
		code, body := call(s.shop, httptest.NewRequest("GET", "http://"+s.host+path, nil), nil)
		if code != 200 {
			t.Fatalf("%s: %d %.500s", path, code, body)
		}
		return string(body)
	}
	var field struct {
		ID, Revision   string
		SchemaRevision string `json:"schema_revision"`
	}
	admin("POST", "metafield-definitions", object{"idempotency_key": "create-fiber", "expected_schema_revision": "0", "owner_type": "product", "namespace": "custom", "key": "fiber", "name": "Fiber composition", "value_type": "single_line_text_field", "public": true, "filterable": true, "position": 1}, &field)
	s.exec(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES('Summer','summer','manual',true)`)
	for i, fiber := range []string{"Linen", "Cotton"} {
		variant := s.product([]string{"Hat", "Shirt"}[i], 1200, "", "", nil)
		var id int64
		if err := s.scalar(&id, `SELECT product_id FROM commerce.product_variants WHERE id=$1`, variant); err != nil {
			t.Fatal(err)
		}
		s.exec(`INSERT INTO commerce.collection_products(product_id,collection_id,position,manual) SELECT $1,id,$2,true FROM commerce.collections WHERE slug='summer'`, id, i+1)
		admin("PATCH", fmt.Sprintf("metafields/product/%d", id), object{"idempotency_key": "set-" + fiber, "expected_revision": "0", "expected_schema_revision": field.SchemaRevision, "operations": []object{{"op": "set", "namespace": "custom", "key": "fiber", "value": fiber}}}, nil)
	}
	var config struct{ Version string }
	admin("GET", "products/discovery", nil, &config)
	admin("PUT", "products/discovery", object{"expected_version": config.Version, "filters": []object{{"key": "metafield:product:custom.fiber", "label": "Primary fiber", "labels": object{"en_US": "Shop by fabric"}}}, "boosts": []object{}}, nil)
	const collection = "/collections/summer"
	const param = "filter.p.m.custom.fiber"
	page := html(collection)
	for _, want := range []string{param, "Shop by fabric", "Linen", "Cotton"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %s on collection: %.500s", want, page)
		}
	}
	product := html("/products/hat")
	if !strings.Contains(product, "Fiber composition") || !strings.Contains(product, "Linen") {
		t.Fatalf("missing specification: %.500s", product)
	}
	admin("PATCH", "metafield-definitions/"+field.ID, object{"idempotency_key": "disable-fiber", "expected_revision": field.Revision, "expected_schema_revision": field.SchemaRevision, "filterable": false}, nil)
	page = html(collection)
	if strings.Contains(page, param) || strings.Contains(page, "Shop by fabric") || !strings.Contains(page, "/products/hat") {
		t.Fatal("disabled filter or missing product on collection")
	}
}

func TestUnpricedStorefrontHTML(t *testing.T) {
	s := startStore(t)
	s.publishStarter()
	variant := s.product("Hat", 1200, "", "", nil)
	s.exec(`UPDATE commerce.products SET regular_price=777 WHERE id=(SELECT product_id FROM commerce.product_variants WHERE id=$1)`, variant)
	s.exec("UPDATE commerce.product_variants SET regular_price=NULL WHERE id=$1", variant)
	code, body := call(s.shop, httptest.NewRequest("GET", "http://"+s.host+"/products/hat", nil), nil)
	html := string(body)
	if code != 200 || !strings.Contains(html, "Hat") || strings.Contains(html, "777.00") || strings.Contains(html, `"@type":"Offer"`) || strings.Contains(html, `"@type":"AggregateOffer"`) || !strings.Contains(html, "Sold out") {
		t.Fatalf("unpriced product response %d: %.300s", code, html)
	}
}
