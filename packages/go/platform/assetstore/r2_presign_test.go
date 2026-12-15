package assetstore

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestR2PresignedPutBindsTargetLengthAndMIME(t *testing.T) {
	r2 := R2{
		Endpoint:        "https://account.r2.cloudflarestorage.com",
		Bucket:          "private-media",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
		Now:             func() time.Time { return time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC) },
	}
	signed := func(key string, size int64, mime string) *url.URL {
		t.Helper()
		raw, err := r2.PresignPut(key, size, mime, 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(raw, r2.SecretAccessKey) {
			t.Fatal("URL includes the private key")
		}
		return parsed
	}
	target := signed("stores/store-a/stage/id", 2048, "application/pdf")
	if target.Host != "account.r2.cloudflarestorage.com" || target.Path != "/private-media/stores/store-a/stage/id" {
		t.Fatalf("unexpected upload target: %s%s", target.Host, target.Path)
	}
	params := target.Query()
	if params.Get("X-Amz-SignedHeaders") != "content-length;content-type;host" ||
		params.Get("X-Amz-Expires") != "300" ||
		params.Get("X-Amz-Credential") != "test-key/20261120/auto/s3/aws4_request" {
		t.Fatalf("unexpected presign constraints: %v", params)
	}
	signature := params.Get("X-Amz-Signature")
	if len(signature) != 64 {
		t.Fatalf("wrong signature length: %d", len(signature))
	}
	for _, other := range []*url.URL{
		signed("stores/store-b/stage/id", 2048, "application/pdf"),
		signed("stores/store-a/stage/id", 2049, "application/pdf"),
		signed("stores/store-a/stage/id", 2048, "image/png"),
	} {
		if other.Query().Get("X-Amz-Signature") == signature {
			t.Fatal("mutated upload parameter retained the original signature")
		}
	}

	for _, invalid := range []struct {
		key  string
		size int64
		mime string
		ttl  time.Duration
	}{
		{"stores/a/../b", 2048, "application/pdf", time.Minute},
		{"stores/a/%2f", 2048, "application/pdf", time.Minute},
		{"stores/a/file", 0, "application/pdf", time.Minute},
		{"stores/a/file", 2048, "image/png\r\nX-Attack: 1", time.Minute},
		{"stores/a/file", 2048, "application/pdf", 5*time.Minute + time.Second},
		{"stores/a/file", 2048, "application/pdf", time.Millisecond},
	} {
		if _, err := r2.PresignPut(invalid.key, invalid.size, invalid.mime, invalid.ttl); err == nil {
			t.Fatalf("invalid upload accepted: %+v", invalid)
		}
	}
}

func TestS3PresignMatchesPublishedVector(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	params := sigV4Presign("GET", "/test.txt", map[string]string{"host": "examplebucket.s3.amazonaws.com"},
		"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1", at, 24*time.Hour)
	query, err := url.ParseQuery(params)
	if err != nil {
		t.Fatal(err)
	}
	if got := query.Get("X-Amz-Signature"); got != "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404" {
		t.Fatalf("AWS documented vector mismatch: %s", got)
	}
}
