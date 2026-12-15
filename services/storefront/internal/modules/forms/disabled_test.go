package forms_test

import (
	"context"

	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	routes "tabcommerce.io/storefront/internal/http/routes/forms"
	"tabcommerce.io/storefront/internal/modules/forms"
)

func TestRetiredCollectionCannotAcceptSubmissions(t *testing.T) {
	router := chi.NewRouter()
	service := forms.New(forms.Deps{Host: func(context.Context, string) (uuid.UUID, error) { return uuid.Nil, nil }})
	routes.Register(router, service, nil, true, "")
	for _, path := range []string{"app-data/forms/submissions"} {
		req := httptest.NewRequest(http.MethodPost, "https://shop.test/api/storefront/v1/forms/"+path, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}
