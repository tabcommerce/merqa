package customers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/platform/pgtest"
)

type recorder struct{ actions []string }

func (r *recorder) Record(_ context.Context, _ audit.Actor, w audit.Write, _ error) {
	r.actions = append(r.actions, w.Action)
}

// The customer routes answer from the store's own rows: validation is refused before any read, and a
// customer written by Storefront is listed, annotated and filtered by tag over HTTP.
func TestCustomerRoutesAreNative(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ids, err := module.NewIDs(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	log := &recorder{}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, IDs: ids, Audit: log})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		method, path, body string
		auth               bool
		status             int
	}{
		{"GET", "/api/v1/customers/workspace", "", false, 401},
		{"GET", "/api/v1/customers/workspace?consent=unsubscribed", "", true, 200},
		{"GET", "/api/v1/customers/workspace?consent=invented", "", true, 422},
		{"PUT", "/api/v1/customers/YUBiLmNvbQ/profile", `{"expected_version":"bad","profile":{}}`, true, 422},
		{"POST", "/api/v1/customers/bulk-tags", `{"customers":[],"add":[],"remove":[]}`, true, 422},
		{"POST", "/api/v1/customers/export", `{"ids":[]}`, true, 422},
		{"GET", "/api/v1/customers/YUBiLmNvbQ", "", true, 404},
	} {
		if w := call(tc.method, tc.path, tc.body, tc.auth); w.Code != tc.status {
			t.Errorf("%s %s: %d want %d: %s", tc.method, tc.path, w.Code, tc.status, w.Body.String())
		}
	}

	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.customers(email,first_name,last_name,phone,accepts_marketing,tags,metadata) VALUES('ada@example.test','Ada','L.','',false,'[]','{}')`); err != nil {
		t.Fatal(err)
	}
	id := ids.ID("ada@example.test")
	var got struct {
		Data struct {
			Version string   `json:"version"`
			Tags    []string `json:"tags"`
			Note    string   `json:"note"`
		} `json:"data"`
	}
	w := call("GET", "/api/v1/customers/"+id, "", true)
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || len(got.Data.Version) != 64 {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	stale := got.Data.Version
	w = call("PUT", "/api/v1/customers/"+id+"/annotations", `{"expected_version":"`+stale+`","note":"n","tags":[" VIP "]}`, true)
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || len(got.Data.Tags) != 1 || got.Data.Tags[0] != "vip" || got.Data.Note != "n" {
		t.Fatalf("annotate: %d %s", w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/v1/customers/"+id+"/annotations", `{"expected_version":"`+stale+`","note":"","tags":[]}`, true); w.Code != 409 || !strings.Contains(w.Body.String(), "edit_conflict") || !strings.Contains(w.Body.String(), got.Data.Version) {
		t.Fatalf("a stale version: %d %s", w.Code, w.Body.String())
	}
	if w := call("PUT", "/api/v1/customers/"+id+"/annotations", `{"expected_version":"`+got.Data.Version+`","note":"","tags":["`+strings.Repeat("x", 41)+`"]}`, true); w.Code != 422 || !strings.Contains(w.Body.String(), "tag_too_long") {
		t.Fatalf("a long tag: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "/api/v1/customers/workspace?tag=vip", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ada@example.test"`) {
		t.Fatalf("tag filter: %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "/api/v1/customers/workspace?tag=other", "", true); w.Code != 200 || strings.Contains(w.Body.String(), `"ada@example.test"`) {
		t.Fatalf("tag filter miss: %d %s", w.Code, w.Body.String())
	}
	// The applied write and the conflict are audited; the tag refused by validation never reached a write.
	if len(log.actions) != 2 || log.actions[0] != "customer.annotate" {
		t.Fatalf("audited writes: %v", log.actions)
	}
}
