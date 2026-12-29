package pages

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

func TestCheckoutAndAccountSettingsNeedNoWorker(t *testing.T) {
	s := newShopPages(t)
	menu := s.ID64(`INSERT INTO commerce.menus(handle,title,items) VALUES ('account','Account','[{"id":1,"kind":"custom","title":"Help","url":"/help/"}]') RETURNING id`)
	ctx := client.WithExecutor(t.Context(), func(context.Context, string, func() ([]byte, error)) ([]byte, error) {
		t.Error("trusted shell invoked the render worker")
		return nil, errors.New("unexpected render")
	})
	reader := &cachedReader{Reader: themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"config/settings_schema.json": []byte(`[{"name":"Logo","settings":[{"type":"image_picker","id":"logo","label":"Logo"},{"id":"color_text","label":"Text","type":"color","default":"#234567"},{"id":"type_body_font","label":"Body","type":"font_picker","default":"inter_n4"}]}]`),
		"config/settings_data.json":   []byte(`{"current":{"logo":{"kind":"image","id":"91"}}}`),
		"config/accounts.json":        []byte(fmt.Sprintf(`{"menu":{"kind":"menu","id":"%d"}}`, menu)),
		"config/checkout.json":        []byte(`{"branding":{"logo_position":"right","colors":{"accent":"#123456"}}}`),
		"sections/header-group.json":  []byte(`{"sections":{"h":{"type":"header"}},"order":["h"]}`),
		"sections/header.liquid":      []byte(`{% schema %}{"name":"Header","settings":[{"id":"logo_height","default":48}]}{% endschema %}`),
		"locales/en.default.json":     []byte(`{"checkout":{"cart":"Bag"},"order_received":{"title":"Confirmed"},"customer":{"orders":"Purchases"}}`),
	}}}
	if ref, width := headerLogo(ctx, reader); ref == nil || ref.ID != "91" || width != 120 {
		t.Fatalf("cold logo: %v at %d", ref, width)
	}
	checkBrand := func(b Brand) {
		t.Helper()
		if b.Text != "#234567" || !strings.Contains(b.BodyFont, "Inter") || b.Accent != "#123456" {
			t.Fatalf("unexpected theme colors or fonts: %+v", b)
		}
	}
	for _, path := range []string{"/checkout", "/checkouts/thank-you", "/account"} {
		result, err := s.svc.Page(ctx, Request{StoreID: s.ID, Origin: "https://shop.test", Path: path, Query: url.Values{"key": {"order_abc"}}, Theme: reader})
		if err != nil || result.Status != 200 {
			t.Fatalf("%s: %v status %d", path, err, result.Status)
		}
		if path == "/account" {
			p := result.Account
			if p == nil || p.Locale != "en-US" || p.Branding.LogoPosition != "right" || p.Strings["orders"] != "Purchases" {
				t.Fatalf("account settings: %+v", p)
			}
			checkBrand(p.Brand)
			if len(p.MenuLinks) != 1 || p.MenuLinks[0].URL != "/help/" {
				t.Fatalf("account layout: %+v", p.MenuLinks)
			}
		} else {
			p := result.Checkout
			if p == nil || p.ReceiptKey != (path != "/checkout") || p.Locale != "en-US" || !p.LogoRight || p.Strings["cart"] != "Bag" || p.Strings["receipt_title"] != "Confirmed" {
				t.Fatalf("%s settings: %+v", path, p)
			}
			checkBrand(p.Brand)
		}
	}
}

