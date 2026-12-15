package pages

import (
	"strings"
	"testing"
)

// The password page's button takes the brand colour with readable text on it; a colour that would
// vanish on the white page, or none, falls back to ink. Merchant text is escaped.
func TestPasswordPage(t *testing.T) {
	for _, c := range []struct{ in, brand, on string }{
		{"", "#18181b", "#ffffff"},
		{"red", "#18181b", "#ffffff"},
		{"#fafafa", "#18181b", "#ffffff"},
		{"#f5d000", "#f5d000", "#18181b"},
		{"#1a4d2e", "#1a4d2e", "#ffffff"},
	} {
		if brand, on := brandColors(c.in); brand != c.brand || on != c.on {
			t.Errorf("%q: %s on %s, want %s on %s", c.in, on, brand, c.on, c.brand)
		}
	}
	page := string(BuiltinPasswordPage(PasswordShop{Name: "Atelier", Locale: "de_DE", CoverURL: "https://cdn.example/cover.jpg"}, PasswordView{Message: `<script>x</script> Back soon`, ReturnTo: "/products/hat", AdminURL: "https://admin.example/"}))
	for _, want := range []string{`lang="de-DE"`, `class="page page--cover"`, "&lt;script&gt;x&lt;/script&gt; Back soon", `value="/products/hat"`, `href="https://admin.example/"`, `action="/password"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>") {
		t.Fatal("merchant text reached the page unescaped")
	}
	if plain := string(BuiltinPasswordPage(PasswordShop{}, PasswordView{})); strings.Contains(plain, `class="page page--cover"`) || !strings.Contains(plain, "Opening soon") {
		t.Fatal("a store without brand data shows the neutral page")
	}

	// Branded + localized password page: carries theme brand tokens, RTL direction, and localized strings.
	rtl := string(BuiltinPasswordPage(
		PasswordShop{
			Name:  "Atelier",
			Dir:   "rtl",
			Brand: Brand{Background: "#fbf8f3", Surface: "#f2ece3", Text: "#2a211b", Accent: "#2a211b", AccentText: "#ffffff", HeadingFont: `"Fraunces", serif`, BodyFont: `"Barlow", sans-serif`, Radius: 12},
			Strings: map[string]string{
				"heading": "قريبًا",
				"lead":    "المتجر محمي بكلمة مرور.",
				"label":   "كلمة المرور",
				"submit":  "دخول",
			},
		},
		PasswordView{Nonce: "n-123"},
	))
	for _, want := range []string{`dir="rtl"`, `--merqa-bg:#fbf8f3`, `--merqa-font-heading:"Fraunces", serif`, `nonce="n-123"`, "قريبًا", "دخول", `data-merqa-toggle`} {
		if !strings.Contains(rtl, want) {
			t.Fatalf("branded RTL password page lacks %q:\n%s", want, rtl)
		}
	}
}
