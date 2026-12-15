package customerevents_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"gopkg.in/yaml.v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/customerevents"
	"tabcommerce.io/api/internal/integrations/meta"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/customerevents"
	"tabcommerce.io/platform/metagraph/metagraphtest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestConversionRoutesAreStoreScopedAndCapabilityChecked(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	fake := metagraphtest.New()
	defer fake.Close()
	key, _ := sealedbox.GenerateKey()
	r := chi.NewRouter()
	role := "owner"
	r.Use(identity.Middleware(func(ctx context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{UserID: user, Role: role}
		if token == store.String() {
			a.StoreID = store
		}
		return a, nil
	}, false))
	customerevents.NewHandler(module.New(module.Deps{DB: db, Key: key, Meta: &meta.Client{HTTP: fake.HTTP()}})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	call := func(method, body string, id uuid.UUID, want int) {
		req := httptest.NewRequest(method, "/api/v1/customer-events/meta", strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: id.String()})
		req.Header.Set(identity.StoreHeader, id.String())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: %d %s; want %d", method, rec.Code, rec.Body.String(), want)
		}
	}
	call("GET", "", store, 200)
	call("GET", "", uuid.New(), 403)
	call("PUT", `{"pixel_id":"bad","access_token":"tok","enabled":true}`, store, 422)
	call("PUT", `{"pixel_id":"123","access_token":"bad","enabled":true}`, store, 422)
	fake.Datasets["123"] = "ok"
	call("PUT", `{"pixel_id":"123","access_token":"ok","enabled":true,"funnel_events":[]}`, store, 204)
	call("PUT", `{"pixel_id":"123","enabled":true,"funnel_events":["Other"]}`, store, 422)
	call("PUT", `{"pixel_id":"123","enabled":true,"funnel_events":[],"reset_funnel_events":true}`, store, 422)
	role = "staff"
	call("DELETE", "", store, 403)
}

func TestConversionRoutesMatchExportedOpenAPI(t *testing.T) {
	const path = "/api/v1/customer-events/meta"
	api := openapi.NewAPI(chi.NewRouter(), "development", slog.New(slog.DiscardHandler))
	customerevents.NewHandler(nil).Register(api)
	generated, err := api.OpenAPI().YAML()
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile("../../../../../../packages/contracts/openapi/admin-api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	type spec struct {
		Paths      map[string]map[string]any
		Components struct{ Schemas map[string]any }
	}
	var registered, exported spec
	if err := yaml.Unmarshal(generated, &registered); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(committed, &exported); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"get", "put", "delete"} {
		if registered.Paths[path][method] == nil || exported.Paths[path][method] == nil {
			t.Errorf("%s %s missing from registered routes or exported contract", method, path)
		}
	}
	if !reflect.DeepEqual(registered.Paths[path], exported.Paths[path]) {
		t.Errorf("exported operations for %s differ from route registration", path)
	}
	for _, name := range []string{"ConversionInput", "EnvelopeConversionStatus", "ConversionStatus", "HumaErrorEnvelope"} {
		if registered.Components.Schemas[name] == nil || !reflect.DeepEqual(registered.Components.Schemas[name], exported.Components.Schemas[name]) {
			t.Errorf("exported schema %s differs from route registration", name)
		}
	}
}

// The Conversions API contract at its Customer events address: the sealed token is never
// returned, the funnel override and its reset work, the store scope holds and the old
// channel address is gone.
func TestMetaConversionsAtCustomerEvents(t *testing.T) {
	const path = "/api/v1/customer-events/meta"
	rt, db := newRoutes(t)
	const token = "merchant-private-token"
	rt.fake.Datasets["123"] = token
	status := func() (string, map[string]any) {
		t.Helper()
		code, body := rt.call("GET", path, "", rt.store)
		if code != 200 {
			t.Fatalf("read: %d %s", code, body)
		}
		var out struct{ Data map[string]any }
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return body, out.Data
	}
	if _, st := status(); st["configured"] != false {
		t.Fatalf("unconfigured store: %v", st)
	}
	if code, body := rt.call("PUT", path, `{"pixel_id":"123","access_token":"`+token+`","enabled":true,"funnel_events":["ViewContent"]}`, rt.store); code != 204 {
		t.Fatalf("save: %d %s", code, body)
	}
	body, st := status()
	if strings.Contains(body, token) || st["configured"] != true || st["state"] != "active" || len(st["effective_funnel_events"].([]any)) != 1 || st["funnel_events"] == nil {
		t.Fatalf("after save: %s", body)
	}
	var sealed []byte
	if err := db.QueryRow(context.Background(), `SELECT sealed_token FROM meta_conversion_settings WHERE true`).Scan(&sealed); err != nil || strings.Contains(string(sealed), token) {
		t.Fatalf("token stored unsealed: %v", err)
	}
	if code, body := rt.call("PUT", path, `{"pixel_id":"123","enabled":true,"reset_funnel_events":true}`, rt.store); code != 204 {
		t.Fatalf("reset: %d %s", code, body)
	}
	if _, st = status(); st["funnel_events"] != nil || len(st["effective_funnel_events"].([]any)) != 4 {
		t.Fatalf("after reset: %v", st)
	}
	if code, _ := rt.call("GET", path, "", uuid.New()); code != 403 {
		t.Fatalf("another store: %d", code)
	}
	if code, _ := rt.call("GET", "/api/v1/channels/meta/conversions", "", rt.store); code != 404 {
		t.Fatalf("old path still served: %d", code)
	}
	if code, body := rt.call("DELETE", path, "", rt.store); code != 204 {
		t.Fatalf("remove: %d %s", code, body)
	}
	if _, st = status(); st["configured"] != false {
		t.Fatalf("after remove: %v", st)
	}
}
