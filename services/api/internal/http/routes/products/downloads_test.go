package products

import (
	"archive/zip"
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
)

func TestDigitalUpload(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, Audit: discoveryAudit{}})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	key := uuid.NewString()
	send := func(blob []byte, want int, scope string) {
		t.Helper()
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		part, _ := form.CreateFormFile("file", "guide.zip")
		part.Write(blob)
		form.Close()
		ctx := identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff", Permissions: []string{scope}})
		req := httptest.NewRequest("POST", "/api/v1/products/digital-files", &b).WithContext(ctx)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("X-Merqa-Idempotency-Key", key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
	}
	send(nil, 403, "products.read")
	send([]byte("fake ZIP"), 422, "products.write")
	send(make([]byte, (32<<20)+1), 413, "products.write")
	var z bytes.Buffer
	a := zip.NewWriter(&z)
	f, _ := a.Create("file.txt")
	f.Write([]byte("hi"))
	a.Close()
	send(z.Bytes(), 201, "products.write")
	send(z.Bytes(), 201, "products.write")
}
