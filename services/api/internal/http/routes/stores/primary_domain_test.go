package stores

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

// Settings › Domains makes a custom domain primary and goes back to the platform domain
// (custom-domains.md "Primary domain").
func TestSetPrimaryDomainRoute(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','fixture')`, user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,serves_market) VALUES('shop.merqa.test','platform',false),('www.brand.test','custom',false),('eu.brand.test','custom',true)`); err != nil {
		t.Fatal(err)
	}
	origin, err := module.ParseOrigin("https://{handle}.merqa.test")
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, Origin: origin})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	put := func(host string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/store/primary-domain", strings.NewReader(`{"host":`+host+`}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(identity.WithStore(ctx, user, store)))
		return rec.Code, rec.Body.String()
	}
	primaries := func(body string) string {
		t.Helper()
		var out struct {
			Data struct {
				Domains []struct {
					Host         string `json:"host"`
					Primary      bool   `json:"primary"`
					ServesMarket bool   `json:"serves_market"`
				} `json:"domains"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Data.Domains) != 3 {
			t.Fatal(body, err)
		}
		var hosts []string
		for _, d := range out.Data.Domains {
			if d.Primary {
				hosts = append(hosts, d.Host)
			}
			if d.ServesMarket != (d.Host == "eu.brand.test") {
				t.Errorf("%s serves_market=%v", d.Host, d.ServesMarket)
			}
		}
		return strings.Join(hosts, ",")
	}
	for _, host := range []string{"www.brand.test", "www.brand.test", "shop.merqa.test"} {
		if code, body := put(`"` + host + `"`); code != http.StatusOK || primaries(body) != host {
			t.Fatalf("%s: %d %s", host, code, body)
		}
	}
	for host, want := range map[string]string{`"gone.brand.test"`: "404 domain_not_found", `"eu.brand.test"`: "409 domain_serves_market", `"https://www.brand.test/"`: "422 domain_invalid", `""`: "422 "} {
		code, body := put(host)
		status, problem, _ := strings.Cut(want, " ")
		if status != strconv.Itoa(code) || !strings.Contains(body, problem) {
			t.Errorf("%s: %d %s; want %s", host, code, body, want)
		}
	}
	var events, byUser int
	if err := db.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE user_id=$1) FROM audit_events WHERE action='store.primary_domain_changed'`, user).Scan(&events, &byUser); err != nil || events != 2 || byUser != 2 {
		t.Fatal(events, byUser, err)
	}
}
