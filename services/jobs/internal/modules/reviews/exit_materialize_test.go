package reviews

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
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
)

type exitOpenFunc func(context.Context, string) (io.ReadCloser, int64, error)

func (f exitOpenFunc) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	return f(ctx, key)
}

type exitFixture struct {
	store, upload        uuid.UUID
	json, csv, body, key string
}

func newExitFixture() exitFixture {
	f := exitFixture{store: uuid.New(), upload: uuid.New(), csv: "id,text\r\n7,review\r\n", body: "validated private bytes"}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(f.body)))
	f.json = fmt.Sprintf(`{"version":1,"store":%q,"records":[{"id":7,"body":"review"}],"receipts":[],"media":[{"source_id":%q,"review_id":7,"id":%q,"media_id":42,"content_type":"image/jpeg","actual_bytes":%d,"actual_sha256":%q,"approved_version":0}]}`, f.store, uuid.New(), f.upload, len(f.body), digest)
	f.key = fmt.Sprintf("stores/%s/reviews/7/validated/%s/%s", f.store, f.upload, digest)
	return f
}

func (f exitFixture) stage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"reviews.json": f.json, "reviews.csv": f.csv} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMaterializeExitDeterministicPrivateMembers(t *testing.T) {
	f := newExitFixture()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/private/"+f.key || req.Header.Get("Authorization") == "" {
			t.Errorf("unexpected private request: %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, f.body)
	}))
	defer server.Close()
	objects := assetstore.R2{Endpoint: server.URL, Bucket: "private", AccessKeyID: "key", SecretAccessKey: "secret", HTTP: server.Client()}
	dir := f.stage(t)
	var first []byte
	for i := range 2 {
		var out bytes.Buffer
		if err := MaterializeExit(t.Context(), f.store, dir, objects, &out); err != nil {
			t.Fatal(err)
		}
		if i > 0 && !bytes.Equal(first, out.Bytes()) {
			t.Fatal("archive changed on retry")
		}
		first = out.Bytes()
	}
	z, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"reviews.json": f.json, "reviews.csv": f.csv, "media/" + f.upload.String(): f.body}
	for _, member := range z.File {
		r, err := member.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if expected, ok := want[member.Name]; err != nil || !ok || string(b) != expected {
			t.Fatalf("unexpected member %q, error %v", member.Name, err)
		}
		delete(want, member.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing members: %v", want)
	}
}

func TestMaterializeExitMetadataOnlyStillBindsStoreAndVersion(t *testing.T) {
	f := newExitFixture()
	before, _, _ := strings.Cut(f.json, `"media":[`)
	f.json = before + `"media":[]}`
	dir := f.stage(t)
	if err := MaterializeExit(t.Context(), f.store, dir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := MaterializeExit(t.Context(), uuid.New(), dir, nil, io.Discard); err == nil {
		t.Fatal("wrong store accepted")
	}
	f.json = strings.Replace(f.json, `"version":1`, `"version":2`, 1)
	if err := MaterializeExit(t.Context(), f.store, f.stage(t), nil, io.Discard); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestPrepareExitRestoreRequiresExactPrivateMedia(t *testing.T) {
	f := newExitFixture()
	media := "media/" + f.upload.String()
	for _, tc := range []struct {
		name  string
		store uuid.UUID
		names []string
		body  string
	}{
		{"wrong store", uuid.New(), []string{media}, f.body},
		{"missing bytes", f.store, nil, ""},
		{"wrong size", f.store, []string{media}, f.body + "x"},
		{"valid zip CRC but wrong sha256", f.store, []string{media}, strings.ToUpper(f.body)},
		{"extra bytes", f.store, []string{media, "other"}, f.body},
		{"duplicate", f.store, []string{media, media}, f.body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			add := func(name, body string) {
				t.Helper()
				w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = io.WriteString(w, body); err != nil {
					t.Fatal(err)
				}
			}
			add("reviews.json", f.json)
			add("reviews.csv", f.csv)
			for _, name := range tc.names {
				add(name, tc.body)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), "reviews.zip")
			if err := os.WriteFile(p, b.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if err := PrepareExitRestore(t.Context(), tc.store, p, t.TempDir(), t.TempDir()); err == nil {
				t.Fatal("accepted invalid media generation")
			}
		})
	}
}

func TestMaterializeExitRejectsIncompleteStage(t *testing.T) {
	f := newExitFixture()
	f.json = strings.Replace(f.json, `"receipts":[],`, "", 1)
	open := exitOpenFunc(func(context.Context, string) (io.ReadCloser, int64, error) {
		t.Fatal("incomplete stage reached private storage")
		return nil, 0, nil
	})
	if err := MaterializeExit(t.Context(), f.store, f.stage(t), open, io.Discard); err == nil {
		t.Fatal("missing stage section accepted")
	}
}

type exitTestBody struct {
	*strings.Reader
	closed   bool
	closeErr error
}

func (b *exitTestBody) Close() error {
	b.closed = true
	return b.closeErr
}

func TestMaterializeExitChecksPrivateObjectAndClosesBody(t *testing.T) {
	f := newExitFixture()
	dir := f.stage(t)
	for _, tc := range []struct {
		name, body        string
		size              int64
		openErr, closeErr error
		wantRead          int
	}{
		{"missing", "", -1, os.ErrNotExist, nil, 0},
		{"declared size mismatch", f.body, 1, nil, nil, 0},
		{"short", f.body[:1], -1, nil, nil, 1},
		{"overlong bounded read", f.body + strings.Repeat("x", 100000), int64(len(f.body)), nil, nil, len(f.body) + 1},
		{"same length wrong hash", strings.ToUpper(f.body), -1, nil, nil, len(f.body)},
		{"close failure", f.body, -1, nil, errors.New("close"), len(f.body)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &exitTestBody{Reader: strings.NewReader(tc.body), closeErr: tc.closeErr}
			open := exitOpenFunc(func(context.Context, string) (io.ReadCloser, int64, error) {
				if tc.openErr != nil {
					return nil, 0, tc.openErr
				}
				return b, tc.size, nil
			})
			if err := MaterializeExit(t.Context(), f.store, dir, open, io.Discard); err == nil {
				t.Fatal("accepted missing or inconsistent private media")
			}
			if read := len(tc.body) - b.Len(); read != tc.wantRead || b.closed != (tc.openErr == nil) {
				t.Fatalf("read %d bytes; closed %t", read, b.closed)
			}
		})
	}
}

func TestMaterializeExitRejectsInvalidReceiptBeforeGET(t *testing.T) {
	f := newExitFixture()
	before, row, _ := strings.Cut(f.json, `"media":[`)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(f.body)))
	for name, invalid := range map[string]string{
		"missing media ID":         strings.Replace(row, `"media_id":42,`, "", 1),
		"missing approved version": strings.Replace(row, `,"approved_version":0`, "", 1),
		"invalid upload ID":        strings.Replace(row, f.upload.String(), "../../other", 1),
		"unknown MIME":             strings.Replace(row, "image/jpeg", "text/html", 1),
		"noncanonical digest":      strings.Replace(row, digest, strings.ToUpper(digest), 1),
	} {
		t.Run(name, func(t *testing.T) {
			bad := f
			bad.json = before + `"media":[` + invalid
			open := exitOpenFunc(func(context.Context, string) (io.ReadCloser, int64, error) {
				t.Fatal("invalid receipt reached private storage")
				return nil, 0, nil
			})
			if err := MaterializeExit(t.Context(), f.store, bad.stage(t), open, io.Discard); err == nil {
				t.Fatal("invalid receipt accepted")
			}
		})
	}
}
