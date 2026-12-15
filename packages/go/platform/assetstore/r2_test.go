package assetstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The two worked examples of "Signature Calculations for the Authorization Header" in the Amazon S3
// API reference: an implementation that reproduces both signs the way S3-compatible stores verify.
func TestR2SignatureMatchesPublishedVector(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	const key, secret = "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	empty := sha256.Sum256(nil)
	get := sigV4("GET", "/test.txt", "", map[string]string{
		"host": "examplebucket.s3.amazonaws.com", "range": "bytes=0-9",
		"x-amz-content-sha256": hex.EncodeToString(empty[:]), "x-amz-date": "20130524T000000Z",
	}, key, secret, "us-east-1", at)
	if want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"; get != want {
		t.Fatalf("GET authorization\n got %s\nwant %s", get, want)
	}
	body := sha256.Sum256([]byte("Welcome to Amazon S3."))
	put := sigV4("PUT", "/test%24file.text", "", map[string]string{
		"date": "Fri, 24 May 2013 00:00:00 GMT", "host": "examplebucket.s3.amazonaws.com",
		"x-amz-content-sha256": hex.EncodeToString(body[:]), "x-amz-date": "20130524T000000Z", "x-amz-storage-class": "REDUCED_REDUNDANCY",
	}, key, secret, "us-east-1", at)
	if !strings.HasSuffix(put, "Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd") {
		t.Fatalf("PUT authorization = %s", put)
	}
}

func TestR2PutAndDelete(t *testing.T) {
	at := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	type call struct{ method, path, body, kind string }
	var calls []call
	status := 200
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		// The store recomputes the signature from what it received; any difference is a 403.
		want := sigV4(r.Method, r.URL.EscapedPath(), "", map[string]string{
			"host": r.Host, "x-amz-content-sha256": hex.EncodeToString(sum[:]), "x-amz-date": r.Header.Get("X-Amz-Date"),
		}, "key-id", "key-secret", "auto", at)
		if r.Header.Get("Authorization") != want || r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
			w.WriteHeader(403)
			return
		}
		calls = append(calls, call{r.Method, r.URL.Path, string(body), r.Header.Get("Content-Type")})
		w.WriteHeader(status)
	}))
	defer server.Close()
	store := R2{Endpoint: server.URL, Bucket: "runtime", AccessKeyID: "key-id", SecretAccessKey: "key-secret", HTTP: server.Client(), Now: func() time.Time { return at }}
	ctx := context.Background()
	if err := store.Put(ctx, "files/abc", []byte("body"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	status = 204
	if err := store.Delete(ctx, "manifests/store/abc"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != (call{"PUT", "/runtime/files/abc", "body", "application/octet-stream"}) || calls[1].method != "DELETE" || calls[1].path != "/runtime/manifests/store/abc" {
		t.Fatalf("calls = %+v", calls)
	}
	// A missing object is already deleted; any other refusal is an error the caller retries.
	status = 404
	if err := store.Delete(ctx, "files/gone"); err != nil {
		t.Fatalf("deleting a missing object: %v", err)
	}
	status = 500
	if err := store.Put(ctx, "files/abc", []byte("body"), ""); err == nil {
		t.Fatal("a refused upload was acknowledged")
	}
	wrong := store
	wrong.SecretAccessKey = "other"
	if err := wrong.Put(ctx, "files/abc", []byte("body"), ""); err == nil {
		t.Fatal("a wrongly signed upload was acknowledged")
	}
	for _, bad := range []R2{{Endpoint: "http://plain.example", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}, {Endpoint: server.URL, AccessKeyID: "k", SecretAccessKey: "s"}, {Endpoint: server.URL, Bucket: "b"}} {
		if err := bad.Put(ctx, "files/abc", nil, ""); err == nil {
			t.Fatalf("unconfigured store accepted: %+v", bad.Endpoint)
		}
	}
	if err := store.Put(ctx, "../escape", nil, ""); err == nil {
		t.Fatal("unsafe key accepted")
	}
}

func TestR2PutImmutableFileStreamsWithDeclaredDigest(t *testing.T) {
	at := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	payload := []byte(strings.Repeat("video-bytes", 4096))
	digest := sha256.Sum256(payload)
	var got []byte
	var gotLength int64
	var headers http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		signed := map[string]string{"host": r.Host, "x-amz-content-sha256": hex.EncodeToString(sum[:]), "x-amz-date": r.Header.Get("X-Amz-Date"),
			"content-type": r.Header.Get("Content-Type"), "cache-control": r.Header.Get("Cache-Control"), "if-none-match": r.Header.Get("If-None-Match")}
		if r.Header.Get("Authorization") != sigV4(r.Method, r.URL.EscapedPath(), "", signed, "key-id", "key-secret", "auto", at) {
			w.WriteHeader(403)
			return
		}
		got, gotLength, headers = body, r.ContentLength, r.Header.Clone()
	}))
	defer server.Close()
	store := R2{Endpoint: server.URL, Bucket: "media", AccessKeyID: "key-id", SecretAccessKey: "key-secret", HTTP: server.Client(), Now: func() time.Time { return at }}
	if err := store.PutImmutableFile(context.Background(), "stores/a/uploads/b/c.mp4", strings.NewReader(string(payload)), int64(len(payload)), digest, "video/mp4", ""); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) || gotLength != int64(len(payload)) || headers.Get("Content-Type") != "video/mp4" ||
		headers.Get("Cache-Control") != "public, max-age=31536000, immutable" || headers.Get("If-None-Match") != "*" || headers.Get("Content-Disposition") != "" {
		t.Fatalf("streamed object: %d bytes, length %d, headers %v", len(got), gotLength, headers)
	}
	// A body that disagrees with its declared digest is refused by the store, never accepted silently.
	if err := store.PutImmutableFile(context.Background(), "stores/a/uploads/b/d.mp4", strings.NewReader("other"), 5, digest, "video/mp4", ""); err == nil {
		t.Fatal("mismatched digest was accepted")
	}
	if err := store.PutImmutableFile(context.Background(), "../escape", strings.NewReader("x"), 1, digest, "video/mp4", ""); err == nil {
		t.Fatal("invalid key was accepted")
	}
}
