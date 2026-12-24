package client_test

import (
	"context"
	"encoding/json"
	"testing"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

func TestAppExtensionsAreRequestScoped(t *testing.T) {
	r := new(countedVersion)
	var received bool
	ctx := client.WithExecutor(t.Context(), func(_ context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
		raw, err := build()
		if err != nil {
			return nil, err
		}
		var q map[string]any
		if err := json.Unmarshal(raw, &q); err != nil {
			t.Fatal(err)
		}
		_, received = q["app_extensions"]
		return []byte("{}"), nil
	})
	for _, extensions := range []*themeproto.AppExtensions{nil, {Placements: []themeproto.AppPlacement{{ID: "help"}}}, nil} {
		_, err := client.RenderPage(ctx, r, "index", nil, client.Options{AppExtensions: extensions})
		if err != nil || received != (extensions != nil) {
			t.Fatal(received, err)
		}
	}
}
