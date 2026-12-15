package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/recovery"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestRecoveryRoutesAndAudit(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	source := nativesource.ID(store)
	email := "private-recovery@example.test"
	origin := "https://merqa.test"
	var auditData []string
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The store has no connection row: its carts and their recoveries sit under its own source.
	for _, buyer := range []string{email, "second@example.test"} {
		exec(`INSERT INTO commerce.checkout_cart_commits(source_id,session_hash,revision,generation,selection,quote_digest,quote,quote_expires,abandon_at)
 VALUES($1,sha256(convert_to($2,'UTF8')),1,1,jsonb_build_object('lines',jsonb_build_array(jsonb_build_object('key','a','id',10,'quantity',1)),'billing',jsonb_build_object('email',$2::text)),sha256('quote'),'{"currency":"USD","decimals":2,"total":1200,"items":1}',now()+interval '1 hour',now()+interval '1 hour')`, source, buyer)
		exec(`INSERT INTO commerce.recovery_generations(source_id,session_hash,email,lines,state,version,created_at,mutated_at,expires_at)
 SELECT $1,sha256(convert_to($2,'UTF8')),$2,'[{"id":10,"quantity":1}]','abandoned',2,now()-interval '65 minutes',now()-interval '65 minutes',now()+interval '29 days'
 WHERE NOT EXISTS (SELECT FROM commerce.recovery_generations WHERE source_id=$1 AND session_hash=sha256(convert_to($2,'UTF8')))`, source, buyer)
	}
	exec(`UPDATE commerce.recovery_generations SET state='abandoned' WHERE source_id=$1`, source)
	exec(`UPDATE commerce.checkout_cart_commits c SET recovery_id=g.id FROM commerce.recovery_generations g WHERE g.source_id=c.source_id AND g.session_hash=c.session_hash`)
	var id, version string
	if err := db.QueryRow(t.Context(), `SELECT commerce.recovery_resource_id(id)::text,version::text FROM commerce.recovery_generations WHERE source_id=$1 AND email=$2`, source, email).Scan(&id, &version); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/recoveries/" + id
	body := `{"expected_version":"` + version + `"}`
	service := module.New(module.Deps{StorefrontURL: func(_ context.Context, id uuid.UUID) (string, error) {
		if id != store {
			t.Fatal("unbound store")
		}
		return origin, nil
	}, Record: func(_ context.Context, a audit.Actor, w audit.Write, e error) {
		if a.StoreID != store {
			t.Error("audit store")
		}
		b, _ := json.Marshal(w)
		auditData = append(auditData, string(b)+fmt.Sprint(e))
	}})
	service.BindCommerce(db)
	router := chi.NewRouter()
	NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r = r.WithContext(identity.WithStore(r.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", path, "", false); w.Code != 401 {
		t.Fatal("unauthenticated", w.Code)
	}
	if w := call("POST", path+"/issue-link", "{}", true); w.Code != 422 || len(auditData) != 0 {
		t.Fatal("invalid write admitted", w.Code)
	}
	page := call("GET", "/api/v1/recoveries?page=2&per_page=1&state=abandoned", "", true)
	var list struct{ Data RecoveryPage }
	if err := json.Unmarshal(page.Body.Bytes(), &list); err != nil || page.Code != 200 || list.Data.Total != 2 || list.Data.Page != 2 || list.Data.PerPage != 1 || len(list.Data.Items) != 1 || page.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("pagination", page.Body.String(), err)
	}
	if w := call("GET", path, "", true); w.Code != 200 || !strings.Contains(w.Body.String(), email) || strings.Contains(w.Body.String(), "#token=") {
		t.Fatal("detail", w.Code, w.Body.String())
	}
	if w := call("GET", path, "", true); !strings.Contains(w.Body.String(), `"total":"12.00"`) || !strings.Contains(w.Body.String(), `"currency":"USD"`) {
		t.Fatal("the amount comes from the cart's quote summary", w.Body.String())
	}
	if w := call("GET", "/api/v1/recoveries", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":2,`) {
		t.Fatal("the default state filter lists every recovery", w.Code, w.Body.String())
	}
	if w := call("GET", "/api/v1/recoveries/1", "", true); w.Code != 404 {
		t.Fatal("unknown recovery", w.Code, w.Body.String())
	}
	issue := call("POST", path+"/issue-link", body, true)
	var issued struct{ Data RecoveryLink }
	if err := json.Unmarshal(issue.Body.Bytes(), &issued); err != nil || issue.Code != 200 || issue.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("issue", issue.Code, issue.Body.String(), err)
	}
	prefix := "https://merqa.test/checkouts/recover/" + id + "#token="
	secret, ok := strings.CutPrefix(issued.Data.URL, prefix)
	if !ok || len(secret) != 64 {
		t.Fatal("link does not belong to the configured storefront and record")
	}
	if w := call("POST", path+"/revoke-link", body, true); w.Code != 409 {
		t.Fatal("stale revoke", w.Code, w.Body.String())
	}
	if w := call("GET", path, "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"link_active":true`) || strings.Contains(w.Body.String(), secret) {
		t.Fatal("stale revoke changed the link or exposed its token")
	}
	origin = "https://merqa.test@unrelated.invalid"
	if w := call("POST", path+"/issue-link", body, true); w.Code != 503 || strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "unrelated.invalid") {
		t.Fatal("foreign recovery URL exposed", w.Code)
	}
	if len(auditData) != 3 || strings.Contains(strings.Join(auditData, ""), secret) || strings.Contains(strings.Join(auditData, ""), email) {
		t.Fatal("sensitive recovery audit", auditData)
	}

}

// TestLegacyKlaviyoRoutesAreGone: Klaviyo is the first-party App (klaviyo-app.md); the Admin's built-in
// Klaviyo settings and recovery follow-up operations no longer exist.
func TestLegacyKlaviyoRoutesAreGone(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{})).Register(api)
	for path, item := range api.OpenAPI().Paths {
		if strings.Contains(path, "klaviyo") || strings.Contains(path, "follow-up") {
			t.Errorf("legacy route still registered: %s", path)
		}
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op != nil && (strings.Contains(op.OperationID, "Klaviyo") || strings.Contains(op.OperationID, "Followup")) {
				t.Errorf("legacy operation still registered: %s", op.OperationID)
			}
		}
	}
	if len(api.OpenAPI().Paths) == 0 {
		t.Fatal("no recovery routes registered")
	}
}
