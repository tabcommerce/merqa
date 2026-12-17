package imports

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/imports/sourcetest"
)

func TestSourceAdapterNeverWrites(t *testing.T) {
	site := sourcetest.New(t, 0)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	site.Pair(base64.StdEncoding.EncodeToString(pub))
	reader := sourceReader{http: site.Client(), base: site.URL, key: key, now: time.Now}
	for _, resource := range SourceResources {
		page, err := reader.page(t.Context(), resource, 0, 50)
		if err != nil || len(page.Items) != int(sourcetest.Totals[resource]) {
			t.Fatalf("%s read: count=%d err=%v", resource, len(page.Items), err)
		}
	}
	for _, unknown := range []string{"orders/update", "../apply", "products?write=1"} {
		if _, err := reader.page(t.Context(), unknown, 0, 1); err == nil {
			t.Fatal("accepted", unknown)
		}
	}
	requests := site.Requests()
	if len(requests) != len(SourceResources) {
		t.Fatalf("unexpected source request: %v", requests)
	}
	for i, resource := range SourceResources {
		if requests[i] != "POST /wp-json/merqa-migrator/v1/export/"+resource {
			t.Fatalf("unexpected request %q", requests[i])
		}
	}
}