func TestStoreWordingAcrossCheckoutSurfaces(t *testing.T) {
	s := newShopPages(t)
	s.ctx = t.Context()
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'checkout',1,'','en_US',x.field,x.value,repeat('a',64),gen_random_uuid()
 FROM (VALUES ('checkout.contact','Contact email'),('order_received.title','Your order details')) x(field,value)`, s.ID)
	s.theme = themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"locales/en.default.json": []byte(`{"checkout":{"contact":"Try to override","purchase_agree":"Unauthorized","test_notice":"Unauthorized"}}`),
	}}
	for _, path := range []string{"/checkout", "/checkout?purchase_plan=1", "/checkouts/thank-you?key=order_abc"} {
		co := s.page(t, path).Checkout
		if co == nil {
			t.Fatalf("no checkout: %s", path)
		}
		if co.Strings["contact"] != "Contact email" || co.Strings["receipt_title"] != "Your order details" {
			t.Fatalf("%s: wrong contact or receipt: %s, %s", path, co.Strings["contact"], co.Strings["receipt_title"])
		}
		for _, key := range []string{"test_notice", "purchase_agree", "policies_label", "close"} {
			if co.Strings[key] == "Unauthorized" || co.Strings[key] == "" {
				t.Fatalf("%s: %s = %q", path, key, co.Strings[key])
			}
		}
	}
}

func TestCheckoutTemplateSwitch(t *testing.T) {
	s := newShopPages(t)
	for _, tc := range []struct {
		name, settings string
		takeover       bool
	}{
		{"legacy", "", true},
		{"preset", `{"current":"A","presets":{"A":{"use_theme_checkout":false}}}`, true},
		{"off", `{"current":{},"use_theme_checkout":false,"theme_layout":"cards"}`, false},
		{"on", `{"current":{},"use_theme_checkout":true,"theme_layout":"cards"}`, true},
		{"invalid", `{"current":{},"use_theme_checkout":"false"}`, false},
		{"null", `{"current":{},"use_theme_checkout":null}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.ctx = nil
			files := map[string][]byte{
				"layout/theme.liquid":        []byte(`<html><head>{{ content_for_header }}</head><body>{{ content_for_layout }}</body></html>`),
				"templates/checkout.liquid":  []byte(`<main>theme-checkout</main>`),
				"templates/thank-you.liquid": []byte(`<main>theme-receipt</main>`),
			}
			if tc.settings != "" {
				files["config/settings_data.json"] = []byte(tc.settings)
			}
			s.theme = themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}
			for path, marker := range map[string]string{"/checkout": "theme-checkout", "/checkouts/thank-you?key=order_abc": "theme-receipt", "/checkout?purchase_plan=7": ""} {
				p := s.page(t, path).Checkout
				want := tc.takeover && marker != ""
				if p == nil || (p.Takeover != nil) != want || want && !strings.Contains(string(p.Takeover), marker) {
					t.Errorf("%s: want takeover %v", path, want)
				}
			}
		})
	}
}

func TestBaseCheckoutFamilyLayout(t *testing.T) {
	s := newShopPages(t)
	s.ctx = t.Context()
	s.pay = &storeapi.OrderPay{State: "verify_email"}
	base := s.theme
	const path = "config/settings_data.json"
	body, err := base.GetThemeFile(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	on := strings.Replace(string(body), `"use_theme_checkout": false`, `"use_theme_checkout": true`, 1)
	for _, tc := range []struct {
		doc   string
		cards bool
	}{
		{string(body), false},
		{on, true},
		{`{"current":{},"theme_layout":"cards"}`, false},
		{`{"current":{},"theme_layout":"unsupported","use_theme_checkout":true}`, false},
		{`{"current":"A","presets":{"A":{}},"theme_layout":"cards","use_theme_checkout":true}`, true},
		{string(body), false},
	} {
		s.theme = themeproto.OverlayReader{Base: base, Files: map[string][]byte{path: []byte(tc.doc)}}
		for _, address := range []string{"/checkout", "/checkout?purchase_plan=1", "/checkouts/thank-you?key=order_abc", "/checkouts/pay?key=order_abc", "/checkouts/recover/71"} {
			page := s.page(t, address).Checkout
			if page == nil || page.Takeover != nil || page.Cards != tc.cards {
				t.Fatalf("%s: expected trusted shell with cards=%t", address, tc.cards)
			}
		}
	}
}
