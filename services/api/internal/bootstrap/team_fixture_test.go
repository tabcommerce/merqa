package bootstrap

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type teamFixtureTransport func(*http.Request) (*http.Response, error)

func (f teamFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Real local identity, team DB transactions and authorization. Only Woo data
// is synthetic. The isolated schema is dropped at shutdown; no external calls.
func TestTeamBrowserFixture(t *testing.T) {
	if os.Getenv("PW_TEAM_BROWSER_TEST") != "1" {
		t.Skip("manual local team UI fixture")
	}
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	now := time.Now
	key, _ := sealedbox.GenerateKey()
	origin, _ := stores.ParseOrigin("https://{handle}.example.test")
	sc := &svc.ServiceContext{DB: db, Now: now, Logger: slog.Default(), SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin, Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	sessionFor := map[string]accounts.Session{}
	userFor := map[string]accounts.User{}
	for _, role := range []string{"owner", "staff", "marketer", "designer", "developer", "invitee"} {
		u, s, err := signUpVerified(ctx, m, db, strings.ToUpper(role[:1])+role[1:]+" Test", role+"@team.example.test", "team-fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		sessionFor[role] = s
		userFor[role] = u
	}
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET name='Atelier team test' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, userFor["owner"].ID); err != nil {
		t.Fatal(err)
	}

	teams := team.New(team.Deps{DB: db, Now: now})
	for _, role := range []string{"staff", "marketer", "designer", "developer"} {
		invite, err := teams.Invite(ctx, store, userFor["owner"].ID, userFor[role].Email, team.Assignment{Role: role})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = teams.Accept(ctx, userFor[role].ID, invite.Token); err != nil {
			t.Fatal(err)
		}
	}
	ga4Queries := atomic.Int32{}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/analytics/ga4/connection" {
				ga4Queries.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Use(http.NewCrossOriginProtection().Handler)
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	r.Get("/api/v1/team-fixture/stats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]int32{"ga4_queries": ga4Queries.Load()})
	})
	done := make(chan struct{}, 1)
	r.Get("/api/v1/team-fixture/login", func(w http.ResponseWriter, r *http.Request) {
		s, ok := sessionFor[r.URL.Query().Get("role")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		cookie := identity.SessionCookie(s.Token, s.ExpiresAt, false)
		http.SetCookie(w, &cookie)
		http.Redirect(w, r, "/store/"+store.String()+"/team", http.StatusSeeOther)
	})
	r.Post("/api/v1/team-fixture/stop", func(w http.ResponseWriter, r *http.Request) {
		select {
		case done <- struct{}{}:
		default:
		}
		w.WriteHeader(204)
	})
	l, err := net.Listen("tcp", "127.0.0.1:8090")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: r, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(l)
	t.Logf("Ready: store=%s; http://localhost:5184/api/v1/team-fixture/login?role=owner", store)
	select {
	case <-done:
	case <-time.After(45 * time.Minute):
	}
}
