package bootstrap

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

func TestPublishedFormDefinitionOnStorefrontPort(t *testing.T) {
	db := pgtest.Pool(t)
	seedStore(t, db, "forms.test", "Forms")
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.forms(id,title,handle,status,fields,create_key,create_digest) VALUES(7,'Inquiry','inquiry','active','[]','inquiry','test')`); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development"}, Logger: slog.Default(), DB: db, Now: time.Now, SealingKey: key}
	r := httptest.NewRequest(http.MethodGet, "http://Forms.test:8080/api/storefront/v1/forms/7", nil)
	w := httptest.NewRecorder()
	NewRouter(sc, NewModules(sc)).ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"title":"Inquiry"`) {
		t.Fatalf("definition: %d %s", w.Code, w.Body.String())
	}
}
