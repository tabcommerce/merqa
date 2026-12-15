package storefront

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	themevalues "tabcommerce.io/themeproto/values"
)

// shop.brand (commerce-settings.md "Brand"): images as image drops, colours and set social links.
func TestShopBrandDrop(t *testing.T) {
	var page data.PageData
	raw := `{"shop":{"name":"Demo","description":"Everyday goods","brand":{
		"logo":{"id":"12","src":"https://woo.example/logo.png","alt":"","width":400,"height":100,"sizes":[]},
		"square_logo":{"id":"13","src":"https://woo.example/icon.png","alt":"","width":512,"height":512,"sizes":[]},
		"cover_image":null,"slogan":"Everyday goods","short_description":"Made well.",
		"colors":{"primary":"#123456","accent":""},"social_links":{"instagram":"https://instagram.com/demo"}}}}`
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatal(err)
	}
	brand, _ := ShopDrop(page.Shop, "https://shop.test")["brand"].(map[string]interface{})
	logo, _ := brand["logo"].(themevalues.Image)
	square, _ := brand["square_logo"].(themevalues.Image)
	colors, _ := brand["colors"].(map[string]interface{})
	social, _ := brand["social_links"].(map[string]interface{})
	if logo["src"] != "https://woo.example/logo.png" || logo["aspect_ratio"] != 4.0 || square["id"] != "13" || brand["cover_image"] != nil ||
		brand["slogan"] != "Everyday goods" || brand["short_description"] != "Made well." || colors["primary"] != "#123456" || colors["accent"] != "" ||
		social["instagram"] != "https://instagram.com/demo" || len(social) != 1 {
		t.Fatalf("brand drop: %#v", brand)
	}
	// A Bridge that predates Brand: the object exists, everything blank, so `shop.brand.logo | default:` falls through.
	old, _ := ShopDrop(data.Shop{Name: "Demo", Description: "Tagline"}, "https://shop.test")["brand"].(map[string]interface{})
	if old == nil || old["logo"] != nil || old["square_logo"] != nil || old["slogan"] != "Tagline" || len(old["social_links"].(map[string]interface{})) != 0 {
		t.Fatalf("old Bridge brand: %#v", old)
	}
}

// Brand values reach CSS and links, so they are checked on read too: another admin-level writer of
// merqa_brand (or a damaged Bridge answer) cannot put CSS or a script URL into the page.
func TestShopBrandDropsInvalidColorsAndLinks(t *testing.T) {
	brand := BrandDrop(data.Shop{Brand: &data.Brand{
		Colors: data.BrandColors{Primary: "red;}body{display:none", Accent: "#ABCDEF"},
		SocialLinks: map[string]string{
			"instagram": "javascript:alert(1)", "facebook": "http://facebook.com/demo", "x": "https://x.com/demo",
			"tiktok": "https://tiktok.com/\"><script>", "youtube": "https://",
		},
	}})
	colors, _ := brand["colors"].(map[string]interface{})
	social, _ := brand["social_links"].(map[string]interface{})
	if colors["primary"] != "" || colors["accent"] != "#ABCDEF" || len(social) != 1 || social["x"] != "https://x.com/demo" {
		t.Fatalf("brand drop kept invalid values: %#v", brand)
	}
	for _, bad := range []string{"#12345", "#1234567", "#12345g", " #123456", "rgb(0,0,0)"} {
		if got := BrandDrop(data.Shop{Brand: &data.Brand{Colors: data.BrandColors{Primary: bad}}})["colors"].(map[string]interface{})["primary"]; got != "" {
			t.Errorf("primary %q read as %q", bad, got)
		}
	}
}
