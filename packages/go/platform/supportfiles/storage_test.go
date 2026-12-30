package supportfiles

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func resetStorage(t *testing.T) {
	t.Helper()
	for _, name := range []string{"MERQA_SUPPORT_STORAGE", "MERQA_MANAGED_MEDIA", "THEME_OBJECT_MODE", "THEME_OBJECT_DIR", "MEDIA_R2_PUBLIC_BUCKET", "MEDIA_R2_STAGING_BUCKET", "R2_BUCKET", "REVIEW_R2_BUCKET", "SUPPORT_S3_REGION"} {
		t.Setenv(name, "")
	}
	for _, prefix := range []string{"THEME_OBJECT_R2_", "SUPPORT_S3_"} {
		for _, key := range []string{"ENDPOINT", "BUCKET", "ACCESS_KEY_ID", "SECRET_ACCESS_KEY"} {
			t.Setenv(prefix+key, "")
		}
	}
}

func TestSupportStorage(t *testing.T) {
	resetStorage(t)
	ctx := t.Context()
	assets := filepath.Join(t.TempDir(), "assets")
	storeID, id := uuid.New(), uuid.New()
	body := []byte("prepared content")
	testDisk := func(t *testing.T) {
		s, err := Open(assets, storeID)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Put(ctx, id, body); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(assets+".private", "support", storeID.String(), id.String())
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("private file %v %v", info, err)
		}
		restarted, err := Open(assets, storeID)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := restarted.Get(ctx, id); err != nil || !bytes.Equal(got, body) {
			t.Fatalf("got %q %v", got, err)
		}
		other, err := Open(assets, uuid.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = other.Get(ctx, id); err == nil {
			t.Fatal("read another store's file")
		}
		if err = s.Put(ctx, uuid.Nil, body); err == nil {
			t.Fatal("accepted nil file ID")
		}
		if err = s.Put(ctx, uuid.New(), make([]byte, MaxBytes+1)); err == nil {
			t.Fatal("accepted oversized file")
		}
		for range 2 {
			if err := s.Delete(ctx, id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Get(ctx, id); err == nil {
			t.Fatal("deleted file still readable")
		}
	}
	t.Run("persistent private disk", testDisk)
	t.Run("managed private disk", func(t *testing.T) {
		t.Setenv("MERQA_MANAGED_MEDIA", "1")
		t.Setenv("MERQA_SUPPORT_STORAGE", "private-disk")
		testDisk(t)
		if _, err := Open("", storeID); err == nil {
			t.Fatal("managed disk accepted missing assets directory")
		}
		t.Setenv("SUPPORT_S3_REGION", "auto")
		if _, err := Open(assets, storeID); err == nil {
			t.Fatal("managed disk ignored partial S3 configuration")
		}
	})
	t.Run("do not follow private directory aliases", func(t *testing.T) {
		assets := filepath.Join(t.TempDir(), "public")
		dir := filepath.Join(assets+".private", "support")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		if err := os.Symlink(other, filepath.Join(dir, storeID.String())); err != nil {
			t.Fatal(err)
		}
		s, err := Open(assets, storeID)
		if err == nil && s.Put(ctx, id, body) == nil {
			t.Fatal("write crossed store directory")
		}
		if err := os.Symlink(dir, assets); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(assets, uuid.New()); err == nil {
			t.Fatal("private storage inside public tree")
		}
	})
	t.Run("no fallback", func(t *testing.T) {
		t.Setenv("MERQA_SUPPORT_STORAGE", "disk")
		if _, err := Open(assets, storeID); err == nil {
			t.Fatal("unknown storage mode fell back to disk")
		}
		t.Setenv("MERQA_SUPPORT_STORAGE", "")
		if _, err := Open(assets, uuid.Nil); err == nil {
			t.Fatal("accepted nil store ID")
		}
		t.Setenv("MERQA_MANAGED_MEDIA", "1")
		if _, err := Open(assets, storeID); err == nil {
			t.Fatal("managed store fell back to disk")
		}
		t.Setenv("MERQA_MANAGED_MEDIA", "")
		t.Setenv("SUPPORT_S3_REGION", "us-east-1")
		if _, err := Open(assets, storeID); err == nil {
			t.Fatal("partial S3 configuration fell back to disk")
		}
	})

	for _, managed := range []bool{true, false} {
		name, prefix, region := "S3", "SUPPORT_S3_", "eu-central-1"
		if managed {
			name, prefix, region = "Host R2", "THEME_OBJECT_R2_", "auto"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			var calls []string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/private/support/"+storeID.String()+"/"+id.String() || r.URL.RawQuery != "" || !strings.Contains(r.Header.Get("Authorization"), "/"+region+"/s3/aws4_request") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				calls = append(calls, r.Method)
				switch r.Method {
				case http.MethodPut:
					data, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(data, body) || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("X-Amz-Acl") != "" {
						t.Error("wrong upload")
					}
				case http.MethodGet:
					w.Write(body)
				case http.MethodDelete:
					w.WriteHeader(http.StatusNotFound)
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			}))
			defer server.Close()
			if managed {
				t.Setenv("MERQA_MANAGED_MEDIA", "1")
				t.Setenv("THEME_OBJECT_MODE", "primary")
			} else {
				t.Setenv("SUPPORT_S3_REGION", region)
			}
			t.Setenv(prefix+"ACCESS_KEY_ID", "key")
			t.Setenv(prefix+"SECRET_ACCESS_KEY", "secret")
			t.Setenv(prefix+"ENDPOINT", server.URL)
			t.Setenv(prefix+"BUCKET", "private")
			s, err := open(filepath.Join(dir, "assets"), storeID, server.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Put(ctx, id, body); err != nil {
				t.Fatal(err)
			}
			if got, err := s.Get(ctx, id); err != nil || !bytes.Equal(got, body) {
				t.Errorf("read %q %v", got, err)
			}
			if err := s.Delete(ctx, id); err != nil {
				t.Fatal(err)
			}
			server.Close()
			if strings.Join(calls, ",") != "PUT,GET,DELETE" {
				t.Errorf("unexpected object I/O %v", calls)
			}
			if err := s.Put(ctx, uuid.New(), body); err == nil {
				t.Fatal("unreachable bucket silently accepted write")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
				t.Fatal("used local fallback")
			}
			for _, mode := range []string{"private-disk", "unknown"} {
				t.Setenv("MERQA_SUPPORT_STORAGE", mode)
				if _, err := Open(assets, storeID); err == nil {
					t.Errorf("accepted %q with %s", mode, name)
				}
			}
			t.Setenv("MERQA_SUPPORT_STORAGE", "")
			t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "private")
			if _, err := Open(assets, storeID); err == nil {
				t.Fatal("selected public bucket")
			}
			t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "")
			t.Setenv(prefix+"ENDPOINT", "http://example.org")
			if _, err := Open(assets, storeID); err == nil {
				t.Fatal("accepted plaintext HTTP")
			}
			t.Setenv(prefix+"ENDPOINT", server.URL)
			if managed {
				t.Setenv("THEME_OBJECT_MODE", "mirror")
			} else {
				t.Setenv("SUPPORT_S3_REGION", "")
			}
			if _, err := Open(assets, storeID); err == nil {
				t.Fatal("unusable object settings fell back to disk")
			}
		})
	}
}

