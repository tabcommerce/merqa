package developer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestDeveloperAuthorizationBoundary(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	// A verified user signs in on an instance without account mail.
	ac := accounts.New(accounts.Deps{DB: pool, Now: time.Now})
	addr := uuid.NewString() + "@example.test"
	hash, err := accounts.HashPassword("test-only-password")
	if err == nil {
		_, err = pool.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, addr, "CLI test", hash)
	}
	if err != nil {
		t.Fatal(err)
	}
	user, session, err := ac.SignIn(ctx, addr, "test-only-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	if _, err = pool.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	service := module.New(module.Deps{DB: pool, Now: func() time.Time { return now }})
	r := chi.NewRouter()
	r.Use(http.NewCrossOriginProtection().Handler)
	r.Use(identity.Middleware(ac.Resolve, false))
	api := humachi.New(r, huma.DefaultConfig("test", "1"))
	themeService := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := themeService.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	NewHandler(service, themeService, nil).WithStorefront(func(context.Context, uuid.UUID) (string, error) { return "https://shop.example.test", nil }).Register(api)
	account.NewHandler(ac, false).Register(api)
	call := func(method, path, body, bearer string, cookie bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session.Token})
			req.Header.Set(identity.StoreHeader, store.String())
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := call("POST", "/api/v1/developer/authorization", `{"device_name":"HTTP test","scopes":["theme.read"]}`, "", false)
	if w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var a struct {
		Data module.Attempt `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	w = call("POST", "/api/v1/developer/inspect", `{"user_code":"`+a.Data.UserCode+`"}`, "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), a.Data.DeviceCode) || !strings.Contains(w.Body.String(), "HTTP test") {
		t.Fatalf("browser approval detail: %d %s", w.Code, w.Body)
	}
	decision := `{"user_code":"` + a.Data.UserCode + `","approve":true}`
	if w = call("POST", "/api/v1/developer/decision", decision, a.Data.DeviceCode, false); w.Code != 401 {
		t.Fatalf("device secret must not approve: %d %s", w.Code, w.Body)
	}
	if w = call("POST", "/api/v1/developer/decision", decision, "", true); w.Code != 204 {
		t.Fatalf("browser approve: %d %s", w.Code, w.Body)
	}
	// Denying a pending attempt must succeed with a browser session even when no X-Merqa-Store header is sent.
	denyAttempt := call("POST", "/api/v1/developer/authorization", `{"device_name":"Untrusted","scopes":["theme.read"]}`, "", false)
	if denyAttempt.Code != 200 {
		t.Fatalf("start deny attempt: %d %s", denyAttempt.Code, denyAttempt.Body)
	}
	var da struct {
		Data module.Attempt `json:"data"`
	}
	if err = json.Unmarshal(denyAttempt.Body.Bytes(), &da); err != nil {
		t.Fatal(err)
	}
	denyReq := httptest.NewRequest("POST", "/api/v1/developer/decision", strings.NewReader(`{"user_code":"`+da.Data.UserCode+`","approve":false}`))
	denyReq.Header.Set("Content-Type", "application/json")
	denyReq.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session.Token})
	denyW := httptest.NewRecorder()
	r.ServeHTTP(denyW, denyReq)
	if denyW.Code != 204 {
		t.Fatalf("browser deny without store header: %d %s", denyW.Code, denyW.Body)
	}
	now = now.Add(6 * time.Second)
	w = call("POST", "/api/v1/developer/token", `{"device_code":"`+a.Data.DeviceCode+`"}`, "", false)
	if w.Code != 200 {
		t.Fatalf("exchange: %d %s", w.Code, w.Body)
	}
	var token struct {
		Data module.Tokens `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &token)

	if w = call("POST", "/api/v1/developer/uploads", `{"operation_id":"`+uuid.NewString()+`","theme_id":"`+th.ID.String()+`","base_revision_id":"`+uuid.NewString()+`","digest":"abc","files":[],"runtime":{"protocol_min":1,"protocol_max":1,"page_schema":1,"theme_contract":1,"engine_build":"test","runtime_build":"test","custom_code":false}}`, token.Data.AccessToken, false); w.Code != 401 {
		t.Fatalf("read-only upload token: %d %s", w.Code, w.Body)
	}
	if w = call("GET", "/api/v1/developer/runtime", "", "", true); w.Code != 401 {
		t.Fatalf("browser session accepted for runtime handshake: %d", w.Code)
	}
	w = call("GET", "/api/v1/developer/runtime", "", token.Data.AccessToken, false)
	var runtimeResponse struct {
		Data themedev.Runtime `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &runtimeResponse) != nil || themedev.CheckRuntime(runtimeResponse.Data) != nil || runtimeResponse.Data.CustomCode {
		t.Fatalf("runtime capability gate: %d %s", w.Code, w.Body)
	}
	if w = call("GET", "/api/v1/developer/whoami", "", token.Data.AccessToken, false); w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(w.Body.String(), `"storefront_origin":"https://shop.example.test"`) {
		t.Fatalf("device identity: %d %s", w.Code, w.Body)
	}
	historyPath := "/api/v1/developer/themes/" + th.ID.String() + "/history"
	if w = call("GET", historyPath, "", token.Data.AccessToken, false); w.Code != 200 {
		t.Fatalf("device history: %d %s", w.Code, w.Body)
	}
	var revision uuid.UUID
	if err = pool.QueryRow(ctx, `SELECT id FROM theme_revisions WHERE theme_id=$1`, th.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	revisionPath := "/api/v1/developer/revisions/" + revision.String()
	if w = call("GET", revisionPath, "", token.Data.AccessToken, false); w.Code != 200 || !strings.Contains(w.Body.String(), "assets/") {
		t.Fatalf("complete manifest: %d %s", w.Code, w.Body)
	}
	if w = call("GET", revisionPath+"/file?path=templates%2Findex.json", "", token.Data.AccessToken, false); w.Code != 200 {
		t.Fatalf("revision file: %d %s", w.Code, w.Body)
	}
	if w = call("GET", revisionPath+"/file?path=..%2F.env", "", token.Data.AccessToken, false); w.Code != 404 {
		t.Fatalf("traversal: %d", w.Code)
	}
	if w = call("GET", revisionPath, "", "", true); w.Code != 401 {
		t.Fatalf("browser cookie impersonated grant: %d", w.Code)
	}
	if w = call("POST", revisionPath+"/restore", `{"name":"not allowed"}`, token.Data.AccessToken, false); w.Code != 401 {
		t.Fatalf("read-only restore: %d", w.Code)
	}
	peerDB := pgtest.IsolatedPool(t)
	foreign := pgtest.Store(t, peerDB)
	peer := themes.New(themes.Deps{DB: peerDB, Assets: assetstore.Dir{Root: t.TempDir()}})
	other, err := peer.InstallStarter(ctx, foreign, "")
	if err != nil {
		t.Fatal(err)
	}
	if w = call("GET", "/api/v1/developer/themes/"+other.ID.String()+"/history", "", token.Data.AccessToken, false); w.Code != 404 {
		t.Fatalf("foreign history: %d", w.Code)
	}
	for _, path := range []string{"/api/v1/account", "/api/v1/developer/devices"} {
		if w = call("GET", path, "", token.Data.AccessToken, false); w.Code != 401 {
			t.Fatalf("bearer escaped into browser session at %s: %d", path, w.Code)
		}
	}
	if w = call("POST", "/api/v1/developer/authorization", `{"device_name":"x","scopes":["orders.write"]}`, "", false); w.Code != 422 {
		t.Fatalf("invalid scope: %d", w.Code)
	}
	if w = call("POST", "/api/v1/developer/authorization", `{"device_name":"x","scopes":["theme.read"],"store_id":"`+store.String()+`"}`, "", false); w.Code != 422 {
		t.Fatalf("store injection: %d", w.Code)
	}
	if w = call("POST", "/api/v1/developer/logout", "{}", token.Data.AccessToken, false); w.Code != 204 {
		t.Fatalf("logout: %d %s", w.Code, w.Body)
	}
	if w = call("GET", "/api/v1/developer/whoami", "", token.Data.AccessToken, false); w.Code != 401 {
		t.Fatalf("revocation: %d", w.Code)
	}
	if w = call("GET", revisionPath, "", token.Data.AccessToken, false); w.Code != 401 {
		t.Fatalf("revoked manifest access: %d", w.Code)
	}

}

func TestDeviceStartLimitsOneSourceOnly(t *testing.T) {
	pool := pgtest.Pool(t)
	r := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: pool, Now: time.Now}), nil, nil).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	start := func(forwarded string) int {
		req := httptest.NewRequest("POST", "/api/v1/developer/authorization", strings.NewReader(`{"device_name":"Source limit test","scopes":["theme.read"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:40000" // the local reverse proxy
		req.Header.Set("X-Forwarded-For", forwarded)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for i := range deviceStartsPerSource {
		if code := start("203.0.113.10"); code != 200 {
			t.Fatalf("start %d from one source: %d", i+1, code)
		}
	}
	if code := start("203.0.113.10"); code != 429 {
		t.Fatalf("the source past its limit: %d", code)
	}
	if code := start("203.0.113.11"); code != 200 {
		t.Fatalf("another source after the first hit its limit: %d", code)
	}
}
