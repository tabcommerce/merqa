package assetstore

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestFeedInventoryPages(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	id := uuid.New()
	prefix := "feeds/" + id.String() + "/"
	a, b := prefix+strings.Repeat("a", 64), prefix+strings.Repeat("b", 64)
	if err := os.MkdirAll(filepath.Join(root, prefix), 0700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{b, a} {
		if err := os.WriteFile(filepath.Join(root, k), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(root, filepath.Join(root, "feeds", uuid.NewString())); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || q.Get("prefix") != "feeds/" || q.Get("max-keys") != "1" || q.Get("list-type") != "2" || r.Header.Get("Authorization") == "" {
			t.Errorf("invalid inventory call %v", r.URL)
		}
		key, more := a, true
		if q.Get("start-after") == a {
			key, more = b, false
		}
		fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated><Contents><Key>%s</Key></Contents></ListBucketResult>", more, key)
	}))
	defer server.Close()
	for _, s := range []*ThemeObjects{NewDirectoryThemeObjects(root), NewR2ThemeObjects(R2{Endpoint: server.URL, HTTP: server.Client(), Bucket: "private", AccessKeyID: "a", SecretAccessKey: "s"})} {
		p, err := s.ListFeedObjects(ctx, "", 1)
		if err != nil || len(p.Keys) != 1 || p.Keys[0] != a || p.Next != a {
			t.Fatal(p, err)
		}
		p, err = s.ListFeedObjects(ctx, p.Next, 1)
		if err != nil || len(p.Keys) != 1 || p.Keys[0] != b || p.Next != "" {
			t.Fatal(p, err)
		}
		if _, err = s.ListFeedObjects(ctx, "../", 2); err == nil {
			t.Fatal("invalid cursor accepted")
		}
	}
}

func TestFeedInventoryVersionNamespace(t *testing.T) {
	id := uuid.New()
	hash := strings.Repeat("a", 64)
	key := "feeds/" + id.String() + "/" + hash
	for _, s := range []*ThemeObjects{NewDirectoryThemeObjects(t.TempDir()), NewR2ThemeObjects(R2{})} {
		for _, k := range []string{key, key + ".partial", key + ".partial-123", "other/" + id.String() + "/" + hash, "feeds/../" + hash} {
			got, digest, ok := s.FeedObjectVersion(k)
			want := k == key || s.FeedDirectoryStorage() && (k == key+".partial" || k == key+".partial-123")
			if ok != want || ok && (id != got || digest != hash) {
				t.Fatal(k, got, digest, ok)
			}
		}
	}
}
