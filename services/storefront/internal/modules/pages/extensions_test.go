package pages

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

func TestAppExtensionsNegotiation(t *testing.T) {
	id := uuid.New()
	req := Request{ThemeKey: id.String() + "/1"}
	calls := 0
	s := New(Deps{AppExtensions: func(ctx context.Context, theme uuid.UUID, template string) (*themeproto.AppExtensions, error) {
		calls++
		if theme != id || template != "product" {
			t.Fatalf("wrong render: %s %s", theme, template)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing budget")
		}
		if calls > 1 {
			return nil, errors.New("offline")
		}
		return &themeproto.AppExtensions{}, nil
	}})
	for _, v := range []struct {
		version int
		kind    string
		fresh   bool
	}{
		{0, "product", false}, {3, "product", false}, {2, "product", true}, {2, "checkout", false}, {2, "account", false}, {1, "product", true}, {1, "checkout", false}, {1, "account", false}, {1, "order_pay", false}, {1, "cart", false},
	} {
		in := req
		in.Fresh = v.fresh
		if batch := s.appExtensions(t.Context(), v.version, in, Route{Kind: v.kind}, "product"); batch != nil || calls > 0 {
			t.Fatal(v, batch)
		}
	}
	for i := 1; i <= 2; i++ {
		batch := s.appExtensions(t.Context(), i, req, Route{Kind: "product"}, "product")
		if (i == 1) != (batch != nil) || calls != i {
			t.Fatal(i, batch, calls)
		}
	}
}

func TestExtensionAssetsMatchReportedPlacements(t *testing.T) {
	batch := &themeproto.AppExtensions{
		Packages:   map[string]themeproto.AppPackage{"chat": {AssetURL: "https://assets.example.org/v1/"}, "other": {AssetURL: "https://other.example.org/1/"}, "unused": {AssetURL: "https://unused.example.org/1/"}},
		Placements: []themeproto.AppPlacement{{Package: "chat"}, {Package: "other"}, {Package: "chat"}}}
	ids := []string{"chat", "chat", "unused", "unknown", "https://injected.example.org/1/"}
	if got := extensionAssets(2, batch, ids); !slices.Equal(got, []string{batch.Packages["chat"].AssetURL}) {
		t.Fatal(got)
	}
	if len(extensionAssets(1, batch, ids))+len(extensionAssets(2, nil, ids))+len(extensionAssets(2, batch, nil)) != 0 {
		t.Fatal("unverified source")
	}
}

func TestRenderedExtensionAssetsAndFallback(t *testing.T) {
	s := newShopPages(t)
	pool, err := renderworker.Self(renderworker.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const base = "https://cdn.example.org/extension/1/"
	s.svc.deps.AppExtensions = func(context.Context, uuid.UUID, string) (*themeproto.AppExtensions, error) {
		return &themeproto.AppExtensions{
			Packages: map[string]themeproto.AppPackage{
				"chat":   {AssetURL: base, Files: map[string]string{"blocks/chat.liquid": `<script src="{{ 'chat.js' | asset_url }}" defer></script>`}},
				"broken": {AssetURL: "https://other.example.org/v1/", Files: map[string]string{"blocks/broken.liquid": "{% if x %}"}},
			},
			Placements: []themeproto.AppPlacement{{ID: "a", Package: "chat", Path: "blocks/chat.liquid", Target: "theme.embed", Position: "body_end"}, {ID: "b", Package: "broken", Path: "blocks/broken.liquid", Target: "theme.embed", Position: "head"}}}, nil
	}
	key := uuid.NewString() + "/1"
	live := func(r *Request) { r.ThemeKey = key }
	s.ctx = client.WithExecutor(t.Context(), pool.Run)
	got := s.page(t, "/", live)
	if !strings.Contains(string(got.HTML), base+"chat.js") || !slices.Equal(got.ExtensionAssets, []string{base}) {
		t.Fatalf("rendered sources %v, worker %v", got.ExtensionAssets, renderworker.Runtime())
	}
	failed := false
	s.ctx = client.WithExecutor(t.Context(), func(ctx context.Context, tenant string, build func() ([]byte, error)) ([]byte, error) {
		raw, err := build()
		if err != nil {
			return nil, err
		}
		var req client.Request
		if err = json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Operation == "page" && req.AppExtensions != nil {
			failed = true
			return nil, errors.New("render failed")
		}
		return pool.Run(ctx, tenant, func() ([]byte, error) { return raw, nil })
	})
	got = s.page(t, "/", live)
	if !failed || got.Status != 200 || len(got.ExtensionAssets) > 0 || strings.Contains(string(got.HTML), base) {
		t.Fatalf("fallback retained extensions: %v", got.ExtensionAssets)
	}
}
