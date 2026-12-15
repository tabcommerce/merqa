package bootstrap

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
)

func TestLazyRouterConcurrentFirstRequests(t *testing.T) {
	sc := &svc.ServiceContext{DB: pgtest.PristinePool(t), Now: time.Now, Logger: slog.Default(), Config: svc.Config{Environment: "production", PreviewOrigin: "https://{token}.preview.test", FeedsPublicOrigin: "https://feeds.test", AdminOrigin: "https://admin.test"}}
	var builds atomic.Int32
	old := composition.Configure
	defer func() { composition.Configure = old }()
	composition.Configure = append(old, func(*svc.ServiceContext, *modules.Options) { builds.Add(1) })
	h := newRouter(sc)
	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest("GET", "/api/v1/health", nil))
	if health.Code != 200 || builds.Load() != 0 {
		t.Fatalf("health %d, built modules %d times", health.Code, builds.Load())
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, tc := range []struct {
		method, path string
		code         int
		body, cache  string
	}{
		{"POST", "/api/hooks/resend", 404, "", "no-store"},
		{"GET", "/.well-known/oauth-authorization-server", 200, "https://admin.test/api/oauth/token", ""},
		{"POST", "/api/oauth/token", 400, "invalid_request", ""},
		{"GET", "/api/public/v1/products", 401, `"error"`, ""},
		{"GET", "/api/public/openapi.json", 200, `"integrationToken"`, ""},
		{"GET", "https://feeds.test/f/bad/items", 404, "", "private, no-cache"},
		{"GET", "/api/v1/stores", 401, `"error"`, ""},
		{"POST", "/api/v1/account/sign-in", 422, `"details"`, ""},
	} {
		wg.Go(func() {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			<-start
			h.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) || tc.cache != "" && w.Header().Get("Cache-Control") != tc.cache {
				t.Errorf("%s: %d %v %.180s", tc.path, w.Code, w.Header(), w.Body.String())
			}
		})
	}
	close(start)
	wg.Wait()
	if builds.Load() != 1 {
		t.Fatalf("built modules %d times", builds.Load())
	}
}

func TestLazyAssemblyFailureIsLoggedAndStable(t *testing.T) {
	var log strings.Builder
	builds := 0
	h := lazyHandler(slog.New(slog.NewTextHandler(&log, nil)), func() http.Handler { builds++; panic("registration failed") })
	for range 2 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 500 || !strings.Contains(w.Body.String(), `"internal_server_error"`) || strings.Contains(w.Body.String(), "registration failed") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if builds != 1 || !strings.Contains(log.String(), "registration failed") {
		t.Fatalf("builds %d log %s", builds, log.String())
	}
}

type registrationCounter struct{ atomic.Int32 }

func (c *registrationCounter) Register(huma.API) { c.Add(1) }

func TestProductionDefersUnrelatedAdminRoutes(t *testing.T) {
	sc := &svc.ServiceContext{DB: pgtest.PristinePool(t), Now: time.Now, Logger: slog.Default(), Config: svc.Config{Environment: "production", AdminOrigin: "https://admin.test", PreviewOrigin: "https://{token}.preview.test"}}
	var counter registrationCounter
	old := composition.Routes
	defer func() { composition.Routes = old }()
	composition.Routes = append(old, func(*svc.ServiceContext, *modules.Services) routes.Extension { return &counter })
	h := newRouter(sc)
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/api/public/v1/products", "/api/v1/stores", "/api/v1/files", "/api/v1/products", "/api/v1/orders", "/api/v1/fonts", "/api/v1/integrations", "/api/v1/reviews", "/api/v1/team", "/api/v1/team"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		want := int32(0)
		if path == "/api/v1/team" {
			want = 1
		}
		if counter.Load() != want {
			t.Fatalf("%s registered extensions %d times", path, counter.Load())
		}
		if w.Code != 401 && !(path == "/.well-known/oauth-authorization-server" && w.Code == 200) {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
}

// Every path must be reachable in the production group selected by its
// first segment, with the same operations, inputs and responses as the export.
func TestAdminGroupsCoverFullRegistry(t *testing.T) {
	registry := DocumentationRegistry()
	api := func() huma.API { return openapi.NewAPI(chi.NewRouter(), "production", slog.Default()) }
	full := api()
	registry.Register(full)
	// Huma numbers same-name schemas by registration order. Resolve local
	// names to a common ID by Go type before comparing operations.
	const prefix = "#/components/schemas/"
	ids := map[reflect.Type]int{}
	normalize := func(api huma.API) *strings.Replacer {
		schemas := api.OpenAPI().Components.Schemas
		var refs []string
		for name := range schemas.Map() {
			typ := schemas.TypeFromRef(prefix + name)
			if typ == nil {
				t.Fatalf("missing type for %s", name)
			}
			if ids[typ] == 0 {
				ids[typ] = len(ids) + 1
			}
			refs = append(refs, prefix+name+"\"", prefix+strconv.Itoa(ids[typ])+"\"")
		}
		return strings.NewReplacer(refs...)
	}
	exported := normalize(full)
	groups := registry.Groups()
	owners := map[string]int{}
	for i, g := range groups {
		for _, root := range g.Roots {
			if _, ok := owners[root]; ok {
				t.Fatalf("shared route root %q", root)
			}
			owners[root] = i
		}
	}
	seen := map[string]bool{}
	for i, g := range groups {
		partial := api()
		registry.RegisterGroup(partial, g)
		runtimeNames := normalize(partial)
		for path, item := range partial.OpenAPI().Paths {
			root, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/v1/"), "/")
			owner, known := owners[root]
			if !strings.HasPrefix(path, "/api/v1/") || known && owner != i || !known && len(g.Roots) != 0 || seen[path] {
				t.Errorf("unreachable or duplicate path %s", path)
			}
			seen[path] = true
			actual, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := json.Marshal(full.OpenAPI().Paths[path])
			if err != nil {
				t.Fatal(err)
			}
			if runtimeNames.Replace(string(actual)) != exported.Replace(string(expected)) {
				t.Errorf("operations differ on %s", path)
			}
		}
	}
	for path := range full.OpenAPI().Paths {
		if !seen[path] {
			t.Errorf("missing %s", path)
		}
	}
}
