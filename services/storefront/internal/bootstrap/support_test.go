package bootstrap

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

func TestStorefrontSupport(t *testing.T) {
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	for _, name := range []string{"MERQA_MANAGED_MEDIA", "SUPPORT_S3_ENDPOINT", "SUPPORT_S3_REGION", "SUPPORT_S3_BUCKET", "SUPPORT_S3_ACCESS_KEY_ID", "SUPPORT_S3_SECRET_ACCESS_KEY"} {
		t.Setenv(name, "")
	}
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "INSERT INTO domains(host,kind,is_primary) VALUES ('shop.test','custom',true)"); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", Secure: true, AssetsDir: t.TempDir()}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	modules := NewModules(sc)
	router := NewRouter(sc, modules)
	const shop = "https://shop.test"
	const path = "/api/storefront/v1/support"
	request := func(method, host, suffix, origin string, cookie *http.Cookie, body, mime string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, host+path+suffix, strings.NewReader(body))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if mime != "" {
			r.Header.Set("Content-Type", mime)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status %d, want %d: %.256s", method, suffix, w.Code, status, w.Body.String())
		}
		return w
	}
	visit := func() *http.Cookie {
		t.Helper()
		w := request("GET", shop, "", "", nil, "", "", 200)
		for _, c := range w.Result().Cookies() {
			if c.Name == "__Host-merqa_support" && len(c.Value) >= 32 && c.HttpOnly && c.Path == "/" && c.Domain == "" && c.Secure && c.SameSite == http.SameSiteStrictMode && strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				return c
			}
		}
		t.Fatal("missing private visitor cookie")
		return nil
	}
	request("GET", shop, "", "", nil, "", "", 404)
	owner := uuid.New()
	setVisitorAccess := func(enabled bool, version int64, key string) {
		t.Helper()
		_, err := modules.Support.UpdateSettings(t.Context(), owner, support.SettingsCommand{
			Enabled: enabled, ExpectedVersion: version, IdempotencyKey: key,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	setVisitorAccess(true, 0, "open")
	guest, other := visit(), visit()
	const message = `{"text":"Private order question","idempotency_key":"retry-1"}`
	const jsonType = "application/json"
	request("POST", shop, "", shop, nil, message, jsonType, 403)
	request("POST", shop, "", "https://bad.test", guest, message, jsonType, 403)
	request("POST", shop, "", "", guest, message, jsonType, 403)
	request("GET", "https://unknown.test", "", "", guest, "", "", 404)
	request("POST", shop, "", shop, guest, message, jsonType, 200)
	request("POST", shop, "", shop, guest, message, jsonType, 200)
	request("POST", shop, "", shop, guest, strings.Replace(message, "Private", "Another", 1), jsonType, 409)
	got := request("GET", shop, "", "", guest, "", "", 200).Body.String()
	if strings.Count(got, "Private order question") != 1 || strings.Contains(got, "conversation") || strings.Contains(got, guest.Value) {
		t.Fatalf("unexpected visitor transcript: %s", got)
	}
	if strings.Contains(request("GET", shop, "", "", other, "", "", 200).Body.String(), "Private") || strings.Contains(request("GET", shop, "?after=1", "", guest, "", "", 200).Body.String(), "Private") {
		t.Fatal("wrong visitor or page")
	}

	request("GET", shop, "?after=-1", "", guest, "", "", 400)
	request("POST", shop, "", shop, guest, `{"action":"takeover","text":"hello","idempotency_key":"inject"}`, jsonType, 400)
	request("POST", shop, "", shop, guest, strings.Repeat("z", 65537), jsonType, 413)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	upload := func(blob []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		if err := writer.WriteField("idempotency_key", "upload-1"); err != nil {
			t.Fatal(err)
		}
		part, err := writer.CreateFormFile("file", "photo.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(blob); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return request("POST", shop, "", shop, guest, form.String(), writer.FormDataContentType(), status)
	}
	upload([]byte("<script>"), 400)
	upload(make([]byte, 5<<20+1), 413)
	sent := upload(append(picture.Bytes(), []byte("trailing")...), 200)
	var posted struct {
		Data struct {
			Messages []struct{ File struct{ ID string } }
		}
	}
	if err := json.Unmarshal(sent.Body.Bytes(), &posted); err != nil || len(posted.Data.Messages) != 1 || posted.Data.Messages[0].File.ID == "" {
		t.Fatalf("upload %v %s", err, sent.Body)
	}
	filePath := "/files/" + posted.Data.Messages[0].File.ID
	request("GET", shop, filePath, "", nil, "", "", 403)
	request("GET", shop, filePath, "", other, "", "", 404)
	download := request("GET", shop, filePath, "", guest, "", "", 200)
	if download.Header().Get("Content-Type") != "image/png" || download.Header().Get("Content-Disposition") != "attachment" || download.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(download.Body.Bytes(), picture.Bytes()) {
		t.Fatal("unsafe download")
	}
	setVisitorAccess(false, 1, "close")
	request("GET", shop, "", "", guest, "", "", 404)
	request("POST", shop, "", shop, guest, message, jsonType, 404)
	request("GET", shop, filePath, "", guest, "", "", 404)
	request("DELETE", shop, "", "https://bad.test", guest, "", "", 403)
	removed := request("DELETE", shop, "", shop, guest, "", "", 204)
	if !strings.Contains(removed.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatal("visitor credential retained")
	}
	setVisitorAccess(true, 2, "reopen")
	if strings.Contains(request("GET", shop, "", "", guest, "", "", 200).Body.String(), "Private") {
		t.Fatal("erased transcript still readable")
	}

	request("GET", shop, filePath, "", guest, "", "", 404)
	var limited bool
	for range 21 {
		req := httptest.NewRequest("POST", shop+path, strings.NewReader("bad json"))
		req.Header.Set("Origin", shop)
		req.Header.Set("Content-Type", jsonType)
		req.AddCookie(other)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == 429 && w.Header().Get("Retry-After") != "" {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("missing write limit")
	}
	if _, err := db.Exec(t.Context(), "UPDATE stores SET password_enabled=true,password='fixture' WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	request("GET", shop, "", "", other, "", "", 401)
}
