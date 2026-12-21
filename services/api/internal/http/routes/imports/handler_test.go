package imports_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/imports"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/imports"
	"tabcommerce.io/api/internal/modules/imports/sourcetest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type session struct {
	ID               string
	Revision         int64
	State            string
	AuthorizationURL string `json:"authorization_url"`
	Source           *struct{ ID, URL string }
	Job              *struct {
		ID, Kind, State string
		Report          *struct {
			Covered int64 `json:"covered_urls"`
		}
		ErrorClass string `json:"error_class"`
		Resources  []struct {
			Resource, State string
			Count           int64
		}
		Issues []struct {
			Code  string
			Count int64
		}
	}
	ExpiresAt *time.Time `json:"expires_at"`
}

// The Admin's whole path: open, pair, connect, preview to the end, end.
func TestMigrationSessionRoutes(t *testing.T) {
	db := pgtest.Pool(t)
	store, role, clock := pgtest.Store(t, db), "owner", time.Now()
	user := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')", user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user) })
	sealing, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	site := sourcetest.New(t, 150)
	router := chi.NewRouter()
	router.Use(identity.Middleware(func(ctx context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{UserID: user, Role: role}
		a.StoreID = store
		return a, nil
	}, false))
	imports.NewHandler(module.New(module.Deps{AdminOrigin: "https://admin.example", DB: db, Sealing: sealing, PrivateSources: true, Now: func() time.Time { return clock },
		SourceHTTP: &http.Client{Timeout: 400 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})).
		Register(openapi.NewAPI(router, "production", nil))

	const base = "/api/v1/imports/sessions"
	var lastBody string
	call := func(method, path, body string, want int) (session, string) {
		t.Helper()
		req := httptest.NewRequest(method, base+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: "token"})
		req.Header.Set(identity.StoreHeader, store.String())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		raw := rec.Body.String()
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, raw)
		}
		lastBody = raw
		var out struct {
			Data  session
			Error struct{ Code string }
		}
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatal(raw, err)
			}
		}
		for _, private := range []string{"sealed", "private_key", `"cursor"`, `"scan"`} {
			if strings.Contains(raw, private) {
				t.Fatalf("%s %s shows %s: %s", method, path, private, raw)
			}
		}
		return out.Data, out.Error.Code
	}
	refused := func(method, path, body string, status int, code string) {
		t.Helper()
		if _, got := call(method, path, body, status); got != code {
			t.Fatalf("%s %s: %q, want %q", method, path, got, code)
		}
	}
	revision := func(s session) string { return `{"revision":` + mustJSON(s.Revision) + `}` }

	call("GET", "/current", "", 200)
	if !strings.Contains(lastBody, `"data":null`) {
		t.Fatal(lastBody)
	}
	role = "staff"
	refused("POST", "", "", 403, "permission_denied")
	refused("GET", "/current", "", 403, "permission_denied")
	role = "owner"
	s, _ := call("POST", "", "", 201)
	if s.State != "pairing" || s.AuthorizationURL != "" || s.Source != nil || s.Job != nil || s.ExpiresAt == nil {
		t.Fatalf("opened: %+v", s)
	}
	refused("POST", "", "", 409, "import_session_in_use")
	path := "/" + s.ID
	connect := func(url string) string { return `{"revision":` + mustJSON(s.Revision) + `,"url":"` + url + `"}` }

	shopify := `{"revision":1,"url":"https://shop.myshopify.com.invalid","shopify":{"client_id":"example","client_secret":"secret-marker"}}`
	role = "staff"
	refused("PUT", path+"/source", shopify, 403, "permission_denied")
	role = "owner"
	refused("PUT", path+"/source", shopify, 422, "import_source_url_invalid")
	if strings.Contains(lastBody, "secret-marker") {
		t.Fatal("exposed Shopify secret")
	}
	call("PUT", path+"/source", strings.Replace(shopify, `"client_id":"example",`, "", 1), 422)
	if strings.Contains(lastBody, "secret-marker") {
		t.Fatal("invalid credentials exposed the client secret")
	}
	// Refusals keep their class and leave the session retryable.
	refused("PUT", path+"/source", connect("ftp://shop.example"), 422, "import_source_url_invalid")
	refused("POST", path+"/preview", revision(s), 409, "import_source_required")
	refused("PUT", "/"+uuid.NewString()+"/source", connect(site.URL), 404, "import_session_not_found")
	refused("PUT", "/not-a-uuid/source", connect(site.URL), 422, "unprocessable_entity")
	s, _ = call("PUT", path+"/source", connect(site.URL), 200)
	u, err := url.Parse(s.AuthorizationURL)
	if err != nil || s.State != "pairing" || u.Query().Get("scope") != "read" {
		t.Fatal("missing redirect")
	}
	callback := func(state string, want int) {
		req := httptest.NewRequest("POST", "/api/v1/imports/woo/callback", strings.NewReader(`{"user_id":"`+state+`","consumer_key":"ck_test","consumer_secret":"cs_test","key_permissions":"read","key_id":32}`))
		req.Header.Set("Content-Type", "application/json;charset=UTF-8")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), "cs_test") {
			t.Fatalf("callback: %d %s", rec.Code, rec.Body.String())
		}
	}
	callback("unrelated", 403)
	callback(u.Query().Get("user_id"), 200)
	callback(u.Query().Get("user_id"), 403)
	s, _ = call("GET", "/current", "", 200)
	if s.State != "connected" || s.Source == nil || s.Source.URL != site.URL || s.Revision != 3 || s.AuthorizationURL != "" {
		t.Fatalf("connected: %+v", s)
	}
	refused("POST", path+"/preview", `{"revision":1}`, 409, "import_session_conflict")

	s, _ = call("POST", path+"/preview", revision(s), 200)
	if s.Job == nil || s.Job.State != "running" || s.Job.Kind != "preview" || len(s.Job.Resources) != 8 || s.Job.Resources[0].State != "pending" {
		t.Fatalf("started: %+v", s.Job)
	}
	job := path + "/jobs/" + s.Job.ID
	refused("POST", path+"/preview", revision(s), 409, "import_job_state_conflict")
	refused("POST", job+"/resume", revision(s), 409, "import_job_state_conflict")
	s, _ = call("POST", job+"/advance", revision(s), 200)
	s, _ = call("POST", job+"/stop", revision(s), 200)
	if s.Job.State != "stopped" || s.Job.Resources[0].Count != sourcetest.Totals["terms"] {
		t.Fatalf("stopped: %+v", s.Job)
	}
	refused("POST", job+"/advance", revision(s), 409, "import_job_state_conflict")
	s, _ = call("POST", job+"/resume", revision(s), 200)
	for range 10 {
		if s.Job.State != "running" {
			break
		}
		s, _ = call("POST", job+"/advance", revision(s), 200)
	}
	read, _ := call("GET", "/current", "", 200)
	if read.Job.State != "completed" || read.Revision != s.Revision || len(read.Job.Issues) != 3 {
		t.Fatalf("completed: %+v", read.Job)
	}
	for _, r := range read.Job.Resources {
		want := sourcetest.Totals[r.Resource]
		if r.Resource == "customers" {
			want += 150
		}
		if r.Count != want || r.State != "completed" {
			t.Errorf("%s: %d %s, want %d", r.Resource, r.Count, r.State, want)
		}
	}

	s, _ = call("POST", path+"/write", revision(s), 200)
	if s.Job.State != "queued" || s.Job.Kind != "write" || s.Job.Report == nil {
		t.Fatalf("queued write: %+v", s.Job)
	}
	refused("POST", path+"/write", revision(s), 409, "import_job_state_conflict")
	s, _ = call("POST", path+"/jobs/"+s.Job.ID+"/stop", revision(s), 200)
	if s.Job.State != "cancelled" || s.Job.Report.Covered != 0 {
		t.Fatal(s.Job)
	}

	// An idle session answers 410 to commands and shows nothing of its pairing.
	clock = clock.Add(31 * 24 * time.Hour)
	if expired, _ := call("GET", "/current", "", 200); expired.State != "expired" || expired.AuthorizationURL != "" || expired.Source != nil || expired.Job != nil || expired.ExpiresAt != nil {
		t.Fatalf("expired: %+v", expired)
	}
	refused("POST", path+"/preview", revision(s), 410, "import_session_expired")
	call("DELETE", path, "", 204)
	call("DELETE", path, "", 204)
	call("GET", "/current", "", 200)
	if !strings.Contains(lastBody, `"data":null`) {
		t.Fatal(lastBody)
	}
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}
