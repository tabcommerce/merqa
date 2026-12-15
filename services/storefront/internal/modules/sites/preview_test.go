package sites

import (
	"context"
	"testing"
)

func TestPreviewMediaScopesOnlyNativeURLs(t *testing.T) {
	ctx := context.WithValue(t.Context(), previewKey{}, RequestPreview{shop: "https://shop.test", origin: "https://shop.test:9443", Prefix: "/__preview/abc"})
	for _, src := range []string{"/media/hash/red%20hat.png?w=48", "https://shop.test/media/hash/red%20hat.png?w=48"} {
		if got := MediaURL(ctx, src); got != "https://shop.test:9443/__preview/abc/media/hash/red%20hat.png?w=48" {
			t.Errorf("scoped media %q", got)
		}
		if MediaURL(t.Context(), src) != src {
			t.Fatal("live media changed")
		}
	}
	for _, src := range []string{"https://other.test/media/a/b", "//other.test/media/a/b", "https://shop.test.evil/media/a/b", "/assets/a/b", "/__preview/abc/media/a/b"} {
		if MediaURL(ctx, src) != src {
			t.Errorf("changed %q", src)
		}
	}
}
