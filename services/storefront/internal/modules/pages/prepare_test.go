package pages

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/themecache"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

func TestCachedThemePreparesEachTemplateOnce(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	ctx := client.WithExecutor(t.Context(), func(_ context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
		raw, err := build()
		if err != nil {
			return nil, err
		}
		var req client.Request
		if err = json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Operation != "prepare" {
			return nil, errors.New("unexpected operation " + req.Operation)
		}
		calls.Add(1)
		if fail.Swap(false) {
			return nil, errors.New("worker unavailable")
		}
		return json.Marshal(client.Response{Prepared: &client.Prepared{Fonts: []string{req.Name}}})
	})
	load := func(r themeproto.Reader, name string) error {
		call, err := shared.DataRequest(ctx, r, Route{Kind: "index"}, true, []string{name}, nil, nil)
		if err == nil && (len(call.FontHandles[name]) != 1 || call.FontHandles[name][0] != name) {
			return errors.New("prepared font handles missing")
		}
		return err
	}
	check := func(r themeproto.Reader, name string, want int32) {
		t.Helper()
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				if err := load(r, name); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if got := calls.Load(); got != want {
			t.Fatalf("%s: got %d prepare calls, want %d", name, got, want)
		}
	}
	a := &themecache.Theme{Version: 1}
	check(a, "index", 1)
	check(a, "product", 2)
	check(settings.MarketReader(a, []string{"eu", "fr"}), "index", 3)
	check(settings.MarketReader(a, []string{"eu", "fr"}), "index", 3)
	check(settings.MarketReader(a, []string{"fr"}), "index", 4)
	b := &themecache.Theme{Version: 2}
	check(b, "index", 5)
	fail.Store(true)
	if err := load(b, "product"); err == nil {
		t.Fatal("failed preparation accepted")
	}
	check(b, "product", 7)
}
