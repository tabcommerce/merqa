package main

import (
	"os"
	"testing"
)

func TestNativeUpgradeOrigin(t *testing.T) {
	for _, tc := range []struct{ shop, scheme, listener, admin, want string }{
		{"localhost", "http", "127.0.0.1:8871", "http://127.0.0.1:8871", "http://localhost:8871"},
		{"shop.example", "https", ":443", "https://shop.example:8443", "https://shop.example"},
		{"shop.example", "https", "127.0.0.1:8080", "https://admin.shop.example", "https://shop.example"},
	} {
		t.Run(tc.admin, func(t *testing.T) {
			t.Setenv("MERQA_STOREFRONT_HOSTS", tc.shop)
			t.Setenv("PUBLIC_SCHEME", tc.scheme)
			t.Setenv("LISTEN_ADDR", tc.listener)
			t.Setenv("ADMIN_ORIGIN", tc.admin)
			t.Setenv("CUSTOMER_CODE_API_ORIGIN", tc.admin)
			t.Setenv("PREVIEW_ORIGIN", tc.scheme+"://"+tc.shop+":9443")
			t.Setenv("MERQA_PREVIEW_LISTEN_ADDR", ":9443")
			if err := nativeUpgradeOrigin(); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"ADMIN_ORIGIN", "CUSTOMER_CODE_API_ORIGIN", "PREVIEW_ORIGIN"} {
				if got := os.Getenv(key); got != tc.want {
					t.Errorf("%s = %q, want %q", key, got, tc.want)
				}
			}
		})
	}
}

func TestNativeCurrentOriginIsValidatedByServer(t *testing.T) {
	t.Setenv("MERQA_PREVIEW_LISTEN_ADDR", "")
	t.Setenv("ADMIN_ORIGIN", "https://other.example")
	if err := nativeUpgradeOrigin(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("ADMIN_ORIGIN") != "https://other.example" {
		t.Fatal("overrode explicit origin")
	}
}