func TestInterruptedAttachmentPublication(t *testing.T) {
	resetStorage(t)
	s, err := Open(filepath.Join(t.TempDir(), "assets"), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	r, w := io.Pipe()
	defer r.Close()
	go func() {
		_, _ = w.Write([]byte("partial"))
		_ = w.CloseWithError(io.ErrUnexpectedEOF)
	}()
	if err := s.putLocal(id, r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("interrupted write: %v", err)
	}
	if files, err := os.ReadDir(s.dir); err != nil || len(files) != 0 {
		t.Fatalf("left partial files: %v %v", files, err)
	}
	body := []byte("complete")
	if err := s.Put(t.Context(), id, body); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), id, []byte("conflict")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replaced published attachment: %v", err)
	}
	if got, err := s.Get(t.Context(), id); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("read after retry: %q %v", got, err)
	}
}

func TestCrashedAttachmentCleanup(t *testing.T) {
	resetStorage(t)
	s, err := Open(filepath.Join(t.TempDir(), "assets"), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	id, other := uuid.New(), uuid.New()
	tmp := filepath.Join(s.dir, ".upload-"+id.String())
	keep := filepath.Join(s.dir, ".upload-"+other.String())
	for _, name := range []string{tmp, keep} {
		if err := os.WriteFile(name, []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A retry owns only the staging path for its ID.
	if err := s.Put(t.Context(), id, []byte("complete")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale upload after retry: %v", err)
	}
	// Crash after publication but before unlinking the staging name.
	if err := os.Link(filepath.Join(s.dir, id.String()), tmp); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), id, []byte("different")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate publication: %v", err)
	}
	if got, err := s.Get(t.Context(), id); err != nil || string(got) != "complete" {
		t.Fatalf("modified published bytes: %q %v", got, err)
	}
	if err := os.Link(filepath.Join(s.dir, id.String()), tmp); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "partial" {
		t.Fatalf("other upload: %q %v", got, err)
	}
	if err := s.Delete(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(s.dir); err != nil || len(files) != 0 {
		t.Fatalf("remaining private files: %v %v", files, err)
	}
}
