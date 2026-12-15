package bootstrap

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// N-1: the Admin console loads a local-volume upload from its own host at the address the library
// stored. The Admin router answers it in a member's session only.
func TestAdminRouterServesUploadsInTheSession(t *testing.T) {
	db := pgtest.PristinePool(t)
	key, _ := sealedbox.GenerateKey()
	w := storeFixtureWithServiceContext(t, &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), SealingKey: key,
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", AssetsDir: t.TempDir()}})
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	id, err := w.m.Media.Upload(t.Context(), w.store, "product-1.png", "image/png", "n1", img.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var href string
	if err = db.QueryRow(t.Context(), "SELECT url FROM commerce.media_files WHERE id=$1", id).Scan(&href); err != nil {
		t.Fatal(err)
	}
	if got := w.admin("GET", href, ""); got.Code != http.StatusOK || got.Header().Get("Content-Type") != "image/png" || !bytes.Equal(got.Body.Bytes(), img.Bytes()) {
		t.Fatalf("member: %d %v", got.Code, got.Header())
	}
	if got := w.adminAs("", w.store, "GET", href, ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", got.Code)
	}
	// A storefront script on a sibling host carries the cookie too; it stays anonymous.
	req := httptest.NewRequest("GET", href, nil)
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: w.session.Token})
	req.Header.Set("Sec-Fetch-Site", "same-site")
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("same-site: %d", rec.Code)
	}
}

// R1: Resend posts its events server to server, with no session and no Origin; the router hands them to
// the webhook, which refuses them while no signing secret is saved. The list itself is Admin-only.
func TestResendWebhookIsMountedWithoutTheSession(t *testing.T) {
	db := pgtest.PristinePool(t)
	key, _ := sealedbox.GenerateKey()
	w := storeFixtureWithServiceContext(t, &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), SealingKey: key,
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", AssetsDir: t.TempDir()}})
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/hooks/resend", bytes.NewReader([]byte(`{"type":"email.bounced"}`))))
	if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("webhook without a secret: %d %v", rec.Code, rec.Header())
	}
	if got := w.admin("GET", "/api/v1/notifications/email-feedback", ""); got.Code != http.StatusOK || !bytes.Contains(got.Body.Bytes(), []byte(`"webhook_path":"/api/hooks/resend"`)) {
		t.Fatalf("member: %d %s", got.Code, got.Body)
	}
	if got := w.adminAs("", w.store, "GET", "/api/v1/notifications/email-feedback", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", got.Code)
	}
}
