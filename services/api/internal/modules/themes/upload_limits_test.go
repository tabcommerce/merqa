package themes

import (
	"archive/zip"
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/themeproto"
)

// Exercise both public service entry points at the actual byte and file
// ceilings, with distinct hashes and the filesystem object backend.
func TestMaximumThemeImportAndCommit(t *testing.T) {
	s := catalogTestService(t)
	store := pgtest.Store(t, s.deps.DB)
	files := officialFixture("maximal")
	initial := len(files)
	const name = "assets/bulk-%04d.css"
	for i := initial; i < themeproto.MaxFiles; i++ {
		files[fmt.Sprintf(name, i)] = []byte(fmt.Sprintf("/*%04d*/", i))
	}
	archive := func() []byte {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for path, body := range files {
			f, err := w.CreateHeader(&zip.FileHeader{Name: path, Method: zip.Store})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	// ZIP Store adds a fixed header per path. Spread the exact remaining
	// capacity across the assets so each file stays inside its own limit.
	padding := themedev.MaxZIPBytes - len(archive())
	count := len(files) - initial
	pad := bytes.Repeat([]byte(" "), padding/count+1)
	for i := 0; i < count; i++ {
		path := fmt.Sprintf(name, i+initial)
		n := padding / count
		if i < padding%count {
			n++
		}
		files[path] = append(files[path], pad[:n]...)
	}
	raw := archive()
	if len(raw) != themedev.MaxZIPBytes {
		t.Fatalf("ZIP bytes: %d", len(raw))
	}
	start := time.Now()
	if _, err := s.ImportZIP(t.Context(), store, uuid.New(), "Maximum ZIP", raw); err != nil {
		t.Fatal(err)
	}
	t.Logf("ZIP import: %d files, %d archive bytes, %s", len(files), len(raw), time.Since(start))
	// The CLI limit counts uncompressed bodies, without archive headers.
	total := 0
	for _, b := range files {
		total += len(b)
	}
	for i := 0; total < themedev.MaxBytes; i++ {
		path := fmt.Sprintf(name, i+initial)
		n := min(1024, themedev.MaxBytes-total)
		files[path] = append(files[path], pad[:n]...)
		total += n
	}
	req := PrepareUpload{OperationID: uuid.New(), UnpublishedName: "Maximum CLI", Files: uploadManifest(t, files), Runtime: themedev.LocalRuntime()}
	var err error
	req.Digest, err = themedev.Digest(req.Files)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.PrepareUpload(t.Context(), store, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range u.Missing {
		if err := s.UploadBlob(t.Context(), store, req.OperationID, f.SHA256, files[f.Path]); err != nil {
			t.Fatal(err)
		}
	}
	start = time.Now()
	result, err := s.CommitUpload(t.Context(), store, req.OperationID)
	if err != nil || result.State != "committed" {
		t.Fatalf("CLI commit: %s, %v", result.State, err)
	}
	t.Logf("CLI commit: %d files, %d bytes, %s", len(files), total, time.Since(start))
}
