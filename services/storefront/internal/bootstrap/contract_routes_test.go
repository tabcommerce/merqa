package bootstrap

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"gopkg.in/yaml.v2"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

// K-09: the Storefront API contract is written by hand; the routes the
// service registers and the paths and methods it names must agree.
func TestStorefrontRoutesMatchContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../packages/contracts/openapi/storefront-api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]interface{} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	contract := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			switch method {
			case "get", "head", "post", "put", "patch", "delete":
				contract[strings.ToUpper(method)+" "+path] = true
			}
		}
	}

	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", AssetsBaseURL: "https://assets.test", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test"},
		DB: pgtest.Pool(t), SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	router := NewRouter(sc, NewModules(sc))
	registered := map[string]bool{}
	err = chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(strings.ReplaceAll(route, "/*/", "/"), "/*")
		// Public collectors share /__merqa/ with internal scripts.
		if strings.HasPrefix(route, "/api/storefront/") || strings.HasPrefix(route, "/__merqa/unsubscribe/") ||
			strings.HasPrefix(route, "/__merqa/challenge/{") || route == "/__merqa/consent-count" || route == "/__merqa/consent-keep" || route == "/__merqa/consent-withdraw" || route == "/__merqa/marketing" {
			registered[method+" "+route] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(registered) < 40 {
		t.Fatalf("found only %d Storefront API routes", len(registered))
	}
	var undocumented, missing []string
	for op := range registered {
		if !contract[op] {
			undocumented = append(undocumented, op)
		}
	}
	for op := range contract {
		if !registered[op] {
			missing = append(missing, op)
		}
	}
	sort.Strings(undocumented)
	sort.Strings(missing)
	if len(undocumented) > 0 || len(missing) > 0 {
		t.Fatalf("routes not in the contract: %v\ncontract operations without a route: %v", undocumented, missing)
	}
}
