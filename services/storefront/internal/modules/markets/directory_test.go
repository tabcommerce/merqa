package markets

import (
	"reflect"
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

func TestBuildDirectoryDerivesStorefrontMarketsAndPrefixes(t *testing.T) {
	raw := []byte(`[
	 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US","es_ES"]},
	 {"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.9","rounding":"none","languages":["fr_FR","en_US"],"parent_id":"us","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}},
	 {"id":"be","name":"Belgium","active":true,"countries":["BE"],"currency":"EUR","currency_decimals":2,"rate":"0.9","rounding":"none","languages":["fr_FR"],"parent_id":"fr","inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"}},
	 {"id":"jp","name":"Japan","active":false,"countries":["JP"],"currency":"JPY","currency_decimals":0,"rate":"150","rounding":"none","languages":["ja"],"parent_id":"us","inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}
	]`)
	dir, err := BuildDirectory(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(dir.Markets) != 2 || dir.Markets[0].ID != "us" || dir.Markets[1].ID != "fr" {
		t.Fatalf("markets %+v", dir.Markets)
	}
	if got, want := dir.Markets[0].Paths, []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "es_ES", Prefix: "/es"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("primary paths %+v", got)
	}
	if got, want := dir.Markets[1].Paths, []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}, {Locale: "en_US", Prefix: "/fr/en"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("market paths %+v", got)
	}
	if got := dir.Markets[1].Countries; !reflect.DeepEqual(got, []string{"FR", "BE"}) {
		t.Fatalf("a delivery-only market adds its countries to the storefront market above it: %v", got)
	}
	if !reflect.DeepEqual(dir.InactivePrefixes, []string{"/jp"}) {
		t.Fatalf("inactive prefixes %v", dir.InactivePrefixes)
	}
	sel, rest, _ := Resolve(dir, "/fr/en/products/tee")
	if sel.Market.ID != "fr" || sel.Locale != "en_US" || rest != "/products/tee" {
		t.Fatalf("resolve %+v %q", sel, rest)
	}
	if empty, err := BuildDirectory(nil); err != nil || len(empty.Markets) != 0 {
		t.Fatalf("a store without markets has an empty directory: %+v %v", empty, err)
	}
	if _, err := BuildDirectory([]byte(`[{"id":"a"},{"id":"a"}]`)); err == nil {
		t.Fatal("duplicate market ids must be refused")
	}
}
