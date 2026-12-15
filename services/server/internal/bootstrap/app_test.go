package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"tabcommerce.io/platform/membudget"
)

func TestAdminPriority(t *testing.T) {
	h := limitAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if membudget.RenderPriority(r.Context()) != membudget.Background {
			t.Fatal("admin acquired customer priority")
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/v1/files", nil))
}

func TestMainMemoryLimit(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct{ container, expected int64 }{
		{128, 40 * mib}, {256, 256 * mib * 3 / 10}, {512, 80 * mib},
	} {
		if limit := mainMemoryLimit(tc.container * mib); limit != tc.expected {
			t.Errorf("%d MiB: got %d bytes, want %d", tc.container, limit, tc.expected)
		}
	}
}
