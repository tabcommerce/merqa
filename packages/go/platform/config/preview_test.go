package config

import "testing"

func TestPreviewURLs(t *testing.T) {
	for _, tc := range []struct{ pattern, domain, origin, path string }{
		{"https://{token}.preview.shop.test", "preview.shop.test", "https://abc.preview.shop.test", "/"},
		{"https://preview.shop.test", "", "https://preview.shop.test", "/__preview/abc/"},
		{"http://localhost:8788", "", "http://localhost:8788", "/__preview/abc/"},
	} {
		if _, err := ParsePreview(tc.pattern, tc.domain, "production"); err != nil {
			t.Error(err)
		}
		origin, address := PreviewURL(tc.pattern, "abc")
		if origin != tc.origin || address != origin+tc.path {
			t.Errorf("%s %s", origin, address)
		}
	}
	for _, raw := range []string{"http://shop.test", "https://shop.test/", "https://shop.test?x", "https://a@shop.test", "https://shop.test:0", "https://shop.test:443", "https://x.{token}.shop.test", "https://{token}.{token}.test", "https://test:99999", "https://[shop.test]", "https://shop.test#fragment"} {
		if _, err := ParsePreview(raw, "", "production"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
