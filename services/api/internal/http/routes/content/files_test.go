package content

import (
	"bytes"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"net/textproto"
	"os/exec"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/platform/pgtest"
)

func TestFilesUseVerifiedStoreAndValidateBeforeRelay(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.media_files(name,mime_type) SELECT 'Photo '||i,'image/png' FROM generate_series(1,30) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.media_files(name,mime_type) VALUES('Unrelated file','image/png'), ('Unrelated file','application/pdf')`); err != nil {
		t.Fatal(err)
	}
	service := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	for _, tc := range []struct {
		method, path, body string
		authenticated      bool
		status             int
	}{
		{"GET", "/api/v1/files?type=image&sort=name_asc&page=2", "", false, 401},
		{"GET", "/api/v1/files?type=image&sort=name_asc&page=2", "", true, 200},
		{"GET", "/api/v1/files?type=script", "", true, 422},
		{"GET", "/api/v1/files?page=0", "", true, 422},
		{"PATCH", "/api/v1/files/1", `{"name":"Guide","alt_text":""}`, true, 422},
		{"DELETE", "/api/v1/files/1", "", true, 422},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Merqa-Store", uuid.NewString())
		req.Header.Set("Content-Type", "application/json")
		if tc.authenticated {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if tc.status == 200 && (!strings.Contains(rec.Body.String(), "Photo ") || strings.Contains(rec.Body.String(), "Unrelated file")) {
			t.Fatal(rec.Body.String())
		}
		if rec.Code != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestMultipartFileUploadUsesSourceTypeAndIdempotencyKey(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	service := module.New(module.Deps{DB: pool, Library: &media.Library{DB: pool, Root: t.TempDir()}, Audit: audit.New(audit.Deps{DB: pool, Logger: slog.Default()})})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	// The production image supplies qpdf. Installations without its parser
	// reject PDFs before writing a file or allocating an ID.
	pdfStatus := 201
	wantRows := 1
	if _, err := exec.LookPath("qpdf"); err != nil {
		pdfStatus = 502
		wantRows = 0
	}
	for _, tc := range []struct {
		mime, key, body string
		status          int
	}{
		{"application/pdf", "file-1234567890123456", string(validPDF()), pdfStatus},
		{"application/pdf", "", "%PDF-1.4\n%%EOF", 422},
		{"text/html", "file-1234567890123456", "<html>bad</html>", 422},
		{"application/pdf", "file-1234567890123456", "", 422},
	} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="guide.pdf"`}, "Content-Type": {tc.mime}})
		_, _ = part.Write([]byte(tc.body))
		_ = writer.Close()
		req := httptest.NewRequest("POST", "/api/v1/files", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("X-Merqa-Idempotency-Key", tc.key)
		req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s with key %q: status=%d %s", tc.mime, tc.key, rec.Code, rec.Body.String())
		}
	}
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM commerce.media_files WHERE mime_type='application/pdf' AND filename='guide.pdf' AND idempotency_key='file-1234567890123456'`).Scan(&n); err != nil || n != wantRows {
		t.Fatalf("uploads %d: %v", n, err)
	}
}

func validPDF() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> >>",
	}
	offsets := make([]int, 0, len(objects))
	for i, object := range objects {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return buf.Bytes()
}
