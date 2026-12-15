package storefront

import (
	"context"
	"slices"
	"testing"

	"tabcommerce.io/themeproto"
)

func TestCandidatesSkipMarketFiles(t *testing.T) {
	ctx := context.Background()
	reader := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"templates/metaobject.faq.json":        []byte(`{"sections":{},"order":[]}`),
		"templates/metaobject.context.ca.json": []byte(`{"context":{"market":"ca"},"parent":"metaobject.json","sections":{}}`),
		"templates/product.context.ca.json":    []byte(`{"context":{"market":"ca"},"parent":"product.json","sections":{}}`),
	}}
	for _, kind := range []string{"metaobject", "product"} {
		names, _, err := Candidates(ctx, reader, Route{Kind: kind}, true)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(names, "metaobject.context.ca") || slices.Contains(names, "product.context.ca") {
			t.Fatalf("%s candidates include a market file: %v", kind, names)
		}
	}
	if HasTemplate(ctx, reader, "metaobject.context.ca") || !HasTemplate(ctx, reader, "metaobject.faq") {
		t.Fatal("a market context file was taken for a template")
	}
}
