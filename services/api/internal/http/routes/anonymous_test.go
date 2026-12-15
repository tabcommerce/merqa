package routes_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
)

// forgetfulRoute is a new operation whose handler forgets to check the
// session; the router must refuse it anyway.
type forgetfulRoute struct{}

func (forgetfulRoute) Register(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "testForgetfulOperation", Method: http.MethodGet, Path: "/api/v1/test-forgetful"},
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// Every Admin operation answers an anonymous request with 401 before its
// handler runs, unless routes.OperationAccess marks it public. The registry
// is the documentation one (no services), so a handler reached anonymously
// would panic and show up as a 500. Runs in both editions.
func TestEveryAdminOperationRefusesAnonymousRequests(t *testing.T) {
	registry := bootstrap.DocumentationRegistry()
	registry.Extensions = append(registry.Extensions, forgetfulRoute{})
	r := chi.NewRouter()
	r.Use(chimiddleware.Recoverer)
	api := openapi.NewAPI(r, "development", slog.New(slog.DiscardHandler))
	registry.Register(api)

	registered := map[string]bool{}
	checked := 0
	for path, item := range api.OpenAPI().Paths {
		for method, op := range map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PUT": item.Put, "PATCH": item.Patch, "DELETE": item.Delete} {
			if op == nil {
				continue
			}
			registered[op.OperationID] = true
			if routes.OperationAccess(op.OperationID) == routes.Public {
				continue
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(method, pathParam.ReplaceAllString(path, "1"), nil))
			checked++
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s (%s) answered an anonymous request with %d", method, path, op.OperationID, w.Code)
			}
		}
	}
	if !registered["testForgetfulOperation"] || checked < 100 {
		t.Fatalf("enumerated only %d operations", checked)
	}
	var stale []string
	for _, id := range routes.PublicOperations() {
		if !registered[id] {
			stale = append(stale, id)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("exemptions name no registered operation: %v", stale)
	}
}
