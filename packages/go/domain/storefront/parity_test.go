package storefront_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/sample"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	themevalues "tabcommerce.io/themeproto/values"
)

func TestNativeThemeProductPresentation(t *testing.T) {
	img := data.Image{ID: "image-2", Src: "https://merchant.example/uploads/product.jpg", Width: 800, Height: 1000}
	p := data.Product{ID: "42", Images: []data.Image{img}, Variants: []data.Variant{{ID: "43", InStock: true, Image: &img}}}
	drop := storefront.ProductDrop(p, "43")
	media, ok := drop["media"].([]interface{})
	if !ok || len(media) != 1 {
		t.Fatalf("missing native product media: %#v", drop["media"])
	}
	m := media[0].(map[string]interface{})
	if m["id"] != img.ID || m["media_type"] != "image" || m["position"] != 1 || m["preview_image"].(themevalues.Image)["src"] != img.Src {
		t.Fatalf("invalid native media: %#v", m)
	}
	selected := drop["selected_or_first_available_variant"].(map[string]interface{})
	if selected["featured_media"].(map[string]interface{})["id"] != img.ID {
		t.Fatal("variant did not resolve its own media")
	}
	other := data.Image{ID: "variant-image", Src: "https://merchant.example/uploads/blue.jpg", Width: 800, Height: 1000}
	variantOnly := storefront.ProductDrop(data.Product{Images: []data.Image{img}, Variants: []data.Variant{{ID: "blue", InStock: true, Image: &other}}}, "blue")
	variantMedia := variantOnly["media"].([]interface{})
	if len(variantMedia) != 2 || variantMedia[1].(map[string]interface{})["src"] != other.Src || variantOnly["selected_or_first_available_variant"].(map[string]interface{})["featured_media"].(map[string]interface{})["position"] != 2 {
		t.Fatalf("variant-only image missing from gallery: %#v", variantOnly)
	}
	listing := storefront.ProductDrop(data.Product{Images: []data.Image{img}}, "")
	if listing["featured_media"].(map[string]interface{})["id"] != img.ID {
		t.Fatal("listing lost featured media")
	}
}

// Adapter rendering assertions live in CLI and Storefront to respect Go internal
// boundaries. This shared fixture test verifies transport and route expectations.
func TestLocalAndCloudRenderParity(t *testing.T) {
	for _, test := range sample.Cases() {
		u, _ := url.Parse(test.Path)
		sel, rest, redirect := storefront.Resolve(sample.Directory(), u.Path)
		if redirect != "" {
			t.Fatalf("unexpected redirect %s", redirect)
		}
		route, _, ok := storefront.ParseRoute(rest, u.Query())
		if ok != (test.Status == 200) {
			t.Fatalf("fixture route %s: ok=%t", test.Path, ok)
		}
		request := data.PageDataRequest{Route: data.Route{Kind: route.Kind, Path: route.Path, Page: route.Page}}
		if route.Kind == "search" {
			request.Route.Kind = "shop"
		}
		before := sample.Page(request, sel)
		body, err := json.Marshal(before)
		if err != nil {
			t.Fatal(err)
		}
		var after data.PageData
		if err := json.Unmarshal(body, &after); err != nil {
			t.Fatal(err)
		}
		globals, _ := storefront.Bindings(&after, route, test.Template, "http://127.0.0.1:9292", u.Path, u.Query())
		if test.Status == 404 {
			if _, ok := globals["canonical_url"]; ok {
				t.Fatal("404 advertises a canonical URL")
			}
		} else if globals["canonical_url"] != "http://127.0.0.1:9292"+u.Path {
			t.Fatalf("origin escaped: %+v", globals)
		}
		if route.Kind == "product" {
			p := globals["product"].(map[string]interface{})
			if p["id"] != "1001" || p["url"] != sel.Prefix+"/products/sample-shirt" {
				t.Fatalf("product semantics: %+v", p)
			}
		}
	}
}

func TestPickupProjection(t *testing.T) {
	var p data.Product
	if err := json.Unmarshal([]byte(`{"id":"42","variants":[{"id":"43","in_stock":true,"pickup_locations":[{"id":9,"name":"Downtown","address":"10 Main St","pick_up_time":"two_hours","ready":true},{"id":10,"name":"Airport","address":"1 Terminal Rd","pick_up_time":"twenty_four_hours","ready":false}]}]}`), &p); err != nil {
		t.Fatal(err)
	}
	selected := storefront.ProductDrop(p, "43")["selected_or_first_available_variant"]
	raw, err := json.Marshal(selected)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal(raw, &got)
	places, ok := got["pickup_locations"].([]any)
	if !ok || len(places) != 2 {
		t.Fatalf("pickup data lost: %s", raw)
	}
	first, second := places[0].(map[string]any), places[1].(map[string]any)
	if first["available"] != true || first["pick_up_time"] != "two_hours" || first["address"] != "10 Main St" || second["available"] != false || second["name"] != "Airport" {
		t.Fatalf("pickup readiness lost: %s", raw)
	}
}

func TestQuantityPriceProjection(t *testing.T) {
	var p data.Product
	json.Unmarshal([]byte(`{"variants":[{"id":"1","quantity_prices":[{"minimum_quantity":3,"price":7500}]}]}`), &p)
	raw, _ := json.Marshal(storefront.ProductDrop(p, "1")["selected_or_first_available_variant"])
	var got map[string]any
	json.Unmarshal(raw, &got)
	tiers, ok := got["quantity_prices"].([]any)
	if !ok || len(tiers) != 1 || tiers[0].(map[string]any)["price"] != float64(7500) {
		t.Fatalf("tiers lost: %s", raw)
	}
}

func TestNativeCapabilitiesWorkerProjection(t *testing.T) {
	product := data.Product{CustomizationFields: []data.CustomizationField{{Key: "name", Label: "Engraving", Type: "text", Required: true, MaxLength: 20}}, Variants: []data.Variant{{ID: "v", InStock: true, PickupLocations: []data.PickupLocation{{ID: 1, Name: "Studio", Address: "10 Main St", PickUpTime: "four_hours", Ready: true}}, QuantityPrices: []data.QuantityPrice{{MinimumQuantity: 3, Price: 2000}}}}}
	reader := themeproto.OverlayReader{Base: themeproto.FSReader{}, Files: map[string][]byte{"config/settings_schema.json": []byte(`[{"name":"theme_info","theme_contract_version":1}]`), "layout/theme.liquid": []byte(`{{content_for_layout}}`), "templates/product.liquid": []byte(`{{product.customization_fields | json}}|{{product.variants | json}}`)}}
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	bindings := themevalues.Bindings{"product": storefront.ProductDrop(product, "v")}
	got, err := client.RenderPage(ctx, reader, "product", bindings)
	if err != nil || !strings.Contains(string(got), `"label":"Engraving"`) || !strings.Contains(string(got), `"pick_up_time":"four_hours"`) || !strings.Contains(string(got), `"price":2000`) {
		t.Fatalf("capability worker parity: err=%v got=%s", err, got)
	}
}
