package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
)

// Exercise a copy verification failure and a failed delete after PostgreSQL commits.
func TestRekeyResumesAcrossCommit(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	old, next := uuid.New(), uuid.New()
	if err := storeidentity.Init(ctx, db, old, "Shop"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MERQA_STORE_ID", old.String())
	src, dst := "media/"+old.String()+"/item", "media/"+next.String()+"/item"
	objects := map[string]string{src: "original"}
	corrupt, failDelete := true, true
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		if prefix := r.URL.Query().Get("prefix"); prefix != "" {
			fmt.Fprint(w, "<ListBucketResult>")
			for name := range objects {
				if strings.HasPrefix(name, prefix) {
					fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", name)
				}
			}
			fmt.Fprint(w, "</ListBucketResult>")
			return
		}
		switch r.Method {
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("unconditional destination write")
			}
			if _, exists := objects[key]; exists {
				w.WriteHeader(412)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			objects[key] = string(data)
		case "GET":
			if corrupt && key == dst {
				fmt.Fprint(w, "corrupt")
				return
			}
			fmt.Fprint(w, objects[key])
		case "DELETE":
			if failDelete {
				w.WriteHeader(503)
				return
			}
			delete(objects, key)
		}
	}))
	defer api.Close()
	buckets := []rekeyBucket{{assetstore.R2{Bucket: "bucket", Endpoint: api.URL, AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: api.Client()}, "media/"}}
	check := func(id uuid.UUID, pending bool) {
		t.Helper()
		var actual uuid.UUID
		var journal bool
		if err := db.QueryRow(ctx, "SELECT store_id,rekey_from IS NOT NULL FROM public.store_identity").Scan(&actual, &journal); err != nil || actual != id || pending != journal {
			t.Fatalf("identity/journal: %s %t %v", actual, journal, err)
		}
	}
	if err := moveStore(ctx, db, next, buckets); err == nil {
		t.Fatal("corrupt copy accepted")
	}
	check(old, true)
	if objects[src] != "original" {
		t.Fatal("lost original before commit")
	}
	corrupt = false
	if err := moveStore(ctx, db, next, buckets); err == nil {
		t.Fatal("delete failure lost")
	}
	check(next, true)
	if err := moveStore(ctx, db, next, nil); err == nil {
		t.Fatal("forgot storage during cleanup")
	}
	failDelete = false
	if err := moveStore(ctx, db, next, buckets); err != nil {
		t.Fatal(err)
	}
	check(next, false)
	if len(objects) != 1 || objects[dst] != "original" {
		t.Fatalf("objects after resume: %v", objects)
	}
}

func TestLocalMediaRekeyKeepsImmutableFile(t *testing.T) {
	ctx := t.Context()
	old, next := uuid.New(), uuid.New()
	db := pgtest.PristinePool(t)
	if err := storeidentity.Init(ctx, db, old, "Local"); err != nil {
		t.Fatal(err)
	}
	assets := t.TempDir()
	t.Setenv("ASSETS_DIR", assets)
	t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "")
	t.Setenv("MERQA_STORE_ID", old.String())
	oldDir := filepath.Join(assets, "media", old.String(), "digest")
	if err := os.MkdirAll(oldDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "résumé.pdf"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := moveStore(ctx, db, next, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatal("old path remains", err)
	}
	data, err := os.ReadFile(filepath.Join(assets, "media", next.String(), "digest", "résumé.pdf"))
	if err != nil || string(data) != "file" {
		t.Fatalf("new media: %q %v", data, err)
	}
}
