package imports

import (
	"context"
	"encoding/json"
	"strings"
	"tabcommerce.io/api/internal/modules/imports/sourcetest"
	"testing"
)

// Exercise normalization-independent option and historical ledger edge cases.
func (m *migration) useRecording(t testing.TB, items map[string][]json.RawMessage) {
	t.Helper()
	m.service.readWooPage = func(_ context.Context, _ sourceReader, r JobResource, size int) (sourcePage, error) {
		rows := items[r.Resource]
		end := min(int(r.Cursor)+size, len(rows))
		return sourcePage{Items: rows[int(r.Cursor):end], Cursor: int64(end), Done: end == len(rows)}, nil
	}
}

func TestSourceAdapterNeverWrites(t *testing.T) {
	site := sourcetest.New(t, 0)
	reader := sourceReader{http: site.Client(), base: site.URL, woo: wooKeys{site.URL, "ck_test", "cs_test"}}
	for _, resource := range SourceResources {
		r := JobResource{Resource: resource}
		for range 12 {
			page, err := wooPage(t.Context(), reader, r, 1)
			if err != nil {
				t.Fatalf("%s: %v", resource, err)
			}
			r.Cursor, r.After, r.Count = page.Cursor, page.After, r.Count+int64(len(page.Items))
			if page.Done {
				break
			}
		}
		if r.Count != sourcetest.Totals[resource] {
			t.Fatal(resource, r.Count)
		}
	}
	for _, unknown := range []string{"orders/update", "../apply", "products?write=1"} {
		if _, err := wooPage(t.Context(), reader, JobResource{Resource: unknown}, 1); err == nil {
			t.Fatal(unknown)
		}
	}
	for _, request := range site.Requests() {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatal(request)
		}
	}
}
