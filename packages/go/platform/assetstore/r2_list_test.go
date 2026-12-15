package assetstore

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestR2ListPrefixBoundsTheRequestAndReturnedKeys(t *testing.T) {
	const prefix = "stores/first-store/"
	const allowed = prefix + "uploads/example.png"
	var returned atomic.Value
	returned.Store(allowed)
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const query = "list-type=2&max-keys=8&prefix=stores%2Ffirst-store%2F"
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/media" || r.URL.RawQuery != query {
			t.Errorf("unbounded R2 listing request: %s %s", r.Method, r.URL.RequestURI())
		}
		headers := map[string]string{"host": r.Host, "x-amz-content-sha256": r.Header.Get("X-Amz-Content-Sha256"), "x-amz-date": r.Header.Get("X-Amz-Date")}
		canonical, signed := sigV4Headers(headers)
		_, signature := sigV4Signature(strings.Join([]string{http.MethodGet, "/media", query, canonical, signed, headers["x-amz-content-sha256"]}, "\n"), "test-secret", "auto", now)
		if !strings.HasSuffix(r.Header.Get("Authorization"), ",Signature="+signature) {
			t.Error("S3 prefix and page size were outside the signed request")
		}
		fmt.Fprintf(w, "<ListBucketResult><Contents><Key>%s</Key></Contents></ListBucketResult>", returned.Load())
	}))
	defer server.Close()
	bucket := R2{Endpoint: server.URL, Bucket: "media", AccessKeyID: "test-key", SecretAccessKey: "test-secret", HTTP: server.Client(), Now: func() time.Time { return now }}
	if keys, err := bucket.ListPrefix(t.Context(), prefix, 8); err != nil || !slices.Equal(keys, []string{allowed}) {
		t.Fatalf("bounded listing failed: %v %v", keys, err)
	}
	returned.Store("stores/other-store/uploads/example.png")
	if _, err := bucket.ListPrefix(t.Context(), prefix, 8); err == nil {
		t.Fatal("listing returned another store's key")
	}
	if _, err := bucket.ListPrefix(t.Context(), "", 8); err == nil {
		t.Fatal("listing accepted a bucket-wide scan")
	}
}
