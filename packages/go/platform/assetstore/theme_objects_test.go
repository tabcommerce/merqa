package assetstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestThemeObjectInterruptedPutAndRecovery(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	body := []byte("private template")
	ref := NewThemeObjectRef(ThemeFile, body)
	key := "/private/objects/" + ref.SHA256()
	var mu sync.Mutex
	var stored []byte

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		sum := sha256.Sum256(data)
		expect := sigV4(r.Method, r.URL.Path, "", map[string]string{
			"host": r.Host, "x-amz-content-sha256": hex.EncodeToString(sum[:]),
			"x-amz-date": r.Header.Get("X-Amz-Date"),
		}, "test-key", "test-secret", "auto", now)
		if r.URL.Path != key || r.Header.Get("Authorization") != expect {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			stored = data
			panic(http.ErrAbortHandler) // Lost response after the object became durable.
		case http.MethodGet:
			if stored == nil {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(stored)))
			_, _ = w.Write(stored)
		case http.MethodDelete:
			stored = nil
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()

	objects := NewR2ThemeObjects(R2{
		Endpoint: server.URL, Bucket: "private", AccessKeyID: "test-key",
		SecretAccessKey: "test-secret", HTTP: server.Client(), Now: func() time.Time { return now },
	})
	objects.cache = nil // every read below must reach and verify storage
	if _, err := objects.Read(ctx, ref); !errors.Is(err, ErrObjectMissing) {
		t.Fatalf("missing object: %v", err)
	}
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatalf("write with lost response: %v", err)
	}
	if data, err := objects.Read(ctx, ref); err != nil || !bytes.Equal(data, body) {
		t.Fatalf("read after retry: %v, %q", err, data)
	}
	mu.Lock()
	stored = bytes.Repeat([]byte("x"), len(body))
	mu.Unlock()
	if _, err := objects.Read(ctx, ref); !errors.Is(err, ErrObjectIntegrity) {
		t.Fatalf("same-size corrupt data: %v", err)
	}
	bad := ref
	bad.Size--
	if _, err := objects.Read(ctx, bad); !errors.Is(err, ErrObjectIntegrity) {
		t.Fatalf("oversized response: %v", err)
	}
	if err := objects.Put(ctx, ref, []byte("wrong bytes")); !errors.Is(err, ErrObjectIntegrity) {
		t.Fatalf("mismatched upload: %v", err)
	}
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatalf("recover corrupt object: %v", err)
	}
	if err := objects.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); !errors.Is(err, ErrObjectMissing) {
		t.Fatalf("deleted object: %v", err)
	}
}

func TestThemeObjectsDirectorySeparatesPackagesAndFiles(t *testing.T) {
	ctx := context.Background()
	objects := NewDirectoryThemeObjects(t.TempDir())
	body := []byte("same hash")
	file := NewThemeObjectRef(ThemeFile, body)
	pack := NewThemeObjectRef(ThemePackage, body)
	snap := NewThemeObjectRef(ThemeSnapshot, body)
	for _, ref := range []ThemeObjectRef{file, pack, snap} {
		if err := objects.Put(ctx, ref, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := objects.Delete(ctx, pack); err != nil {
		t.Fatal(err)
	}
	if data, err := objects.Read(ctx, file); err != nil || !bytes.Equal(data, body) {
		t.Fatalf("file after deletion of package: %q, %v", data, err)
	}
	if data, err := objects.Read(ctx, snap); err != nil || !bytes.Equal(data, body) {
		t.Fatalf("snapshot after deletion of package: %q, %v", data, err)
	}
}

func TestThemeObjectSuccessfulPutSkipsReadAfterPut(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	body := []byte("clean theme file")
	ref := NewThemeObjectRef(ThemeFile, body)
	gets := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets++
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	objects := NewR2ThemeObjects(R2{
		Endpoint: server.URL, Bucket: "private", AccessKeyID: "test-key",
		SecretAccessKey: "test-secret", HTTP: server.Client(), Now: func() time.Time { return now },
	})
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatal(err)
	}
	if gets != 0 {
		t.Fatalf("successful Put should not perform an extra Read-after-Put GET, got %d GETs", gets)
	}
}

func TestThemeObjectCacheServesRepeatReads(t *testing.T) {
	ctx := context.Background()
	objects := NewDirectoryThemeObjects(t.TempDir())
	body := []byte("{\"sections\":{}}")
	ref := NewThemeObjectRef(ThemeFile, body)
	if err := objects.Put(ctx, ref, body); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		got, err := objects.Read(ctx, ref)
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("read %q %v", got, err)
		}
		got[0] = 'X' // callers own their copy
	}
	if n := objects.StorageReads(); n != 1 {
		t.Fatalf("storage reads %d, want 1", n)
	}
	if err := objects.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); !errors.Is(err, ErrObjectMissing) {
		t.Fatalf("deleted object served from cache: %v", err)
	}
}

func TestThemeObjectCacheIsBoundedByBytes(t *testing.T) {
	ctx := context.Background()
	objects := NewDirectoryThemeObjects(t.TempDir())
	objects.cache = newObjectCache(100)
	var refs []ThemeObjectRef
	for i := range 4 {
		body := bytes.Repeat([]byte{byte('a' + i)}, 40)
		ref := NewThemeObjectRef(ThemeFile, body)
		if err := objects.Put(ctx, ref, body); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, ref)
		if _, err := objects.Read(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	if used := objects.cache.bytes(); used > 100 {
		t.Fatalf("cache holds %d bytes over its 100 byte cap", used)
	}
	before := objects.StorageReads()
	if _, err := objects.Read(ctx, refs[3]); err != nil {
		t.Fatal(err)
	}
	if objects.StorageReads() != before {
		t.Fatal("most recent object was evicted")
	}
	if _, err := objects.Read(ctx, refs[0]); err != nil {
		t.Fatal(err)
	}
	if objects.StorageReads() != before+1 {
		t.Fatal("oldest object was not evicted")
	}
	big := bytes.Repeat([]byte("z"), 101)
	ref := NewThemeObjectRef(ThemeFile, big)
	if err := objects.Put(ctx, ref, big); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Read(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if used := objects.cache.bytes(); used > 100 {
		t.Fatalf("an object over the cap was cached: %d bytes", used)
	}
}
